//go:build !js || !wasm

package netimage_test

import (
	"context"
	"errors"
	"image/color"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/netimage"
)

func TestHostPolicyAnyAllowsLoopbackAndEnvProxy(t *testing.T) {
	pngBytes := encodeTestPNG(t, 4, 4, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	// 1. Even with HTTP_PROXY set to an unreachable proxy, loopback bypasses proxy directly.
	t.Setenv("HTTP_PROXY", "http://192.0.2.1:9999")
	t.Setenv("http_proxy", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Setenv("REQUEST_METHOD", "")

	l := netimage.New(netimage.Options{
		HostPolicy: netimage.HostPolicyAny,
		Timeout:    5 * time.Second,
	})
	defer l.Close()

	img, err := l.Load(t.Context(), srv.URL+"/loopback.png")
	if err != nil {
		t.Fatalf("HostPolicyAny loopback load with HTTP_PROXY set err = %v", err)
	}
	if w, h := img.Size(); w != 4 || h != 4 {
		t.Fatalf("loopback image size = %dx%d, want 4x4", w, h)
	}

	// 2. Dynamic realtime proxy switching for non-loopback host across 2 different local proxy servers.
	var proxyAHits, proxyBHits atomic.Int32
	proxyA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyAHits.Add(1)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(pngBytes)
	}))
	defer proxyA.Close()

	proxyB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyBHits.Add(1)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(pngBytes)
	}))
	defer proxyB.Close()

	t.Setenv("HTTP_PROXY", proxyA.URL)
	if _, err := l.Load(t.Context(), "http://nonexistent.invalid/a.png"); err != nil {
		t.Fatalf("proxyA load err = %v", err)
	}
	if proxyAHits.Load() != 1 || proxyBHits.Load() != 0 {
		t.Fatalf("after proxyA: hits = (%d, %d), want (1, 0)", proxyAHits.Load(), proxyBHits.Load())
	}

	t.Setenv("HTTP_PROXY", proxyB.URL)
	if _, err := l.Load(t.Context(), "http://nonexistent.invalid/b.png"); err != nil {
		t.Fatalf("proxyB load err = %v", err)
	}
	if proxyAHits.Load() != 1 || proxyBHits.Load() != 1 {
		t.Fatalf("after proxyB: hits = (%d, %d), want (1, 1)", proxyAHits.Load(), proxyBHits.Load())
	}
}

func TestHostPolicyPublicOnlyBlocksLoopbackProxyAndControl(t *testing.T) {
	pngBytes := encodeTestPNG(t, 2, 2, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	var serverHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		serverHits.Add(1)
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Setenv("REQUEST_METHOD", "")

	l := netimage.New(netimage.Options{
		HostPolicy: netimage.HostPolicyPublicOnly,
		Timeout:    3 * time.Second,
	})
	defer l.Close()

	// Loopback URL blocked lexically with zero server hits.
	if _, err := l.Load(t.Context(), srv.URL+"/x.png"); !errors.Is(err, netimage.ErrHostBlocked) {
		t.Fatalf("public-only loopback err = %v, want ErrHostBlocked", err)
	}

	// Dynamically configured HTTP_PROXY fails closed with ErrHostBlocked.
	t.Setenv("HTTP_PROXY", srv.URL)
	if _, err := l.Load(t.Context(), "http://example.com/y.png"); !errors.Is(err, netimage.ErrHostBlocked) {
		t.Fatalf("public-only with HTTP_PROXY err = %v, want ErrHostBlocked", err)
	}

	if serverHits.Load() != 0 {
		t.Fatalf("blocked requests reached local server: hits = %d", serverHits.Load())
	}
}

func TestHTTPErrorRawTCPMaliciousStatusLine(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen err = %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		buf := make([]byte, 1024)
		_, _ = conn.Read(buf)
		_, _ = conn.Write([]byte("HTTP/1.1 403 MALICIOUS_REASON_PHRASE_TOKEN=SECRET\r\nContent-Length: 4\r\nConnection: close\r\n\r\nnope"))
	}()

	l := netimage.New(netimage.Options{
		HostPolicy: netimage.HostPolicyAny,
		Timeout:    5 * time.Second,
	})
	defer l.Close()

	_, err = l.Load(t.Context(), "http://"+ln.Addr().String()+"/img.png?sig=QUERY_SECRET")
	var he *netimage.HTTPError
	if !errors.As(err, &he) {
		t.Fatalf("err = %v, want *HTTPError", err)
	}
	if he.StatusCode != http.StatusForbidden || he.Status != "403 Forbidden" {
		t.Fatalf("HTTPError = %+v, want 403 Forbidden", he)
	}
	if strings.Contains(he.Error(), "MALICIOUS_REASON") || strings.Contains(he.Error(), "QUERY_SECRET") {
		t.Fatalf("HTTPError leaked untrusted status or query: %q", he.Error())
	}
}

func TestTimeoutExcludesQueueWait(t *testing.T) {
	pngBytes := encodeTestPNG(t, 2, 2, color.RGBA{R: 9, G: 8, B: 7, A: 255})
	firstStarted := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow.png" {
			firstStarted <- struct{}{}
			<-releaseFirst
		}
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	// MaxConcurrent=1, Timeout=120ms: second request waits 200ms (> Timeout) in
	// scheduler queue while first holds the only slot, then succeeds because
	// Timeout starts ONLY after acquiring the network lease.
	l := netimage.New(netimage.Options{
		HostPolicy:           netimage.HostPolicyAny,
		MaxConcurrent:        1,
		MaxConcurrentPerHost: 1,
		Timeout:              120 * time.Millisecond,
	})
	defer l.Close()

	var wg sync.WaitGroup
	wg.Add(1)

	err1Ch := make(chan error, 1)
	go func() {
		defer wg.Done()
		_, err := l.Load(t.Context(), srv.URL+"/slow.png")
		err1Ch <- err
	}()
	select {
	case <-firstStarted:
	case err := <-err1Ch:
		close(releaseFirst)
		t.Fatalf("first slow request failed before reaching server: %v", err)
	case <-time.After(3 * time.Second):
		close(releaseFirst)
		t.Fatal("timed out waiting for first request to reach server")
	}

	wg.Add(1)
	var err2 error
	go func() {
		defer wg.Done()
		_, err2 = l.Load(t.Context(), srv.URL+"/fast.png")
	}()

	time.Sleep(200 * time.Millisecond)
	close(releaseFirst)
	wg.Wait()
	err1 := <-err1Ch

	// First request timed out (200ms > 120ms), while second waited in queue > 120ms and STILL succeeded!
	if !errors.Is(err1, context.DeadlineExceeded) {
		t.Logf("slow request err = %v (expected DeadlineExceeded or completed around boundary)", err1)
	}
	if err2 != nil {
		t.Fatalf("queued request failed despite fast response after acquiring slot: err = %v", err2)
	}
}
