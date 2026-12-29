package netimage_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/netimage"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type trackingBody struct {
	r         io.Reader
	bytesRead atomic.Int64
	closes    atomic.Int32
	onClose   func()
}

func (b *trackingBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 {
		b.bytesRead.Add(int64(n))
	}
	return n, err
}

func (b *trackingBody) Close() error {
	if b.closes.Add(1) == 1 && b.onClose != nil {
		b.onClose()
	}
	return nil
}

func encodeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode err = %v", err)
	}
	return buf.Bytes()
}

func encodeTestNoisyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var state uint32 = 0x9e3779b9
	for i := 0; i < len(img.Pix); i += 4 {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		img.Pix[i] = byte(state)
		img.Pix[i+1] = byte(state >> 8)
		img.Pix[i+2] = byte(state >> 16)
		img.Pix[i+3] = 0xff
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode(noisy) err = %v", err)
	}
	return buf.Bytes()
}

func encodeTestJPEGWithEXIF6(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: 120, G: 60, B: 200, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode err = %v", err)
	}
	b := raw.Bytes()
	var app1 bytes.Buffer
	app1.WriteString("Exif\x00\x00II\x2a\x00")
	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], 8)
	app1.Write(u32[:])
	var u16 [2]byte
	binary.LittleEndian.PutUint16(u16[:], 1)
	app1.Write(u16[:])
	var entry [12]byte
	binary.LittleEndian.PutUint16(entry[0:2], 0x0112)
	binary.LittleEndian.PutUint16(entry[2:4], 3)
	binary.LittleEndian.PutUint32(entry[4:8], 1)
	binary.LittleEndian.PutUint16(entry[8:10], 6) // Rotate90CW: swaps w and h
	app1.Write(entry[:])
	app1.Write([]byte{0, 0, 0, 0})

	var out bytes.Buffer
	out.Write(b[:2])
	out.Write([]byte{0xff, 0xe1})
	binary.BigEndian.PutUint16(u16[:], uint16(app1.Len()+2))
	out.Write(u16[:])
	out.Write(app1.Bytes())
	out.Write(b[2:])
	return out.Bytes()
}

type cancelOnDoneCtx struct {
	context.Context
	once sync.Once
	done chan struct{}
	err  atomic.Pointer[error]
}

func newCancelOnDoneCtx(parent context.Context) *cancelOnDoneCtx {
	return &cancelOnDoneCtx{
		Context: parent,
		done:    make(chan struct{}),
	}
}

func (c *cancelOnDoneCtx) Done() <-chan struct{} {
	c.once.Do(func() {
		canceled := context.Canceled
		c.err.Store(&canceled)
		close(c.done)
	})
	return c.done
}

func (c *cancelOnDoneCtx) Err() error {
	if p := c.err.Load(); p != nil {
		return *p
	}
	return c.Context.Err()
}

func okImageResponse(req *http.Request, body []byte, cc string) *http.Response {
	h := http.Header{"Content-Type": {"image/png"}}
	if cc != "" {
		h.Set("Cache-Control", cc)
	}
	return &http.Response{
		StatusCode:    http.StatusOK,
		Status:        "200 OK",
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}
}

func TestLoaderReturnedImageDataHandlesAreIsolated(t *testing.T) {
	pngBytes := encodeTestPNG(t, 4, 3, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var hits atomic.Int32
	l := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			return okImageResponse(r, pngBytes, "max-age=600"), nil
		}),
	})
	defer l.Close()

	// Load concurrently (singleflight) and again from L1a cache -> 4 distinct *core.ImageData pointers.
	var wg sync.WaitGroup
	handles := make([]*core.ImageData, 4)
	errs := make([]error, 4)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			handles[idx], errs[idx] = l.Load(t.Context(), "https://cdn.example.com/a.png")
		}(i)
	}
	wg.Wait()
	for i := 2; i < 4; i++ {
		handles[i], errs[i] = l.Load(t.Context(), "https://cdn.example.com/a.png")
	}

	for i, err := range errs {
		if err != nil {
			t.Fatalf("handle[%d] err = %v", i, err)
		}
		if handles[i] == nil {
			t.Fatalf("handle[%d] is nil", i)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("network hits = %d, want 1", hits.Load())
	}
	for i := range handles {
		for j := i + 1; j < len(handles); j++ {
			if handles[i] == handles[j] {
				t.Fatalf("handles[%d] and handles[%d] share the same pointer %p", i, j, handles[i])
			}
		}
	}

	// Concurrent Size() queries on all returned immutable handles are race-free.
	var swg sync.WaitGroup
	for _, h := range handles {
		swg.Add(1)
		go func(img *core.ImageData) {
			defer swg.Done()
			for range 50 {
				w, ht := img.Size()
				if w != 4 || ht != 3 {
					t.Errorf("Size() = (%d, %d), want (4, 3)", w, ht)
					return
				}
			}
		}(h)
	}
	swg.Wait()
}

