package gpu

import (
	"fmt"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

// Rounded clips (ADR-057 §4.2).
//
// Every instance carries the index of a clip mask chain in the frame's
// RGBA32Float mask table, or -1. A chain lists at most
// scene.MaxClipMaskDepth masks, innermost first; the shader walks it with a
// bounded loop. The scene splits deeper nesting into segment layers.
//
// Per draw, buildCommands drops from the chain the masks that cover every
// pixel the draw can touch, and drops the draw when a mask covers none of
// them (as Skia's ClipStack and WebRender's clip chains do). The test is
// conservative: it works in target pixels, keeps the anti-aliased band
// around each contour, and uses a convex region inside each mask, so the
// shader would have computed full or zero coverage anyway and the pixels do
// not change. The reduced chains are interned per target, sharing their
// outer masks.

const (
	clipMaskTexWidth  = 256
	clipMasksPerRow   = clipMaskTexWidth / 4 // 64 masks per row, 4 vec4<f32> texels each
	clipMaskRowFloats = clipMaskTexWidth * 4 // 1024 float32s (4096 bytes) per row, 256-byte aligned
	clipMaskItemFloat = 16

	// clipFullMargin is how far inside a contour, in pixels, a pixel center
	// must lie for clip_mask_sample to return full coverage: 0.55 for the
	// analytic fast path of rounded masks, and enough for the four RGSS taps
	// of inset masks to reach their saturated ramp.
	clipFullMargin = 0.55
)

// A chain's masks are tracked in one uint64 bit set.
var _ [64 - scene.MaxClipMaskDepth]struct{}

// disableClipSkip turns the per-draw chain reduction off, so tests can
// compare pixels with and without it.
var disableClipSkip = false

type clipMaskGPU struct {
	rect   [4]float32
	radii  [4]float32
	insets [4]float32
	meta   [4]float32 // parent index as float32 (-1 for chain end), 0, 0, 0
}

// clipBox is a closed range of pixel center positions in target pixels.
type clipBox struct{ x0, y0, x1, y1 float64 }

var (
	clipBoxAll  = clipBox{math.Inf(-1), math.Inf(-1), math.Inf(1), math.Inf(1)}
	clipBoxNone = clipBox{0, 0, -1, -1}
)

func (b clipBox) intersect(o clipBox) clipBox {
	return clipBox{max(b.x0, o.x0), max(b.y0, o.y0), min(b.x1, o.x1), min(b.y1, o.y1)}
}

func (b clipBox) empty() bool { return !(b.x0 <= b.x1 && b.y0 <= b.y1) }

func (b clipBox) inside(o clipBox) bool {
	return b.x0 >= o.x0 && b.y0 >= o.y0 && b.x1 <= o.x1 && b.y1 <= o.y1
}

// rectBox returns the pixel centers a draw of rectangle (x, y, w, h) grown by
// grow pixels can shade.
func rectBox(x, y, w, h, grow float32) clipBox {
	g := float64(grow)
	return clipBox{float64(x) - g, float64(y) - g, float64(x) + float64(w) + g, float64(y) + float64(h) + g}
}

// scissorBox returns the pixel centers kept by a scissor.
func scissorBox(x, y, w, h uint32) clipBox {
	if w == 0 || h == 0 {
		return clipBoxNone
	}
	return clipBox{float64(x) + 0.5, float64(y) + 0.5, float64(x+w) - 0.5, float64(y+h) - 0.5}
}

// clipElement is one mask of the chain selected in a target, in target
// pixels, with the regions the per-draw test uses.
type clipElement struct {
	src  int32 // scene ClipMasks index
	mask clipMaskGPU
	// outer holds every pixel center the mask covers at all.
	outer clipBox
	// Pixel centers in hband or vband, or in inner and within each rounded
	// corner's circle shrunk by the margin, are covered fully.
	inner, hband, vband clipBox
	center              [4][2]float64 // corner circle centers (TL, TR, BR, BL)
	radius              [4]float64    // corner radii shrunk by the margin
	arcs                uint8         // corners whose circle test applies
}

// full reports whether the mask covers every pixel center in b.
func (e *clipElement) full(b clipBox) bool {
	if b.inside(e.hband) || b.inside(e.vband) {
		return true
	}
	if e.arcs == 0 || !b.inside(e.inner) {
		return false
	}
	// The region is convex, so the corner of b nearest each mask corner
	// decides; it lies in the corner's quadrant only if part of b does.
	for i := range 4 {
		if e.arcs&(1<<i) == 0 {
			continue
		}
		vx, vy := b.x0, b.y0
		if i == 1 || i == 2 {
			vx = b.x1
		}
		if i >= 2 {
			vy = b.y1
		}
		c := e.center[i]
		inX := (i == 0 || i == 3) && vx <= c[0] || (i == 1 || i == 2) && vx >= c[0]
		inY := i <= 1 && vy <= c[1] || i >= 2 && vy >= c[1]
		if inX && inY && !(e.radius[i] > 0 && math.Hypot(c[0]-vx, c[1]-vy) <= e.radius[i]) {
			return false
		}
	}
	return true
}

// ulp32 is the spacing of float32 values near v.
func ulp32(v float64) float64 {
	f := float32(math.Abs(v))
	return float64(math.Nextafter32(f, float32(math.Inf(1))) - f)
}

// newClipElement translates scene mask m by (dx, dy) and derives its regions.
func newClipElement(src int32, m scene.ClipMask, dx, dy float32) clipElement {
	var radii [4]float32
	if rectFinite(m.Rect) {
		radii = scene.NormalizeRadii(m.Rect, m.Radii)
	}
	e := clipElement{src: src, mask: clipMaskGPU{
		rect:   [4]float32{m.Rect.X + dx, m.Rect.Y + dy, m.Rect.W, m.Rect.H},
		radii:  radii,
		insets: sanitizeNonNegFinite4(m.Insets),
	}, outer: clipBoxAll, inner: clipBoxNone, hband: clipBoxNone, vband: clipBoxNone}
	r := e.mask.rect
	x0, y0 := float64(r[0]), float64(r[1])
	w, h := float64(r[2]), float64(r[3])
	x1, y1 := x0+w, y0+h
	if !(radii[0] > 0 || radii[1] > 0 || radii[2] > 0 || radii[3] > 0) {
		// The shader skips masks without radii.
		e.hband, e.vband = clipBoxAll, clipBoxAll
		return e
	}
	// Room for float32 rounding in the shader at these coordinates.
	big := max(math.Abs(x0), math.Abs(y0), math.Abs(x1), math.Abs(y1), w, h, 1<<14)
	if !(big < 1<<60) {
		return e // never full, never culled
	}
	mg := clipFullMargin + 1.0/64 + 8*ulp32(big)
	var rr [4]float64
	for i, v := range radii {
		rr[i] = min(max(float64(v), 0), max(min(w, h), 0))
	}
	ins := e.mask.insets
	if ins[0] > 0 || ins[1] > 0 || ins[2] > 0 || ins[3] > 0 {
		// Inner border contour: elliptical corners whose radii shrink by the
		// adjacent insets. Only the straight bands are used.
		if !(r[2]-ins[1] > ins[3] && r[3]-ins[2] > ins[0]) {
			e.outer = clipBoxNone // the shader covers nothing (same float32 test)
			return e
		}
		top, right, bottom, left := float64(ins[0]), float64(ins[1]), float64(ins[2]), float64(ins[3])
		sx, sy, ex, ey := x0+left, y0+top, x1-right, y1-bottom
		e.outer = clipBox{sx - mg, sy - mg, ex + mg, ey + mg}
		e.inner = clipBox{sx + mg, sy + mg, ex - mg, ey - mg}
		topR := max(rr[0]-top, rr[1]-top, 0)
		bottomR := max(rr[3]-bottom, rr[2]-bottom, 0)
		leftR := max(rr[0]-left, rr[3]-left, 0)
		rightR := max(rr[1]-right, rr[2]-right, 0)
		e.hband = clipBox{sx + mg, sy + topR + mg, ex - mg, ey - bottomR - mg}
		e.vband = clipBox{sx + leftR + mg, sy + mg, ex - rightR - mg, ey - mg}
		return e
	}
	e.outer = clipBox{x0 - mg, y0 - mg, x1 + mg, y1 + mg}
	e.inner = clipBox{x0 + mg, y0 + mg, x1 - mg, y1 - mg}
	e.hband = clipBox{x0 + mg, y0 + max(rr[0], rr[1], mg), x1 - mg, y1 - max(rr[3], rr[2], mg)}
	e.vband = clipBox{x0 + max(rr[0], rr[3], mg), y0 + mg, x1 - max(rr[1], rr[2], mg), y1 - mg}
	e.center = [4][2]float64{{x0 + rr[0], y0 + rr[0]}, {x1 - rr[1], y0 + rr[1]}, {x1 - rr[2], y1 - rr[2]}, {x0 + rr[3], y1 - rr[3]}}
	for i, v := range rr {
		if v > 0 {
			e.arcs |= 1 << i
			e.radius[i] = v - mg
		}
	}
	return e
}

// clipState is the clip selected in a draw target.
type clipState struct {
	head      int32   // scene mask of the selected clip; -1 when unmasked
	base      int32   // start of the target's chains in Context.clipElems
	n         int32   // masks in the chain, at clipElems[base:base+n], outermost first
	scissor   clipBox // pixel centers the scissor keeps
	core      clipBox // pixel centers every mask of the chain covers fully
	lastKeep  uint64  // the most recent reduced chain
	lastIndex float32
}

type clipNodeKey struct{ layer, src, parent int32 }

type clipChainKey struct {
	layer, head int32
	keep        uint64
}

// selectClip makes the clip with mask chain head and pixel centers scissor
// current in t.
func (c *Context) selectClip(sc *scene.Scene, t *drawTarget, head int32, scissor clipBox) {
	cs := &t.clip
	c.clipElems = c.clipElems[:cs.base]
	cs.head, cs.n, cs.scissor, cs.core = head, 0, scissor, clipBoxAll
	cs.lastKeep, cs.lastIndex = 0, -1
	var chain [scene.MaxClipMaskDepth]int32
	n := 0
	for i := head; i >= 0 && n < len(chain); i = sc.ClipMasks[i].Parent {
		chain[n] = i
		n++
	}
	for k := n - 1; k >= 0; k-- {
		e := newClipElement(chain[k], sc.ClipMasks[chain[k]], t.dx, t.dy)
		cs.core = cs.core.intersect(e.hband).intersect(e.vband)
		c.clipElems = append(c.clipElems, e)
	}
	cs.n = int32(n)
	if n == 0 {
		cs.head = -1
	}
}

// clipFor returns the chain index for a draw shading at most the pixel
// centers in b, and false when the draw shows nothing.
func (c *Context) clipFor(t *drawTarget, b clipBox) (float32, bool) {
	cs := &t.clip
	if cs.n == 0 {
		return -1, true
	}
	all := uint64(1)<<cs.n - 1
	keep := all
	if !disableClipSkip {
		// Slack for the float32 vertex math placing the quad.
		const slack = 1.0 / 64
		b = clipBox{b.x0 - slack, b.y0 - slack, b.x1 + slack, b.y1 + slack}.intersect(cs.scissor)
		if b.empty() {
			return 0, false
		}
		if b.inside(cs.core) {
			return -1, true
		}
		keep = 0
		for k, e := range c.clipElems[cs.base : cs.base+cs.n] {
			if b.intersect(e.outer).empty() {
				return 0, false
			}
			if !e.full(b) {
				keep |= 1 << k
			}
		}
		if keep == 0 {
			return -1, true
		}
	}
	if keep == cs.lastKeep {
		return cs.lastIndex, true
	}
	idx := c.clipChain(t, keep)
	cs.lastKeep, cs.lastIndex = keep, idx
	return idx, true
}

// clipChain returns the index of the chain of t's current masks in keep.
func (c *Context) clipChain(t *drawTarget, keep uint64) float32 {
	cs := &t.clip
	key := clipChainKey{t.layer, cs.head, keep}
	if idx, ok := c.clipChains[key]; ok {
		return idx
	}
	parent := int32(-1)
	for k, e := range c.clipElems[cs.base : cs.base+cs.n] {
		if keep&(1<<k) == 0 {
			continue
		}
		nk := clipNodeKey{t.layer, e.src, parent}
		idx, ok := c.clipNodes[nk]
		if !ok {
			idx = int32(len(c.clipMasks))
			m := e.mask
			m.meta[0] = float32(parent)
			c.clipMasks = append(c.clipMasks, m)
			c.clipNodes[nk] = idx
		}
		parent = idx
	}
	c.clipChains[key] = float32(parent)
	return float32(parent)
}

// resetClips clears the clip scratch for a frame.
func (c *Context) resetClips() {
	c.clipMasks = c.clipMasks[:0]
	c.clipElems = c.clipElems[:0]
	if c.clipNodes == nil {
		c.clipNodes = map[clipNodeKey]int32{}
		c.clipChains = map[clipChainKey]float32{}
	}
	clear(c.clipNodes)
	clear(c.clipChains)
}

func sanitizeNonNegFinite4(v [4]float32) [4]float32 {
	for i, x := range v {
		if !(x > 0) || math.IsInf(float64(x), 0) {
			v[i] = 0
		}
	}
	return v
}

func rectFinite(r scene.Rect) bool {
	return !math.IsNaN(float64(r.X)) && !math.IsNaN(float64(r.Y)) &&
		!math.IsNaN(float64(r.W)) && !math.IsNaN(float64(r.H)) &&
		!math.IsInf(float64(r.X), 0) && !math.IsInf(float64(r.Y), 0) &&
		!math.IsInf(float64(r.W), 0) && !math.IsInf(float64(r.H), 0)
}

// checkMaskTexture reports whether the frame's mask table fits the texture
// limit, before anything is created or written.
func (c *Context) checkMaskTexture() error {
	if rows := (len(c.clipMasks) + clipMasksPerRow - 1) / clipMasksPerRow; rows > maxImageSize {
		return sceneContentErr(fmt.Errorf("gpu: clip masks need %d rows, more than %d", rows, maxImageSize))
	}
	return nil
}

// prepareMaskTexture grows the mask table texture to hold needMasks masks.
// The old texture and the bind groups using it stay valid until the new one
// exists.
func (c *Context) prepareMaskTexture(needMasks int) error {
	s := c.activeSlot()
	needRows := max(1, (needMasks+clipMasksPerRow-1)/clipMasksPerRow)
	if s.maskTex != 0 && needRows <= s.maskTexHeight {
		return nil
	}
	h := max(1, s.maskTexHeight)
	for h < needRows {
		h = min(h*2, maxImageSize)
	}
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "clip masks",
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
		Size:   webgpu.Extent3D{Width: clipMaskTexWidth, Height: uint32(h), DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA32Float,
	})
	if tex == 0 {
		return c.faultOr("gpu: clip mask texture creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseTexture(tex)
		return err
	}
	view := c.draw.CreateTextureView(tex)
	if view == 0 {
		c.draw.ReleaseTexture(tex)
		return c.faultOr("gpu: clip mask view creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseTextureView(view)
		c.draw.ReleaseTexture(tex)
		return err
	}
	s.releaseMaskTexture(c)
	s.maskTex, s.maskTexView, s.maskTexHeight = tex, view, h
	s.maskTexGen++
	c.invalidateMaskBindGroups(s)
	return nil
}

// uploadMaskTexture writes the frame's mask table.
func (c *Context) uploadMaskTexture() {
	n := len(c.clipMasks)
	if n == 0 {
		return
	}
	s := c.activeSlot()
	rows := (n + clipMasksPerRow - 1) / clipMasksPerRow
	floats := rows * clipMaskRowFloats
	c.clipMaskData = slices.Grow(c.clipMaskData[:0], floats)[:floats]
	for i, m := range c.clipMasks {
		base := i * clipMaskItemFloat
		copy(c.clipMaskData[base:base+4], m.rect[:])
		copy(c.clipMaskData[base+4:base+8], m.radii[:])
		copy(c.clipMaskData[base+8:base+12], m.insets[:])
		copy(c.clipMaskData[base+12:base+16], m.meta[:])
	}
	clear(c.clipMaskData[n*clipMaskItemFloat : floats])
	c.draw.WriteTexture(
		webgpu.TextureCopy{Texture: s.maskTex},
		bytesOf(c.clipMaskData),
		webgpu.TextureDataLayout{BytesPerRow: clipMaskRowFloats * 4, RowsPerImage: uint32(rows)},
		webgpu.Extent3D{Width: clipMaskTexWidth, Height: uint32(rows), DepthOrArrayLayers: 1},
	)
}

func (s *frameUploadSlot) releaseMaskTexture(c *Context) {
	if s.maskTexView != 0 {
		c.draw.ReleaseTextureView(s.maskTexView)
		s.maskTexView = 0
	}
	if s.maskTex != 0 {
		c.draw.ReleaseTexture(s.maskTex)
		s.maskTex = 0
	}
	s.maskTexHeight = 0
}

// invalidateMaskBindGroups releases only slot s's shared @group(0) bind groups
// holding the replaced mask table view (main target and page slots), leaving
// other potentially in-flight upload slots untouched.
func (c *Context) invalidateMaskBindGroups(s *frameUploadSlot) {
	c.pageGroups = c.pageGroups[:0]
	if s.mainGroup != 0 {
		c.draw.ReleaseBindGroup(s.mainGroup)
		s.mainGroup = 0
	}
	s.mainGen = 0
	s.releaseSlots(c)
}
