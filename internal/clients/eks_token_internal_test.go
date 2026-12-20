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
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/stretchr/testify/require"
)

// eksVerifierParams are the only query parameters the EKS token verifier
// (aws-iam-authenticator) accepts in the presigned URL; any other parameter
// makes it reject the token with 401.
var eksVerifierParams = map[string]bool{
	"action":               true,
	"version":              true,
	"x-amz-algorithm":      true,
	"x-amz-credential":     true,
	"x-amz-date":           true,
	"x-amz-expires":        true,
	"x-amz-security-token": true,
	"x-amz-signature":      true,
	"x-amz-signedheaders":  true,
}

func decodeEKSToken(t *testing.T, tok string) *url.URL {
	t.Helper()
	require.True(t, strings.HasPrefix(tok, eksPresignScheme), "token must start with %q", eksPresignScheme)
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(tok, eksPresignScheme))
	require.NoError(t, err, "token must be unpadded URL-safe base64")
	u, err := url.Parse(string(raw))
	require.NoError(t, err)
	return u
}

// TestGetEKSToken_MeetsVerifierRules checks the token against the rules the
// EKS authenticator enforces, for long-lived and temporary (SSO/STS)
// credentials. A missing X-Amz-Expires made every EKS request fail with 401.
func TestGetEKSToken_MeetsVerifierRules(t *testing.T) {
	cases := []struct {
		name         string
		sessionToken string
	}{
		{name: "long-lived keys"},
		{name: "temporary session credentials", sessionToken: "session-token-value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := aws.Config{
				Region:      "us-east-1",
				Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", tc.sessionToken),
			}
			tok, err := getEKSToken(context.Background(), cfg, "prod-cluster")
			require.NoError(t, err)
			u := decodeEKSToken(t, tok)

			require.Equal(t, "https", u.Scheme)
			require.Equal(t, "sts.us-east-1.amazonaws.com", u.Host)

			q := url.Values{}
			for k, v := range u.Query() {
				require.True(t, eksVerifierParams[strings.ToLower(k)], "parameter %q is not accepted by the EKS verifier", k)
				q[strings.ToLower(k)] = v
			}
			require.Equal(t, "GetCallerIdentity", q.Get("action"))

			expires, err := strconv.Atoi(q.Get("x-amz-expires"))
			require.NoError(t, err, "X-Amz-Expires must be present")
			require.GreaterOrEqual(t, expires, 0)
			require.LessOrEqual(t, expires, 900)

			require.Contains(t, strings.Split(q.Get("x-amz-signedheaders"), ";"), eksClusterIDHeader)

			if tc.sessionToken != "" {
				require.Equal(t, tc.sessionToken, q.Get("x-amz-security-token"))
			} else {
				require.Empty(t, q.Get("x-amz-security-token"))
			}
		})
	}
}

func TestEKSTokenSource_CachesUntilRefreshWindow(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	calls := 0
	src := &eksTokenSource{
		clusterName: "c",
		now:         func() time.Time { return now },
		generate: func(context.Context, aws.Config, string) (string, error) {
			calls++
			return "tok-" + strconv.Itoa(calls), nil
		},
	}

	tok, err := src.token(context.Background())
	require.NoError(t, err)
	require.Equal(t, "tok-1", tok)

	now = now.Add(eksTokenLifetime - eksTokenRefreshBefore - time.Second)
	tok, err = src.token(context.Background())
	require.NoError(t, err)
	require.Equal(t, "tok-1", tok, "token reused before the refresh window")

	now = now.Add(2 * time.Second)
	tok, err = src.token(context.Background())
	require.NoError(t, err)
	require.Equal(t, "tok-2", tok, "token renewed before it expires")
}

func TestEKSTokenSource_GenerateErrorKeepsNoToken(t *testing.T) {
	src := &eksTokenSource{
		now: time.Now,
		generate: func(context.Context, aws.Config, string) (string, error) {
			return "", errors.New("presign failed")
		},
	}
	_, err := src.token(context.Background())
	require.ErrorContains(t, err, "presign failed")
	require.Empty(t, src.cached)
}

func TestEKSBearerTransport_SetsCurrentToken(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	src := &eksTokenSource{
		now:      time.Now,
		generate: func(context.Context, aws.Config, string) (string, error) { return "k8s-aws-v1.abc", nil },
	}
	rt := &bearerTransport{src: src, inner: http.DefaultTransport}
	client := &http.Client{Transport: rt}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	// An explicit Authorization header is left alone.
	req2, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	req2.Header.Set("Authorization", "Bearer other")
	resp, err = client.Do(req2)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Equal(t, []string{"Bearer k8s-aws-v1.abc", "Bearer other"}, got)
	require.Equal(t, http.DefaultTransport, rt.WrappedRoundTripper())
}

