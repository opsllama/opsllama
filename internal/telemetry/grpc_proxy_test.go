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
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"golang.org/x/net/proxy"
	"google.golang.org/grpc"
)

func TestGRPCDialOptions_EmptyProxy(t *testing.T) {
	opts, err := grpcDialOptions("")
	require.NoError(t, err)
	require.Nil(t, opts)
}

func TestGRPCDialOptions_InvalidScheme(t *testing.T) {
	_, err := grpcDialOptions("ftp://proxy:21")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported scheme")
}

func TestGRPCDialOptions_InvalidURLParse(t *testing.T) {
	_, err := grpcDialOptions("http://%")
	require.Error(t, err)
	require.Contains(t, err.Error(), "malformed URL")
}

func TestGRPCDialOptions_MissingHost(t *testing.T) {
	_, err := grpcDialOptions("http://")
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing host")
}

func TestGRPCDialOptions_ValidProxy(t *testing.T) {
	opts, err := grpcDialOptions("http://127.0.0.1:9")
	require.NoError(t, err)
	require.Len(t, opts, 1)
}

func TestGRPCContextDialer_HTTPDefaultPort(t *testing.T) {
	var dialedAddr string
	restore := setProxyTCPDialContextForTest(func(_ context.Context, _, addr string) (net.Conn, error) {
		dialedAddr = addr
		return nil, errors.New("dial stopped for test")
	})
	defer restore()

	dialer, err := grpcContextDialer("http://127.0.0.1")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err = dialer(ctx, "127.0.0.1:9")
	require.Error(t, err)
	require.Equal(t, "127.0.0.1:80", dialedAddr)
	require.Contains(t, err.Error(), "proxy dial")
}

func TestGRPCContextDialer_HTTPSDefaultPort(t *testing.T) {
	var dialedAddr string
	restore := setProxyTLSDialContextForTest(func(_ context.Context, _, addr string, _ *tls.Config) (net.Conn, error) {
		dialedAddr = addr
		return nil, errors.New("dial stopped for test")
	})
	defer restore()

	dialer, err := grpcContextDialer("https://127.0.0.1")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err = dialer(ctx, "127.0.0.1:9")
	require.Error(t, err)
	require.Equal(t, "127.0.0.1:443", dialedAddr)
	require.Contains(t, err.Error(), "proxy dial")
}

func TestGRPCContextDialer_SOCKS5DefaultPort(t *testing.T) {
	dialer, err := grpcContextDialer("socks5://127.0.0.1")
	require.NoError(t, err)
	require.NotNil(t, dialer)
}

type failWriteConn struct {
	net.Conn
}

func (c *failWriteConn) Write([]byte) (int, error) {
	return 0, io.ErrClosedPipe
}

func TestGRPCContextDialer_CONNECTWriteError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	acceptEcho(t, ln)

	origDial := proxyTCPDialContext
	restore := setProxyTCPDialContextForTest(func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := origDial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &failWriteConn{Conn: conn}, nil
	})
	defer restore()

	dialer, err := grpcContextDialer("http://" + ln.Addr().String())
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = dialer(ctx, "127.0.0.1:9")
	require.Error(t, err)
	require.Contains(t, err.Error(), "CONNECT write")
}

func TestGRPCContextDialer_CONNECTRespectsContextCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	// stop releases the per-connection goroutines at cleanup. The previous
	// version slept 30s after reading the CONNECT: closing the listener stops
	// Accept, but the in-flight goroutine kept sleeping long past the end of the
	// test, overlapping everything that ran after it.
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })

	// connectRead fires once the server has read the client's CONNECT request,
	// which means the dial is genuinely in flight and cancelling now exercises
	// the path under test. This replaces a 100ms sleep that only guessed at it.
	connectRead := make(chan struct{})
	var readOnce sync.Once

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				buf := make([]byte, 4096)
				_, _ = c.Read(buf)
				readOnce.Do(func() { close(connectRead) })
				// Hold the connection open without replying, so the dialer stays
				// blocked until the context is cancelled — but exit at cleanup.
				<-stop
			}(conn)
		}
	}()

	dialer, err := grpcContextDialer("http://" + ln.Addr().String())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		select {
		case <-connectRead:
		case <-stop:
		}
		cancel()
	}()
	_, err = dialer(ctx, "127.0.0.1:9")
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
}