func TestLoaderOrientationDecodedCacheIsolation(t *testing.T) {
	exifJPEG := encodeTestJPEGWithEXIF6(t, 6, 3) // raw 6x3, EXIF6 oriented 3x6
	var hits atomic.Int32
	l := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			return okImageResponse(r, exifJPEG, "max-age=600"), nil
		}),
	})
	defer l.Close()

	// 1. Default (embedded orientation enabled) populates both L1a(orient=false) and L1b.
	oriented, err := l.Load(t.Context(), "https://cdn.example.com/photo.jpg")
	if err != nil {
		t.Fatalf("oriented load err = %v", err)
	}
	if w, h := oriented.Size(); w != 3 || h != 6 {
		t.Fatalf("oriented size = %dx%d, want 3x6", w, h)
	}

	// 2. WithEmbeddedOrientation(false) misses L1a, hits L1b (0 additional network hits!), and caches raw 6x3 in L1a.
	raw, err := l.Load(t.Context(), "https://cdn.example.com/photo.jpg", netimage.WithEmbeddedOrientation(false))
	if err != nil {
		t.Fatalf("raw load err = %v", err)
	}
	if w, h := raw.Size(); w != 6 || h != 3 {
		t.Fatalf("raw size = %dx%d, want 6x3", w, h)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits after L1b re-decode = %d, want 1", hits.Load())
	}

	// 3. Codex P1-5 + Neon P2-3: canceling a live in-flight fromL1b flight
	// deterministically returns context.Canceled (zero sleep, works on both multi-core
	// host and single-threaded js/wasm) and NEVER evicts L1b.
	largeEXIFJPEG := encodeTestJPEGWithEXIF6(t, 256, 128) // oriented 128x256, raw 256x128
	var p3Hits atomic.Int32
	l3 := netimage.New(netimage.Options{
		MaxConcurrentDecode: 1,
		DecodedCacheBytes:   -1, // force every repeat load of p3.jpg to take the fromL1b path
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			p3Hits.Add(1)
			return okImageResponse(r, largeEXIFJPEG, "max-age=600"), nil
		}),
	})
	defer l3.Close()

	if _, err := l3.Load(t.Context(), "https://cdn.example.com/p3.jpg"); err != nil {
		t.Fatalf("seed p3 err = %v", err)
	}
	if p3Hits.Load() != 1 {
		t.Fatalf("seed p3 hits = %d, want 1", p3Hits.Load())
	}

	// cancelOnDoneCtx passes LoadRequest's initial ctx.Err() guard, lets joinOrStartFlight
	// create the live fromL1b flight, and deterministically cancels on select's ctx.Done().
	cctx := newCancelOnDoneCtx(t.Context())
	if _, err := l3.Load(cctx, "https://cdn.example.com/p3.jpg", netimage.WithEmbeddedOrientation(false)); !errors.Is(err, context.Canceled) {
		t.Fatalf("in-flight fromL1b cancel err = %v, want context.Canceled", err)
	}

	// L1b must remain completely intact (0 extra network requests for p3.jpg).
	imgAfter, err := l3.Load(t.Context(), "https://cdn.example.com/p3.jpg", netimage.WithEmbeddedOrientation(false))
	if err != nil {
		t.Fatalf("post-cancel L1b load err = %v", err)
	}
	if w, h := imgAfter.Size(); w != 256 || h != 128 {
		t.Fatalf("post-cancel L1b size = %dx%d, want 256x128", w, h)
	}
	if p3Hits.Load() != 1 {
		t.Fatalf("L1b was evicted on cancel: p3 network hits = %d, want 1", p3Hits.Load())
	}
}

func TestLoaderSingleflightPartialAndFullCancel(t *testing.T) {
	pngBytes := encodeTestPNG(t, 4, 4, color.RGBA{R: 50, G: 100, B: 150, A: 255})

	// 1. Partial cancel: 2 callers share 1 flight; canceling caller 1 does NOT cancel backend; caller 2 succeeds.
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	var reqCount atomic.Int32
	var canceledInTransport atomic.Int32

	l := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			reqCount.Add(1)
			started <- struct{}{}
			select {
			case <-release:
				return okImageResponse(r, pngBytes, "no-store"), nil
			case <-r.Context().Done():
				canceledInTransport.Add(1)
				return nil, r.Context().Err()
			}
		}),
	})
	defer l.Close()

	c1, cancel1 := context.WithCancel(t.Context())
	err1 := make(chan error, 1)
	go func() {
		_, err := l.Load(c1, "https://cdn.example.com/shared.png")
		err1 <- err
	}()
	<-started

	img2Ch := make(chan *core.ImageData, 1)
	err2 := make(chan error, 1)
	go func() {
		im, err := l.Load(t.Context(), "https://cdn.example.com/shared.png")
		img2Ch <- im
		err2 <- err
	}()
	// Give caller 2 time to join the existing flight.
	time.Sleep(15 * time.Millisecond)

	cancel1()
	if err := <-err1; !errors.Is(err, context.Canceled) {
		t.Fatalf("caller 1 err = %v, want context.Canceled", err)
	}
	close(release)
	if err := <-err2; err != nil {
		t.Fatalf("caller 2 err = %v", err)
	}
	if im := <-img2Ch; im == nil {
		t.Fatal("caller 2 image is nil")
	}
	if reqCount.Load() != 1 || canceledInTransport.Load() != 0 {
		t.Fatalf("partial cancel: reqCount=%d canceled=%d, want 1/0", reqCount.Load(), canceledInTransport.Load())
	}

	// 2. Full cancel: all callers cancel -> backend flight context cancels immediately.
	release2 := make(chan struct{})
	defer close(release2)
	started2 := make(chan struct{}, 2)
	transportCanceled := make(chan struct{}, 2)
	l2 := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			started2 <- struct{}{}
			select {
			case <-release2:
				return okImageResponse(r, pngBytes, "max-age=60"), nil
			case <-r.Context().Done():
				transportCanceled <- struct{}{}
				return nil, r.Context().Err()
			}
		}),
	})
	defer l2.Close()

	fc, fcancel := context.WithCancel(t.Context())
	fullErr := make(chan error, 1)
	go func() {
		_, err := l2.Load(fc, "https://cdn.example.com/full.png")
		fullErr <- err
	}()
	<-started2
	fcancel()
	if err := <-fullErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("full cancel err = %v, want context.Canceled", err)
	}
	select {
	case <-transportCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("full cancel did not cancel backend transport context")
	}
}