func TestEKSBearerTransport_TokenErrorFailsRequest(t *testing.T) {
	src := &eksTokenSource{
		now: time.Now,
		generate: func(context.Context, aws.Config, string) (string, error) {
			return "", errors.New("expired SSO session")
		},
	}
	rt := &bearerTransport{src: src, inner: http.DefaultTransport}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:1", nil)
	require.NoError(t, err)
	_, err = rt.RoundTrip(req) //nolint:bodyclose // no response on error
	require.ErrorContains(t, err, "expired SSO session")
}

// rejectingServer returns 401 for every token in reject and 200 otherwise,
// recording the Authorization header and body of each request.
func rejectingServer(t *testing.T, reject map[string]bool) (*httptest.Server, func() []string) {
	t.Helper()
	var (
		mu   sync.Mutex
		seen []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		auth := r.Header.Get("Authorization")
		mu.Lock()
		seen = append(seen, auth+"|"+string(body))
		mu.Unlock()
		if reject[strings.TrimPrefix(auth, "Bearer ")] {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func sequenceSource(tokens ...string) *eksTokenSource {
	i := 0
	return &eksTokenSource{
		now: time.Now,
		generate: func(context.Context, aws.Config, string) (string, error) {
			if i >= len(tokens) {
				return "", errors.New("no more tokens")
			}
			tok := tokens[i]
			i++
			return tok, nil
		},
	}
}

func TestEKSBearerTransport_RetriesOnceWithFreshTokenOn401(t *testing.T) {
	srv, seen := rejectingServer(t, map[string]bool{"stale": true})
	src := sequenceSource("stale", "fresh")
	rt := &bearerTransport{src: src, inner: http.DefaultTransport}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, strings.NewReader("payload"))
	require.NoError(t, err)
	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, []string{"Bearer stale|payload", "Bearer fresh|payload"}, seen(), "body is replayed on retry")
	require.Equal(t, "fresh", src.cached)
}

func TestEKSBearerTransport_SecondRejectionIsReturned(t *testing.T) {
	srv, seen := rejectingServer(t, map[string]bool{"a": true, "b": true})
	rt := &bearerTransport{src: sequenceSource("a", "b"), inner: http.DefaultTransport}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	require.Len(t, seen(), 2, "retried exactly once")
}

func TestEKSBearerTransport_NoRetryWhenBodyCannotBeReplayed(t *testing.T) {
	srv, seen := rejectingServer(t, map[string]bool{"stale": true})
	rt := &bearerTransport{src: sequenceSource("stale", "fresh"), inner: http.DefaultTransport}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, io.NopCloser(strings.NewReader("once")))
	require.NoError(t, err)
	req.GetBody = nil
	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	require.Len(t, seen(), 1)
}

func TestEKSBearerTransport_KeepsOriginal401WhenRegenerationFails(t *testing.T) {
	srv, seen := rejectingServer(t, map[string]bool{"stale": true})
	rt := &bearerTransport{src: sequenceSource("stale"), inner: http.DefaultTransport}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	require.Len(t, seen(), 1)
}

func TestEKSTokenSource_InvalidateKeepsRenewedToken(t *testing.T) {
	src := &eksTokenSource{cached: "renewed"}
	src.invalidate("old")
	require.Equal(t, "renewed", src.cached)
	src.invalidate("renewed")
	require.Empty(t, src.cached)
}

func TestNewKubeClientsFromEKS_TokenFailureFailsConnect(t *testing.T) {
	endpoint := "https://example.eks.amazonaws.com"
	ca := base64.StdEncoding.EncodeToString([]byte("not-a-real-ca"))
	name := "prod"
	awsClients := &AWSClients{Config: aws.Config{
		Region: "us-east-1",
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{}, errors.New("SSO session expired")
		}),
	}}
	_, err := NewKubeClientsFromEKS(context.Background(), &eksTypes.Cluster{
		Name:                 &name,
		Endpoint:             &endpoint,
		CertificateAuthority: &eksTypes.Certificate{Data: &ca},
	}, awsClients)
	require.ErrorContains(t, err, "prod")
}

func TestEKSBearerTransport_GetBodyErrorFailsRequest(t *testing.T) {
	rt := &bearerTransport{src: sequenceSource("tok"), inner: http.DefaultTransport}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://127.0.0.1:1", strings.NewReader("x"))
	require.NoError(t, err)
	req.GetBody = func() (io.ReadCloser, error) { return nil, errors.New("body gone") }
	_, err = rt.RoundTrip(req) //nolint:bodyclose // no response on error
	require.ErrorContains(t, err, "body gone")
}
