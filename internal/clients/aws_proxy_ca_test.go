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

package clients_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/clients"
)

type proxyConnTracker struct {
	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

func (ct *proxyConnTracker) add(c net.Conn) {
	ct.mu.Lock()
	if ct.conns == nil {
		ct.conns = make(map[net.Conn]struct{})
	}
	ct.conns[c] = struct{}{}
	ct.mu.Unlock()
}

func (ct *proxyConnTracker) remove(c net.Conn) {
	ct.mu.Lock()
	delete(ct.conns, c)
	ct.mu.Unlock()
}

func (ct *proxyConnTracker) closeAll() {
	ct.mu.Lock()
	for c := range ct.conns {
		_ = c.Close()
	}
	ct.conns = nil
	ct.mu.Unlock()
}

func generateCustomCAAndLeaf(t *testing.T) (string, tls.Certificate) {
	t.Helper()

	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	caTmpl := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "clients-proxy-e2e-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, &caTmpl, &caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	caPEMPath := filepath.Join(t.TempDir(), "custom-ca.pem")
	require.NoError(t, os.WriteFile(caPEMPath, caPEM, 0o600))

	leafKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	leafTmpl := x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, &leafTmpl, caCert, &leafKey.PublicKey, caKey)
	require.NoError(t, err)
	leafCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	leafKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(leafKey)})
	leafCert, err := tls.X509KeyPair(leafCertPEM, leafKeyPEM)
	require.NoError(t, err)

	return caPEMPath, leafCert
}

func startMockTLSEKSServer(t *testing.T, cert tls.Certificate) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/clusters" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"clusters":["prod-eks-537"]}`))
	}))
	srv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.URL
}

func relayProxyConn(clientConn net.Conn, clientReader io.Reader, targetConn net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(targetConn, clientReader)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, targetConn)
		done <- struct{}{}
	}()
	<-done
	_ = clientConn.Close()
	_ = targetConn.Close()
	<-done
}

func startTestHTTPConnectProxy(t *testing.T, user, pass string, tlsCert *tls.Certificate) (string, *atomic.Int64) {
	t.Helper()
	var (
		ln     net.Listener
		err    error
		scheme = "http://"
	)
	if tlsCert != nil {
		ln, err = tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{*tlsCert},
		})
		scheme = "https://"
	} else {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	require.NoError(t, err)

	var hits atomic.Int64
	var wg sync.WaitGroup
	var ct proxyConnTracker
	t.Cleanup(func() {
		_ = ln.Close()
		ct.closeAll()
		wg.Wait()
	})

	go func() {
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			ct.add(conn)
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer ct.remove(c)
				handleTestHTTPConnect(c, user, pass, &hits, &ct)
			}(conn)
		}
	}()

	return scheme + ln.Addr().String(), &hits
}

func handleTestHTTPConnect(conn net.Conn, user, pass string, hits *atomic.Int64, ct *proxyConnTracker) {
	defer func() { _ = conn.Close() }()
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	if req.Method != http.MethodConnect {
		_, _ = io.WriteString(conn, "HTTP/1.1 405 Method Not Allowed\r\n\r\n")
		return
	}
	if user != "" {
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
		if req.Header.Get("Proxy-Authorization") != want {
			_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
			return
		}
	}
	targetConn, err := net.DialTimeout("tcp", req.Host, 5*time.Second)
	if err != nil {
		_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	ct.add(targetConn)
	defer func() {
		ct.remove(targetConn)
		_ = targetConn.Close()
	}()
	hits.Add(1)
	_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
	relayProxyConn(conn, br, targetConn)
}

func startTestSOCKS5Proxy(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	var hits atomic.Int64
	var wg sync.WaitGroup
	var ct proxyConnTracker
	t.Cleanup(func() {
		_ = ln.Close()
		ct.closeAll()
		wg.Wait()
	})

	go func() {
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			ct.add(conn)
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer ct.remove(c)
				handleTestSOCKS5(c, &hits, &ct)
			}(conn)
		}
	}()

	return "socks5://" + ln.Addr().String(), &hits
}

func readSOCKS5Target(conn net.Conn) (string, bool) {
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(conn, hdr); err != nil || hdr[0] != 0x05 || hdr[1] == 0 {
		return "", false
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return "", false
	}
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return "", false
	}
	req := make([]byte, 4)
	if _, err := io.ReadFull(conn, req); err != nil || req[0] != 0x05 || req[1] != 0x01 {
		return "", false
	}

	var host string
	switch req[3] {
	case 0x01:
		addr := make([]byte, 4)
		if _, err := io.ReadFull(conn, addr); err != nil {
			return "", false
		}
		host = net.IP(addr).String()
	case 0x03:
		l := make([]byte, 1)
		if _, err := io.ReadFull(conn, l); err != nil {
			return "", false
		}
		dom := make([]byte, int(l[0]))
		if _, err := io.ReadFull(conn, dom); err != nil {
			return "", false
		}
		host = string(dom)
	case 0x04:
		addr := make([]byte, 16)
		if _, err := io.ReadFull(conn, addr); err != nil {
			return "", false
		}
		host = net.IP(addr).String()
	default:
		return "", false
	}

	portBuf := make([]byte, 2)
	if _, err := io.ReadFull(conn, portBuf); err != nil {
		return "", false
	}
	port := binary.BigEndian.Uint16(portBuf)
	return net.JoinHostPort(host, strconv.Itoa(int(port))), true
}

func handleTestSOCKS5(conn net.Conn, hits *atomic.Int64, ct *proxyConnTracker) {
	defer func() { _ = conn.Close() }()
	target, ok := readSOCKS5Target(conn)
	if !ok {
		return
	}
	targetConn, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		_, _ = conn.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	ct.add(targetConn)
	defer func() {
		ct.remove(targetConn)
		_ = targetConn.Close()
	}()
	hits.Add(1)
	if _, err := conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	relayProxyConn(conn, conn, targetConn)
}

