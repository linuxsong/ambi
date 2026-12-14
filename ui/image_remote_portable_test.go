package ui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type portableTestFetcher struct {
	id   string
	data *[]byte
	err  error
}

func (f portableTestFetcher) FetchImage(ctx context.Context, key string) (io.ReadCloser, error) {
	if f.err != nil {
		return nil, f.err
	}
	return io.NopCloser(bytes.NewReader(*f.data)), nil
}

type portableTestFetcherUncomparable struct {
	data []byte
}

func (f portableTestFetcherUncomparable) FetchImage(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(f.data)), nil
}

type blockingTestFetcher struct {
	started chan string
	release <-chan struct{}
	data    []byte
	nilRC   bool
	panic   bool
}

func (f *blockingTestFetcher) FetchImage(ctx context.Context, key string) (io.ReadCloser, error) {
	if f.panic {
		panic("boom in fetcher")
	}
	if f.started != nil {
		f.started <- key
	}
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.nilRC {
		return nil, nil
	}
	return io.NopCloser(bytes.NewReader(f.data)), nil
}

func TestImageHTTPCachePolicyLimits(t *testing.T) {
	const longest = 9_223_372_036 * time.Second
	for _, tc := range []struct {
		control, age string
		wantTTL      time.Duration // Zero means the encoded cache must be skipped.
	}{
		{"max-age=9223372036", "", longest},
		{"max-age=9223372037", "", longest},
		{"max-age=10000000000", "", longest},
		{`max-age="10000000000"`, "9999999999", time.Second},
		{"max-age=9223372036854775807", "9223372036854775806", time.Second},
		{"max-age=9223372036854775807", "9223372036854775807", 0},
		{"max-age=9223372036854775808", "", 0},
		{"max-age", "", 0},
		{"max-age=60", "9223372036854775808", 0},
		{"", "9223372036854775808", 0},
		{"max-age=60", "invalid", 60 * time.Second},
	} {
		header := http.Header{"Cache-Control": {tc.control}, "Age": {tc.age}}
		want := imageHTTPCachePolicy{skipEncLRU: tc.wantTTL == 0, hasMaxAge: tc.wantTTL > 0, maxAge: tc.wantTTL}
		if got := parseImageHTTPCachePolicy(header); got != want {
			t.Errorf("cache policy for %v = %+v, want %+v", header, got, want)
		}
	}
}

func TestImageRemotePortableURLAndCache(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	var hits atomic.Int32
	rt := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		hits.Add(1)
		switch req.URL.Path {
		case "/ok.png":
			return &http.Response{
				StatusCode:    http.StatusOK,
				Status:        "200 OK",
				Header:        http.Header{"Cache-Control": []string{"max-age=120"}},
				ContentLength: int64(len(png)),
				Body:          io.NopCloser(bytes.NewReader(png)),
				Request:       req,
			}, nil
		case "/nostore.png":
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{"Cache-Control": []string{"no-store"}},
				Body:       io.NopCloser(bytes.NewReader(png)),
				Request:    req,
			}, nil
		case "/404.png":
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Status:     "404 Not Found",
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader("missing")),
				Request:    req,
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader("not-an-image-payload-longer-than-21")),
				Request:    req,
			}, nil
		}
	})

	path := "/ok.png"
	shown := false
	var loaded ImageLoad
	var gotErr error
	view := newView(func(*Cx) Element {
		if !shown {
			return Div()
		}
		return ImageFromSource(ImageURL("https://portable.example" + path)).ID("pic").
			OnLoad(func(_ *Cx, l ImageLoad) { loaded = l }).
			OnError(func(_ *Cx, err error) { gotErr = err })
	})
	h := NewHeadless(view, HeadlessOptions{})
	t.Cleanup(h.Close)
	h.Run(func(a *App) {
		a.SetImageHTTPOptions(ImageHTTPOptions{Transport: rt})
		shown = true
		h.w.invalidate(view)
	})
	h.Settle()
	if loaded != (ImageLoad{PixelWidth: 3, PixelHeight: 2}) || gotErr != nil || hits.Load() != 1 {
		t.Fatalf("portable OK: load=%+v err=%v hits=%d", loaded, gotErr, hits.Load())
	}

	h.Run(func(*App) {
		path = "/404.png"
		h.w.invalidate(view)
	})
	h.Settle()
	var httpErr *ImageHTTPError
	if !errors.As(gotErr, &httpErr) || httpErr.StatusCode != 404 {
		t.Fatalf("portable 404 err = %v", gotErr)
	}

	h.Run(func(*App) {
		path = "/bad.png"
		h.w.invalidate(view)
	})
	h.Settle()
	if !errors.Is(gotErr, image.ErrFormat) {
		t.Fatalf("portable bad format err = %v, want image.ErrFormat", gotErr)
	}
}

