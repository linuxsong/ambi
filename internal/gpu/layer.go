package gpu

import (
	"cmp"
	"math"
	"slices"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

// Compositing layers (scene.CmdLayer to CmdLayerEnd; ADR-023, D1123).
//
// The content of every layer is drawn into a page texture before the main
// pass and composited where the layer ends, in the pass of its parent (the
// main target or the page of the enclosing layer), as one textured quad
// transformed about the layer origin: by a 2D linear map, or by the
// homography of the layer's scene.LayerTransform, the GPU clipping the
// quad at its near plane (ADR-091). A texture cannot be a render target
// and be sampled in the same pass, so a page holds layers of one nesting
// depth only, and pages are drawn deepest first.
//
// A layer occupies its bounds rounded out to whole pixels; a transformed one
// also has a border of layerPadding transparent texels. Its content instances
// are moved into the page by whole pixels, so texels map 1:1 to target
// pixels: an untransformed layer composites texel for texel, reading nothing
// outside its pixels, so it can be as large as a page (a segment layer
// covering a whole 8192-pixel target, for one), and the border gives
// transformed edges anti-aliasing through the linear sampler. Pages hold
// premultiplied color: they are cleared transparent and drawn with the usual
// "over" blending.

const (
	maxLayerTexture    = 8192 // WebGPU default maxTextureDimension2D
	layerPadding       = 1
	layerTextureStep   = 256      // page sizes round up to this, so pooled textures fit later frames
	layerMaxIdleFrames = 60       // prepared scenes an unused page texture survives
	layerPoolBudget    = 64 << 20 // soft byte limit; active pages always survive
	layerLargeBytes    = 16 << 20 // smaller textures tolerate long size fluctuations
	layerSmallFrames   = 8        // consecutive uses below 25% before downsizing
	layerSlotSize      = 256      // minUniformBufferOffsetAlignment: one page viewport per slot
	maxLayerCoord      = 1 << 24  // layers farther out are not drawn; float32 keeps whole pixels exact
)

// Internal range kinds next to the scene's.
const (
	// cmdScissor sets the scissor of a page pass to scissors[start].
	cmdScissor scene.CmdKind = 0xF0 + iota
	// cmdComposite composites layerData[start:end] into the pass.
	cmdComposite
)

// layerInstance composites one layer. In the linear mode the rectangle is
// mapped to the target by p' = origin + M(p - origin); in the projective
// mode by the homography H of a scene.LayerTransform:
// (x', y', w') = H·(p - origin, 1) and p' = origin + (x', y')/w'. The
// linear mode is the projective one with h02 = h12 = h20 = h21 = 0 and
// h22 = 1, kept so that layers without a general transform composite
// exactly as before (D3387).
type layerInstance struct {
	rect   [4]float32 // the layer's pixels in target coordinates, before the transform
	src    [4]float32 // page texel x, y of rect's top-left; h22; mode: 0 linear, 1 projective
	xform  [4]float32 // M or the top-left of H row by row: m00, m01, m10, m11
	params [4]float32 // origin x, y, opacity, clipIndex
	persp  [4]float32 // h02, h12, h20, h21; zero in the linear mode
}

const layerStride = uint64(unsafe.Sizeof(layerInstance{}))

// layerPlan places one scene layer for the frame.
type layerPlan struct {
	page       int32 // index into Context.pages; -1 when the layer is not drawn
	x, y, w, h int32 // the layer's pixels: bounds rounded out, scene coordinates
	pad        int32 // transparent border texels around them: layerPadding when transformed, else 0
	tx, ty     int32 // top-left of the border in the page texture
}

// layerPage is one texture drawn in one render pass, holding layers of one
// depth.
type layerPage struct {
	depth         int
	width, height int // texture size
	packer        shelfPacker
	tex           *layerTexture // assigned by encode
}

// layerRef is a drawn layer and its nesting depth (1 for a top-level one).
type layerRef struct{ depth, layer int }

// layerTexture is a pooled page texture.
type layerTexture struct {
	texture       webgpu.Texture
	view          webgpu.TextureView
	format        webgpu.TextureFormat
	smallFrames   int
	width, height int
	lastUsed      uint64           // imageCache.frame of the last scene that drew into it
	group         webgpu.BindGroup // shared @group(1) bind group compositing it into any pass
}

// drawTarget is where buildCommands sends the commands it meets: the main
// target or the page of the layer being drawn.
type drawTarget struct {
	pass        uint16 // 0 for the main target, else 1 + page index
	layer       int32  // layer being drawn; -1 for the main target
	dx, dy      float32
	physScissor [4]uint32 // active physical scissor rectangle in target pixels
	clip        clipState // clip of following draws; see clip.go
}

// slotGroup is the shared @group(0) bind group of a page pass that binds its
// viewport slot and the frame's clip mask data texture.
type slotGroup struct {
	group   webgpu.BindGroup
	maskGen uint64 // maskTexGen group was built for
}

// layerRegion stores the pixels of l in pl and reports whether l shows
// anything: its bounds have area and its opacity and transform are usable.
// lt is l's general plane transform, or nil.
func layerRegion(l *scene.Layer, lt *scene.LayerTransform, pl *layerPlan) bool {
	finite := func(v float32) bool { return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) }
	if !(l.Opacity > 0) || !(l.Scale > 0) || !finite(l.Scale) || !finite(l.Rotation) ||
		!finite(l.Origin.X) || !finite(l.Origin.Y) {
		return false
	}
	b := l.Bounds
	if b.Empty() {
		return false
	}
	if lt != nil {
		if lt.Hidden() {
			return false
		}
		for _, v := range lt.H {
			if !finite(v) {
				return false
			}
		}
		// Nothing in front of the near plane.
		if lt.ProjectRect(l.Origin, b).Empty() {
			return false
		}
	}
	x0, y0 := math.Floor(float64(b.X)), math.Floor(float64(b.Y))
	x1, y1 := math.Ceil(float64(b.X+b.W)), math.Ceil(float64(b.Y+b.H))
	if !(x1 > x0 && y1 > y0 && math.Abs(x0) < maxLayerCoord && math.Abs(y0) < maxLayerCoord) {
		return false
	}
	// Larger layers are cut to the texture limit; layer bounds are already
	// cut to the clip, so only huge transformed content gets here.
	pl.pad = 0
	if l.Transformed() {
		pl.pad = layerPadding
	}
	limit := float64(maxLayerTexture - 2*pl.pad)
	pl.x, pl.y = int32(x0), int32(y0)
	pl.w, pl.h = int32(min(x1-x0, limit)), int32(min(y1-y0, limit))
	return true
}

