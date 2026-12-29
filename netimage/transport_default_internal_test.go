//go:build !js || !wasm

package netimage

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

type stubRoundTripper struct{}

func (stubRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("stub round tripper")
}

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
	const wantAccept = "image/webp,image/png,image/jpeg,image/gif,image/bmp,image/tiff,*/*;q=0.8"
	if got := req.Header.Get("Accept"); got != wantAccept {
		t.Fatalf("Accept = %q, want %q", got, wantAccept)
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

func TestNewDefaultTransportClonesDefaultTransport(t *testing.T) {
	orig := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = orig
	})

	var dialHookCalled atomic.Int32
	dummyDial := func(string, string) (net.Conn, error) {
		dialHookCalled.Add(1)
		return nil, errors.New("unexpected legacy dial")
	}
	dummyDialCtx := func(context.Context, string, string) (net.Conn, error) {
		dialHookCalled.Add(1)
		return nil, errors.New("unexpected tls dial")
	}
	customBase := &http.Transport{
		DialTLSContext:        dummyDialCtx,
		TLSClientConfig:       &tls.Config{ServerName: "custom.example"},
		ResponseHeaderTimeout: 99 * time.Second,
	}
	// Inject legacy Dial and DialTLS via reflection to verify allowlist projection
	// strips them without referencing deprecated fields directly.
	baseVal := reflect.ValueOf(customBase).Elem()
	baseVal.FieldByName("Dial").Set(reflect.ValueOf(dummyDial))
	baseVal.FieldByName("DialTLS").Set(reflect.ValueOf(dummyDial))
	http.DefaultTransport = customBase

	cloned := newDefaultTransport(normalizeOptions(Options{
		HostPolicy: HostPolicyPublicOnly,
		Timeout:    5 * time.Second,
	}))
	defer cloned.CloseIdleConnections()

	if cloned == customBase {
		t.Fatal("newDefaultTransport returned http.DefaultTransport directly without cloning")
	}
	clonedVal := reflect.ValueOf(cloned).Elem()
	if !clonedVal.FieldByName("Dial").IsNil() || !clonedVal.FieldByName("DialTLS").IsNil() || cloned.DialTLSContext != nil {
		t.Fatalf("cloned transport retained custom dial hooks: Dial=%v DialTLS=%v DialTLSContext=%v",
			!clonedVal.FieldByName("Dial").IsNil(), !clonedVal.FieldByName("DialTLS").IsNil(), cloned.DialTLSContext != nil)
	}
	if cloned.DialContext == nil {
		t.Fatal("cloned.DialContext is nil")
	}
	if baseVal.FieldByName("Dial").IsNil() || baseVal.FieldByName("DialTLS").IsNil() || customBase.DialTLSContext == nil {
		t.Fatal("newDefaultTransport cleared dial hooks on original http.DefaultTransport")
	}
	if cloned.TLSClientConfig == nil || cloned.TLSClientConfig.ServerName != "custom.example" {
		t.Fatalf("cloned.TLSClientConfig = %+v, want ServerName custom.example", cloned.TLSClientConfig)
	}

	// End-to-end HTTPS RoundTrip against loopback must invoke controlPublicIPOnly
	// via cloned.DialContext (returning ErrHostBlocked) rather than any custom TLS dialer.
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	httpsReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://127.0.0.1:1/x.png", nil)
	if err != nil {
		t.Fatalf("NewRequest(https) err = %v", err)
	}
	resp, rtErr := cloned.RoundTrip(httpsReq)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(rtErr, ErrHostBlocked) {
		t.Fatalf("cloned.RoundTrip(https loopback) err = %v, want ErrHostBlocked", rtErr)
	}
	if dialHookCalled.Load() != 0 {
		t.Fatalf("custom dial hook called %d times, want 0", dialHookCalled.Load())
	}
	if cloned.TLSClientConfig == customBase.TLSClientConfig {
		t.Fatal("cloned.TLSClientConfig aliased customBase.TLSClientConfig")
	}
	if cloned.ResponseHeaderTimeout != 5*time.Second {
		t.Fatalf("cloned.ResponseHeaderTimeout = %v, want 5s", cloned.ResponseHeaderTimeout)
	}
	if customBase.ResponseHeaderTimeout != 99*time.Second {
		t.Fatalf("customBase.ResponseHeaderTimeout mutated to %v, want 99s", customBase.ResponseHeaderTimeout)
	}

	// Non-*http.Transport and typed-nil *http.Transport fall back cleanly to a fresh &http.Transport{}.
	for _, nonTransport := range []http.RoundTripper{stubRoundTripper{}, (*http.Transport)(nil)} {
		http.DefaultTransport = nonTransport
		fb := newDefaultTransport(normalizeOptions(Options{}))
		if fb == nil || fb.TLSClientConfig != nil || fb.ResponseHeaderTimeout != 15*time.Second {
			t.Fatalf("fallback transport for %T = %+v", nonTransport, fb)
		}
		fb.CloseIdleConnections()
	}
}

