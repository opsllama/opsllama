// Copyright 2026 Thiago Gonzaga
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package clients

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

type funcTokenSource struct {
	fn func() (*oauth2.Token, error)
}

func (f funcTokenSource) Token() (*oauth2.Token, error) { return f.fn() }

func TestIsGKEExecPlugin(t *testing.T) {
	cases := []struct {
		name string
		exec *clientcmdapi.ExecConfig
		want bool
	}{
		{name: "nil", exec: nil, want: false},
		{
			name: "exact gke-gcloud-auth-plugin",
			exec: &clientcmdapi.ExecConfig{
				Command:            "gke-gcloud-auth-plugin",
				APIVersion:         "client.authentication.k8s.io/v1beta1",
				ProvideClusterInfo: true,
			},
			want: true,
		},
		{
			name: "full path rejected",
			exec: &clientcmdapi.ExecConfig{Command: "/usr/bin/gke-gcloud-auth-plugin"},
			want: false,
		},
		{
			name: "different command rejected",
			exec: &clientcmdapi.ExecConfig{Command: "kubelogin"},
			want: false,
		},
		{
			name: "extra args rejected",
			exec: &clientcmdapi.ExecConfig{Command: "gke-gcloud-auth-plugin", Args: []string{"--use_application_default_credentials"}},
			want: false,
		},
		{
			name: "custom env rejected",
			exec: &clientcmdapi.ExecConfig{
				Command: "gke-gcloud-auth-plugin",
				Env:     []clientcmdapi.ExecEnvVar{{Name: "CLOUDSDK_CONFIG", Value: "/tmp"}},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isGKEExecPlugin(tc.exec))
		})
	}
}

func TestHasOtherAuthCredentials(t *testing.T) {
	cases := []struct {
		name string
		auth clientcmdapi.AuthInfo
		want bool
	}{
		{
			name: "exec only",
			auth: clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{Command: gkeAuthPluginCommand}},
			want: false,
		},
		{name: "token", auth: clientcmdapi.AuthInfo{Token: "tok"}, want: true},
		{name: "tokenFile", auth: clientcmdapi.AuthInfo{TokenFile: t.TempDir()}, want: true},
		{name: "username", auth: clientcmdapi.AuthInfo{Username: "admin"}, want: true},
		{name: "password", auth: clientcmdapi.AuthInfo{Password: "pw"}, want: true},
		{name: "clientCertificate", auth: clientcmdapi.AuthInfo{ClientCertificate: "/path/cert.pem"}, want: true},
		{name: "clientCertificateData", auth: clientcmdapi.AuthInfo{ClientCertificateData: []byte("pem")}, want: true},
		{name: "clientKey", auth: clientcmdapi.AuthInfo{ClientKey: "/path/key.pem"}, want: true},
		{name: "clientKeyData", auth: clientcmdapi.AuthInfo{ClientKeyData: []byte("key")}, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, hasOtherAuthCredentials(&tc.auth))
		})
	}
}