func roundUpTo(v, step int) int { return (v + step - 1) / step * step }

// layerTransform returns the general plane transform of sc.Layers[i], or
// nil. validate checks the index.
func layerTransform(sc *scene.Scene, i int) *scene.LayerTransform {
	if k := sc.Layers[i].TransformPlusOne; k != 0 {
		return &sc.LayerTransforms[k-1]
	}
	return nil
}

// planLayers places the layers sc draws in pages, in order of increasing
// depth. Layers that show nothing are not drawn, nor is anything inside
// them.
func (c *Context) planLayers(sc *scene.Scene) {
	c.pages = c.pages[:0]
	c.layerPlans = slices.Grow(c.layerPlans[:0], len(sc.Layers))[:len(sc.Layers)]
	if len(sc.Layers) == 0 {
		return
	}
	for i := range c.layerPlans {
		c.layerPlans[i].page = -1
	}
	order := c.layerOrder[:0]
	depth, hidden := 0, 0 // hidden counts open layers in one that is not drawn
	for _, cmd := range sc.Cmds {
		switch cmd.Kind {
		case scene.CmdLayer:
			if hidden > 0 || !layerRegion(&sc.Layers[cmd.Start], layerTransform(sc, cmd.Start), &c.layerPlans[cmd.Start]) {
				hidden++
				continue
			}
			depth++
			order = append(order, layerRef{depth, cmd.Start})
		case scene.CmdLayerEnd:
			if hidden > 0 {
				hidden--
				continue
			}
			depth--
		}
	}
	slices.SortStableFunc(order, func(a, b layerRef) int { return cmp.Compare(a.depth, b.depth) })
	c.layerOrder = order
	for i := 0; i < len(order); {
		d := order[i].depth
		j, maxW, area := i, 0, 0
		for ; j < len(order) && order[j].depth == d; j++ {
			pl := &c.layerPlans[order[j].layer]
			w, h := int(pl.w+2*pl.pad), int(pl.h+2*pl.pad)
			maxW, area = max(maxW, w), area+w*h
		}
		width := min(roundUpTo(max(maxW, int(math.Ceil(math.Sqrt(float64(area))))), layerTextureStep), maxLayerTexture)
		for ; i < j; i++ {
			pl := &c.layerPlans[order[i].layer]
			w, h := int(pl.w+2*pl.pad), int(pl.h+2*pl.pad)
			n := len(c.pages) - 1
			if n < 0 || c.pages[n].depth != d {
				n = c.addPage(d, width)
			}
			x, y, ok := c.pages[n].packer.alloc(w, h)
			if !ok {
				n = c.addPage(d, width)
				x, y, _ = c.pages[n].packer.alloc(w, h)
			}
			pl.page, pl.tx, pl.ty = int32(n), int32(x), int32(y)
		}
	}
	for i := range c.pages {
		pg := &c.pages[i]
		pg.height = min(roundUpTo(pg.packer.nextY, layerTextureStep), maxLayerTexture)
	}
}

