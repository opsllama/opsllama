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

package telemetry_test

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"

	"github.com/devops-thiago/opsllama/internal/telemetry"
)

func TestGRPCDialOptions_EmptyProxy(t *testing.T) {
	opts, err := telemetry.GRPCDialOptionsForTest("")
	require.NoError(t, err)
	assert.Nil(t, opts)
}

func TestGRPCDialOptions_InvalidScheme(t *testing.T) {
	_, err := telemetry.GRPCDialOptionsForTest("ftp://proxy:21")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported scheme")
}

func TestGRPCContextDialer_HTTPProxy_CONNECT(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })
	go acceptEcho(t, echoLn)

	proxyURL, proxyLn := startHTTPConnectProxy(t, "", "")
	t.Cleanup(func() { _ = proxyLn.Close() })

	dialer, err := telemetry.GRPCContextDialerForTest(proxyURL)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialer(ctx, echoLn.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	_, err = conn.Write([]byte("ping"))
	require.NoError(t, err)

	buf := make([]byte, 4)
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(buf))
}

func TestGRPCContextDialer_HTTPProxy_Auth(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })
	go acceptEcho(t, echoLn)

	const user, pass = "testuser", "testpass"
	proxyURL, proxyLn := startHTTPConnectProxy(t, user, pass)
	t.Cleanup(func() { _ = proxyLn.Close() })

	dialer, err := telemetry.GRPCContextDialerForTest("http://" + user + ":" + pass + "@" + strings.TrimPrefix(proxyURL, "http://"))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialer(ctx, echoLn.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
}

func TestGRPCContextDialer_HTTPProxy_AuthRejected(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })

	proxyURL, proxyLn := startHTTPConnectProxy(t, "user", "pass")
	t.Cleanup(func() { _ = proxyLn.Close() })

	dialer, err := telemetry.GRPCContextDialerForTest(proxyURL)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = dialer(ctx, echoLn.Addr().String())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "407")
}

func TestGRPCContextDialer_SOCKS5(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })
	go acceptEcho(t, echoLn)

	proxyURL, proxyLn := startSOCKS5Proxy(t)
	t.Cleanup(func() { _ = proxyLn.Close() })

	dialer, err := telemetry.GRPCContextDialerForTest(proxyURL)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialer(ctx, echoLn.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	_, err = conn.Write([]byte("sock"))
	require.NoError(t, err)
	buf := make([]byte, 4)
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	assert.Equal(t, "sock", string(buf))
}

func TestSetup_OTelGrpc_ThroughHTTPProxy(t *testing.T) {
	exportCh := make(chan struct{}, 1)
	collectorLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = collectorLn.Close() })

	grpcServer := grpc.NewServer()
	coltracepb.RegisterTraceServiceServer(grpcServer, &traceCollectorStub{exportCh: exportCh})
	go func() { _ = grpcServer.Serve(collectorLn) }()
	t.Cleanup(func() { grpcServer.Stop() })

	proxyURL, proxyLn := startHTTPConnectProxy(t, "", "")
	t.Cleanup(func() { _ = proxyLn.Close() })

	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "proxy-test",
		OTelEndpoint: collectorLn.Addr().String(),
		Insecure:     true,
		ProxyURL:     proxyURL,
	})
	require.NotNil(t, p.Tracer)

	_, span := p.Tracer.Start(context.Background(), "through-proxy")
	span.End()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p.Shutdown(ctx)

	select {
	case <-exportCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for trace export through HTTP CONNECT proxy")
	}
}

func acceptEcho(t *testing.T, ln net.Listener) {
	t.Helper()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer func() { _ = c.Close() }()
			buf := make([]byte, 64)
			n, err := c.Read(buf)
			if err != nil {
				return
			}
			_, _ = c.Write(buf[:n])
		}(conn)
	}
}

func startHTTPConnectProxy(t *testing.T, user, pass string) (proxyURL string, ln net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleHTTPConnect(conn, user, pass)
		}
	}()
	return "http://" + ln.Addr().String(), ln
}

func handleHTTPConnect(conn net.Conn, user, pass string) {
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
		auth := req.Header.Get("Proxy-Authorization")
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
		if auth != want {
			_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
			return
		}
	}
	targetConn, err := net.Dial("tcp", req.Host)
	if err != nil {
		_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer func() { _ = targetConn.Close() }()
	_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
	go func() { _, _ = io.Copy(targetConn, br) }()
	_, _ = io.Copy(conn, targetConn)
}

func startSOCKS5Proxy(t *testing.T) (proxyURL string, ln net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleSOCKS5(conn)
		}
	}()
	return "socks5://" + ln.Addr().String(), ln
}

// handleSOCKS5 implements a minimal no-auth SOCKS5 server for tests.
func handleSOCKS5(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	buf := make([]byte, 2)
	if _, err := io.ReadFull(conn, buf); err != nil || buf[0] != 0x05 || buf[1] != 0x01 {
		return
	}
	if _, err := conn.Read(make([]byte, 1)); err != nil {
		return
	}
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return
	}
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(conn, hdr); err != nil || hdr[1] != 0x01 {
		return
	}
	var target string
	switch hdr[3] {
	case 0x01: // IPv4
		addr := make([]byte, 4+2)
		if _, err := io.ReadFull(conn, addr); err != nil {
			return
		}
		port := int(addr[4])<<8 | int(addr[5])
		target = net.JoinHostPort(net.IP(addr[:4]).String(), strconv.Itoa(port))
	case 0x03: // domain
		var domLen [1]byte
		if _, err := io.ReadFull(conn, domLen[:]); err != nil {
			return
		}
		dom := make([]byte, int(domLen[0])+2)
		if _, err := io.ReadFull(conn, dom); err != nil {
			return
		}
		port := int(dom[len(dom)-2])<<8 | int(dom[len(dom)-1])
		target = net.JoinHostPort(string(dom[:len(dom)-2]), strconv.Itoa(port))
	default:
		return
	}
	remote, err := net.Dial("tcp", target)
	if err != nil {
		_, _ = conn.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer func() { _ = remote.Close() }()
	_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	go func() { _, _ = io.Copy(remote, conn) }()
	_, _ = io.Copy(conn, remote)
}

type traceCollectorStub struct {
	coltracepb.UnimplementedTraceServiceServer
	exportCh chan struct{}
}

func (s *traceCollectorStub) Export(_ context.Context, _ *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	select {
	case s.exportCh <- struct{}{}:
	default:
	}
	return &coltracepb.ExportTraceServiceResponse{}, nil
}