func TestLoaderClearCacheGenerationAndRepEpochRace(t *testing.T) {
	pngA := encodeTestPNG(t, 2, 2, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	pngB := encodeTestPNG(t, 5, 5, color.RGBA{R: 4, G: 5, B: 6, A: 255})

	// 1. Codex P1-2: ClearCache -> start F2 -> cancel old F1 -> new caller MUST still join F2 (F1 must NOT delete F2!).
	f1Started := make(chan struct{}, 1)
	f2Started := make(chan struct{}, 1)
	f2Release := make(chan struct{})
	var callNum atomic.Int32

	l := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := callNum.Add(1)
			switch n {
			case 1:
				f1Started <- struct{}{}
				<-r.Context().Done()
				return nil, r.Context().Err()
			case 2:
				f2Started <- struct{}{}
				<-f2Release
				return okImageResponse(r, pngB, "no-store"), nil
			default:
				return okImageResponse(r, pngA, "max-age=600"), nil
			}
		}),
	})
	defer l.Close()

	f1Ctx, f1Cancel := context.WithCancel(t.Context())
	f1Err := make(chan error, 1)
	go func() {
		_, err := l.Load(f1Ctx, "https://cdn.example.com/race.png")
		f1Err <- err
	}()
	<-f1Started

	l.ClearCache()

	f2Res := make(chan *core.ImageData, 1)
	f2Err := make(chan error, 1)
	go func() {
		im, err := l.Load(t.Context(), "https://cdn.example.com/race.png")
		f2Res <- im
		f2Err <- err
	}()
	<-f2Started

	// Cancel old F1: deleteFlightIfCurrentLocked must NOT delete F2 from l.flights!
	f1Cancel()
	if err := <-f1Err; !errors.Is(err, context.Canceled) {
		t.Fatalf("F1 err = %v, want context.Canceled", err)
	}

	// Third caller must join F2 rather than starting a 3rd network request.
	f3Res := make(chan *core.ImageData, 1)
	f3Err := make(chan error, 1)
	go func() {
		im, err := l.Load(t.Context(), "https://cdn.example.com/race.png")
		f3Res <- im
		f3Err <- err
	}()
	time.Sleep(15 * time.Millisecond)
	close(f2Release)

	if err := <-f2Err; err != nil {
		t.Fatalf("F2 err = %v", err)
	}
	if err := <-f3Err; err != nil {
		t.Fatalf("F3 err = %v", err)
	}
	if im2, im3 := <-f2Res, <-f3Res; im2 == nil || im3 == nil {
		t.Fatal("F2/F3 returned nil image")
	}
	if got := callNum.Load(); got != 2 {
		t.Fatalf("network call count = %d, want 2 (F1 cancellation must not delete F2)", got)
	}

	// 2. Codex P1-3: same eKey with F1(orient=false, epoch=1) and F2(orient=true, epoch=2).
	// Canceling F1 must NOT increment shared repState.epoch and invalidate F2!
	var hits2 atomic.Int32
	e1Started := make(chan struct{}, 1)
	e2Started := make(chan struct{}, 1)
	e2Release := make(chan struct{})
	exifJPEG := encodeTestJPEGWithEXIF6(t, 6, 3)

	l2 := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := hits2.Add(1)
			if n == 1 {
				e1Started <- struct{}{}
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			e2Started <- struct{}{}
			<-e2Release
			return okImageResponse(r, exifJPEG, "max-age=600"), nil
		}),
	})
	defer l2.Close()

	e1Ctx, e1Cancel := context.WithCancel(t.Context())
	e1Err := make(chan error, 1)
	go func() {
		_, err := l2.Load(e1Ctx, "https://cdn.example.com/ep.jpg")
		e1Err <- err
	}()
	<-e1Started

	e2Err := make(chan error, 1)
	go func() {
		_, err := l2.Load(t.Context(), "https://cdn.example.com/ep.jpg", netimage.WithEmbeddedOrientation(false))
		e2Err <- err
	}()
	<-e2Started

	// Cancel F1(epoch=1) while F2(epoch=2) is active.
	e1Cancel()
	if err := <-e1Err; !errors.Is(err, context.Canceled) {
		t.Fatalf("E1 err = %v", err)
	}
	close(e2Release)
	if err := <-e2Err; err != nil {
		t.Fatalf("E2 err = %v", err)
	}

	// Now loading default orientation MUST hit L1b written by F2(epoch=2) with 0 new network calls!
	imFromL1b, err := l2.Load(t.Context(), "https://cdn.example.com/ep.jpg")
	if err != nil {
		t.Fatalf("post-F2 load err = %v", err)
	}
	if w, h := imFromL1b.Size(); w != 3 || h != 6 {
		t.Fatalf("post-F2 oriented size = %dx%d, want 3x6", w, h)
	}
	if hits2.Load() != 2 {
		t.Fatalf("F1 cancel invalidated F2 epoch: hits = %d, want 2", hits2.Load())
	}

	// 3. Stale-generation flight completing after ClearCache must NOT pollute new cache.
	g1Started := make(chan struct{}, 1)
	g1Release := make(chan struct{})
	var hits3 atomic.Int32
	l3 := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := hits3.Add(1)
			if n == 1 {
				g1Started <- struct{}{}
				<-g1Release
				return okImageResponse(r, pngA, "max-age=600"), nil
			}
			return okImageResponse(r, pngB, "max-age=600"), nil
		}),
	})
	defer l3.Close()

	g1Done := make(chan *core.ImageData, 1)
	go func() {
		im, _ := l3.Load(t.Context(), "https://cdn.example.com/gen.png")
		g1Done <- im
	}()
	<-g1Started
	l3.ClearCache()
	close(g1Release)
	<-g1Done

	// Next load must miss cache (since G1 was old gen) and fetch pngB (5x5).
	imNew, err := l3.Load(t.Context(), "https://cdn.example.com/gen.png")
	if err != nil {
		t.Fatalf("post-ClearCache load err = %v", err)
	}
	if w, h := imNew.Size(); w != 5 || h != 5 {
		t.Fatalf("post-ClearCache size = %dx%d, want 5x5", w, h)
	}
}

