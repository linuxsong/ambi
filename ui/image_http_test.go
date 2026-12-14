//go:build !js || !wasm

package ui

import (
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memPipeAddr string

func (a memPipeAddr) Network() string { return "pipe" }
func (a memPipeAddr) String() string  { return string(a) }

type memPipeListener struct {
	addr  memPipeAddr
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *memPipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *memPipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *memPipeListener) Addr() net.Addr { return l.addr }

func (l *memPipeListener) dial(ctx context.Context) (net.Conn, error) {
	srvConn, cliConn := net.Pipe()
	select {
	case l.conns <- srvConn:
		return cliConn, nil
	case <-l.done:
		_ = srvConn.Close()
		_ = cliConn.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		_ = srvConn.Close()
		_ = cliConn.Close()
		return nil, ctx.Err()
	}
}

// memHTTPNetwork serves HTTP and HTTPS endpoints purely over in-memory
// net.Pipe connections so HTTP logic tests never touch OS loopback sockets.
type memHTTPNetwork struct {
	mu       sync.Mutex
	nextID   int
	hosts    map[string]*memPipeListener
	rootPool *x509.CertPool
	caCert   *x509.Certificate
	caKey    *ecdsa.PrivateKey
}

type memHTTPServer struct {
	URL string
	srv *http.Server
	ln  *memPipeListener
}

func (s *memHTTPServer) Close() {
	_ = s.srv.Close()
}

func newMemHTTPNetwork(t *testing.T) *memHTTPNetwork {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test CA key: %v", err)
	}
	now := time.Now()
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ambi-test-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create test CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse test CA cert: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return &memHTTPNetwork{
		hosts:    make(map[string]*memPipeListener),
		rootPool: pool,
		caCert:   caCert,
		caKey:    caKey,
	}
}

func (n *memHTTPNetwork) newTransport(t *testing.T) *http.Transport {
	t.Helper()
	tr := &http.Transport{
		DialContext: n.dialContext,
		TLSClientConfig: &tls.Config{
			RootCAs: n.rootPool,
		},
	}
	t.Cleanup(tr.CloseIdleConnections)
	return tr
}

func (n *memHTTPNetwork) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	n.mu.Lock()
	ln := n.hosts[host]
	n.mu.Unlock()
	if ln == nil {
		return nil, &net.OpError{Op: "dial", Net: network, Err: fmt.Errorf("unknown test host %q", addr)}
	}
	return ln.dial(ctx)
}

func (n *memHTTPNetwork) allocHost() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.nextID++
	return fmt.Sprintf("srv-%d.test", n.nextID)
}

func (n *memHTTPNetwork) newServer(t *testing.T, h http.Handler) *memHTTPServer {
	t.Helper()
	host := n.allocHost()
	ln := &memPipeListener{
		addr:  memPipeAddr(host + ":80"),
		conns: make(chan net.Conn),
		done:  make(chan struct{}),
	}
	n.mu.Lock()
	n.hosts[host] = ln
	n.mu.Unlock()

	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(ln) }()
	ms := &memHTTPServer{URL: "http://" + host, srv: srv, ln: ln}
	t.Cleanup(ms.Close)
	return ms
}

func (n *memHTTPNetwork) newTLSServer(t *testing.T, h http.Handler) *memHTTPServer {
	t.Helper()
	host := n.allocHost()
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	now := time.Now()
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, n.caCert, &leafKey.PublicKey, n.caKey)
	if err != nil {
		t.Fatalf("sign leaf cert: %v", err)
	}
	cert := tls.Certificate{
		Certificate: [][]byte{leafDER},
		PrivateKey:  leafKey,
	}

	ln := &memPipeListener{
		addr:  memPipeAddr(host + ":443"),
		conns: make(chan net.Conn),
		done:  make(chan struct{}),
	}
	n.mu.Lock()
	n.hosts[host] = ln
	n.mu.Unlock()

	tlsLn := tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}})
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(tlsLn) }()
	ms := &memHTTPServer{URL: "https://" + host, srv: srv, ln: ln}
	t.Cleanup(ms.Close)
	return ms
}

func headlessWithHTTP(t *testing.T, tr http.RoundTripper, build func(*Cx) Element) *Headless {
	t.Helper()
	return headlessWithHTTPOptions(t, tr, HeadlessOptions{}, build)
}

