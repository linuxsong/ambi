//go:build windows

package win32

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var (
	procCreateStreamOnHGlobal = ole32.NewProc("CreateStreamOnHGlobal")
	procGetHGlobalFromStream  = ole32.NewProc("GetHGlobalFromStream")
	iidWebCaptureCompleted    = windows.GUID{Data1: 0x697e05e9, Data2: 0x3d8f, Data3: 0x45fa,
		Data4: [8]byte{0x96, 0xf4, 0x8f, 0xfe, 0x1e, 0xde, 0xda, 0xf5}}
)

// ICoreWebView2::CapturePreview and COREWEBVIEW2_CAPTURE_PREVIEW_IMAGE_FORMAT_PNG.
const webCapturePreview = 30
const webPreviewPNG = 0

type webCaptureKey struct {
	region platform.Rect // logical coordinates relative to the full view
	bounds rect          // physical size of the full view
	crop   rect          // physical crop relative to bounds
}

type webSnapshot struct {
	key        webCaptureKey
	image      platform.HostImage
	ready      bool
	composited bool
}

type webCapture struct {
	stream comObject
	done   func(platform.HostImage)
}

var _ platform.HostCapture = (*window)(nil)

func (w *window) HostSnapshot(id string) platform.HostImage {
	if h := w.webHosts[id]; h != nil && h.snapshot != nil {
		return h.snapshot.image
	}
	return platform.HostImage{}
}

func (w *window) CaptureHost(id string, done func(platform.HostImage)) {
	if done == nil {
		return
	}
	if h := w.webHosts[id]; h != nil && h.session.isReady() && h.placement.visible {
		h.takeWebCapture(webCaptureRegion(h.applied, h.w.scale(), h.applied.Clip), done)
		return
	}
	done(platform.HostImage{})
}

func webCaptureRegion(s platform.HostSpec, scale float32, region platform.Rect) webCaptureKey {
	bounds := webViewBounds(s.Rect, scale)
	windowRegion := intersectWebRects(intersectWebRects(region, s.Clip), s.Rect)
	if windowRegion.Empty() {
		return webCaptureKey{}
	}
	return webCaptureKey{
		region: platform.Rect{X: windowRegion.X - s.Rect.X, Y: windowRegion.Y - s.Rect.Y, W: windowRegion.W, H: windowRegion.H},
		bounds: bounds.relativeTo(bounds),
		crop:   webViewBounds(windowRegion, scale).relativeTo(bounds),
	}
}

func (h *webHost) snapshotKey(s platform.HostSpec) webCaptureKey {
	if s.Mode != platform.HostSnapshot {
		return webCaptureKey{}
	}
	area := s.Occlude
	if h.fullSnapshot {
		area = s.Clip
	}
	return webCaptureRegion(s, h.w.scale(), area)
}

func (snap *webSnapshot) windowRegion(s platform.HostSpec) platform.Rect {
	r := snap.key.region
	r.X += s.Rect.X
	r.Y += s.Rect.Y
	return r
}

func (h *webHost) refreshSnapshot(s platform.HostSpec) {
	if !h.session.isReady() {
		return
	}
	if s.Mode != platform.HostSnapshot {
		h.snapshot = nil
		return
	}
	key := h.snapshotKey(s)
	if key.crop.empty() || h.snapshot != nil && h.snapshot.key == key {
		return
	}
	snap := &webSnapshot{key: key}
	h.snapshot = snap
	h.takeWebCapture(key, func(img platform.HostImage) {
		if h.live() && h.session.isReady() && h.snapshot == snap {
			snap.image, snap.ready = img, true
			h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventSnapshot})
		}
	})
}

func (h *webHost) takeWebCapture(key webCaptureKey, done func(platform.HostImage)) {
	if !h.session.isReady() || key.crop.empty() || len(h.dialogs) != 0 {
		done(platform.HostImage{})
		return
	}
	job := &webCapture{done: done}
	if hr := uint32(call(procCreateStreamOnHGlobal, 0, 1, uintptr(unsafe.Pointer(&job.stream)))); failed(hr) {
		done(platform.HostImage{})
		return
	}
	if h.captures == nil {
		h.captures = make(map[*webCapture]struct{})
	}
	h.captures[job] = struct{}{}
	captureEpoch := h.session.epoch
	handler, err := newCOMHandler(iidWebCaptureCompleted, func(hr, _ uintptr) uint32 {
		if job.stream == 0 || !h.live() || !h.session.matchesReady(captureEpoch) { // disposed
			return 0
		}
		var data []byte
		if !failed(uint32(hr)) {
			data = webPreviewBytes(job.stream)
		}
		job.stream.release()
		job.stream = 0
		if len(data) == 0 {
			h.finishCapture(job, platform.HostImage{})
		} else {
			go func() {
				img := decodeWebPreview(data, key)
				h.w.p.Post(func() { h.finishCapture(job, img) })
			}()
		}
		return 0
	})
	if err == nil {
		hr := h.core.call(webCapturePreview, webPreviewPNG, uintptr(job.stream), uintptr(handler))
		handler.release()
		if !failed(hr) {
			return
		}
	}
	h.finishCapture(job, platform.HostImage{})
}

func (h *webHost) finishCapture(job *webCapture, img platform.HostImage) {
	if _, ok := h.captures[job]; !ok {
		return
	}
	delete(h.captures, job)
	if job.stream != 0 {
		job.stream.release()
		job.stream = 0
	}
	var p *plat
	if h.w != nil {
		p = h.w.p
	}
	p.enterUI()
	defer p.leaveUI()
	job.done(img)
}

func webPreviewBytes(stream comObject) []byte {
	var global uintptr
	if hr := uint32(call(procGetHGlobalFromStream, uintptr(stream), uintptr(unsafe.Pointer(&global)))); failed(hr) {
		return nil
	}
	ptr := call(procGlobalLock, global)
	if ptr == 0 {
		return nil
	}
	defer call(procGlobalUnlock, global)
	return bytes.Clone(unsafe.Slice((*byte)(addrPointer(ptr)), call(procGlobalSize, global)))
}

func decodeWebPreview(data []byte, key webCaptureKey) platform.HostImage {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return platform.HostImage{}
	}
	b, r := img.Bounds(), key.crop
	// The image can differ from the HWND's physical size at non-default
	// rasterization scales. Take the equivalent fraction of the viewport.
	scaleX := func(x int32) int { return (int(x)*b.Dx() + int(key.bounds.width())/2) / int(key.bounds.width()) }
	scaleY := func(y int32) int { return (int(y)*b.Dy() + int(key.bounds.height())/2) / int(key.bounds.height()) }
	crop := image.Rect(scaleX(r.left), scaleY(r.top), scaleX(r.right), scaleY(r.bottom)).Add(b.Min).Intersect(b)
	if crop.Empty() {
		return platform.HostImage{}
	}
	out := image.NewRGBA(image.Rect(0, 0, crop.Dx(), crop.Dy()))
	draw.Draw(out, out.Bounds(), img, crop.Min, draw.Src)
	return platform.HostImage{Pixels: out, Region: key.region}
}
