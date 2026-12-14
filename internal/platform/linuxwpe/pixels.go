package linuxwpe

import (
	"encoding/binary"
	"image"
	"math"
	"sync"
)

// PixelFormat identifies the byte layout of raw pixel buffers produced by WPE.
type PixelFormat uint32

const (
	// PixelFormatBGRA8888 matches Cairo/DRM ARGB8888 on little-endian hosts (B, G, R, A in memory).
	PixelFormatBGRA8888 PixelFormat = iota
	// PixelFormatRGBA8888 stores R, G, B, A bytes in memory order.
	PixelFormatRGBA8888
	// PixelFormatBGRX8888 matches DRM XRGB8888 on little-endian hosts (B, G, R, unused X in memory);
	// conversion forces output alpha to 0xFF.
	PixelFormatBGRX8888
)

// FrameBuffer converts raw WPE pixel frames into tightly packed premultiplied
// zero-origin *image.RGBA frames and publishes them with immutable ownership.
//
// Ownership invariant: once Front returns an *image.RGBA (delivered to
// platform.HostImage.Pixels and retained across threads by ui.ImageData and
// ADR-040 render submissions), that *image.RGBA and its underlying Pix slice,
// Stride, and Rect are never mutated or reused again.
//
// Unexposed frames in the staging slot (written by CopyFrom before Front
// publishes them) remain exclusively owned by FrameBuffer and reuse their
// backing buffer with zero heap allocations.
type FrameBuffer struct {
	mu           sync.Mutex
	staged       *image.RGBA
	stagedVer    uint64
	published    *image.RGBA
	publishedVer uint64
	nextVer      uint64
	epoch        uint64
}