func headlessWithHTTPOptions(t *testing.T, tr http.RoundTripper, opts HeadlessOptions, build func(*Cx) Element) *Headless {
	t.Helper()
	ready := false
	var view View
	view = newView(func(cx *Cx) Element {
		if !ready {
			return Div()
		}
		return build(cx)
	})
	h := NewHeadless(view, opts)
	t.Cleanup(h.Close)
	h.Run(func(a *App) {
		a.SetImageHTTPOptions(ImageHTTPOptions{Transport: tr})
		ready = true
		h.w.invalidate(view)
	})
	return h
}

func TestImageURLLoading(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	memNet := newMemHTTPNetwork(t)
	tr := memNet.newTransport(t)

	t.Run("success and OnLoad", func(t *testing.T) {
		var gotAccept, gotUA string
		srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAccept = r.Header.Get("Accept")
			gotUA = r.Header.Get("User-Agent")
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		}))

		var loaded ImageLoad
		var errs []error
		h := headlessWithHTTP(t, tr, func(*Cx) Element {
			return ImageFromSource(ImageURL(srv.URL + "/photo.png")).ID("img").
				OnLoad(func(_ *Cx, info ImageLoad) { loaded = info }).
				OnError(func(_ *Cx, err error) { errs = append(errs, err) })
		})
		h.Settle()
		if len(errs) != 0 || loaded != (ImageLoad{PixelWidth: 3, PixelHeight: 2}) {
			t.Fatalf("loaded=%+v errs=%v", loaded, errs)
		}
		if !strings.Contains(gotAccept, "image/webp") || !strings.Contains(gotAccept, "image/svg+xml") || strings.Contains(gotAccept, "avif") {
			t.Errorf("unexpected Accept header: %q", gotAccept)
		}
		if gotUA != defaultImageHTTPUserAgent {
			t.Errorf("User-Agent = %q, want %q", gotUA, defaultImageHTTPUserAgent)
		}
		noErrors(t, h)
	})

	t.Run("custom UserAgent", func(t *testing.T) {
		var gotUA string
		srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotUA = r.Header.Get("User-Agent")
			_, _ = w.Write(png)
		}))

		var loaded ImageLoad
		shown := false
		view := newView(func(*Cx) Element {
			if !shown {
				return Div()
			}
			return ImageFromSource(ImageURL(srv.URL + "/ua.png")).OnLoad(func(_ *Cx, info ImageLoad) { loaded = info })
		})
		h := NewHeadless(view, HeadlessOptions{})
		t.Cleanup(h.Close)
		h.Run(func(a *App) {
			a.SetImageHTTPOptions(ImageHTTPOptions{
				Transport: tr,
				UserAgent: "custom-agent/2",
			})
			shown = true
			h.w.invalidate(view)
		})
		h.Settle()
		if gotUA != "custom-agent/2" || loaded.PixelWidth != 3 {
			t.Fatalf("gotUA=%q loaded=%+v", gotUA, loaded)
		}
	})

	t.Run("http status errors redact query", func(t *testing.T) {
		for _, code := range []int{http.StatusNotFound, http.StatusInternalServerError, http.StatusNoContent} {
			srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
			}))
			var gotErr error
			h := headlessWithHTTP(t, tr, func(*Cx) Element {
				return ImageFromSource(ImageURL(srv.URL + "/secret.png?token=TOPSECRET")).
					OnError(func(_ *Cx, err error) { gotErr = err })
			})
			h.Settle()
			srv.Close()
			var httpErr *ImageHTTPError
			if !errors.As(gotErr, &httpErr) || httpErr.StatusCode != code {
				t.Errorf("status %d: got %T %v", code, gotErr, gotErr)
			}
			if gotErr != nil && strings.Contains(gotErr.Error(), "TOPSECRET") {
				t.Errorf("error leaked query parameter: %q", gotErr.Error())
			}
		}
	})

	t.Run("early 21B sniff rejects HTML without reading whole stream", func(t *testing.T) {
		var bytesWritten atomic.Int64
		srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			chunk := []byte("<html><body>not an image at all</body></html>")
			for range 10000 {
				n, err := w.Write(chunk)
				bytesWritten.Add(int64(n))
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				if err != nil {
					return
				}
			}
		}))

		var gotErr error
		h := headlessWithHTTP(t, tr, func(*Cx) Element {
			return ImageFromSource(ImageURL(srv.URL + "/page.html")).
				OnError(func(_ *Cx, err error) { gotErr = err })
		})
		h.Settle()
		if !errors.Is(gotErr, image.ErrFormat) {
			t.Fatalf("got %v, want image.ErrFormat", gotErr)
		}
		if bytesWritten.Load() >= 1<<20 {
			t.Fatalf("early sniff downloaded too much HTML: %d bytes", bytesWritten.Load())
		}
	})

	t.Run("Content-Length and chunked and gzip limits", func(t *testing.T) {
		srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/declared-over":
				w.Header().Set("Content-Length", fmt.Sprintf("%d", maxImageEncodedBytes+1))
				w.WriteHeader(http.StatusOK)
			case "/chunked-over":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00"))
				zeros := make([]byte, 64<<10)
				for range (maxImageEncodedBytes / len(zeros)) + 2 {
					if _, err := w.Write(zeros); err != nil {
						return
					}
				}
			case "/gzip-ok":
				w.Header().Set("Content-Encoding", "gzip")
				gz := gzip.NewWriter(w)
				_, _ = gz.Write(png)
				_ = gz.Close()
			case "/gzip-bomb":
				w.Header().Set("Content-Encoding", "gzip")
				gz := gzip.NewWriter(w)
				_, _ = gz.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00"))
				zeros := make([]byte, 64<<10)
				for range (maxImageEncodedBytes / len(zeros)) + 2 {
					if _, err := gz.Write(zeros); err != nil {
						return
					}
				}
				_ = gz.Close()
			}
		}))

		for _, tc := range []struct {
			path string
			want error
			ok   bool
		}{
			{"/declared-over", ErrImageTooLarge, false},
			{"/chunked-over", ErrImageTooLarge, false},
			{"/gzip-ok", nil, true},
			{"/gzip-bomb", ErrImageTooLarge, false},
		} {
			t.Run(tc.path, func(t *testing.T) {
				var gotErr error
				var loaded ImageLoad
				h := headlessWithHTTP(t, tr, func(*Cx) Element {
					return ImageFromSource(ImageURL(srv.URL + tc.path)).
						OnLoad(func(_ *Cx, info ImageLoad) { loaded = info }).
						OnError(func(_ *Cx, err error) { gotErr = err })
				})
				h.Settle()
				if tc.ok {
					if gotErr != nil || loaded.PixelWidth != 3 {
						t.Fatalf("gotErr=%v loaded=%+v", gotErr, loaded)
					}
				} else if !errors.Is(gotErr, tc.want) {
					t.Fatalf("got %v, want %v", gotErr, tc.want)
				}
			})
		}
	})

	t.Run("redirects security and limit", func(t *testing.T) {
		var sawReferer, sawAuth, sawCookie string
		targetSrv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sawReferer = r.Header.Get("Referer")
			sawAuth = r.Header.Get("Authorization")
			sawCookie = r.Header.Get("Cookie")
			_, _ = w.Write(png)
		}))

		var srv *memHTTPServer
		srv = memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/ok":
				http.Redirect(w, r, targetSrv.URL+"/img.png", http.StatusFound)
			case "/userinfo":
				http.Redirect(w, r, strings.Replace(targetSrv.URL, "http://", "http://alice:secret@", 1)+"/img.png", http.StatusFound)
			case "/ftp":
				http.Redirect(w, r, "ftp://example.com/a.png", http.StatusFound)
			case "/loop":
				http.Redirect(w, r, srv.URL+"/loop", http.StatusFound)
			}
		}))

		var loaded ImageLoad
		hOK := headlessWithHTTP(t, tr, func(*Cx) Element {
			return ImageFromSource(ImageURL(srv.URL + "/ok?sig=SECRET")).
				OnLoad(func(_ *Cx, info ImageLoad) { loaded = info })
		})
		hOK.Settle()
		if loaded.PixelWidth != 3 || sawReferer != "" || sawAuth != "" || sawCookie != "" {
			t.Fatalf("redirect leaked headers or failed: loaded=%+v ref=%q auth=%q cookie=%q", loaded, sawReferer, sawAuth, sawCookie)
		}

		for _, tc := range []struct {
			path    string
			wantErr error
		}{
			{"/userinfo", fs.ErrInvalid},
			{"/ftp", fs.ErrInvalid},
		} {
			var gotErr error
			h := headlessWithHTTP(t, tr, func(*Cx) Element {
				return ImageFromSource(ImageURL(srv.URL + tc.path)).OnError(func(_ *Cx, err error) { gotErr = err })
			})
			h.Settle()
			if !errors.Is(gotErr, tc.wantErr) {
				t.Errorf("%s: got %v, want %v", tc.path, gotErr, tc.wantErr)
			}
		}

		var loopErr error
		hLoop := headlessWithHTTP(t, tr, func(*Cx) Element {
			return ImageFromSource(ImageURL(srv.URL + "/loop")).OnError(func(_ *Cx, err error) { loopErr = err })
		})
		hLoop.Settle()
		if loopErr == nil || !strings.Contains(loopErr.Error(), "10 redirects") {
			t.Fatalf("redirect loop err = %v", loopErr)
		}

		// HTTPS -> HTTP downgrade redirect must be rejected.
		plainTarget := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(png)
		}))
		tlsSrv := memNet.newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, plainTarget.URL+"/down.png", http.StatusFound)
		}))

		var downErr error
		hDown := headlessWithHTTP(t, tr, func(*Cx) Element {
			return ImageFromSource(ImageURL(tlsSrv.URL + "/start")).OnError(func(_ *Cx, err error) { downErr = err })
		})
		hDown.Settle()
		if !errors.Is(downErr, fs.ErrInvalid) {
			t.Fatalf("HTTPS->HTTP downgrade err = %v, want fs.ErrInvalid", downErr)
		}
	})

	t.Run("timeout excludes queue wait and normalizes net.Error", func(t *testing.T) {
		var releaseGate sync.Once
		gate := make(chan struct{})
		started := make(chan string, 4)

		srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started <- r.URL.Path
			switch r.URL.Path {
			case "/slow-queued":
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
				_, _ = w.Write(png)
			case "/hang-header":
				select {
				case <-gate:
				case <-r.Context().Done():
				}
			}
		}))
		defer releaseGate.Do(func() { close(gate) })

		// 1. Test queue wait longer than Timeout: queued request starts fresh timeout.
		var errs [2]error
		var loads [2]ImageLoad
		showFirst, showSecond := false, false
		view := newView(func(*Cx) Element {
			root := Div()
			if showFirst {
				root.Child(
					ImageFromSource(ImageURL(srv.URL + "/hang-header")).
						OnError(func(_ *Cx, err error) { errs[0] = err }),
				)
			}
			if showSecond {
				root.Child(
					ImageFromSource(ImageURL(srv.URL + "/slow-queued")).
						OnLoad(func(_ *Cx, l ImageLoad) { loads[1] = l }).
						OnError(func(_ *Cx, err error) { errs[1] = err }),
				)
			}
			return root
		})
		h := NewHeadless(view, HeadlessOptions{})
		t.Cleanup(h.Close)
		h.Run(func(a *App) {
			a.SetImageHTTPOptions(ImageHTTPOptions{
				Transport:            tr,
				MaxConcurrent:        1,
				MaxConcurrentPerHost: 1,
				Timeout:              45 * time.Millisecond,
			})
			showFirst = true
			h.w.invalidate(view)
		})
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("first request did not start")
		}
		// Wait until first request almost times out while second hasn't even started.
		h.Run(func(a *App) {
			showSecond = true
			h.w.invalidate(view)
		})
		// When /hang-header times out (~45ms), /slow-queued will begin and receive gate.
		select {
		case path := <-started:
			if path != "/slow-queued" {
				t.Fatalf("second request path = %q", path)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("queued request did not start after first timed out")
		}
		releaseGate.Do(func() { close(gate) })
		h.Settle()
		if !errors.Is(errs[0], context.DeadlineExceeded) {
			t.Fatalf("header timeout err = %v, want context.DeadlineExceeded", errs[0])
		}
		if errs[1] != nil || loads[1].PixelWidth != 3 {
			t.Fatalf("queued request failed despite starting after queue wait: err=%v load=%+v", errs[1], loads[1])
		}

		// 2. Test body timeout and synthetic dial timeout (net.Error.Timeout() == true).
		gate2 := make(chan struct{})
		bodySrv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-gate2:
			case <-r.Context().Done():
			}
		}))
		defer close(gate2)
		var bodyErr error
		bodyShown := false
		bodyView := newView(func(*Cx) Element {
			if !bodyShown {
				return Div()
			}
			return ImageFromSource(ImageURL(bodySrv.URL + "/body")).OnError(func(_ *Cx, err error) { bodyErr = err })
		})
		hBody := NewHeadless(bodyView, HeadlessOptions{})
		t.Cleanup(hBody.Close)
		hBody.Run(func(a *App) {
			a.SetImageHTTPOptions(ImageHTTPOptions{
				Transport: tr,
				Timeout:   30 * time.Millisecond,
			})
			bodyShown = true
			hBody.w.invalidate(bodyView)
		})
		hBody.Settle()
		if !errors.Is(bodyErr, context.DeadlineExceeded) {
			t.Fatalf("body timeout err = %v, want context.DeadlineExceeded", bodyErr)
		}

		// Dial timeout via net.Error without wrapping context.DeadlineExceeded.
		dialTr := &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return nil, syntheticTimeoutNetError{}
			},
		}
		var dialErr error
		hDial := headlessWithHTTP(t, dialTr, func(*Cx) Element {
			return ImageFromSource(ImageURL("https://example.invalid/dial.png")).OnError(func(_ *Cx, err error) { dialErr = err })
		})
		hDial.Settle()
		if !errors.Is(dialErr, context.DeadlineExceeded) {
			t.Fatalf("dial timeout err = %v, want context.DeadlineExceeded", dialErr)
		}
	})

	t.Run("cancellation and WithVersion refresh", func(t *testing.T) {
		var hits atomic.Int32
		inFlight := make(chan struct{})
		canceled := make(chan struct{})
		srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := hits.Add(1)
			if n == 1 {
				close(inFlight)
				<-r.Context().Done()
				close(canceled)
				return
			}
			_, _ = w.Write(png)
		}))

		src := ImageURL(srv.URL + "/item.png")
		show := false
		var loaded ImageLoad
		view := newView(func(*Cx) Element {
			if !show {
				return Div()
			}
			return ImageFromSource(src).OnLoad(func(_ *Cx, l ImageLoad) { loaded = l })
		})
		h := NewHeadless(view, HeadlessOptions{})
		t.Cleanup(h.Close)
		h.Run(func(a *App) {
			a.SetImageHTTPOptions(ImageHTTPOptions{Transport: tr})
			show = true
			h.w.invalidate(view)
		})
		select {
		case <-inFlight:
		case <-time.After(5 * time.Second):
			t.Fatal("in-flight request did not reach server")
		}
		h.Run(func(*App) {
			show = false
			h.w.invalidate(view)
		})
		select {
		case <-canceled:
		case <-time.After(2 * time.Second):
			t.Fatal("unmounting URL image did not cancel server request")
		}
		h.Run(func(*App) {
			show = true
			src = src.WithVersion("v2")
			h.w.invalidate(view)
		})
		h.Settle()
		if loaded.PixelWidth != 3 || hits.Load() != 2 {
			t.Fatalf("WithVersion refresh: hits=%d loaded=%+v", hits.Load(), loaded)
		}
	})
}