func TestNewDefaultTransportHTTP2AndTLSNextProto(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())

	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	orig := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = orig
	})

	doHTTPSGet := func(tr *http.Transport) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/h2", nil)
		if err != nil {
			t.Fatalf("NewRequest err = %v", err)
		}
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatalf("RoundTrip err = %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		return resp.ProtoMajor
	}

	// 1a. Standard cloned http.DefaultTransport (with test server RootCAs) upgrades cleanly to HTTP/2.
	stdBase, ok := orig.(*http.Transport)
	if !ok || stdBase == nil {
		t.Fatalf("orig http.DefaultTransport = %T, want *http.Transport", orig)
	}
	stdWithRoots := stdBase.Clone()
	stdWithRoots.TLSClientConfig = &tls.Config{RootCAs: roots}
	http.DefaultTransport = stdWithRoots
	trStd := newDefaultTransport(normalizeOptions(Options{HostPolicy: HostPolicyAny}))
	defer trStd.CloseIdleConnections()
	if trStd.TLSNextProto != nil {
		t.Fatalf("trStd.TLSNextProto = %v, want nil", trStd.TLSNextProto)
	}
	if proto := doHTTPSGet(trStd); proto != 2 {
		t.Fatalf("std base ProtoMajor = %d, want 2", proto)
	}

	// 1b. Non-empty TLSNextProto["h2"] stub on http.DefaultTransport is dropped so ForceAttemptHTTP2
	// wires its own h2Transport bound to the new DialContext and never invokes the legacy stub.
	var stubCalls atomic.Int32
	http.DefaultTransport = &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots},
		TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{
			"h2": func(string, *tls.Conn) http.RoundTripper {
				stubCalls.Add(1)
				return stubRoundTripper{}
			},
		},
	}
	trDropStub := newDefaultTransport(normalizeOptions(Options{HostPolicy: HostPolicyAny}))
	defer trDropStub.CloseIdleConnections()
	if trDropStub.TLSNextProto != nil {
		t.Fatalf("trDropStub.TLSNextProto = %v, want nil", trDropStub.TLSNextProto)
	}
	if proto := doHTTPSGet(trDropStub); proto != 2 {
		t.Fatalf("stub base ProtoMajor = %d, want 2", proto)
	}
	if got := stubCalls.Load(); got != 0 {
		t.Fatalf("legacy TLSNextProto h2 stub called %d times, want 0", got)
	}

	// 2. Non-nil empty TLSNextProto (Go's documented HTTP/2 opt-out) is preserved and stays on HTTP/1.1.
	http.DefaultTransport = &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots},
		TLSNextProto:    map[string]func(string, *tls.Conn) http.RoundTripper{},
	}
	trNoH2 := newDefaultTransport(normalizeOptions(Options{HostPolicy: HostPolicyAny}))
	defer trNoH2.CloseIdleConnections()
	if trNoH2.TLSNextProto == nil || len(trNoH2.TLSNextProto) != 0 {
		t.Fatalf("trNoH2.TLSNextProto = %#v, want non-nil empty map", trNoH2.TLSNextProto)
	}
	if proto := doHTTPSGet(trNoH2); proto != 1 {
		t.Fatalf("empty TLSNextProto ProtoMajor = %d, want 1", proto)
	}
}
