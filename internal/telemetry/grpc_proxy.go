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

package telemetry

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"
	"google.golang.org/grpc"
)

// proxyTLSConfig builds the TLS client config for HTTPS forward proxies.
// Tests may override it via setProxyTLSConfigForTest in grpc_proxy_test.go.
var proxyTLSConfig = func(hostname string) *tls.Config {
	return &tls.Config{ServerName: hostname}
}

// socks5Constructor is the SOCKS5 dialer factory; tests may override it.
var socks5Constructor = proxy.SOCKS5

// proxyTCPDialContext dials the proxy TCP endpoint; tests may override it.
var proxyTCPDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

// proxyTLSDialContext dials the proxy TLS endpoint; tests may override it.
var proxyTLSDialContext = func(ctx context.Context, network, addr string, config *tls.Config) (net.Conn, error) {
	var d tls.Dialer
	d.Config = config
	return d.DialContext(ctx, network, addr)
}

// grpcDialOptions returns gRPC dial options that route connections through
// proxyURL. When proxyURL is empty, nil is returned so gRPC keeps its default
// direct-connection dialer.
func grpcDialOptions(proxyURL string) ([]grpc.DialOption, error) {
	if proxyURL == "" {
		return nil, nil
	}
	dialer, err := grpcContextDialer(proxyURL)
	if err != nil {
		return nil, err
	}
	return []grpc.DialOption{grpc.WithContextDialer(dialer)}, nil
}

func grpcContextDialer(proxyURL string) (func(context.Context, string) (net.Conn, error), error) {
	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, errors.New("proxy URL: malformed URL")
	}
	if u.Hostname() == "" {
		return nil, errors.New("proxy URL: missing host")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	switch u.Scheme {
	case "http", "https":
		return httpProxyDialer(u), nil
	case "socks5":
		return socks5ProxyDialer(u)
	default:
		return nil, fmt.Errorf("proxy URL: unsupported scheme %q", u.Scheme)
	}
}

func httpProxyDialer(u *url.URL) func(context.Context, string) (net.Conn, error) {
	proxyAddr := u.Host
	if _, _, err := net.SplitHostPort(proxyAddr); err != nil {
		port := "80"
		if u.Scheme == "https" {
			port = "443"
		}
		proxyAddr = net.JoinHostPort(u.Hostname(), port)
	}
	var proxyAuth string
	if u.User != nil {
		pw, _ := u.User.Password()
		proxyAuth = base64.StdEncoding.EncodeToString([]byte(u.User.Username() + ":" + pw))
	}
	return func(ctx context.Context, addr string) (net.Conn, error) {
		var conn net.Conn
		var err error
		if u.Scheme == "https" {
			conn, err = proxyTLSDialContext(ctx, "tcp", proxyAddr, proxyTLSConfig(u.Hostname()))
		} else {
			conn, err = proxyTCPDialContext(ctx, "tcp", proxyAddr)
		}
		if err != nil {
			return nil, fmt.Errorf("proxy dial: %w", err)
		}
		if deadline, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(deadline)
		}
		connectReq := &http.Request{
			Method: http.MethodConnect,
			URL:    &url.URL{Opaque: addr},
			Host:   addr,
			Header: make(http.Header),
		}
		if proxyAuth != "" {
			connectReq.Header.Set("Proxy-Authorization", "Basic "+proxyAuth)
		}
		type connectResult struct {
			statusCode int
			status     string
			err        error
		}
		done := make(chan connectResult, 1)
		go func() {
			if err := connectReq.Write(conn); err != nil {
				done <- connectResult{err: fmt.Errorf("proxy CONNECT write: %w", err)}
				return
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), connectReq)
			if err != nil {
				done <- connectResult{err: fmt.Errorf("proxy CONNECT response: %w", err)}
				return
			}
			if resp.Body != nil {
				// Safe to discard Close error as we only need the response status and the connection is closed/returned.
				_ = resp.Body.Close()
			}
			done <- connectResult{statusCode: resp.StatusCode, status: resp.Status}
		}()
		select {
		case <-ctx.Done():
			// Safe to discard Close error because the context has been canceled or expired.
			_ = conn.Close()
			return nil, ctx.Err()
		case r := <-done:
			if r.err != nil {
				// Safe to discard Close error because connection establishment already failed.
				_ = conn.Close()
				return nil, r.err
			}
			if r.statusCode != http.StatusOK {
				// Safe to discard Close error because the proxy returned a non-OK status.
				_ = conn.Close()
				return nil, fmt.Errorf("proxy CONNECT failed: %s", r.status)
			}
			_ = conn.SetDeadline(time.Time{})
			return conn, nil
		}
	}
}

func socks5ProxyDialer(u *url.URL) (func(context.Context, string) (net.Conn, error), error) {
	addr := u.Host
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(u.Hostname(), "1080")
	}
	var auth *proxy.Auth
	if u.User != nil {
		pw, _ := u.User.Password()
		auth = &proxy.Auth{User: u.User.Username(), Password: pw}
	}
	d, err := socks5Constructor("tcp", addr, auth, proxy.Direct)
	if err != nil {
		return nil, fmt.Errorf("socks5 proxy: %w", err)
	}
	cd, ok := d.(proxy.ContextDialer)
	if !ok {
		return nil, errors.New("socks5 proxy: context dialer not supported")
	}
	return func(ctx context.Context, addr string) (net.Conn, error) {
		return cd.DialContext(ctx, "tcp", addr)
	}, nil
}