type syntheticTimeoutNetError struct{}

func (syntheticTimeoutNetError) Error() string   { return "synthetic dial timeout" }
func (syntheticTimeoutNetError) Timeout() bool   { return true }
func (syntheticTimeoutNetError) Temporary() bool { return true }

func TestImageURLCacheAndNoStore(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	jpegData := jpegWithOrientation(readImageSourceFixture(t, "progressive.jpg"), binary.LittleEndian, 6, nil)
	memNet := newMemHTTPNetwork(t)
	tr := memNet.newTransport(t)

	t.Run("no-store skips idle and encoded caches", func(t *testing.T) {
		var hits atomic.Int32
		srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(png)
		}))

		ready := false
		show := true
		var view View
		view = newView(func(*Cx) Element {
			if !ready || !show {
				return Div()
			}
			return ImageFromSource(ImageURL(srv.URL + "/nostore.png")).ID("img")
		})
		h := NewHeadless(view, HeadlessOptions{})
		t.Cleanup(h.Close)
		h.Run(func(a *App) {
			a.SetImageHTTPOptions(ImageHTTPOptions{Transport: tr})
			ready = true
			h.w.invalidate(view)
		})
		h.Settle()

		var encBytes int
		var hasImg bool
		h.Run(func(a *App) {
			encBytes = a.images.encoded.bytes
			node := h.w.presented.byID.get("img")
			hasImg = node != nil && node.img != nil
			show = false
			h.w.invalidate(view)
		})
		if encBytes != 0 || !hasImg {
			t.Fatalf("initial no-store state wrong: enc=%d hasImg=%v", encBytes, hasImg)
		}
		h.Settle()

		var idleBytes int
		h.Run(func(a *App) {
			idleBytes = a.images.bytes
			encBytes = a.images.encoded.bytes
			show = true
			h.w.invalidate(view)
		})
		if idleBytes != 0 || encBytes != 0 {
			t.Fatalf("no-store remained in caches: idle=%d enc=%d", idleBytes, encBytes)
		}
		h.Settle()
		if hits.Load() != 2 {
			t.Fatalf("no-store did not refetch on remount: hits=%d", hits.Load())
		}
	})

	t.Run("encoded cache survives pixel eviction and preserves max-age expiry", func(t *testing.T) {
		var hits atomic.Int32
		srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			switch r.URL.Path {
			case "/maxage.png":
				w.Header().Set("Cache-Control", "max-age=60")
				w.Header().Set("Age", "50") // effective TTL = 10s
				_, _ = w.Write(png)
			case "/nocache.png":
				w.Header().Set("Cache-Control", "no-cache")
				_, _ = w.Write(png)
			case "/maxage0.png":
				w.Header().Set("Cache-Control", "max-age=0")
				_, _ = w.Write(png)
			case "/orient.jpg":
				w.Header().Set("Cache-Control", "max-age=300")
				_, _ = w.Write(jpegData)
			}
		}))

		path := "/maxage.png"
		show := true
		ignoreOrient := false
		var loaded ImageLoad
		var view View
		ready := false
		view = newView(func(*Cx) Element {
			if !ready || !show {
				return Div()
			}
			src := ImageURL(srv.URL + path).WithEmbeddedOrientation(!ignoreOrient)
			return ImageFromSource(src).ID("img").OnLoad(func(_ *Cx, l ImageLoad) { loaded = l })
		})
		h := NewHeadless(view, HeadlessOptions{ManualClock: true})
		t.Cleanup(h.Close)
		h.Run(func(a *App) {
			a.SetImageHTTPOptions(ImageHTTPOptions{Transport: tr})
			ready = true
			h.w.invalidate(view)
		})
		h.Settle()
		if hits.Load() != 1 || loaded.PixelWidth != 3 {
			t.Fatalf("initial load hits=%d loaded=%+v", hits.Load(), loaded)
		}

		// Evict from pixel idle LRU, advance 5s (still within 10s TTL), remount:
		// must hit encoded cache (0 extra HTTP hits) AND not reset expiresAt!
		h.Advance(5 * time.Second)
		h.Run(func(a *App) {
			show = false
			h.w.invalidate(view)
		})
		h.Settle()
		var encBytes int
		h.Run(func(a *App) {
			// Force-evict pixel idle cache while keeping encoded cache intact.
			if job := a.images.jobs[ImageURL(srv.URL+"/maxage.png").key]; job != nil && job.queue != nil {
				a.images.removeIdle(job)
				delete(a.images.jobs, job.key)
			}
			encBytes = a.images.encoded.bytes
			show = true
			h.w.invalidate(view)
		})
		if encBytes == 0 {
			t.Fatal("cacheable response missing from encoded cache")
		}
		h.Settle()
		if hits.Load() != 1 {
			t.Fatalf("expected encoded cache hit at t=5s, got HTTP hits=%d", hits.Load())
		}

		// Advance another 6s -> total 11s > 10s original TTL: must expire now!
		h.Advance(6 * time.Second)
		h.Run(func(*App) {
			show = false
			h.w.invalidate(view)
		})
		h.Settle()
		h.Run(func(a *App) {
			if job := a.images.jobs[ImageURL(srv.URL+"/maxage.png").key]; job != nil && job.queue != nil {
				a.images.removeIdle(job)
				delete(a.images.jobs, job.key)
			}
			show = true
			h.w.invalidate(view)
		})
		h.Settle()
		if hits.Load() != 2 {
			t.Fatalf("expected encoded cache expiry at t=11s (regression check for MoveToFront/put overwrite), got hits=%d", hits.Load())
		}

		// no-cache and max-age=0 skip encoded cache, while remaining eligible for pixel cache.
		for _, p := range []string{"/nocache.png", "/maxage0.png"} {
			before := hits.Load()
			h.Run(func(a *App) {
				path = p
				h.w.invalidate(view)
			})
			h.Settle()
			if hits.Load() != before+1 {
				t.Fatalf("%s did not fetch once", p)
			}
			var inEncCache bool
			h.Run(func(a *App) {
				_, inEncCache = a.images.encoded.entries[ImageEncodedKeyForTest(srv.URL+p)]
			})
			if inEncCache {
				t.Errorf("%s was placed into encoded cache", p)
			}
		}

		// Orientation toggle shares encoded bytes with zero extra HTTP hit.
		beforeOrient := hits.Load()
		h.Run(func(*App) {
			path = "/orient.jpg"
			ignoreOrient = false
			h.w.invalidate(view)
		})
		h.Settle()
		if loaded != (ImageLoad{PixelWidth: 2, PixelHeight: 3}) || hits.Load() != beforeOrient+1 {
			t.Fatalf("oriented load = %+v, hits=%d", loaded, hits.Load())
		}
		h.Run(func(*App) {
			ignoreOrient = true
			h.w.invalidate(view)
		})
		h.Settle()
		if loaded != (ImageLoad{PixelWidth: 3, PixelHeight: 2}) || hits.Load() != beforeOrient+1 {
			t.Fatalf("raw orientation did not reuse encoded cache: load=%+v hits=%d (want %d)", loaded, hits.Load(), beforeOrient+1)
		}
	})

	t.Run("EncodedCacheBytes negative disables cache", func(t *testing.T) {
		srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "max-age=60")
			_, _ = w.Write(png)
		}))

		shown := false
		view := newView(func(*Cx) Element {
			if !shown {
				return Div()
			}
			return ImageFromSource(ImageURL(srv.URL + "/a.png"))
		})
		h := NewHeadless(view, HeadlessOptions{})
		t.Cleanup(h.Close)
		h.Run(func(a *App) {
			a.SetImageHTTPOptions(ImageHTTPOptions{
				Transport:         tr,
				EncodedCacheBytes: -1,
			})
			shown = true
			h.w.invalidate(view)
		})
		h.Settle()
		var budget, encBytes int
		h.Run(func(a *App) {
			budget = a.images.encoded.budget
			encBytes = a.images.encoded.bytes
		})
		if budget != 0 || encBytes != 0 {
			t.Fatalf("encoded cache not disabled: budget=%d bytes=%d", budget, encBytes)
		}
	})
}

