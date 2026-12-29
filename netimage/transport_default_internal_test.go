//go:build !js || !wasm

package netimage

import (
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestDefaultTransportDialControlAndRealtimeProxy(t *testing.T) {
	// 1. Public-only default transport wires OS Dialer.Control to block loopback
	// with zero accepted connections on the listening socket.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen err = %v", err)
	}
	var accepted atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			accepted.Add(1)
			_ = c.Close()
		}
	}()
	defer func() {
		_ = ln.Close()
		<-done
	}()

	pubTr := newDefaultTransport(normalizeOptions(Options{HostPolicy: HostPolicyPublicOnly}))
	defer pubTr.CloseIdleConnections()

	conn, dialErr := pubTr.DialContext(t.Context(), "tcp4", ln.Addr().String())
	if conn != nil {
		_ = conn.Close()
	}
	if !errors.Is(dialErr, ErrHostBlocked) {
		t.Fatalf("pubTr.DialContext(loopback) err = %v, want ErrHostBlocked", dialErr)
	}

	// Post-DNS Control must also block hostname "localhost:<port>" with zero accepted connections.
	_, port, splitErr := net.SplitHostPort(ln.Addr().String())
	if splitErr != nil {
		t.Fatalf("SplitHostPort err = %v", splitErr)
	}
	connHost, dialHostErr := pubTr.DialContext(t.Context(), "tcp4", net.JoinHostPort("localhost", port))
	if connHost != nil {
		_ = connHost.Close()
	}
	if !errors.Is(dialHostErr, ErrHostBlocked) {
		t.Fatalf("pubTr.DialContext(localhost) err = %v, want ErrHostBlocked", dialHostErr)
	}
	if got := accepted.Load(); got != 0 {
		t.Fatalf("listener accepted %d connections, want 0", got)
	}

	// 2. HostPolicyAny default transport allows dialing loopback and reads proxy
	// env vars dynamically without sync.Once caching.
	anyTr := newDefaultTransport(normalizeOptions(Options{HostPolicy: HostPolicyAny}))
	defer anyTr.CloseIdleConnections()

	conn2, dialErr2 := anyTr.DialContext(t.Context(), "tcp4", ln.Addr().String())
	if dialErr2 != nil {
		t.Fatalf("anyTr.DialContext(loopback) err = %v", dialErr2)
	}
	_ = conn2.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/img.png", nil)
	if err != nil {
		t.Fatalf("NewRequest err = %v", err)
	}
	applyPlatformRequestHeaders(req, "test-agent/1")
	if got := req.Header.Get("User-Agent"); got != "test-agent/1" {
		t.Fatalf("User-Agent = %q, want test-agent/1", got)
	}
	if got := req.Header.Get("Accept"); got != defaultAcceptHeader {
		t.Fatalf("Accept = %q, want %q", got, defaultAcceptHeader)
	}

	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Setenv("REQUEST_METHOD", "")

	p1, err := anyTr.Proxy(req)
	if err != nil || p1 != nil {
		t.Fatalf("phase 1 proxy = (%v, %v), want (nil, nil)", p1, err)
	}

	t.Setenv("HTTP_PROXY", "http://proxy-a.local:8080")
	p2, err := anyTr.Proxy(req)
	if err != nil || p2 == nil || p2.String() != "http://proxy-a.local:8080" {
		t.Fatalf("phase 2 proxy = (%v, %v), want http://proxy-a.local:8080", p2, err)
	}

	t.Setenv("HTTP_PROXY", "http://proxy-b.local:9090")
	p3, err := anyTr.Proxy(req)
	if err != nil || p3 == nil || p3.String() != "http://proxy-b.local:9090" {
		t.Fatalf("phase 3 proxy = (%v, %v), want http://proxy-b.local:9090", p3, err)
	}

	if _, err := pubTr.Proxy(req); !errors.Is(err, ErrHostBlocked) {
		t.Fatalf("pubTr.Proxy with HTTP_PROXY err = %v, want ErrHostBlocked", err)
	}
}
