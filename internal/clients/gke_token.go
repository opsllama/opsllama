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
	"fmt"
	"net/http"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/opsllama/opsllama/internal/httpproxy"
)

const (
	gkeAuthPluginCommand = "gke-gcloud-auth-plugin"
	gkeTokenHTTPTimeout  = 30 * time.Second
)

// gkeTokenScopes are the OAuth2 scopes requested by gke-gcloud-auth-plugin
// when minting bearer tokens for GKE API servers.
var gkeTokenScopes = []string{
	"https://www.googleapis.com/auth/cloud-platform",
	"https://www.googleapis.com/auth/userinfo.email",
}

// googleDefaultTokenSource is a test seam for google.DefaultTokenSource.
var googleDefaultTokenSource = google.DefaultTokenSource

// isGKEExecPlugin reports whether exec is the exact gke-gcloud-auth-plugin
// configuration handled in-process via Google Application Default Credentials.
// Extra arguments or custom env entries are rejected so no unexpected flags or
// credential overrides pass silently.
func isGKEExecPlugin(exec *clientcmdapi.ExecConfig) bool {
	return exec != nil &&
		exec.Command == gkeAuthPluginCommand &&
		len(exec.Args) == 0 &&
		len(exec.Env) == 0
}

// hasOtherAuthCredentials reports whether a carries any static credential
// alongside an exec plugin (which could otherwise override or bypass the
// in-process ADC bearer token and break 401 refresh).
func hasOtherAuthCredentials(a *clientcmdapi.AuthInfo) bool {
	return a.Token != "" ||
		a.TokenFile != "" ||
		a.Username != "" ||
		a.Password != "" ||
		a.ClientCertificate != "" ||
		len(a.ClientCertificateData) > 0 ||
		a.ClientKey != "" ||
		len(a.ClientKeyData) > 0
}

// gkeTokenSource fetches and refreshes GKE bearer tokens in-process from
// Google Application Default Credentials without executing any external binary.
type gkeTokenSource struct {
	baseCtx   context.Context
	newSource func(context.Context) (oauth2.TokenSource, error)

	mu        sync.Mutex
	ts        oauth2.TokenSource
	lastToken string
}

func newGKETokenSource(ctx context.Context, proxyURL string) (*gkeTokenSource, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		httpClient *http.Client
		err        error
	)
	if proxyURL != "" {
		httpClient, err = httpproxy.NewClient(proxyURL)
		if err != nil {
			return nil, fmt.Errorf("kube: gke token proxy: %w", err)
		}
		httpClient.Timeout = gkeTokenHTTPTimeout
	} else {
		httpClient = &http.Client{Timeout: gkeTokenHTTPTimeout}
	}

	tsCtx := context.WithValue(ctx, oauth2.HTTPClient, httpClient)
	newSource := func(callCtx context.Context) (oauth2.TokenSource, error) {
		return googleDefaultTokenSource(callCtx, gkeTokenScopes...)
	}
	ts, err := newSource(tsCtx)
	if err != nil {
		return nil, fmt.Errorf(
			"kube: load Google Application Default Credentials for GKE: %w; run \"gcloud auth application-default login\" or set GOOGLE_APPLICATION_CREDENTIALS",
			err,
		)
	}
	return &gkeTokenSource{
		baseCtx:   tsCtx,
		newSource: newSource,
		ts:        ts,
	}, nil
}

func (s *gkeTokenSource) token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.ts == nil {
		// Derive the refreshed source from baseCtx so oauth2.HTTPClient stays
		// attached while respecting cancellation if the caller passes a live ctx.
		callCtx := s.baseCtx
		if ctx != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		ts, err := s.newSource(callCtx)
		if err != nil {
			return "", fmt.Errorf(
				"kube: load Google Application Default Credentials for GKE: %w; run \"gcloud auth application-default login\" or set GOOGLE_APPLICATION_CREDENTIALS",
				err,
			)
		}
		s.ts = ts
	}

	tok, err := s.ts.Token()
	if err != nil {
		return "", fmt.Errorf(
			"kube: fetch GKE access token: %w; run \"gcloud auth application-default login\" or check GOOGLE_APPLICATION_CREDENTIALS",
			err,
		)
	}
	if tok == nil || tok.AccessToken == "" {
		return "", errors.New("kube: fetch GKE access token: empty token returned by Google ADC")
	}
	s.lastToken = tok.AccessToken
	return tok.AccessToken, nil
}

// invalidate drops the cached token source if its last issued token matches
// tok, forcing the next call to obtain a fresh credential from ADC.
func (s *gkeTokenSource) invalidate(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastToken == tok {
		s.ts = nil
		s.lastToken = ""
	}
}