func ImageEncodedKeyForTest(canonicalURL string) imageEncodedKey {
	return imageEncodedKey{url: canonicalURL}
}

func TestImageURLQuotasAndHostIsolation(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	memNet := newMemHTTPNetwork(t)
	tr := memNet.newTransport(t)

	t.Run("slow host does not starve other hosts or local/fetcher lanes", func(t *testing.T) {
		slowGate := make(chan struct{})
		var releaseSlow sync.Once
		var slowStarted atomic.Int32
		slowSrv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			slowStarted.Add(1)
			select {
			case <-slowGate:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write(png)
		}))
		defer releaseSlow.Do(func() { close(slowGate) })

		fastSrv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(png)
		}))

		dir := filepath.Join("testdata", "image-source")
		showSlow, showFast := false, false
		var fastLoaded, localLoaded, fetchLoaded ImageLoad
		fetcher := portableTestFetcher{id: "fast", data: &png}

		view := newView(func(*Cx) Element {
			root := Div()
			if showSlow {
				for i := range 5 { // 5 > per-host cap (4), so 1 stays queued behind slowSrv
					root.Child(ImageFromSource(ImageURL(fmt.Sprintf("%s/slow/%d.png", slowSrv.URL, i))).ID(fmt.Sprintf("s%d", i)))
				}
			}
			if showFast {
				root.Child(
					ImageFromSource(ImageURL(fastSrv.URL+"/fast.png")).ID("fast").
						OnLoad(func(_ *Cx, l ImageLoad) { fastLoaded = l }),
					ImageFromSource(ImageResource(os.DirFS(dir), "alpha.png")).ID("local").
						OnLoad(func(_ *Cx, l ImageLoad) { localLoaded = l }),
					ImageFromSource(ImageFetch(fetcher, "fast")).ID("custom").
						OnLoad(func(_ *Cx, l ImageLoad) { fetchLoaded = l }),
				)
			}
			return root
		})
		h := NewHeadless(view, HeadlessOptions{})
		t.Cleanup(h.Close)
		h.Run(func(a *App) {
			a.SetImageHTTPOptions(ImageHTTPOptions{Transport: tr})
			showSlow = true
			h.w.invalidate(view)
		})
		waitImageTest(t, func() bool { return slowStarted.Load() == defaultImageHTTPMaxPerHost })

		var netActive, netQueue int
		h.Run(func(a *App) {
			netActive = a.images.network.active
			netQueue = a.images.network.queue.Len()
			showFast = true
			h.w.invalidate(view)
		})
		if netActive != defaultImageHTTPMaxPerHost || netQueue != 1 {
			t.Fatalf("network lane = active:%d queue:%d", netActive, netQueue)
		}
		waitImageTest(t, func() bool {
			var ok bool
			h.Run(func(*App) {
				ok = fastLoaded.PixelWidth == 3 && localLoaded.PixelWidth == 3 && fetchLoaded.PixelWidth == 3
			})
			return ok
		})
		releaseSlow.Do(func() { close(slowGate) })
		h.Settle()
	})

	t.Run("SetImageHTTPOptions scales MaxIdleConnsPerHost and custom transport keeps guardrails", func(t *testing.T) {
		h := headless(t, newView(func(*Cx) Element { return Div() }))
		var hasOwned bool
		var maxIdle int
		h.Run(func(a *App) {
			a.SetImageHTTPOptions(ImageHTTPOptions{
				MaxConcurrent:        12,
				MaxConcurrentPerHost: 10,
			})
			owned := a.imageLoader().http.ownedTransport
			hasOwned = owned != nil
			if owned != nil {
				maxIdle = owned.MaxIdleConnsPerHost
			}
		})
		if !hasOwned || maxIdle != 10 {
			t.Fatalf("owned=%v MaxIdleConnsPerHost=%d, want 10", hasOwned, maxIdle)
		}

		customTr := memNet.newTransport(t)
		srv := memNet.newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "ftp://bad.example/a.png", http.StatusFound)
		}))

		var gotErr error
		var ownedIsNil bool
		shown2 := false
		v2 := newView(func(*Cx) Element {
			if !shown2 {
				return Div()
			}
			return ImageFromSource(ImageURL(srv.URL + "/redir")).OnError(func(_ *Cx, err error) { gotErr = err })
		})
		h2 := NewHeadless(v2, HeadlessOptions{})
		t.Cleanup(h2.Close)
		h2.Run(func(a *App) {
			a.SetImageHTTPOptions(ImageHTTPOptions{Transport: customTr})
			ownedIsNil = a.imageLoader().http.ownedTransport == nil
			shown2 = true
			h2.w.invalidate(v2)
		})
		if !ownedIsNil {
			t.Fatal("custom transport should not be marked as owned")
		}
		h2.Settle()
		if !errors.Is(gotErr, fs.ErrInvalid) {
			t.Fatalf("custom transport bypassed redirect guardrail: %v", gotErr)
		}
	})
}

func TestImageURLDefaultTransportLoopback(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer srv.Close()

	var loaded ImageLoad
	var gotErr error
	h := headless(t, newView(func(*Cx) Element {
		return ImageFromSource(ImageURL(srv.URL + "/loopback.png")).
			OnLoad(func(_ *Cx, l ImageLoad) { loaded = l }).
			OnError(func(_ *Cx, err error) { gotErr = err })
	}))
	h.Settle()
	if gotErr != nil {
		skipIfSandboxSocketBlocked(t, gotErr)
		t.Fatalf("default transport loopback load failed: %v", gotErr)
	}
	if loaded != (ImageLoad{PixelWidth: 3, PixelHeight: 2}) {
		t.Fatalf("loaded = %+v, want {PixelWidth:3 PixelHeight:2}", loaded)
	}
}