func TestLoaderCachePolicyRedirectNoCacheAndL1bExpiry(t *testing.T) {
	exifJPEG := encodeTestJPEGWithEXIF6(t, 6, 3) // 72 B decoded pixels
	pngOther := encodeTestPNG(t, 6, 3, color.RGBA{R: 9, G: 8, B: 7, A: 255})

	// 1. Codex P2-6: non-exact-capacity response flows through real Loader.Load -> off-lock compactBytes -> L1b with no panic.
	// 2. Pre-seed BOTH orientations in L1a + shared L1b for same eKey, then verify both
	//    redirect responses and no-store responses genuinely evict prior L1a/L1b for that eKey.
	var phase atomic.Int32
	var targetHits atomic.Int32
	l := netimage.New(netimage.Options{
		// Fit 2 images in L1a (144 B) and 1 JPEG in L1b so we can selectively evict L1b + one L1a slot via /filler.png
		// while leaving the other orientation of /target.jpg live in L1a, then prove redirect / no-store evicts it!
		DecodedCacheBytes: 144,
		EncodedCacheBytes: len(exifJPEG),
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/filler.png" {
				return okImageResponse(r, pngOther, "max-age=600"), nil
			}
			targetHits.Add(1)
			switch phase.Load() {
			case 0:
				return okImageResponse(r, exifJPEG, "max-age=600"), nil
			case 1:
				if r.URL.Path == "/target.jpg" {
					return &http.Response{
						StatusCode: http.StatusFound,
						Header:     http.Header{"Location": {"/final.jpg"}},
						Body:       io.NopCloser(strings.NewReader("moved")),
						Request:    r,
					}, nil
				}
				return okImageResponse(r, exifJPEG, "max-age=600"), nil
			default:
				return okImageResponse(r, exifJPEG, "no-store"), nil
			}
		}),
	})
	defer l.Close()

	seedBothOrientations := func(version string) {
		t.Helper()
		phase.Store(0)
		hits0 := targetHits.Load()
		// Populate L1a(orient=false) + L1b.
		if _, err := l.Load(t.Context(), "https://cdn.example.com/target.jpg", netimage.WithVersion(version)); err != nil {
			t.Fatalf("seed orient=false (%s) err = %v", version, err)
		}
		// Populate L1a(orient=true) from L1b (0 extra network calls).
		if _, err := l.Load(t.Context(), "https://cdn.example.com/target.jpg", netimage.WithVersion(version), netimage.WithEmbeddedOrientation(false)); err != nil {
			t.Fatalf("seed orient=true (%s) err = %v", version, err)
		}
		if targetHits.Load() != hits0+1 {
			t.Fatalf("seed (%s) network hits delta = %d, want 1", version, targetHits.Load()-hits0)
		}
		// Evict L1a(orient=false) and L1b by loading /filler.png (72 B L1a, len(pngOther) L1b),
		// keeping L1a(orient=true) fresh in L1a.
		if _, err := l.Load(t.Context(), "https://cdn.example.com/filler.png"); err != nil {
			t.Fatalf("filler load err = %v", err)
		}
	}

	// Verify redirect evicts the still-fresh opposite-orientation L1a entry for same eKey.
	seedBothOrientations("v-redir")
	phase.Store(1)
	hitsBefore := targetHits.Load()
	// Loading orient=false misses L1a & L1b, follows redirect -> must NOT cache and must evict L1a(orient=true)!
	if _, err := l.Load(t.Context(), "https://cdn.example.com/target.jpg", netimage.WithVersion("v-redir")); err != nil {
		t.Fatalf("redirect load err = %v", err)
	}
	if delta := targetHits.Load() - hitsBefore; delta != 2 {
		t.Fatalf("redirect load hops = %d, want 2", delta)
	}
	// Now orient=true MUST also miss L1a (proving eviction) and trigger another 2-hop redirect fetch.
	if _, err := l.Load(t.Context(), "https://cdn.example.com/target.jpg", netimage.WithVersion("v-redir"), netimage.WithEmbeddedOrientation(false)); err != nil {
		t.Fatalf("post-redirect opposite orientation err = %v", err)
	}
	if delta := targetHits.Load() - hitsBefore; delta != 4 {
		t.Fatalf("post-redirect opposite orientation hits delta = %d, want 4 (prior L1a was not evicted)", delta)
	}

	// Verify no-store evicts the still-fresh opposite-orientation L1a entry for same eKey.
	seedBothOrientations("v-nostore")
	phase.Store(2)
	hitsBefore = targetHits.Load()
	if _, err := l.Load(t.Context(), "https://cdn.example.com/target.jpg", netimage.WithVersion("v-nostore")); err != nil {
		t.Fatalf("no-store load err = %v", err)
	}
	// Opposite orientation MUST also miss L1a now.
	if _, err := l.Load(t.Context(), "https://cdn.example.com/target.jpg", netimage.WithVersion("v-nostore"), netimage.WithEmbeddedOrientation(false)); err != nil {
		t.Fatalf("post-no-store opposite orientation err = %v", err)
	}
	if delta := targetHits.Load() - hitsBefore; delta != 2 {
		t.Fatalf("post-no-store opposite orientation hits delta = %d, want 2 (prior L1a was not evicted)", delta)
	}

	// 3. Real L1b expiry: seed max-age=1 with L1a disabled so repeated loads hit L1b;
	// wait past 1s expiry and verify expired L1b entry is lazily evicted and re-fetched.
	var expHits atomic.Int32
	lExp := netimage.New(netimage.Options{
		DecodedCacheBytes: -1,
		EncodedCacheBytes: 1 << 20,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			expHits.Add(1)
			return okImageResponse(r, exifJPEG, "max-age=1"), nil
		}),
	})
	defer lExp.Close()

	if _, err := lExp.Load(t.Context(), "https://cdn.example.com/exp.jpg"); err != nil {
		t.Fatalf("L1b seed err = %v", err)
	}
	if _, err := lExp.Load(t.Context(), "https://cdn.example.com/exp.jpg", netimage.WithEmbeddedOrientation(false)); err != nil {
		t.Fatalf("L1b fresh hit err = %v", err)
	}
	if expHits.Load() != 1 {
		t.Fatalf("L1b fresh hits = %d, want 1", expHits.Load())
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := lExp.Load(t.Context(), "https://cdn.example.com/exp.jpg", netimage.WithEmbeddedOrientation(false)); err != nil {
		t.Fatalf("L1b expired refetch err = %v", err)
	}
	if expHits.Load() != 2 {
		t.Fatalf("L1b expired hits = %d, want 2", expHits.Load())
	}
}