func TestGKETokenSource_NewAndErrors(t *testing.T) {
	orig := googleDefaultTokenSource
	t.Cleanup(func() { googleDefaultTokenSource = orig })

	t.Run("invalid proxy URL fails", func(t *testing.T) {
		_, err := newGKETokenSource(context.Background(), "://bad-proxy")
		require.ErrorContains(t, err, "gke token proxy")
	})

	t.Run("missing ADC includes hint", func(t *testing.T) {
		googleDefaultTokenSource = func(context.Context, ...string) (oauth2.TokenSource, error) {
			return nil, errors.New("could not find default credentials")
		}
		_, err := newGKETokenSource(context.Background(), "")
		require.ErrorContains(t, err, "gcloud auth application-default login")
		require.ErrorContains(t, err, "could not find default credentials")
	})

	t.Run("token fetch attaches proxy client and exact scopes", func(t *testing.T) {
		var gotScopes []string
		var hasHTTPClient bool
		googleDefaultTokenSource = func(ctx context.Context, scopes ...string) (oauth2.TokenSource, error) {
			gotScopes = scopes
			_, hasHTTPClient = ctx.Value(oauth2.HTTPClient).(*http.Client)
			return funcTokenSource{fn: func() (*oauth2.Token, error) {
				return &oauth2.Token{AccessToken: "gke-tok-1"}, nil
			}}, nil
		}
		src, err := newGKETokenSource(context.Background(), "http://127.0.0.1:8080")
		require.NoError(t, err)
		require.True(t, hasHTTPClient)
		require.Equal(t, gkeTokenScopes, gotScopes)

		tok, err := src.token(context.Background())
		require.NoError(t, err)
		require.Equal(t, "gke-tok-1", tok)
	})

	t.Run("token error includes hint", func(t *testing.T) {
		googleDefaultTokenSource = func(context.Context, ...string) (oauth2.TokenSource, error) {
			return funcTokenSource{fn: func() (*oauth2.Token, error) {
				return nil, errors.New("invalid_grant")
			}}, nil
		}
		src, err := newGKETokenSource(context.Background(), "")
		require.NoError(t, err)
		_, err = src.token(context.Background())
		require.ErrorContains(t, err, "invalid_grant")
		require.ErrorContains(t, err, "gcloud auth application-default login")
	})

	t.Run("nil context falls back to background", func(t *testing.T) {
		googleDefaultTokenSource = func(ctx context.Context, _ ...string) (oauth2.TokenSource, error) {
			require.NotNil(t, ctx)
			return funcTokenSource{fn: func() (*oauth2.Token, error) {
				return &oauth2.Token{AccessToken: "bg-tok"}, nil
			}}, nil
		}
		var nilCtx context.Context
		src, err := newGKETokenSource(nilCtx, "")
		require.NoError(t, err)
		tok, err := src.token(context.Background())
		require.NoError(t, err)
		require.Equal(t, "bg-tok", tok)
	})

	t.Run("empty access token fails", func(t *testing.T) {
		googleDefaultTokenSource = func(context.Context, ...string) (oauth2.TokenSource, error) {
			return funcTokenSource{fn: func() (*oauth2.Token, error) {
				return &oauth2.Token{AccessToken: ""}, nil
			}}, nil
		}
		src, err := newGKETokenSource(context.Background(), "")
		require.NoError(t, err)
		_, err = src.token(context.Background())
		require.ErrorContains(t, err, "empty token")
	})
}

func TestGKETokenSource_InvalidateRecreatesSource(t *testing.T) {
	calls := 0
	src := &gkeTokenSource{
		baseCtx: context.Background(),
		newSource: func(context.Context) (oauth2.TokenSource, error) {
			calls++
			tok := "tok-" + strconv.Itoa(calls)
			return funcTokenSource{fn: func() (*oauth2.Token, error) {
				return &oauth2.Token{AccessToken: tok}, nil
			}}, nil
		},
	}

	tok1, err := src.token(context.Background())
	require.NoError(t, err)
	require.Equal(t, "tok-1", tok1)

	// Invalidating an older token must keep the current source.
	src.invalidate("stale")
	require.NotNil(t, src.ts)

	// Invalidating the active token forces a fresh source on the next call.
	src.invalidate("tok-1")
	require.Nil(t, src.ts)

	tok2, err := src.token(context.Background())
	require.NoError(t, err)
	require.Equal(t, "tok-2", tok2)
	require.Equal(t, 2, calls)

	// Canceled caller context when rebuilding the source fails promptly.
	src.invalidate("tok-2")
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = src.token(canceledCtx)
	require.ErrorIs(t, err, context.Canceled)

	// Source creation failure during rebuild surfaces ADC hint.
	failSrc := &gkeTokenSource{
		baseCtx: context.Background(),
		newSource: func(context.Context) (oauth2.TokenSource, error) {
			return nil, errors.New("adc disappeared")
		},
	}
	_, err = failSrc.token(context.Background())
	require.ErrorContains(t, err, "adc disappeared")
	require.ErrorContains(t, err, "gcloud auth application-default login")
}

func TestGKETokenSource_BearerTransportRetriesOn401(t *testing.T) {
	srv, seen := rejectingServer(t, map[string]bool{"tok-1": true})
	calls := 0
	src := &gkeTokenSource{
		baseCtx: context.Background(),
		newSource: func(context.Context) (oauth2.TokenSource, error) {
			calls++
			tok := "tok-" + strconv.Itoa(calls)
			return funcTokenSource{fn: func() (*oauth2.Token, error) {
				return &oauth2.Token{AccessToken: tok}, nil
			}}, nil
		},
	}
	rt := &bearerTransport{src: src, inner: http.DefaultTransport}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, []string{"Bearer tok-1|", "Bearer tok-2|"}, seen())
	require.Equal(t, 2, calls)
}