func (c *Context) addPage(depth, width int) int {
	if len(c.pages) < cap(c.pages) {
		c.pages = c.pages[:len(c.pages)+1]
		pg := &c.pages[len(c.pages)-1]
		pg.packer.reset()
		pg.packer.grow(width, maxLayerTexture)
		pg.depth, pg.width, pg.height, pg.tex = depth, width, 0, nil
	} else {
		c.pages = append(c.pages, layerPage{depth: depth, width: width, packer: newShelfPacker(width, maxLayerTexture)})
	}
	return len(c.pages) - 1
}

// enterLayer begins drawing layer i into its page and reports whether it
// is drawn.
func (c *Context) enterLayer(t *drawTarget, i int) bool {
	pl := &c.layerPlans[i]
	if pl.page < 0 {
		return false
	}
	c.targets = append(c.targets, *t)
	x, y := pl.tx+pl.pad, pl.ty+pl.pad
	sc := [4]uint32{uint32(x), uint32(y), uint32(pl.w), uint32(pl.h)}
	*t = drawTarget{pass: uint16(pl.page) + 1, layer: int32(i), dx: float32(x - pl.x), dy: float32(y - pl.y), physScissor: sc}
	t.clip = clipState{head: -1, base: int32(len(c.clipElems)), scissor: scissorBox(sc[0], sc[1], sc[2], sc[3]), lastIndex: -1}
	if disableBatching {
		// Confine the content to the layer's pixels in the page.
		c.scissors = append(c.scissors, sc)
		c.ranges = append(c.ranges, cmdRange{kind: cmdScissor, pass: t.pass, start: uint32(len(c.scissors) - 1), end: uint32(len(c.scissors))})
	}
	return true
}