func TestLoaderRoundTripSingleHopAndLandedURLPropagation(t *testing.T) {
	pngBytes := encodeTestPNG(t, 2, 2, color.RGBA{R: 10, G: 20, B: 30, A: 255})

	// 1. Codex P2-1: real tls.RecordHeaderError{"HTTP/"} maps to http.ErrSchemeMismatch (both resp==nil and resp!=nil).
	for _, withResp := range []bool{false, true} {
		var body *trackingBody
		l := netimage.New(netimage.Options{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				tlsErr := tls.RecordHeaderError{
					Msg:          "first record does not look like a TLS handshake",
					RecordHeader: [5]byte{'H', 'T', 'T', 'P', '/'},
				}
				if withResp {
					body = &trackingBody{r: strings.NewReader("err")}
					return &http.Response{StatusCode: http.StatusOK, Body: body, Request: r}, tlsErr
				}
				return nil, tlsErr
			}),
		})
		_, err := l.Load(t.Context(), "https://cdn.example.com/tls.png")
		l.Close()
		if !errors.Is(err, http.ErrSchemeMismatch) {
			t.Fatalf("withResp=%v err = %v, want http.ErrSchemeMismatch", withResp, err)
		}
		if withResp && body.closes.Load() != 1 {
			t.Fatalf("error resp.Body close count = %d, want 1", body.closes.Load())
		}
	}

	// 2. resp == nil and resp.Body == nil (both ContentLength > 0 error and ContentLength == 0 -> http.NoBody).
	lNilResp := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, nil
		}),
	})
	if _, err := lNilResp.Load(t.Context(), "https://cdn.example.com/nil.png"); err == nil {
		t.Fatal("nil response must return error")
	}
	lNilResp.Close()

	lNilBodyPos := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, ContentLength: 100, Body: nil, Request: r}, nil
		}),
	})
	if _, err := lNilBodyPos.Load(t.Context(), "https://cdn.example.com/nilbody.png"); err == nil {
		t.Fatal("nil body with positive ContentLength must return error")
	}
	lNilBodyPos.Close()

	lNilBodyZero := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, ContentLength: 0, Body: nil, Request: r}, nil
		}),
	})
	if _, err := lNilBodyZero.Load(t.Context(), "https://cdn.example.com/empty.png"); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("nil body ContentLength=0 err = %v, want image.ErrFormat", err)
	}
	lNilBodyZero.Close()

	// 3. Implicit landed URL change (simulating browser Fetch redirect) propagates landed URL,
	// blocks https->http downgrade, blocks private landed host, and treats implicit redirect as non-cacheable.
	lDowngrade := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			landedReq := r.Clone(r.Context())
			landedReq.URL, _ = url.Parse("http://cdn.example.com/plain.png")
			return okImageResponse(landedReq, pngBytes, "max-age=600"), nil
		}),
	})
	if _, err := lDowngrade.Load(t.Context(), "https://cdn.example.com/sec.png"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("implicit https->http downgrade err = %v, want fs.ErrInvalid", err)
	}
	lDowngrade.Close()

	lBlockedLanded := netimage.New(netimage.Options{
		HostPolicy: netimage.HostPolicyPublicOnly,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			landedReq := r.Clone(r.Context())
			landedReq.URL, _ = url.Parse("https://127.0.0.1/internal.png")
			return okImageResponse(landedReq, pngBytes, "max-age=600"), nil
		}),
	})
	if _, err := lBlockedLanded.Load(t.Context(), "https://cdn.example.com/sec.png"); !errors.Is(err, netimage.ErrHostBlocked) {
		t.Fatalf("implicit landed loopback err = %v, want ErrHostBlocked", err)
	}
	lBlockedLanded.Close()

	var implicitHits atomic.Int32
	lImplicit := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			implicitHits.Add(1)
			landedReq := r.Clone(r.Context())
			landedReq.URL, _ = url.Parse("https://cdn2.example.com/landed.png")
			return okImageResponse(landedReq, pngBytes, "max-age=600"), nil
		}),
	})
	defer lImplicit.Close()
	if _, err := lImplicit.Load(t.Context(), "https://cdn.example.com/orig.png"); err != nil {
		t.Fatalf("implicit redirect 1 err = %v", err)
	}
	if _, err := lImplicit.Load(t.Context(), "https://cdn.example.com/orig.png"); err != nil {
		t.Fatalf("implicit redirect 2 err = %v", err)
	}
	if implicitHits.Load() != 2 {
		t.Fatalf("implicit redirect hits = %d, want 2 (must not cache)", implicitHits.Load())
	}
}

