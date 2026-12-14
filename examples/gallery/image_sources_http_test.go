//go:build !js || !wasm

package main

import (
	"context"
	_ "embed"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

//go:embed assets/image-sources/tiles@2x.png
var galleryHTTPTestTiles []byte

type galleryPipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *galleryPipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *galleryPipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *galleryPipeListener) Addr() net.Addr { return galleryPipeAddr{} }

func (l *galleryPipeListener) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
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

type galleryPipeAddr struct{}

func (galleryPipeAddr) Network() string { return "pipe" }
func (galleryPipeAddr) String() string  { return "gallery.test:80" }

func TestGalleryImageSourceURL(t *testing.T) {
	var failFirst atomic.Bool
	failFirst.Store(true)

	ln := &galleryPipeListener{
		conns: make(chan net.Conn),
		done:  make(chan struct{}),
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if failFirst.Swap(false) {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(galleryHTTPTestTiles)
		}),
	}
	go func() { _ = srv.Serve(ln) }()

	tr := &http.Transport{DialContext: ln.DialContext}

	gallery := NewGallery()
	w := ui.NewHeadless(gallery, ui.HeadlessOptions{Width: 920, Height: 1100})
	t.Cleanup(func() {
		w.Close()
		_ = srv.Close()
		tr.CloseIdleConnections()
	})
	w.Run(func(app *ui.App) {
		app.SetImageHTTPOptions(ui.ImageHTTPOptions{Transport: tr})
	})

	must(t, w.Click("gallery/nav/visuals"))
	w.Settle()

	const panel = "gallery/page/visuals/image-sources/"
	must(t, w.Click(panel+"url"))
	must(t, w.Press("mod-a"))
	w.Type("http://gallery.test/tiles.png")
	must(t, w.Click(panel+"load-url"))
	w.Settle()

	const retry = panel + "preview/retry"
	if w.Find(retry) == nil {
		t.Fatal("missing Retry button after 503 URL load")
	}
	must(t, w.Click(retry))
	w.Settle()

	n := w.Find(panel + "preview")
	if n == nil || n.Role != string(ui.RoleImage) || n.Label != "Remote image" {
		t.Fatalf("URL preview after retry: %+v", n)
	}
	if errors := w.Errors(); len(errors) != 0 {
		t.Fatal(errors)
	}
}