// leaveLayer ends the layer drawn into t and composites it into the
// enclosing target, which t becomes.
func (c *Context) leaveLayer(sc *scene.Scene, t *drawTarget, width, height int) {
	i := t.layer
	*t = c.targets[len(c.targets)-1]
	c.targets = c.targets[:len(c.targets)-1]
	c.clipElems = c.clipElems[:t.clip.base+t.clip.n]
	l, pl := &sc.Layers[i], &c.layerPlans[i]
	rect := [4]float32{float32(pl.x) + t.dx, float32(pl.y) + t.dy, float32(pl.w), float32(pl.h)}
	origin := [2]float32{l.Origin.X + t.dx, l.Origin.Y + t.dy}
	inst := layerInstance{rect: rect, src: [4]float32{float32(pl.tx + pl.pad), float32(pl.ty + pl.pad), 0, 0}}
	// The quad covers the rectangle grown by the border texels, mapped.
	var b clipBox
	if lt := layerTransform(sc, int(i)); lt != nil && (lt.Perspective || lt.H[2] != 0 || lt.H[5] != 0) {
		h := &lt.H
		inst.src[2], inst.src[3] = h[8], 1
		inst.xform = [4]float32{h[0], h[1], h[3], h[4]}
		inst.persp = [4]float32{h[2], h[5], h[6], h[7]}
		// The GPU draws only the part in front of the near plane.
		r := lt.ProjectRect(scene.Point{X: origin[0], Y: origin[1]}, scene.Rect{X: rect[0] - 1, Y: rect[1] - 1, W: rect[2] + 2, H: rect[3] + 2})
		if r.Empty() {
			return
		}
		b = clipBox{float64(r.X), float64(r.Y), float64(r.X + r.W), float64(r.Y + r.H)}
	} else {
		if lt != nil {
			inst.xform = [4]float32{lt.H[0], lt.H[1], lt.H[3], lt.H[4]}
		} else {
			sin, cos := math.Sincos(float64(l.Rotation))
			s := float64(l.Scale)
			inst.xform = [4]float32{float32(s * cos), float32(-s * sin), float32(s * sin), float32(s * cos)}
		}
		m := &inst.xform
		b = clipBox{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
		for _, p := range [4][2]float32{{rect[0] - 1, rect[1] - 1}, {rect[0] + rect[2] + 1, rect[1] - 1}, {rect[0] - 1, rect[1] + rect[3] + 1}, {rect[0] + rect[2] + 1, rect[1] + rect[3] + 1}} {
			x, y := float64(p[0]-origin[0]), float64(p[1]-origin[1])
			x, y = float64(origin[0])+float64(m[0])*x+float64(m[1])*y, float64(origin[1])+float64(m[2])*x+float64(m[3])*y
			b = clipBox{min(b.x0, x), min(b.y0, y), max(b.x1, x), max(b.y1, y)}
		}
	}
	if disableBatching {
		clipIndex, shown := c.clipFor(t, b)
		if !shown {
			return
		}
		inst.params = [4]float32{origin[0], origin[1], min(l.Opacity, 1), clipIndex}
		c.layerData = append(c.layerData, inst)
		c.layerRefs = append(c.layerRefs, pl.page)
		n := uint32(len(c.layerData))
		c.ranges = append(c.ranges, cmdRange{kind: cmdComposite, pass: t.pass, start: n - 1, end: n})
		return
	}
	if boxHasNaN(b) {
		return
	}
	barrier := inst.src[3] != 0
	var extraSlack float64
	if !barrier {
		if rectHasNaN(rect) || math.IsNaN(float64(origin[0])) || math.IsNaN(float64(origin[1])) ||
			rectHasNaN(inst.xform) || !boxCoordsSafe(b.x0, b.y0, b.x1, b.y1) ||
			!boxCoordsSafe(float64(rect[0])-1, float64(rect[1])-1, float64(rect[0])+float64(rect[2])+1, float64(rect[1])+float64(rect[3])+1) ||
			!boxCoordsSafe(float64(origin[0]), float64(origin[1]), float64(origin[0]), float64(origin[1])) ||
			math.Abs(float64(inst.xform[0])) > maxSafeLinearMatrix || math.Abs(float64(inst.xform[1])) > maxSafeLinearMatrix ||
			math.Abs(float64(inst.xform[2])) > maxSafeLinearMatrix || math.Abs(float64(inst.xform[3])) > maxSafeLinearMatrix {
			barrier = true
		} else {
			mNorm := math.Abs(float64(inst.xform[0])) + math.Abs(float64(inst.xform[1])) +
				math.Abs(float64(inst.xform[2])) + math.Abs(float64(inst.xform[3])) + 1
			maxIn := max(
				math.Abs(float64(rect[0])-1), math.Abs(float64(rect[1])-1),
				math.Abs(float64(rect[0])+float64(rect[2])+1), math.Abs(float64(rect[1])+float64(rect[3])+1),
				math.Abs(float64(origin[0])), math.Abs(float64(origin[1])), 1,
			)
			extraSlack = 8 * mNorm * ulp32(maxIn)
			if math.IsNaN(extraSlack) || math.IsInf(extraSlack, 0) || extraSlack > maxSafeExtraSlack {
				barrier = true
			}
		}
	}
	clipIndex, shown := c.clipForBatch(t, b, extraSlack, barrier, width, height)
	if !shown {
		return
	}
	inst.params = [4]float32{origin[0], origin[1], min(l.Opacity, 1), clipIndex}
	c.layerData = append(c.layerData, inst)
	c.layerRefs = append(c.layerRefs, pl.page)
	n := uint32(len(c.layerData))
	c.batch.addItem(t.pass, batchLayer, 0, t.physScissor, uint64(pl.page), n-1, n, [4]float64{b.x0, b.y0, b.x1, b.y1}, extraSlack, barrier)
}

// pageScissor adds the scissor of a page pass for clip rectangle r, given
// in scene coordinates, and returns the pixel centers it keeps.
func (c *Context) pageScissor(t *drawTarget, r scene.Rect) clipBox {
	pg := &c.pages[t.pass-1]
	pl := &c.layerPlans[t.layer]
	x, y, w, h := scissorRect(scene.Rect{X: r.X + t.dx, Y: r.Y + t.dy, W: r.W, H: r.H}, pg.width, pg.height)
	// Intersect with the layer's pixels so no layer draws over another.
	x0, y0 := uint32(pl.tx+pl.pad), uint32(pl.ty+pl.pad)
	x1, y1 := x0+uint32(pl.w), y0+uint32(pl.h)
	ax, ay := max(x, x0), max(y, y0)
	bx, by := min(x+w, x1), min(y+h, y1)
	if bx < ax || by < ay {
		bx, by = ax, ay
	}
	sc := [4]uint32{ax, ay, bx - ax, by - ay}
	t.physScissor = sc
	if disableBatching {
		c.scissors = append(c.scissors, sc)
		c.ranges = append(c.ranges, cmdRange{kind: cmdScissor, pass: t.pass, start: uint32(len(c.scissors) - 1), end: uint32(len(c.scissors))})
	}
	return scissorBox(ax, ay, bx-ax, by-ay)
}

func (t *layerTexture) bytes() uint64 {
	return uint64(t.width) * uint64(t.height) * textureFormatBPP(t.format)
}

func textureFormatBPP(format webgpu.TextureFormat) uint64 {
	switch format {
	case webgpu.TextureFormatR8Unorm:
		return 1
	case webgpu.TextureFormatRGBA16Float:
		return 8
	case webgpu.TextureFormatRGBA32Float:
		return 16
	default:
		return 4
	}
}

func layerPoolBudgetFor(format webgpu.TextureFormat) uint64 {
	if format == webgpu.TextureFormatRGBA16Float {
		return 2 * layerPoolBudget
	}
	return layerPoolBudget
}

func layerLargeBytesFor(format webgpu.TextureFormat) uint64 {
	if format == webgpu.TextureFormatRGBA16Float {
		return 2 * layerLargeBytes
	}
	return layerLargeBytes
}

// layerTexture returns an unused pooled page texture of format at least
// width×height, creating one of exactly that size when none fits.
func (c *Context) layerTexture(format webgpu.TextureFormat, width, height int) (*layerTexture, error) {
	frame := c.cache.frame
	var best *layerTexture
	for _, t := range c.layerPool {
		if t.lastUsed == frame || t.format != format || t.width < width || t.height < height {
			continue
		}
		if best == nil || t.width*t.height < best.width*best.height {
			best = t
		}
	}
	if best != nil {
		if best.lastUsed+1 != frame {
			best.smallFrames = 0
		}
		if best.bytes() > layerLargeBytesFor(best.format) && 4*width*height < best.width*best.height {
			best.smallFrames++
			if best.smallFrames > layerSmallFrames {
				// A later, larger page this frame may still need it.
				best = nil
			}
		} else {
			best.smallFrames = 0
		}
	}
	if best == nil {
		tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
			Label:  "layer",
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: uint32(width), Height: uint32(height), DepthOrArrayLayers: 1},
			Format: format,
		})
		if tex == 0 {
			return nil, c.faultOr("gpu: layer texture creation failed")
		}
		view := c.draw.CreateTextureView(tex)
		if view == 0 {
			c.draw.ReleaseTexture(tex)
			return nil, c.faultOr("gpu: layer view creation failed")
		}
		best = &layerTexture{texture: tex, view: view, format: format, width: width, height: height}
		c.layerPool = append(c.layerPool, best)
	}
	best.lastUsed = frame
	return best, nil
}