func TestLoaderRedirectsMalformedLocationAndHeaders(t *testing.T) {
	pngBytes := encodeTestPNG(t, 3, 2, color.RGBA{R: 1, G: 2, B: 3, A: 255})

	// 1. Codex P1-4: context canceled right after RoundTrip returns non-nil resp -> resp.Body closed exactly once!
	cancelCtx, cancel := context.WithCancel(t.Context())
	bodyClosed := make(chan struct{})
	var bodyAfterCancel *trackingBody
	lCancel := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			bodyAfterCancel = &trackingBody{
				r:       bytes.NewReader(pngBytes),
				onClose: func() { close(bodyClosed) },
			}
			cancel()
			// Wait for the flight context to reflect cancellation before returning
			// so doGetWithRedirects deterministically takes step 4 early-exit close.
			<-r.Context().Done()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Body:       bodyAfterCancel,
				Request:    r,
			}, nil
		}),
	})
	_, err := lCancel.Load(cancelCtx, "https://cdn.example.com/cancel.png")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("post-RoundTrip cancel err = %v, want context.Canceled", err)
	}
	select {
	case <-bodyClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for post-RoundTrip canceled response body to close")
	}
	lCancel.Close()
	if bodyAfterCancel == nil || bodyAfterCancel.closes.Load() != 1 {
		t.Fatalf("post-RoundTrip cancel body closes = %v, want 1", bodyAfterCancel)
	}

	// 2. Relative redirect resolves against landed URL, drains at most 2 KiB and closes intermediate body once, and omits Cookie/Authorization.
	var hop1Body *trackingBody
	var seenHeaders []http.Header
	lRel := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenHeaders = append(seenHeaders, r.Header.Clone())
			if r.URL.Path == "/dir/start.png" {
				hop1Body = &trackingBody{r: bytes.NewReader(bytes.Repeat([]byte("r"), 8<<10))}
				return &http.Response{
					StatusCode: http.StatusMovedPermanently,
					Header:     http.Header{"Location": {"sub/final.png"}},
					Body:       hop1Body,
					Request:    r,
				}, nil
			}
			if r.URL.String() != "https://cdn.example.com/dir/sub/final.png" {
				t.Errorf("resolved redirect URL = %q", r.URL.String())
			}
			return okImageResponse(r, pngBytes, ""), nil
		}),
	})
	defer lRel.Close()
	if _, err := lRel.Load(t.Context(), "https://cdn.example.com/dir/start.png"); err != nil {
		t.Fatalf("relative redirect err = %v", err)
	}
	if hop1Body.closes.Load() != 1 {
		t.Fatalf("redirect hop1 body closes = %d, want 1", hop1Body.closes.Load())
	}
	if got := hop1Body.bytesRead.Load(); got != 2<<10 {
		t.Fatalf("redirect hop1 body drained = %d bytes, want %d (2 KiB cap)", got, 2<<10)
	}
	for i, h := range seenHeaders {
		if h.Get("Cookie") != "" || h.Get("Authorization") != "" {
			t.Fatalf("hop %d sent sensitive headers: %v", i, h)
		}
		if strings.Contains(h.Get("Accept"), "svg") || strings.Contains(h.Get("Accept"), "avif") {
			t.Fatalf("hop %d Accept included unsupported format: %q", i, h.Get("Accept"))
		}
	}

	// 2b. Relative Location containing "://" in query parameter (RFC 3986 §3.1) must be accepted, not rejected as malformed authority.
	relWithSchemeInQuery := []struct {
		loc  string
		want string
	}{
		{"/resize?url=https://origin.example.com%2Fphoto.png", "https://cdn.example.com/resize?url=https://origin.example.com%2Fphoto.png"},
		{"sub/proxy?next=https://origin.example.com/a%20b.png", "https://cdn.example.com/dir/sub/proxy?next=https://origin.example.com/a%20b.png"},
	}
	for _, tc := range relWithSchemeInQuery {
		var landed string
		lQuery := netimage.New(netimage.Options{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/dir/start.png" {
					return &http.Response{
						StatusCode: http.StatusFound,
						Header:     http.Header{"Location": {tc.loc}},
						Body:       io.NopCloser(strings.NewReader("")),
						Request:    r,
					}, nil
				}
				landed = r.URL.String()
				return okImageResponse(r, pngBytes, "no-store"), nil
			}),
		})
		if _, err := lQuery.Load(t.Context(), "https://cdn.example.com/dir/start.png"); err != nil {
			lQuery.Close()
			t.Fatalf("relative Location %q failed: %v", tc.loc, err)
		}
		lQuery.Close()
		if landed != tc.want {
			t.Fatalf("relative Location %q resolved to %q, want %q", tc.loc, landed, tc.want)
		}
	}

	// 2c. Body read timeout is classified as context.DeadlineExceeded BEFORE reqCancel runs.
	lBodyTimeout := netimage.New(netimage.Options{
		Timeout: 30 * time.Millisecond,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			pr, pw := io.Pipe()
			go func() {
				_, _ = pw.Write(pngBytes[:21])
				<-r.Context().Done()
				_ = pw.CloseWithError(errors.New("stalled stream"))
			}()
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       pr,
				Request:    r,
			}, nil
		}),
	})
	_, bodyTimeoutErr := lBodyTimeout.Load(t.Context(), "https://cdn.example.com/stall.png")
	lBodyTimeout.Close()
	if !errors.Is(bodyTimeoutErr, context.DeadlineExceeded) {
		t.Fatalf("body read timeout err = %v, want context.DeadlineExceeded", bodyTimeoutErr)
	}

	// 3. Explicit https->http redirect downgrade blocked, malformed Locations rejected without echo, >10 redirects blocked.
	badLocs := []string{
		"http://cdn.example.com/downgrade.png",
		" https://cdn.example.com/space.png",
		"https://cdn.example.com/\x01ctrl.png",
		"https://bad%2fhost/a.png",
		"http+1.-://bad%2fhost/a.png",
		"//bad%2fhost/a.png",
		"://broken?secret=XYZ",
		"%zz",
	}
	for _, loc := range badLocs {
		lBad := netimage.New(netimage.Options{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": {loc}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}),
		})
		_, err := lBad.Load(t.Context(), "https://cdn.example.com/start.png")
		lBad.Close()
		if !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("Location %q err = %v, want fs.ErrInvalid", loc, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret=XYZ") {
			t.Errorf("Location error echoed secret: %v", err)
		}
	}

	// >10 redirects rejected.
	lLoop := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusTemporaryRedirect,
				Header:     http.Header{"Location": {"https://cdn.example.com/loop.png"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		}),
	})
	if _, err := lLoop.Load(t.Context(), "https://cdn.example.com/loop.png"); err == nil || !strings.Contains(err.Error(), "10 redirects") {
		t.Fatalf("redirect loop err = %v, want 10 redirects error", err)
	}
	lLoop.Close()

	// Redirect to private IP blocked under HostPolicyPublicOnly.
	lPriv := netimage.New(netimage.Options{
		HostPolicy: netimage.HostPolicyPublicOnly,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://10.0.0.1/secret.png"}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		}),
	})
	if _, err := lPriv.Load(t.Context(), "https://cdn.example.com/start.png"); !errors.Is(err, netimage.ErrHostBlocked) {
		t.Fatalf("redirect to private IP err = %v, want ErrHostBlocked", err)
	}
	lPriv.Close()
}

