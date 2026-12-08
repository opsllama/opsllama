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

package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/httpproxy"
)

// httpStatusErrFmt is the shared format for the Envelope.Error field built from
// an HTTP status code and (scrubbed, truncated) response body.
const httpStatusErrFmt = "HTTP %d: %s"

var (
	httpClientMu     sync.RWMutex
	noRedirectClient = defaultNoRedirectClient()
)

func defaultNoRedirectClient() *http.Client {
	transport, err := httpproxy.NewTransport("")
	if err != nil {
		return newNoRedirectClient(http.DefaultTransport)
	}
	return newNoRedirectClient(transport)
}

func newNoRedirectClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			// Never follow redirects; the provider APIs we target do not issue them
			// in normal operation, and following them could leak auth headers.
			return http.ErrUseLastResponse
		},
	}
}

func closeIdleConnections(client *http.Client) {
	if client == nil || client.Transport == nil {
		return
	}
	if tr, ok := client.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
}

// ConfigureHTTPProxy rebuilds the shared tool HTTP client for proxyURL. When
// proxyURL is empty the client falls back to http.ProxyFromEnvironment. Call
// once per run before any outbound tool HTTP requests.
func ConfigureHTTPProxy(proxyURL string) error {
	transport, err := httpproxy.NewTransport(proxyURL)
	if err != nil {
		return err
	}
	client := newNoRedirectClient(transport)
	httpClientMu.Lock()
	old := noRedirectClient
	noRedirectClient = client
	httpClientMu.Unlock()
	closeIdleConnections(old)
	return nil
}

func toolHTTPClient() *http.Client {
	httpClientMu.RLock()
	defer httpClientMu.RUnlock()
	return noRedirectClient
}

// DoHTTPWithLimit performs an HTTP request, checks the response body size limit, and returns the body and status code.
// Redirects are not followed (CheckRedirect returns http.ErrUseLastResponse) to prevent custom authentication headers
// such as DD-API-KEY or API-Key from being forwarded to an attacker-controlled redirect target.
func DoHTTPWithLimit(req *http.Request, maxToolBytes int, timeout time.Duration) ([]byte, int, error) {
	if timeout > 0 {
		ctx, cancel := context.WithTimeout(req.Context(), timeout)
		defer cancel()
		req = req.WithContext(ctx)
	}

	// #nosec G704 -- the request URL is built from an operator-configured provider
	// endpoint (e.g. deps.DatadogURL), not from model or end-user input, and redirects
	// are disabled above so auth headers cannot leak to an attacker-controlled target.
	resp, err := toolHTTPClient().Do(req)
	if err != nil {
		return nil, 0, err
	}
	// Safe to discard Close error here as we only read from the body, and the connection is closed.
	defer func() { _ = resp.Body.Close() }()

	limit := int64(maxToolBytes) * 2
	if limit <= 0 {
		limit = 10 * 1024 * 1024 // 10MB default fallback
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("failed to read response body: %w", err)
	}
	if int64(len(respBody)) > limit {
		return nil, resp.StatusCode, fmt.Errorf("response body exceeded limit of %d bytes", limit)
	}

	return respBody, resp.StatusCode, nil
}

// MapAPIResponseError converts HTTP errors (4xx, 5xx) or unexpected status codes from Datadog/NewRelic to an Envelope.
func MapAPIResponseError(apiName string, statusCode int, body []byte) (Envelope, error) {
	bodyStr := ScrubRedact(string(body))
	if len(bodyStr) > 512 {
		bodyStr = bodyStr[:512] + "..."
	}

	if statusCode >= 200 && statusCode < 300 {
		return Envelope{
			Outcome:   OutcomeError,
			Summary:   fmt.Sprintf("unexpected successful status from %s API (HTTP %d)", apiName, statusCode),
			Error:     fmt.Sprintf(httpStatusErrFmt, statusCode, bodyStr),
			Retryable: false,
		}, nil
	}

	if statusCode >= 300 && statusCode < 400 {
		return Envelope{
			Outcome:   OutcomeError,
			Summary:   fmt.Sprintf("unexpected redirect from %s API (redirects are not followed)", apiName),
			Error:     fmt.Sprintf(httpStatusErrFmt, statusCode, bodyStr),
			Retryable: false,
		}, nil
	}

	if statusCode == http.StatusUnauthorized {
		return Envelope{
			Outcome:   OutcomeBlocked,
			Summary:   fmt.Sprintf("authentication failed for %s API (HTTP 401): check the configured credentials or headers", apiName),
			Error:     fmt.Sprintf(httpStatusErrFmt, statusCode, bodyStr),
			Retryable: false,
		}, nil
	}

	if statusCode == http.StatusForbidden {
		return Envelope{
			Outcome:   OutcomeBlocked,
			Summary:   fmt.Sprintf("permission denied by %s API (HTTP 403): check the credentials and their permissions or scopes", apiName),
			Error:     fmt.Sprintf(httpStatusErrFmt, statusCode, bodyStr),
			Retryable: false,
		}, nil
	}

	if statusCode == http.StatusTooManyRequests {
		return Envelope{
			Outcome:   OutcomeError,
			Summary:   apiName + " rate limit exceeded (HTTP 429)",
			Error:     fmt.Sprintf(httpStatusErrFmt, statusCode, bodyStr),
			Retryable: true,
		}, nil
	}

	if statusCode >= 400 && statusCode < 500 {
		return Envelope{
			Outcome:   OutcomeError,
			Summary:   fmt.Sprintf("%s client error (HTTP %d)", apiName, statusCode),
			Error:     fmt.Sprintf(httpStatusErrFmt, statusCode, bodyStr),
			Retryable: false,
		}, nil
	}

	return Envelope{}, fmt.Errorf("%s server error: HTTP %d: %s", strings.ToLower(apiName), statusCode, bodyStr)
}

// MapExecutionError converts common execution errors (breaker open, canceled context, general errors) to an Envelope.
func MapExecutionError(err error, summaryText string) (Envelope, error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Envelope{}, err
	}
	if guard.IsOpenCircuit(err) {
		return Envelope{Outcome: OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
	}
	return Envelope{
		Outcome:   OutcomeError,
		Summary:   summaryText,
		Error:     ScrubRedact(err.Error()),
		Retryable: true,
	}, nil
}