// trimLayers releases page textures not drawn into for layerMaxIdleFrames
// prepared scenes.
func (c *Context) trimLayers(format webgpu.TextureFormat) {
	frame := c.cache.frame
	c.layerPool = slices.DeleteFunc(c.layerPool, func(t *layerTexture) bool {
		if frame-t.lastUsed <= layerMaxIdleFrames {
			return false
		}
		c.releaseLayerTexture(t)
		return true
	})
	if len(c.pages) == 0 {
		c.trimLayerBudget(layerPoolBudgetFor(format))
	}
}

// trimLayerBudget runs after page assignment so a working set larger than
// the budget can be reused in full without allocating again every frame.
func (c *Context) trimLayerBudget(budget uint64) {
	var total uint64
	idle := false
	for _, t := range c.layerPool {
		total += t.bytes()
		idle = idle || t.lastUsed != c.cache.frame
	}
	if !idle {
		return
	}
	if total > budget {
		slices.SortFunc(c.layerPool, func(a, b *layerTexture) int { return cmp.Compare(a.lastUsed, b.lastUsed) })
	}
	c.layerPool = slices.DeleteFunc(c.layerPool, func(t *layerTexture) bool {
		if t.lastUsed == c.cache.frame || (total <= budget && t.smallFrames <= layerSmallFrames) {
			return false
		}
		total -= t.bytes()
		c.releaseLayerTexture(t)
		return true
	})
}