func TestSocks5ProxyDialer_DialUnreachable(t *testing.T) {
	dialer, err := socks5ProxyDialer(&url.URL{Scheme: "socks5", Host: "127.0.0.1:1"})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err = dialer(ctx, "127.0.0.1:9")
	require.Error(t, err)
}

func TestGRPCContextDialer_CONNECTMalformedResponse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_, _ = c.Write([]byte("not-http"))
			}(conn)
		}
	}()

	dialer, err := grpcContextDialer("http://" + ln.Addr().String())
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = dialer(ctx, "127.0.0.1:9")
	require.Error(t, err)
	require.Contains(t, err.Error(), "CONNECT response")
}

func TestGRPCContextDialer_CONNECTBadGateway(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
			}(conn)
		}
	}()

	dialer, err := grpcContextDialer("http://" + ln.Addr().String())
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = dialer(ctx, "127.0.0.1:9")
	require.Error(t, err)
	require.Contains(t, err.Error(), "502")
}

func TestGRPCContextDialer_HTTPProxy_CONNECT(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })
	acceptEcho(t, echoLn)

	proxyURL, proxyLn := startHTTPConnectProxy(t, "", "")
	t.Cleanup(func() { _ = proxyLn.Close() })

	dialer, err := grpcContextDialer(proxyURL)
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
	require.Equal(t, "ping", string(buf))
}

func TestGRPCContextDialer_HTTPProxy_AuthUserOnly(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })
	acceptEcho(t, echoLn)

	const user = "onlyuser"
	proxyURL, proxyLn := startHTTPConnectProxy(t, user, "secret")
	t.Cleanup(func() { _ = proxyLn.Close() })

	dialer, err := grpcContextDialer("http://" + user + "@" + strings.TrimPrefix(proxyURL, "http://"))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = dialer(ctx, echoLn.Addr().String())
	require.Error(t, err)
	require.Contains(t, err.Error(), "407")
}

func TestGRPCContextDialer_HTTPProxy_Auth(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })
	acceptEcho(t, echoLn)

	const user, pass = "testuser", "testpass"
	proxyURL, proxyLn := startHTTPConnectProxy(t, user, pass)
	t.Cleanup(func() { _ = proxyLn.Close() })

	dialer, err := grpcContextDialer("http://" + user + ":" + pass + "@" + strings.TrimPrefix(proxyURL, "http://"))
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

	dialer, err := grpcContextDialer(proxyURL)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = dialer(ctx, echoLn.Addr().String())
	require.Error(t, err)
	require.Contains(t, err.Error(), "407")
}

func TestGRPCContextDialer_UppercaseHTTPSScheme(t *testing.T) {
	ca, serverCert := generateLoopbackCertChain(t)
	t.Cleanup(setProxyTLSConfigForTest(func(hostname string) *tls.Config {
		pool := x509.NewCertPool()
		pool.AddCert(ca)
		return &tls.Config{RootCAs: pool, ServerName: hostname}
	}))

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })
	acceptEcho(t, echoLn)

	proxyURL, proxyLn := startHTTPSConnectProxyWithCert(t, serverCert, "", "")
	proxyURL = strings.Replace(proxyURL, "https://", "HTTPS://", 1)
	t.Cleanup(func() { _ = proxyLn.Close() })

	dialer, err := grpcContextDialer(proxyURL)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialer(ctx, echoLn.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
}

func TestGRPCContextDialer_HTTPSProxy_CONNECT(t *testing.T) {
	ca, serverCert := generateLoopbackCertChain(t)
	t.Cleanup(setProxyTLSConfigForTest(func(hostname string) *tls.Config {
		pool := x509.NewCertPool()
		pool.AddCert(ca)
		return &tls.Config{RootCAs: pool, ServerName: hostname}
	}))

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })
	acceptEcho(t, echoLn)

	proxyURL, proxyLn := startHTTPSConnectProxyWithCert(t, serverCert, "", "")
	t.Cleanup(func() { _ = proxyLn.Close() })

	dialer, err := grpcContextDialer(proxyURL)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialer(ctx, echoLn.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	_, err = conn.Write([]byte("tls"))
	require.NoError(t, err)
	buf := make([]byte, 3)
	_, err = io.ReadFull(conn, buf)
	require.NoError(t, err)
	require.Equal(t, "tls", string(buf))
}