func TestLoaderHTTPErrorDropsUntrustedReasonPhrase(t *testing.T) {
	var errBody *trackingBody
	l := netimage.New(netimage.Options{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			errBody = &trackingBody{r: bytes.NewReader(bytes.Repeat([]byte("e"), 8<<10))}
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Status:     "403 EVIL_SERVER_REASON?token=LEAK",
				Body:       errBody,
				Request:    r,
			}, nil
		}),
	})
	defer l.Close()

	_, err := l.Load(t.Context(), "https://cdn.example.com/private.png?sig=SECRET")
	var he *netimage.HTTPError
	if !errors.As(err, &he) {
		t.Fatalf("err = %v, want *HTTPError", err)
	}
	if he.StatusCode != http.StatusForbidden || he.Status != "403 Forbidden" {
		t.Fatalf("HTTPError = %+v, want 403 Forbidden", he)
	}
	if strings.Contains(he.Error(), "EVIL_SERVER_REASON") || strings.Contains(he.Error(), "SECRET") {
		t.Fatalf("HTTPError leaked untrusted data: %q", he.Error())
	}
	if errBody == nil || errBody.closes.Load() != 1 {
		t.Fatalf("non-200 error body closes = %v, want 1", errBody)
	}
	if got := errBody.bytesRead.Load(); got != 2<<10 {
		t.Fatalf("non-200 error body drained = %d bytes, want %d (2 KiB cap)", got, 2<<10)
	}
}