func TestImageFetchLoadingAndIsolation(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	gif := readImageSourceFixture(t, "offset.gif")

	t.Run("comparable account isolation and reuse", func(t *testing.T) {
		var aliceLoad, bobLoad ImageLoad
		view := newView(func(*Cx) Element {
			return Div().Child(
				ImageFromSource(ImageFetch(portableTestFetcher{id: "alice", data: &png}, "avatar")).ID("a1").
					OnLoad(func(_ *Cx, l ImageLoad) { aliceLoad = l }),
				ImageFromSource(ImageFetch(portableTestFetcher{id: "alice", data: &png}, "avatar")).ID("a2"),
				ImageFromSource(ImageFetch(portableTestFetcher{id: "bob", data: &gif}, "avatar")).ID("b1").
					OnLoad(func(_ *Cx, l ImageLoad) { bobLoad = l }),
			)
		})
		h := NewHeadless(view, HeadlessOptions{verifyIncremental: true, verifyNotify: true})
		t.Cleanup(h.Close)
		h.Settle()
		h.Run(func(*App) {
			f := h.w.presented
			if f.byID.get("a1").img == nil || f.byID.get("a1").img != f.byID.get("a2").img {
				t.Error("comparable fetcher instances did not coalesce")
			}
			if aliceLoad != (ImageLoad{PixelWidth: 3, PixelHeight: 2}) || bobLoad != (ImageLoad{PixelWidth: 4, PixelHeight: 3}) {
				t.Errorf("account isolation loads: alice=%+v bob=%+v", aliceLoad, bobLoad)
			}
		})
		noErrors(t, h)
	})

	t.Run("uncomparable fetcher diagnostic without panic", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_NOTIFY", "")
		shown := false
		var alerts []string
		view := newView(func(*Cx) Element {
			if !shown {
				return Div()
			}
			return ImageFromSource(ImageFetch(portableTestFetcherUncomparable{data: png}, "k")).ID("unstable-fetch")
		})
		h := NewHeadless(view, HeadlessOptions{verifyIncremental: true})
		t.Cleanup(h.Close)
		h.Run(func(a *App) {
			h.w.imageSubscriptions().warn = func(msg string) {
				alerts = append(alerts, msg)
				shown = false
				h.w.invalidate(view)
			}
			shown = true
			h.w.invalidate(view)
		})
		h.Settle()
		if len(alerts) != 1 || !strings.Contains(alerts[0], "unstable-fetch") {
			t.Fatalf("uncomparable fetcher alerts = %v", alerts)
		}
		noErrors(t, h)
	})

	t.Run("panic recovery nil reader and quota isolation", func(t *testing.T) {
		release := make(chan struct{})
		var closeOnce sync.Once
		defer closeOnce.Do(func() { close(release) })

		started := make(chan string, 8)
		slow := &blockingTestFetcher{started: started, release: release, data: png}
		nilFetcher := &blockingTestFetcher{nilRC: true}
		panicFetcher := &blockingTestFetcher{panic: true}

		var nilErr, panicErr error
		var bytesLoad ImageLoad
		bytesSrc := ImageBytes(png)
		shown := false
		view := newView(func(*Cx) Element {
			root := Div()
			if shown {
				for i := range imageCustomReadQuota + 1 {
					root.Child(ImageFromSource(ImageFetch(slow, string(rune('a'+i)))))
				}
				root.Child(
					ImageFromSource(ImageFetch(nilFetcher, "nil")).OnError(func(_ *Cx, err error) { nilErr = err }),
					ImageFromSource(ImageFetch(panicFetcher, "panic")).OnError(func(_ *Cx, err error) { panicErr = err }),
					ImageFromSource(bytesSrc).OnLoad(func(_ *Cx, l ImageLoad) { bytesLoad = l }),
				)
			}
			return root
		})
		h := NewHeadless(view, HeadlessOptions{})
		t.Cleanup(h.Close)
		h.Run(func(*App) {
			shown = true
			h.w.invalidate(view)
		})
		for range imageCustomReadQuota {
			<-started
		}
		waitImageTest(t, func() bool {
			var ready bool
			h.Run(func(*App) { ready = bytesLoad.PixelWidth == 3 })
			return ready
		})
		closeOnce.Do(func() { close(release) })
		h.Settle()
		if !errors.Is(nilErr, fs.ErrInvalid) {
			t.Errorf("nil ReadCloser err = %v, want fs.ErrInvalid", nilErr)
		}
		if panicErr == nil || !strings.Contains(panicErr.Error(), "panic") {
			t.Errorf("panic fetcher err = %v", panicErr)
		}
	})
}