func TestGRPCContextDialer_SOCKS5(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })
	acceptEcho(t, echoLn)

	proxyURL, proxyLn := startSOCKS5Proxy(t)
	t.Cleanup(func() { _ = proxyLn.Close() })

	dialer, err := grpcContextDialer(proxyURL)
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
	require.Equal(t, "sock", string(buf))
}

func TestGRPCContextDialer_SOCKS5WithAuth(t *testing.T) {
	dialer, err := grpcContextDialer("socks5://user:pass@127.0.0.1:19999")
	require.NoError(t, err)
	require.NotNil(t, dialer)
}

func TestSetup_OTelGrpc_ThroughHTTPSProxy(t *testing.T) {
	exportCh := make(chan struct{}, 1)
	collectorLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = collectorLn.Close() })

	grpcServer := grpc.NewServer()
	coltracepb.RegisterTraceServiceServer(grpcServer, &traceCollectorStub{exportCh: exportCh})
	go func() { _ = grpcServer.Serve(collectorLn) }()
	t.Cleanup(func() { grpcServer.Stop() })

	ca, serverCert := generateLoopbackCertChain(t)
	t.Cleanup(setProxyTLSConfigForTest(func(hostname string) *tls.Config {
		pool := x509.NewCertPool()
		pool.AddCert(ca)
		return &tls.Config{RootCAs: pool, ServerName: hostname}
	}))

	proxyURL, proxyLn := startHTTPSConnectProxyWithCert(t, serverCert, "", "")
	t.Cleanup(func() { _ = proxyLn.Close() })

	p := Setup(context.Background(), Config{
		ServiceName:  "proxy-test-tls",
		OTelEndpoint: collectorLn.Addr().String(),
		Insecure:     true,
		ProxyURL:     proxyURL,
	})
	require.NotNil(t, p.Tracer)

	_, span := p.Tracer.Start(context.Background(), "through-https-proxy")
	span.End()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p.Shutdown(ctx)

	select {
	case <-exportCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for trace export through HTTPS CONNECT proxy")
	}
}

func TestSetup_OTelGrpc_ThroughSOCKS5Proxy(t *testing.T) {
	exportCh := make(chan struct{}, 1)
	collectorLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = collectorLn.Close() })

	grpcServer := grpc.NewServer()
	coltracepb.RegisterTraceServiceServer(grpcServer, &traceCollectorStub{exportCh: exportCh})
	go func() { _ = grpcServer.Serve(collectorLn) }()
	t.Cleanup(func() { grpcServer.Stop() })

	proxyURL, proxyLn := startSOCKS5Proxy(t)
	t.Cleanup(func() { _ = proxyLn.Close() })

	p := Setup(context.Background(), Config{
		ServiceName:  "proxy-test-socks5",
		OTelEndpoint: collectorLn.Addr().String(),
		Insecure:     true,
		ProxyURL:     proxyURL,
	})
	_, span := p.Tracer.Start(context.Background(), "through-socks5")
	span.End()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p.Shutdown(ctx)

	select {
	case <-exportCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for trace export through SOCKS5 proxy")
	}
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

	p := Setup(context.Background(), Config{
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

func TestSetup_NoProxySkipsDialOptions(t *testing.T) {
	exportCh := make(chan struct{}, 1)
	collectorLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = collectorLn.Close() })

	grpcServer := grpc.NewServer()
	coltracepb.RegisterTraceServiceServer(grpcServer, &traceCollectorStub{exportCh: exportCh})
	go func() { _ = grpcServer.Serve(collectorLn) }()
	t.Cleanup(func() { grpcServer.Stop() })

	p := Setup(context.Background(), Config{
		ServiceName:  "no-proxy",
		OTelEndpoint: collectorLn.Addr().String(),
		Insecure:     true,
	})
	_, span := p.Tracer.Start(context.Background(), "direct")
	span.End()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p.Shutdown(ctx)

	select {
	case <-exportCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for direct trace export")
	}
}

