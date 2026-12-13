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

// Package httpproxy configures outbound HTTP transports from an explicit proxy
// URL or from the HTTPS_PROXY/NO_PROXY environment variables.
package httpproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/proxy"
)

// ValidateURL checks that raw is empty or a well-formed proxy URL with scheme
// http, https, or socks5 and a non-empty host.
func ValidateURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid --proxy: %w", err)
	}
	switch u.Scheme {
	case "http", "https", "socks5":
	default:
		return fmt.Errorf("invalid --proxy: scheme %q is not supported (want http, https, or socks5)", u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("invalid --proxy: missing host (got %q)", raw)
	}
	return nil
}

// NewTransport returns an http.Transport configured for proxyURL. When
// proxyURL is empty the transport uses http.ProxyFromEnvironment, which
// respects HTTPS_PROXY and NO_PROXY.
func NewTransport(proxyURL string) (*http.Transport, error) {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("httpproxy: unexpected DefaultTransport type %T", http.DefaultTransport)
	}
	configure, err := TransportOption(proxyURL)
	if err != nil {
		return nil, err
	}
	transport := base.Clone()
	configure(transport)
	return transport, nil
}

// TransportOption validates proxyURL and returns a function that routes an
// existing http.Transport through it. Use it when another library owns the
// transport, such as the AWS SDK's BuildableClient, so the library's own
// settings (custom CA bundles, timeouts) are kept. When proxyURL is empty the
// option sets http.ProxyFromEnvironment, which respects HTTPS_PROXY and
// NO_PROXY.
func TransportOption(proxyURL string) (func(*http.Transport), error) {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" {
		return func(tr *http.Transport) { tr.Proxy = http.ProxyFromEnvironment }, nil
	}

	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("httpproxy: invalid URL: %w", err)
	}

	switch u.Scheme {
	case "http", "https":
		proxyFunc := http.ProxyURL(u)
		return func(tr *http.Transport) { tr.Proxy = proxyFunc }, nil
	case "socks5":
		dialer, err := proxy.FromURL(u, proxy.Direct)
		if err != nil {
			return nil, fmt.Errorf("httpproxy: socks5: %w", err)
		}
		return func(tr *http.Transport) {
			tr.Proxy = nil
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				return dialContext(dialer, ctx, network, addr)
			}
		}, nil
	default:
		return nil, fmt.Errorf("httpproxy: unsupported scheme %q (want http, https, or socks5)", u.Scheme)
	}
}

// ProxyFunc returns the http.Transport.Proxy function for proxyURL. When
// proxyURL is empty it returns http.ProxyFromEnvironment. This helper is for
// HTTP-based OTLP exporters; socks5 proxies require a custom transport via
// NewTransport instead.
func ProxyFunc(proxyURL string) (func(*http.Request) (*url.URL, error), error) {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" {
		return http.ProxyFromEnvironment, nil
	}
	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("httpproxy: invalid URL: %w", err)
	}
	switch u.Scheme {
	case "http", "https":
		return http.ProxyURL(u), nil
	case "socks5":
		return nil, errors.New("httpproxy: socks5 proxy requires a custom HTTP client transport")
	default:
		return nil, fmt.Errorf("httpproxy: unsupported scheme %q (want http, https, or socks5)", u.Scheme)
	}
}

func dialContext(dialer proxy.Dialer, ctx context.Context, network, addr string) (net.Conn, error) {
	if cd, ok := dialer.(proxy.ContextDialer); ok {
		return cd.DialContext(ctx, network, addr)
	}
	return dialer.Dial(network, addr)
}

// NewClient returns an http.Client using NewTransport(proxyURL).
func NewClient(proxyURL string) (*http.Client, error) {
	transport, err := NewTransport(proxyURL)
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: transport}, nil
}