// CopyFrom copies src pixels (with given byte stride and format) into an
// unexposed staging *image.RGBA as tightly packed premultiplied RGBA8888 and
// increments the monotonic version counter. It reports whether a new frame was
// actually staged (false on invalid inputs, unsupported format, or concurrent
// Reset).
//
// Any *image.RGBA previously returned by Front is never modified or reused.
// Repeated CopyFrom calls while the staged frame has not yet been consumed by
// Front reuse the staging buffer with 0 heap allocations.
func (fb *FrameBuffer) CopyFrom(src []byte, width, height, stride int, format PixelFormat) (uint64, bool) {
	if fb == nil {
		return 0, false
	}
	switch format {
	case PixelFormatBGRA8888, PixelFormatRGBA8888, PixelFormatBGRX8888:
	default:
		fb.mu.Lock()
		ver := fb.nextVer
		fb.mu.Unlock()
		return ver, false
	}
	if width <= 0 || height <= 0 || width > math.MaxInt/4/height {
		fb.mu.Lock()
		ver := fb.nextVer
		fb.mu.Unlock()
		return ver, false
	}
	rowBytes := width * 4
	if stride < rowBytes {
		fb.mu.Lock()
		ver := fb.nextVer
		fb.mu.Unlock()
		return ver, false
	}
	if height > 1 && stride > (math.MaxInt-rowBytes)/(height-1) {
		fb.mu.Lock()
		ver := fb.nextVer
		fb.mu.Unlock()
		return ver, false
	}
	needSrc := (height-1)*stride + rowBytes
	if len(src) < needSrc {
		fb.mu.Lock()
		ver := fb.nextVer
		fb.mu.Unlock()
		return ver, false
	}

	fb.mu.Lock()
	dstImg := fb.staged
	fb.staged = nil
	startEpoch := fb.epoch
	fb.mu.Unlock()

	need := height * rowBytes
	if dstImg == nil {
		dstImg = &image.RGBA{
			Pix:    make([]byte, need),
			Stride: rowBytes,
			Rect:   image.Rect(0, 0, width, height),
		}
	} else {
		if cap(dstImg.Pix) < need {
			dstImg.Pix = make([]byte, need)
		} else {
			dstImg.Pix = dstImg.Pix[:need]
		}
		dstImg.Stride = rowBytes
		dstImg.Rect = image.Rect(0, 0, width, height)
	}

	dst := dstImg.Pix
	switch format {
	case PixelFormatRGBA8888:
		if stride == rowBytes {
			copy(dst, src[:len(dst)])
		} else {
			for y := range height {
				sOff := y * stride
				dOff := y * rowBytes
				copy(dst[dOff:dOff+rowBytes], src[sOff:sOff+rowBytes])
			}
		}
	case PixelFormatBGRA8888:
		// Convert BGRA8888 (B, G, R, A) -> RGBA8888 (R, G, B, A) using 64-bit SWAR
		// (2 pixels per iteration on little-endian hosts).
		for y := range height {
			sRow := src[y*stride : y*stride+rowBytes]
			dRow := dst[y*rowBytes : y*rowBytes+rowBytes]
			x := 0
			for ; x+8 <= rowBytes; x += 8 {
				v := binary.LittleEndian.Uint64(sRow[x:])
				swapped := (v & 0xFF00FF00FF00FF00) |
					((v & 0x000000FF000000FF) << 16) |
					((v & 0x00FF000000FF0000) >> 16)
				binary.LittleEndian.PutUint64(dRow[x:], swapped)
			}
			for ; x < rowBytes; x += 4 {
				dRow[x+0] = sRow[x+2]
				dRow[x+1] = sRow[x+1]
				dRow[x+2] = sRow[x+0]
				dRow[x+3] = sRow[x+3]
			}
		}
	case PixelFormatBGRX8888:
		// Convert BGRX8888 (B, G, R, unused X) -> opaque RGBA8888 (R, G, B, 0xFF)
		// using 64-bit SWAR (2 pixels per iteration on little-endian hosts).
		for y := range height {
			sRow := src[y*stride : y*stride+rowBytes]
			dRow := dst[y*rowBytes : y*rowBytes+rowBytes]
			x := 0
			for ; x+8 <= rowBytes; x += 8 {
				v := binary.LittleEndian.Uint64(sRow[x:])
				swapped := (v & 0x0000FF000000FF00) |
					((v & 0x000000FF000000FF) << 16) |
					((v & 0x00FF000000FF0000) >> 16) |
					0xFF000000FF000000
				binary.LittleEndian.PutUint64(dRow[x:], swapped)
			}
			for ; x < rowBytes; x += 4 {
				dRow[x+0] = sRow[x+2]
				dRow[x+1] = sRow[x+1]
				dRow[x+2] = sRow[x+0]
				dRow[x+3] = 0xff
			}
		}
	}

	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.epoch != startEpoch {
		return fb.nextVer, false
	}
	fb.nextVer++
	fb.staged = dstImg
	fb.stagedVer = fb.nextVer
	return fb.nextVer, true
}

// Front publishes and returns the latest immutable *image.RGBA (or nil before
// the first valid CopyFrom or after Reset) and its monotonic version.
//
// Once returned, the *image.RGBA and its Pix slice are frozen forever:
// subsequent CopyFrom calls allocate a fresh buffer rather than mutating any
// published frame.
func (fb *FrameBuffer) Front() (*image.RGBA, uint64) {
	if fb == nil {
		return nil, 0
	}
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.staged != nil {
		fb.published = fb.staged
		fb.publishedVer = fb.stagedVer
		fb.staged = nil
		fb.stagedVer = 0
	}
	return fb.published, fb.publishedVer
}

// Reset discards staged and published frame references without affecting any
// immutable *image.RGBA already returned by Front.
func (fb *FrameBuffer) Reset() {
	if fb == nil {
		return
	}
	fb.mu.Lock()
	defer fb.mu.Unlock()
	fb.staged = nil
	fb.stagedVer = 0
	fb.published = nil
	fb.publishedVer = 0
	fb.epoch++
}