func TestSetup_InvalidProxyURLDisablesOTel(t *testing.T) {
	var buf strings.Builder
	p := Setup(context.Background(), Config{
		ServiceName:  "proxy-invalid",
		OTelEndpoint: "127.0.0.1:4317",
		Insecure:     true,
		ProxyURL:     "ftp://proxy:21",
		Writer:       &buf,
	})
	require.NotNil(t, p.Tracer)
	out := buf.String()
	require.Contains(t, out, "invalid proxy URL; traces disabled")
	require.Contains(t, out, "invalid proxy URL; metrics disabled")
	require.Contains(t, out, "invalid proxy URL; OTel logs disabled")
	require.Contains(t, out, "unsupported scheme")
}

func TestSetup_UnknownProtocolFallsBackToGRPC(t *testing.T) {
	var buf strings.Builder
	p := Setup(context.Background(), Config{
		ServiceName:  "unknown-proto",
		OTelEndpoint: "127.0.0.1:4317",
		Insecure:     true,
		Protocol:     "websocket",
		Writer:       &buf,
	})
	require.NotNil(t, p.Tracer)
	require.Contains(t, buf.String(), "unknown protocol; falling back to grpc")
}

func TestBuildTracerProvider_GRPC_InvalidProxyWithHeaders(t *testing.T) {
	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	_, shutdown := buildTracerProvider(context.Background(), Config{
		OTelEndpoint: "127.0.0.1:4317",
		Insecure:     true,
		Protocol:     protocolGRPC,
		Headers:      map[string]string{"x-test": "1"},
		ProxyURL:     "ftp://proxy:21",
	}, resource.Default(), logger)
	require.Nil(t, shutdown)
	require.Contains(t, buf.String(), "invalid proxy URL; traces disabled")
	require.Contains(t, buf.String(), "unsupported scheme")
}

func TestBuildMeterProvider_GRPC_InvalidProxyWithHeaders(t *testing.T) {
	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	_, shutdown := buildMeterProvider(context.Background(), Config{
		OTelEndpoint: "127.0.0.1:4317",
		Insecure:     true,
		Protocol:     protocolGRPC,
		Headers:      map[string]string{"x-test": "1"},
		ProxyURL:     "ftp://proxy:21",
	}, resource.Default(), logger)
	require.Nil(t, shutdown)
	require.Contains(t, buf.String(), "invalid proxy URL; metrics disabled")
}

func TestBuildLogProvider_GRPC_InvalidProxyWithHeaders(t *testing.T) {
	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	lp, shutdown := buildLogProvider(context.Background(), Config{
		OTelEndpoint: "127.0.0.1:4317",
		Insecure:     true,
		Protocol:     protocolGRPC,
		Headers:      map[string]string{"x-test": "1"},
		ProxyURL:     "ftp://proxy:21",
	}, resource.Default(), logger)
	require.Nil(t, lp)
	require.Nil(t, shutdown)
	require.Contains(t, buf.String(), "invalid proxy URL; OTel logs disabled")
}

func TestBuildTracerProvider_InvalidProxyReturnsFreshNoop(t *testing.T) {
	prevTP := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prevTP) })

	exporting := sdktrace.NewTracerProvider()
	otel.SetTracerProvider(exporting)

	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	tp, shutdown := buildTracerProvider(context.Background(), Config{
		OTelEndpoint: "127.0.0.1:4317",
		Insecure:     true,
		Protocol:     protocolGRPC,
		ProxyURL:     "ftp://proxy:21",
	}, resource.Default(), logger)
	require.Nil(t, shutdown)
	require.NotEqual(t, exporting, tp)
	require.Equal(t, tp, otel.GetTracerProvider())
}

func TestBuildMeterProvider_InvalidProxyReturnsFreshNoop(t *testing.T) {
	prevMP := otel.GetMeterProvider()
	t.Cleanup(func() { otel.SetMeterProvider(prevMP) })

	exporting := sdkmetric.NewMeterProvider()
	otel.SetMeterProvider(exporting)

	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	mp, shutdown := buildMeterProvider(context.Background(), Config{
		OTelEndpoint: "127.0.0.1:4317",
		Insecure:     true,
		Protocol:     protocolGRPC,
		ProxyURL:     "ftp://proxy:21",
	}, resource.Default(), logger)
	require.Nil(t, shutdown)
	require.NotEqual(t, exporting, mp)
	require.Equal(t, mp, otel.GetMeterProvider())
}

type staticSocks5Dialer struct{}

func (staticSocks5Dialer) Dial(string, string) (net.Conn, error) { return nil, nil }