func TestLoaderCloseNeverPublishesSuccessAfterClose(t *testing.T) {
	pngBytes := encodeTestPNG(t, 2, 2, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	started := make(chan struct{}, 2)
	release := make(chan struct{})

	// 1. Transport stays blocked and ignores cancellation: Close() must wake BOTH
	//    the active in-flight Load and a queued netSched waiter IMMEDIATELY with ErrClosed
	//    WHILE release is still blocked, and late 200 after release never publishes success.
	l := netimage.New(netimage.Options{
		MaxConcurrent:        1,
		MaxConcurrentPerHost: 1,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			started <- struct{}{}
			<-release
			return okImageResponse(r, pngBytes, "max-age=600"), nil
		}),
	})

	type loadOut struct {
		img *core.ImageData
		err error
	}
	activeDone := make(chan loadOut, 1)
	go func() {
		im, err := l.Load(t.Context(), "https://cdn.example.com/late1.png")
		activeDone <- loadOut{img: im, err: err}
	}()
	<-started

	queuedDone := make(chan loadOut, 1)
	go func() {
		im, err := l.Load(t.Context(), "https://cdn.example.com/late2.png")
		queuedDone <- loadOut{img: im, err: err}
	}()
	// Give late2 time to park in netSched queue behind late1.
	time.Sleep(15 * time.Millisecond)

	// Close while transport is STILL blocked (release NOT closed yet!).
	l.Close()
	l.Close() // idempotent

	for name, ch := range map[string]chan loadOut{"active": activeDone, "queued": queuedDone} {
		select {
		case out := <-ch:
			if out.img != nil || !errors.Is(out.err, netimage.ErrClosed) {
				t.Fatalf("%s Load on Close while transport blocked = (%v, %v), want (nil, ErrClosed)", name, out.img, out.err)
			}
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatalf("%s Load did not wake immediately on Close while transport remained blocked", name)
		}
	}

	// Now unblock transport so late 200 flows into commitAndFinishFlight -> must remain closed and safe.
	close(release)

	if _, err := l.Load(t.Context(), "https://cdn.example.com/after.png"); !errors.Is(err, netimage.ErrClosed) {
		t.Fatalf("Load after Close err = %v, want ErrClosed", err)
	}

	// 2. Close while callers are queued on decodeSched immediately wakes them with ErrClosed.
	noisePNG := encodeTestNoisyPNG(t, 1024, 1024)
	decClosed1 := make(chan struct{}, 2)
	lDec := netimage.New(netimage.Options{
		MaxConcurrent:        4,
		MaxConcurrentPerHost: 4,
		MaxConcurrentDecode:  1,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			tb := &trackingBody{
				r: bytes.NewReader(noisePNG),
				onClose: func() {
					select {
					case decClosed1 <- struct{}{}:
					default:
					}
				},
			}
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        http.Header{"Cache-Control": {"no-store"}},
				Body:          tb,
				ContentLength: int64(len(noisePNG)),
				Request:       r,
			}, nil
		}),
	})
	decDone1 := make(chan error, 1)
	decDone2 := make(chan error, 1)
	go func() {
		_, err := lDec.Load(t.Context(), "https://cdn.example.com/dec1.png")
		decDone1 <- err
	}()
	go func() {
		_, err := lDec.Load(t.Context(), "https://cdn.example.com/dec2.png")
		decDone2 <- err
	}()
	<-decClosed1
	lDec.Close()
	for name, ch := range map[string]chan error{"dec1": decDone1, "dec2": decDone2} {
		select {
		case err := <-ch:
			if !errors.Is(err, netimage.ErrClosed) {
				t.Fatalf("%s after Close err = %v, want ErrClosed", name, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not return promptly on Close", name)
		}
	}
}

func TestDefaultLazyLoaderAndNilSafety(t *testing.T) {
	var nilLoader *netimage.Loader
	nilLoader.ClearCache()
	nilLoader.Close()
	if _, err := nilLoader.Load(t.Context(), "https://example.com/a.png"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("nilLoader.Load err = %v, want fs.ErrInvalid", err)
	}
	if _, err := nilLoader.LoadRequest(t.Context(), netimage.Request{URL: "https://example.com/a.png"}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("nilLoader.LoadRequest err = %v, want fs.ErrInvalid", err)
	}

	// Default() is lazily initialized and stable across calls (do NOT Close Default()).
	d1 := netimage.Default()
	d2 := netimage.Default()
	if d1 == nil || d1 != d2 {
		t.Fatalf("Default() returned (%p, %p), want same non-nil loader", d1, d2)
	}

	// nil ctx normalizes to context.Background() (invalid URL returns fs.ErrInvalid, not nil panic).
	var nilCtx context.Context
	if _, err := netimage.Load(nilCtx, "ftp://bad.example.com/a.png"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("Load(nil, badURL) err = %v, want fs.ErrInvalid", err)
	}

	// ResourceURL panics immediately when urlSource is nil.
	var panicked bool
	func() {
		defer func() { panicked = recover() != nil }()
		_ = d1.ResourceURL(nil, nil)
	}()
	if !panicked {
		t.Fatal("ResourceURL with nil urlSource must panic")
	}
}