func isolateProxyAWSEnv(t *testing.T, endpointURL, configContent string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(cfgPath, []byte(configContent), 0o600))
	credsPath := filepath.Join(dir, "credentials")
	credsContent := "[default]\naws_access" + "_key_id = mock_key\naws_secret" + "_access_key = mock_secret\n" +
		"[corp]\naws_access" + "_key_id = mock_key\naws_secret" + "_access_key = mock_secret\n"
	require.NoError(t, os.WriteFile(credsPath, []byte(credsContent), 0o600))

	t.Setenv("AWS_CONFIG_FILE", cfgPath)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credsPath)
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_DEFAULT_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "mock_key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "mock_secret")
	t.Setenv("AWS_ENDPOINT_URL", endpointURL)
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CA_BUNDLE", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
}

func TestNewAWSClients_ProxyAndCABundle_OverTheWire(t *testing.T) {
	caPath, leafCert := generateCustomCAAndLeaf(t)
	awsURL := startMockTLSEKSServer(t, leafCert)

	t.Run("http_proxy_with_AWS_CA_BUNDLE", func(t *testing.T) {
		proxyURL, hits := startTestHTTPConnectProxy(t, "", "", nil)
		isolateProxyAWSEnv(t, awsURL, "[default]\nregion = us-east-1\n")
		t.Setenv("AWS_CA_BUNDLE", caPath)

		c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", proxyURL)
		require.NoError(t, err)
		clusters, err := c.ListClusters(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"prod-eks-537"}, clusters)
		require.Equal(t, int64(1), hits.Load())
	})

	t.Run("http_proxy_basic_auth_with_AWS_CA_BUNDLE", func(t *testing.T) {
		rawURL, hits := startTestHTTPConnectProxy(t, "proxyuser", "proxypass", nil)
		authURL := "http://proxyuser:proxypass@" + strings.TrimPrefix(rawURL, "http://")
		isolateProxyAWSEnv(t, awsURL, "[default]\nregion = us-east-1\n")
		t.Setenv("AWS_CA_BUNDLE", caPath)

		c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", authURL)
		require.NoError(t, err)
		clusters, err := c.ListClusters(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"prod-eks-537"}, clusters)
		require.Equal(t, int64(1), hits.Load())
	})

	t.Run("http_proxy_with_profile_ca_bundle", func(t *testing.T) {
		proxyURL, hits := startTestHTTPConnectProxy(t, "", "", nil)
		isolateProxyAWSEnv(t, awsURL, "[profile corp]\nregion = us-east-1\nca_bundle = "+caPath+"\n")

		c, err := clients.NewAWSClients(context.Background(), "corp", "", proxyURL)
		require.NoError(t, err)
		clusters, err := c.ListClusters(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"prod-eks-537"}, clusters)
		require.Equal(t, int64(1), hits.Load())
	})

	t.Run("socks5_proxy_with_AWS_CA_BUNDLE", func(t *testing.T) {
		proxyURL, hits := startTestSOCKS5Proxy(t)
		isolateProxyAWSEnv(t, awsURL, "[default]\nregion = us-east-1\n")
		t.Setenv("AWS_CA_BUNDLE", caPath)

		c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", proxyURL)
		require.NoError(t, err)
		clusters, err := c.ListClusters(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"prod-eks-537"}, clusters)
		require.Equal(t, int64(1), hits.Load())
	})

	t.Run("socks5_proxy_with_profile_ca_bundle", func(t *testing.T) {
		proxyURL, hits := startTestSOCKS5Proxy(t)
		isolateProxyAWSEnv(t, awsURL, "[profile corp]\nregion = us-east-1\nca_bundle = "+caPath+"\n")

		c, err := clients.NewAWSClients(context.Background(), "corp", "", proxyURL)
		require.NoError(t, err)
		clusters, err := c.ListClusters(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"prod-eks-537"}, clusters)
		require.Equal(t, int64(1), hits.Load())
	})

	t.Run("https_proxy_with_AWS_CA_BUNDLE", func(t *testing.T) {
		proxyURL, hits := startTestHTTPConnectProxy(t, "", "", &leafCert)
		isolateProxyAWSEnv(t, awsURL, "[default]\nregion = us-east-1\n")
		t.Setenv("AWS_CA_BUNDLE", caPath)

		c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", proxyURL)
		require.NoError(t, err)
		clusters, err := c.ListClusters(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"prod-eks-537"}, clusters)
		require.Equal(t, int64(1), hits.Load())
	})

	t.Run("http_proxy_without_ca_bundle_fails_tls", func(t *testing.T) {
		proxyURL, hits := startTestHTTPConnectProxy(t, "", "", nil)
		isolateProxyAWSEnv(t, awsURL, "[default]\nregion = us-east-1\n")

		c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", proxyURL)
		require.NoError(t, err)
		_, err = c.ListClusters(context.Background())
		require.ErrorContains(t, err, "certificate signed by unknown authority")
		require.GreaterOrEqual(t, hits.Load(), int64(1))
	})

	t.Run("socks5_proxy_without_ca_bundle_fails_tls", func(t *testing.T) {
		proxyURL, hits := startTestSOCKS5Proxy(t)
		isolateProxyAWSEnv(t, awsURL, "[default]\nregion = us-east-1\n")

		c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", proxyURL)
		require.NoError(t, err)
		_, err = c.ListClusters(context.Background())
		require.ErrorContains(t, err, "certificate signed by unknown authority")
		require.GreaterOrEqual(t, hits.Load(), int64(1))
	})
}