func TestSocks5ProxyDialer_ConstructorError(t *testing.T) {
	restore := setSocks5ConstructorForTest(func(string, string, *proxy.Auth, proxy.Dialer) (proxy.Dialer, error) {
		return nil, errors.New("socks5 init failed")
	})
	defer restore()
	_, err := socks5ProxyDialer(&url.URL{Scheme: "socks5", Host: "127.0.0.1:1080"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "socks5 init failed")
}

func TestSocks5ProxyDialer_NotContextDialer(t *testing.T) {
	restore := setSocks5ConstructorForTest(func(string, string, *proxy.Auth, proxy.Dialer) (proxy.Dialer, error) {
		return staticSocks5Dialer{}, nil
	})
	defer restore()
	_, err := socks5ProxyDialer(&url.URL{Scheme: "socks5", Host: "127.0.0.1:1080"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "context dialer not supported")
}

func setProxyTCPDialContextForTest(fn func(context.Context, string, string) (net.Conn, error)) func() {
	prev := proxyTCPDialContext
	proxyTCPDialContext = fn
	return func() { proxyTCPDialContext = prev }
}

func setProxyTLSDialContextForTest(fn func(context.Context, string, string, *tls.Config) (net.Conn, error)) func() {
	prev := proxyTLSDialContext
	proxyTLSDialContext = fn
	return func() { proxyTLSDialContext = prev }
}

func setSocks5ConstructorForTest(fn func(string, string, *proxy.Auth, proxy.Dialer) (proxy.Dialer, error)) func() {
	prev := socks5Constructor
	socks5Constructor = fn
	return func() { socks5Constructor = prev }
}

func setProxyTLSConfigForTest(fn func(hostname string) *tls.Config) func() {
	prev := proxyTLSConfig
	proxyTLSConfig = fn
	return func() { proxyTLSConfig = prev }
}

// connTracker closes every accepted connection when the test ends.
//
// Closing a listener stops its Accept loop but does not unblock per-connection
// goroutines already parked in Read: those outlive the test. goleak reports
// them with internal/poll.runtime_pollWait on top, which is indistinguishable
// from any other network wait — so ignoring that top function to silence them
// would blind the leak check to every network-blocked goroutine in the package.
// Closing the connections instead lets the guard stay strict.
type connTracker struct {
	mu     sync.Mutex
	conns  []net.Conn
	closed bool
}

func newConnTracker(t *testing.T) *connTracker {
	t.Helper()
	ct := &connTracker{}
	t.Cleanup(ct.closeAll)
	return ct
}

func (ct *connTracker) add(c net.Conn) {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	if ct.closed {
		_ = c.Close() // accepted during teardown
		return
	}
	ct.conns = append(ct.conns, c)
}

func (ct *connTracker) closeAll() {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	ct.closed = true
	for _, c := range ct.conns {
		_ = c.Close()
	}
	ct.conns = nil
}

// acceptEcho serves an echo listener for the duration of the test. It registers
// its cleanup synchronously, so callers must not invoke it with `go`.
func acceptEcho(t *testing.T, ln net.Listener) {
	t.Helper()
	ct := newConnTracker(t)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			ct.add(conn)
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
	}()
}

func startHTTPConnectProxy(t *testing.T, user, pass string) (proxyURL string, ln net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ct := newConnTracker(t)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			ct.add(conn)
			go handleHTTPConnect(conn, user, pass)
		}
	}()
	return "http://" + ln.Addr().String(), ln
}

func startHTTPSConnectProxyWithCert(t *testing.T, cert tls.Certificate, user, pass string) (proxyURL string, ln net.Listener) {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	require.NoError(t, err)
	ct := newConnTracker(t)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			ct.add(conn)
			go handleHTTPConnect(conn, user, pass)
		}
	}()
	return "https://" + ln.Addr().String(), ln
}

func generateLoopbackCertChain(t *testing.T) (ca *x509.Certificate, serverCert tls.Certificate) {
	t.Helper()
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	caTemplate := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, &caTemplate, &caTemplate, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	ca, err = x509.ParseCertificate(caDER)
	require.NoError(t, err)

	serverKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	serverTemplate := x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, &serverTemplate, ca, &serverKey.PublicKey, caKey)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(serverKey)})
	serverCert, err = tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)
	return ca, serverCert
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
	ver := make([]byte, 1)
	if _, err := io.ReadFull(conn, ver); err != nil {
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
