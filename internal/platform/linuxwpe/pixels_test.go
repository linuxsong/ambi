package linuxwpe

import (
	"bytes"
	"image"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

func TestFrameBufferBGRAAndRGBA(t *testing.T) {
	var fb FrameBuffer
	if img, ver := fb.Front(); img != nil || ver != 0 {
		t.Fatalf("empty Front() = (%v, %d), want (nil, 0)", img, ver)
	}

	// 3x2 BGRA image (odd width exercises both the 64-bit SWAR path and 4-byte tail)
	// with stride padding (16 bytes > 12 row bytes).
	stride := 16
	src := make([]byte, 2*stride)
	setBGRA := func(x, y int, r, g, b, a uint8) {
		off := y*stride + x*4
		src[off+0] = b
		src[off+1] = g
		src[off+2] = r
		src[off+3] = a
	}
	setBGRA(0, 0, 255, 10, 20, 255)
	setBGRA(1, 0, 30, 240, 40, 250)
	setBGRA(2, 0, 50, 60, 230, 200)
	setBGRA(2, 1, 128, 64, 32, 255)

	v1, ok := fb.CopyFrom(src, 3, 2, stride, PixelFormatBGRA8888)
	if !ok || v1 != 1 {
		t.Fatalf("CopyFrom = (%d, %v), want (1, true)", v1, ok)
	}
	img1, ver := fb.Front()
	if img1 == nil || ver != 1 {
		t.Fatalf("Front() = (%v, %d), want non-nil, 1", img1, ver)
	}
	if img1.Rect != image.Rect(0, 0, 3, 2) || img1.Stride != 12 {
		t.Fatalf("Rect=%v Stride=%d, want (0,0)-(3,2) stride 12", img1.Rect, img1.Stride)
	}
	checkPixel := func(img *image.RGBA, x, y int, wr, wg, wb, wa uint8) {
		t.Helper()
		c := img.RGBAAt(x, y)
		if c.R != wr || c.G != wg || c.B != wb || c.A != wa {
			t.Fatalf("pixel(%d,%d) = %+v, want {%d %d %d %d}", x, y, c, wr, wg, wb, wa)
		}
	}
	checkPixel(img1, 0, 0, 255, 10, 20, 255)
	checkPixel(img1, 1, 0, 30, 240, 40, 250)
	checkPixel(img1, 2, 0, 50, 60, 230, 200)
	checkPixel(img1, 2, 1, 128, 64, 32, 255)
	snap1 := bytes.Clone(img1.Pix)

	// Repeated Front() without new CopyFrom returns the same immutable frame.
	if img1Again, verAgain := fb.Front(); img1Again != img1 || verAgain != 1 {
		t.Fatalf("repeat Front() = (%p, %d), want (%p, 1)", img1Again, verAgain, img1)
	}

	// RGBA tight + padded stride copy must not mutate previously published img1.
	rgbaTight := []byte{11, 22, 33, 255, 44, 55, 66, 255}
	v2, ok := fb.CopyFrom(rgbaTight, 2, 1, 8, PixelFormatRGBA8888)
	if !ok || v2 != 2 {
		t.Fatalf("CopyFrom RGBA = (%d, %v), want (2, true)", v2, ok)
	}
	img2, ver2 := fb.Front()
	if img2 == img1 || ver2 != 2 {
		t.Fatalf("Front() after CopyFrom = (%p, %d), want distinct pointer and ver 2", img2, ver2)
	}
	checkPixel(img2, 0, 0, 11, 22, 33, 255)
	checkPixel(img2, 1, 0, 44, 55, 66, 255)
	if !bytes.Equal(img1.Pix, snap1) || img1.Rect != image.Rect(0, 0, 3, 2) || img1.Stride != 12 {
		t.Fatal("subsequent CopyFrom mutated previously published img1")
	}

	rgbaPadded := make([]byte, 2*12)
	copy(rgbaPadded[0:8], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	copy(rgbaPadded[12:20], []byte{9, 10, 11, 12, 13, 14, 15, 16})
	v3, ok := fb.CopyFrom(rgbaPadded, 2, 2, 12, PixelFormatRGBA8888)
	if !ok || v3 != 3 {
		t.Fatalf("CopyFrom padded RGBA = (%d, %v), want (3, true)", v3, ok)
	}
	img3, _ := fb.Front()
	checkPixel(img3, 1, 1, 13, 14, 15, 16)

	// 3x2 BGRX8888 (odd width exercises both 64-bit SWAR and 4-byte tail)
	// forces output alpha to 0xFF regardless of the unused X byte.
	bgrxSrc := make([]byte, 2*stride)
	setBGRX := func(x, y int, r, g, b, xByte uint8) {
		off := y*stride + x*4
		bgrxSrc[off+0] = b
		bgrxSrc[off+1] = g
		bgrxSrc[off+2] = r
		bgrxSrc[off+3] = xByte
	}
	setBGRX(0, 0, 200, 10, 20, 0x00)
	setBGRX(1, 0, 30, 210, 40, 0x42)
	setBGRX(2, 0, 50, 60, 220, 0x00)
	setBGRX(0, 1, 15, 25, 35, 0x7f)
	setBGRX(1, 1, 45, 55, 65, 0x00)
	setBGRX(2, 1, 75, 85, 95, 0x01)
	v4, ok := fb.CopyFrom(bgrxSrc, 3, 2, stride, PixelFormatBGRX8888)
	if !ok || v4 != 4 {
		t.Fatalf("CopyFrom BGRX = (%d, %v), want (4, true)", v4, ok)
	}
	img4, ver4 := fb.Front()
	if img4 == nil || ver4 != 4 {
		t.Fatalf("Front() BGRX = (%v, %d), want non-nil, 4", img4, ver4)
	}
	checkPixel(img4, 0, 0, 200, 10, 20, 255)
	checkPixel(img4, 1, 0, 30, 210, 40, 255)
	checkPixel(img4, 2, 0, 50, 60, 220, 255)
	checkPixel(img4, 0, 1, 15, 25, 35, 255)
	checkPixel(img4, 1, 1, 45, 55, 65, 255)
	checkPixel(img4, 2, 1, 75, 85, 95, 255)

	// Invalid dimensions / format / overflow / truncated src return ok=false without changing version.
	if v, ok := fb.CopyFrom(src, 0, 2, stride, PixelFormatBGRA8888); ok || v != v4 {
		t.Fatalf("invalid width = (%d, %v), want (%d, false)", v, ok, v4)
	}
	if v, ok := fb.CopyFrom(src, math.MaxInt/2, 2, stride, PixelFormatBGRA8888); ok || v != v4 {
		t.Fatalf("overflow width = (%d, %v), want (%d, false)", v, ok, v4)
	}
	if v, ok := fb.CopyFrom(src, 3, 2, 4, PixelFormatBGRA8888); ok || v != v4 {
		t.Fatalf("short stride = (%d, %v), want (%d, false)", v, ok, v4)
	}
	if v, ok := fb.CopyFrom(src, 2, 2, math.MaxInt, PixelFormatBGRA8888); ok || v != v4 {
		t.Fatalf("overflow stride = (%d, %v), want (%d, false)", v, ok, v4)
	}
	if v, ok := fb.CopyFrom(src[:4], 3, 2, stride, PixelFormatBGRA8888); ok || v != v4 {
		t.Fatalf("truncated src = (%d, %v), want (%d, false)", v, ok, v4)
	}
	if v, ok := fb.CopyFrom(src, 3, 2, stride, PixelFormat(99)); ok || v != v4 {
		t.Fatalf("unknown pixel format = (%d, %v), want (%d, false)", v, ok, v4)
	}

	// Reset clears Front without affecting previously published frames.
	fb.Reset()
	if img, ver := fb.Front(); img != nil || ver != 0 {
		t.Fatalf("after Reset Front() = (%v, %d), want (nil, 0)", img, ver)
	}
	if !bytes.Equal(img1.Pix, snap1) {
		t.Fatal("Reset mutated previously published img1")
	}

	// Nil receiver guards degrade cleanly without panicking.
	var nilFB *FrameBuffer
	if ver, ok := nilFB.CopyFrom(src, 3, 2, stride, PixelFormatBGRA8888); ok || ver != 0 {
		t.Fatalf("nilFB.CopyFrom = (%d, %v), want (0, false)", ver, ok)
	}
	if img, ver := nilFB.Front(); img != nil || ver != 0 {
		t.Fatalf("nilFB.Front = (%v, %d), want (nil, 0)", img, ver)
	}
	nilFB.Reset()
}

func TestFrameBufferStagingCoalesceZeroAllocs(t *testing.T) {
	var fb FrameBuffer
	src := make([]byte, 320*240*4)
	// Warm the unexposed staging buffer.
	fb.CopyFrom(src, 320, 240, 320*4, PixelFormatBGRA8888)

	// Unconsumed CopyFrom updates reuse the private staging buffer with 0 allocs.
	allocs := testing.AllocsPerRun(20, func() {
		fb.CopyFrom(src, 320, 240, 320*4, PixelFormatBGRA8888)
	})
	if allocs != 0 {
		t.Fatalf("coalesced unconsumed CopyFrom allocs = %v, want 0", allocs)
	}

	// Publishing freezes the frame; subsequent Front() with no new CopyFrom is 0 allocs.
	img, _ := fb.Front()
	if img == nil {
		t.Fatal("nil front image")
	}
	frontAllocs := testing.AllocsPerRun(20, func() {
		got, _ := fb.Front()
		if got != img {
			t.Fatal("repeat Front returned different pointer")
		}
	})
	if frontAllocs != 0 {
		t.Fatalf("steady Front() allocs = %v, want 0", frontAllocs)
	}

	// After publication, the next CopyFrom allocates a new frame so img stays immutable,
	// and subsequent coalesced writes before the next Front return to 0 allocs.
	fb.CopyFrom(src, 320, 240, 320*4, PixelFormatBGRA8888)
	coalescedAfterPub := testing.AllocsPerRun(10, func() {
		fb.CopyFrom(src, 320, 240, 320*4, PixelFormatBGRA8888)
	})
	if coalescedAfterPub != 0 {
		t.Fatalf("coalesced post-publish CopyFrom allocs = %v, want 0", coalescedAfterPub)
	}

	// Shrink reuses staging capacity with 0 allocs across both BGRA and BGRX paths.
	big := make([]byte, 400*300*4)
	fb.CopyFrom(big, 400, 300, 400*4, PixelFormatBGRA8888)
	shrinkAllocs := testing.AllocsPerRun(10, func() {
		fb.CopyFrom(src, 320, 240, 320*4, PixelFormatBGRA8888)
	})
	if shrinkAllocs != 0 {
		t.Fatalf("shrunk staging CopyFrom allocs = %v, want 0", shrinkAllocs)
	}
	bgrxAllocs := testing.AllocsPerRun(10, func() {
		fb.CopyFrom(src, 320, 240, 320*4, PixelFormatBGRX8888)
	})
	if bgrxAllocs != 0 {
		t.Fatalf("coalesced BGRX CopyFrom allocs = %v, want 0", bgrxAllocs)
	}
}

// TestFrameBufferConcurrentImmutableOwnership exercises concurrent CopyFrom,
// Front, Reset, and delayed cross-goroutine pixel reads (simulating ADR-040
// render thread submission) under -race.
func TestFrameBufferConcurrentImmutableOwnership(t *testing.T) {
	var fb FrameBuffer
	type frameRef struct {
		img  *image.RGBA
		tag  byte
		w, h int
	}
	renderCh := make(chan frameRef, 64)

	var wg sync.WaitGroup
	// Simulate 2 render-consumer workers holding delivered frames across subsequent writes.
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range renderCh {
				img := item.img
				if img.Rect.Min != (image.Point{}) {
					t.Errorf("non-zero origin Rect %v", img.Rect)
					continue
				}
				w, h := img.Rect.Dx(), img.Rect.Dy()
				if w <= 0 || h <= 0 || img.Stride != w*4 || len(img.Pix) != h*img.Stride {
					t.Errorf("corrupted frame geometry: Rect=%v Stride=%d len(Pix)=%d", img.Rect, img.Stride, len(img.Pix))
					continue
				}
				// Sample corners and center; every pixel in one frame shares the same RGB tag.
				tag := img.Pix[0]
				for _, idx := range []int{0, 4, len(img.Pix) / 2 &^ 3, len(img.Pix) - 4} {
					if img.Pix[idx] != tag || img.Pix[idx+1] != tag^0x5a || img.Pix[idx+2] != ^tag || img.Pix[idx+3] != 0xff {
						t.Errorf("frame tear/mutation detected: got %v, tag %d", img.Pix[idx:idx+4], tag)
						break
					}
				}
			}
		}()
	}

	var stop atomic.Bool
	// Producer: rapidly writes varying dimensions and pixel patterns into fb.
	var prodWG sync.WaitGroup
	prodWG.Add(1)
	go func() {
		defer prodWG.Done()
		dims := [][2]int{{64, 48}, {160, 120}, {33, 27}, {128, 96}}
		var seq byte
		for i := range 600 {
			seq++
			d := dims[i%len(dims)]
			w, h := d[0], d[1]
			stride := w*4 + (i%3)*8
			src := make([]byte, h*stride)
			for y := range h {
				row := src[y*stride : y*stride+w*4]
				for x := 0; x < len(row); x += 4 {
					// BGRA input: B=^seq, G=seq^0x5a, R=seq, A=0xff
					row[x+0] = ^seq
					row[x+1] = seq ^ 0x5a
					row[x+2] = seq
					row[x+3] = 0xff
				}
			}
			fb.CopyFrom(src, w, h, stride, PixelFormatBGRA8888)
			if i%97 == 0 {
				fb.Reset()
			}
		}
		stop.Store(true)
	}()

	// UI thread reader: snapshots frames and forwards them to async render workers.
	var lastVer uint64
	for !stop.Load() {
		if img, ver := fb.Front(); img != nil && ver != lastVer {
			lastVer = ver
			renderCh <- frameRef{img: img}
		} else {
			// Yield so single-threaded cooperative runtimes (such as js/wasm)
			// schedule the producer goroutine instead of spinning forever.
			runtime.Gosched()
		}
	}
	if img, ver := fb.Front(); img != nil && ver != lastVer {
		renderCh <- frameRef{img: img}
	}

	prodWG.Wait()
	close(renderCh)
	wg.Wait()
}

func BenchmarkFrameBufferBGRA1080pUnconsumed(b *testing.B) {
	const w, h = 1920, 1080
	src := make([]byte, w*h*4)
	for i := 0; i < len(src); i += 4 {
		src[i+0] = 0x20
		src[i+1] = 0x40
		src[i+2] = 0x80
		src[i+3] = 0xff
	}
	var fb FrameBuffer
	fb.CopyFrom(src, w, h, w*4, PixelFormatBGRA8888)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		fb.CopyFrom(src, w, h, w*4, PixelFormatBGRA8888)
	}
}

func BenchmarkFrameBufferBGRA1080pPublished(b *testing.B) {
	const w, h = 1920, 1080
	src := make([]byte, w*h*4)
	for i := 0; i < len(src); i += 4 {
		src[i+0] = 0x20
		src[i+1] = 0x40
		src[i+2] = 0x80
		src[i+3] = 0xff
	}
	var fb FrameBuffer

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		fb.CopyFrom(src, w, h, w*4, PixelFormatBGRA8888)
		img, _ := fb.Front()
		if img == nil {
			b.Fatal("nil front")
		}
	}
}