func (c *Context) releaseLayerTexture(t *layerTexture) {
	if t.group != 0 {
		c.draw.ReleaseBindGroup(t.group)
		t.group = 0
	}
	c.draw.ReleaseTextureView(t.view)
	c.draw.ReleaseTexture(t.texture)
}

// sampler returns the shared linear, clamp-to-edge sampler.
func (c *Context) sampler() (webgpu.Sampler, error) {
	return c.samplerFor(false)
}

func (c *Context) samplerFor(nearest bool) (webgpu.Sampler, error) {
	ic := &c.cache
	if nearest {
		if ic.nearestSampler == 0 {
			ic.nearestSampler = c.draw.CreateSampler(webgpu.SamplerDescriptor{Label: "nearest", Nearest: true})
			if ic.nearestSampler == 0 {
				return 0, c.faultOr("gpu: sampler creation failed")
			}
		}
		return ic.nearestSampler, nil
	}
	if ic.sampler == 0 {
		ic.sampler = c.draw.CreateSampler(webgpu.SamplerDescriptor{Label: "linear"})
		if ic.sampler == 0 {
			return 0, c.faultOr("gpu: sampler creation failed")
		}
	}
	return ic.sampler, nil
}

// slotOffset is the offset of the viewport of the pass in the active slot's layerViews.
func slotOffset(pass uint16) uint64 { return uint64(pass-1) * layerSlotSize }

