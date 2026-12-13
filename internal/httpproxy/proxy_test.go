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

package httpproxy_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/httpproxy"
)

func TestValidateURL_Empty(t *testing.T) {
	require.NoError(t, httpproxy.ValidateURL(""))
}

func TestValidateURL_HTTP(t *testing.T) {
	require.NoError(t, httpproxy.ValidateURL("http://proxy.corp:8080"))
}

func TestValidateURL_HTTPS(t *testing.T) {
	require.NoError(t, httpproxy.ValidateURL("https://proxy.corp:8443"))
}

func TestValidateURL_SOCKS5(t *testing.T) {
	require.NoError(t, httpproxy.ValidateURL("socks5://127.0.0.1:1080"))
}

func TestValidateURL_Malformed(t *testing.T) {
	err := httpproxy.ValidateURL("://bad")
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid --proxy")
}

func TestValidateURL_UnsupportedScheme(t *testing.T) {
	err := httpproxy.ValidateURL("ftp://proxy:21")
	require.Error(t, err)
	require.Contains(t, err.Error(), "ftp")
}

func TestValidateURL_MissingHost(t *testing.T) {
	err := httpproxy.ValidateURL("http://")
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing host")
}

func TestNewTransport_EmptyUsesEnvironment(t *testing.T) {
	transport, err := httpproxy.NewTransport("")
	require.NoError(t, err)
	require.NotNil(t, transport)
	require.NotNil(t, transport.Proxy)
}

func TestNewTransport_HTTP(t *testing.T) {
	transport, err := httpproxy.NewTransport("http://proxy:3128")
	require.NoError(t, err)
	require.NotNil(t, transport.Proxy)
}

func TestNewTransport_HTTPS(t *testing.T) {
	transport, err := httpproxy.NewTransport("https://proxy:3128")
	require.NoError(t, err)
	require.NotNil(t, transport.Proxy)
}

func TestNewTransport_SOCKS5(t *testing.T) {
	transport, err := httpproxy.NewTransport("socks5://127.0.0.1:1080")
	require.NoError(t, err)
	require.Nil(t, transport.Proxy)
	require.NotNil(t, transport.DialContext)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, dialErr := transport.DialContext(ctx, "tcp", "127.0.0.1:1")
	require.Error(t, dialErr)
}

func TestTransportOption_ConfiguresExistingTransport(t *testing.T) {
	configure, err := httpproxy.TransportOption("http://proxy:3128")
	require.NoError(t, err)

	tr := &http.Transport{}
	configure(tr)
	require.NotNil(t, tr.Proxy)
	req, err := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	require.NoError(t, err)
	u, err := tr.Proxy(req)
	require.NoError(t, err)
	require.Equal(t, "proxy:3128", u.Host)
}

func TestTransportOption_EmptyUsesEnvironment(t *testing.T) {
	configure, err := httpproxy.TransportOption("  ")
	require.NoError(t, err)
	tr := &http.Transport{}
	configure(tr)
	require.NotNil(t, tr.Proxy)
}

func TestTransportOption_SOCKS5SetsDialer(t *testing.T) {
	configure, err := httpproxy.TransportOption("socks5://127.0.0.1:1080")
	require.NoError(t, err)
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	configure(tr)
	require.Nil(t, tr.Proxy)
	require.NotNil(t, tr.DialContext)
}

func TestTransportOption_Invalid(t *testing.T) {
	_, err := httpproxy.TransportOption("ftp://proxy:21")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported scheme")

	_, err = httpproxy.TransportOption("://nope")
	require.Error(t, err)
}

func TestNewTransport_InvalidURL(t *testing.T) {
	_, err := httpproxy.NewTransport("://nope")
	require.Error(t, err)
}

func TestProxyFunc_SOCKS5RequiresCustomTransport(t *testing.T) {
	_, err := httpproxy.ProxyFunc("socks5://127.0.0.1:1080")
	require.Error(t, err)
	require.Contains(t, err.Error(), "custom HTTP client transport")
}

func TestProxyFunc_HTTP(t *testing.T) {
	pf, err := httpproxy.ProxyFunc("http://proxy:3128")
	require.NoError(t, err)
	require.NotNil(t, pf)
}

func TestProxyFunc_HTTPS(t *testing.T) {
	pf, err := httpproxy.ProxyFunc("https://proxy:3128")
	require.NoError(t, err)
	require.NotNil(t, pf)
}

func TestNewClient_HTTP(t *testing.T) {
	client, err := httpproxy.NewClient("http://proxy:3128")
	require.NoError(t, err)
	require.NotNil(t, client)
	require.NotNil(t, client.Transport)
}

func TestNewClient_SOCKS5(t *testing.T) {
	client, err := httpproxy.NewClient("socks5://127.0.0.1:1080")
	require.NoError(t, err)
	require.NotNil(t, client)
}

func TestProxyFunc_InvalidURL(t *testing.T) {
	_, err := httpproxy.ProxyFunc("://bad")
	require.Error(t, err)
}

func TestProxyFunc_EmptyUsesEnvironment(t *testing.T) {
	pf, err := httpproxy.ProxyFunc("")
	require.NoError(t, err)
	require.NotNil(t, pf)
}

func TestProxyFunc_UnsupportedScheme(t *testing.T) {
	_, err := httpproxy.ProxyFunc("ftp://proxy:21")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported scheme")
}

func TestNewTransport_UnsupportedScheme(t *testing.T) {
	_, err := httpproxy.NewTransport("ftp://proxy:21")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported scheme")
}

func TestNewClient_InvalidURL(t *testing.T) {
	_, err := httpproxy.NewClient("://bad")
	require.Error(t, err)
}

type nonTransportRoundTripper struct{}

func (nonTransportRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, nil
}

func TestNewTransport_UnexpectedDefaultTransport(t *testing.T) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = nonTransportRoundTripper{}

	_, err := httpproxy.NewTransport("")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unexpected DefaultTransport")
}