// slotGroup0 returns the shared @group(0) bind group of page pass pass.
func (c *Context) slotGroup0(pass uint16) (webgpu.BindGroup, error) {
	s := c.activeSlot()
	if s.slotBuffer != s.layerViews.buffer {
		s.releaseSlots(c)
		s.slotBuffer = s.layerViews.buffer
	}
	for len(s.slots) < int(pass) {
		s.slots = append(s.slots, slotGroup{})
	}
	sg := &s.slots[pass-1]
	if sg.group == 0 || sg.maskGen != s.maskTexGen {
		g, err := c.sharedBindGroup0(s, s.layerViews.buffer, slotOffset(pass))
		if err != nil {
			return 0, err
		}
		if sg.group != 0 {
			c.draw.ReleaseBindGroup(sg.group)
		}
		sg.group, sg.maskGen = g, s.maskTexGen
	}
	return sg.group, nil
}

func (s *frameUploadSlot) releaseSlots(c *Context) {
	for _, sg := range s.slots {
		if sg.group != 0 {
			c.draw.ReleaseBindGroup(sg.group)
		}
	}
	s.slots = s.slots[:0]
	s.slotBuffer = 0
}

// prepareLayers assigns page textures, ensures the layer viewport buffer and
// creates shared @group(0) bind groups without issuing queue writes yet.
func (c *Context) prepareLayers(format webgpu.TextureFormat) error {
	s := c.activeSlot()
	for i := range c.pages {
		pg := &c.pages[i]
		t, err := c.layerTexture(format, pg.width, pg.height)
		if err != nil {
			return err
		}
		pg.tex = t
	}
	c.trimLayerBudget(layerPoolBudgetFor(format))
	if err := s.layerViews.ensure(c, uint64(len(c.pages))*layerSlotSize); err != nil {
		return err
	}
	// Each slot's viewport is the size of the page texture it draws into.
	const n = layerSlotSize / 4
	c.slotData = slices.Grow(c.slotData[:0], len(c.pages)*n)[:len(c.pages)*n]
	for i := range c.pages {
		t := c.pages[i].tex
		c.slotData[i*n], c.slotData[i*n+1] = float32(t.width), float32(t.height)
	}
	c.pageGroups = slices.Grow(c.pageGroups[:0], len(c.pages))[:0]
	for i := range c.pages {
		g, err := c.slotGroup0(uint16(i) + 1)
		if err != nil {
			return err
		}
		c.pageGroups = append(c.pageGroups, g)
	}
	return nil
}

func (c *Context) uploadLayerViews() {
	s := c.activeSlot()
	c.draw.WriteBuffer(s.layerViews.buffer, 0, bytesOf(c.slotData))
}

// compositeGroup returns the shared @group(1) bind group compositing page texture t.
func (c *Context) compositeGroup(t *layerTexture) (webgpu.BindGroup, error) {
	if t.group != 0 {
		return t.group, nil
	}
	if err := c.ensureLayouts(); err != nil {
		return 0, err
	}
	samp, err := c.sampler()
	if err != nil {
		return 0, err
	}
	g, err := c.sharedBindGroup1(c.group1TexSamplerLayout, t.view, samp, "gpu: layer bind group creation failed")
	if err != nil {
		return 0, err
	}
	t.group = g
	return g, nil
}

func (c *Context) releaseLayers() {
	for _, t := range c.layerPool {
		c.releaseLayerTexture(t)
	}
	c.layerPool = nil
}
