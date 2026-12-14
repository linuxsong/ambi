package ui

import (
	"image"
	"image/draw"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/layout"
)

// RoleImage is the semantic role of Image elements.
const RoleImage Role = "image"

var imageKeys, imageVersions atomic.Uint64

// imageResizes counts size changes of any ImageData: a kept view subtree
// (keepView) lays out its images again only after one.
var imageResizes atomic.Uint64

// ImageData holds decoded pixels for Image elements and Painter.DrawImage.
// Create it once (for example when loading a file) and keep it: the GPU caches
// it by identity. Call Update when the pixels change.
type ImageData struct {
	rgba         *image.RGBA
	key, version uint64
	subs         *imageSubSet // nil until first DrawImage subscription
}

// NewImage converts img to an ImageData (copying unless it is already an
// *image.RGBA with a zero origin). It may be called from any goroutine, for
// example to decode files off the UI thread.
func NewImage(img image.Image) *ImageData {
	d := &ImageData{}
	d.setImage(img, false)
	return d
}

// Update replaces the pixels; elements showing d update at the next frame, and
// Canvas painters subscribed via DrawImage are scheduled for repaint (same frame
// when called on that App's UI thread, or posted to other Apps' UI threads).
// Update is safe to call from any goroutine. An *image.RGBA with zero origin may
// be retained by a rendered frame, so leave its pixels immutable after passing it.
func (d *ImageData) Update(img image.Image) {
	if d == nil {
		return
	}
	d.setImage(img, true)
}

func (d *ImageData) setImage(img image.Image, trackResize bool) {
	var rgba *image.RGBA
	if img != nil {
		var ok bool
		rgba, ok = img.(*image.RGBA)
		if !ok || rgba == nil || rgba.Rect.Min != (image.Point{}) {
			b := img.Bounds()
			rgba = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
			draw.Draw(rgba, rgba.Rect, img, b.Min, draw.Src)
		}
	}
	var subBuf [4]*windowRuntime
	var subs []*windowRuntime
	var ver uint64

	mu := d.lock()
	if trackResize {
		old := d.rgba
		oldEmpty, newEmpty := old == nil, rgba == nil
		if oldEmpty != newEmpty || (!oldEmpty && old.Rect.Size() != rgba.Rect.Size()) {
			imageResizes.Add(1)
		}
	}
	d.rgba = rgba
	if d.key == 0 {
		d.key = imageKeys.Add(1)
	}
	// A value copy shares the identity until and after an update. Assign
	// versions globally so independent updates of copies never alias.
	d.version = imageVersions.Add(1)
	ver = d.version
	if trackResize && d.subs != nil && d.subs.owner == d && len(d.subs.windows) > 0 {
		if len(d.subs.windows) <= len(subBuf) {
			subs = subBuf[:0]
		} else {
			subs = make([]*windowRuntime, 0, len(d.subs.windows))
		}
		for w := range d.subs.windows {
			subs = append(subs, w)
		}
	}
	mu.Unlock()

	if len(subs) > 0 {
		callerGID := currentGoroutineID()
		for _, w := range subs {
			w.notifyCanvasImageUpdate(d, ver, callerGID)
		}
	}
}

func (d *ImageData) snapshot() (rgba *image.RGBA, key, version uint64) {
	if d == nil {
		return nil, 0, 0
	}
	mu := d.lock()
	rgba, key, version = d.rgba, d.key, d.version
	mu.Unlock()
	return rgba, key, version
}

// Size returns the image size in pixels.
func (d *ImageData) Size() (width, height int) {
	rgba, _, _ := d.snapshot()
	if rgba == nil {
		return 0, 0
	}
	return rgba.Rect.Dx(), rgba.Rect.Dy()
}

// ImageElement shows pixels or a loaded resource. Create it with Image or ImageFromSource.
type ImageElement struct {
	base
	data     *ImageData
	resource *resourceImageElement
	fit      ObjectFit
}

// ObjectFit says how an image fills a box whose aspect ratio differs from
// the image's (CSS object-fit).
type ObjectFit uint8

const (
	FitFill    ObjectFit = iota // stretch to the box (default)
	FitContain                  // scale to fit inside, centered; may leave bars
	FitCover                    // scale to cover the box, centered; crops
)

func (*ImageElement) isElement() {}

// Image returns an element showing data, scaled to its box. Its natural
// size is the pixel size in logical pixels; setting only Width or Height
// keeps the aspect ratio.
func Image(data *ImageData) *ImageElement { return &ImageElement{data: data} }

// ID names the image.
func (e *ImageElement) ID(id string) *ImageElement { e.id = id; return e }

// Fit sets how the image fills its box when both Width and Height are set
// and the aspect ratios differ.
func (e *ImageElement) Fit(f ObjectFit) *ImageElement { e.fit = f; return e }

// Label sets the alternative text reported to Agents and accessibility.
func (e *ImageElement) Label(alt string) *ImageElement { e.label, e.hasLabel = alt, true; return e }

func (b *builder) buildImage(e *ImageElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	var binding imageBinding
	if e.resource != nil && !e.style.hidden && (parent == nil || !parent.hidden) {
		binding = b.snapshotImage(e.resource, owner)
		var alternative Element
		switch {
		case binding.result.err != nil:
			alternative = e.resource.fallback
		case binding.result.data == nil:
			alternative = e.resource.placeholder
		}
		if alternative != nil {
			container := &DivElement{base: e.base, children: []Element{alternative}}
			if e.id != "" || e.hasLabel {
				container.role = RoleGroup
			}
			n := b.buildContainer(container, parent, owner, scope, ts, disabled, true)
			if n != nil {
				b.recordImage(n, binding)
			}
			return n
		}
	}
	n := b.newNode(nodeBuild{kind: kindImage, owner: owner, checked: -1, img: e.data, fit: e.fit, disabled: disabled}, parent)
	if !b.register(n, scope, e.id) || !b.attachRef(n, e.ref, scope) {
		return nil
	}
	b.setPrivate(n, e.private)
	n.attrs = e.sem
	n.style = e.style
	n.hidden = n.style.hidden || (parent != nil && parent.hidden)
	n.ts = ts.inherit(&n.style, b.th)
	b.consumeToolbarNoShrink(&n.style)
	n.style.resolveEdges(n.ts.layoutDirection, ts.layoutDirection)
	b.prepareBuildStyle(n, &n.style, nil, false)
	n.role, n.label, n.hasLabel = RoleImage, e.label, e.hasLabel
	b.trackMotion(n)
	if n.hasPaintBindings() {
		b.slotOf(n)
	}
	if e.resource != nil {
		n.sourceImage = true
		n.img, n.imageScale = binding.result.data, binding.source.scale
	}
	ls := toLayoutStyle(&n.style, n.ts.layoutDirection)
	measure := b.imageLayout(n, &ls)
	n.lid = b.layoutNode(n, ls, measure)
	if n.sourceImage {
		b.recordImage(n, binding)
	} else if k := len(b.viewBuilds); k != 0 {
		c := b.viewBuilds[k-1]
		c.images = append(c.images, n.slot)
		b.markImages()
	}
	return n
}

func (b *builder) imageLayout(n *node, style *layout.Style) layout.Leaf {
	if n.sourceImage || n.img == nil {
		return n.imageLayout(style)
	}
	var width, height int
	if p := b.w.verify; p != nil && p.replaying {
		var ok bool
		width, height, ok = p.replayImageSize(n.img)
		if ok {
			return imageMeasureWithSize(style, n.imageScale, width, height)
		}
	}
	rgba, key, ver := n.img.snapshot()
	if rgba != nil {
		width, height = rgba.Rect.Dx(), rgba.Rect.Dy()
	}
	if b.liveImageSnaps == nil {
		b.liveImageSnaps = make(map[*node]imageLiveSnapshot, 4)
	}
	b.liveImageSnaps[n] = imageLiveSnapshot{rgba: rgba, key: key, version: ver}
	if p := b.w.verify; p != nil && !p.replaying {
		p.recordImageSize(n.img, width, height)
	}
	return imageMeasureWithSize(style, n.imageScale, width, height)
}

func (n *node) imageLayout(style *layout.Style) layout.Leaf {
	width, height := n.img.Size()
	return imageMeasureWithSize(style, n.imageScale, width, height)
}

func imageMeasureWithSize(style *layout.Style, imageScale float32, width, height int) layout.Leaf {
	w, h := float32(width), float32(height)
	if w > 0 && h > 0 {
		style.AspectRatio = w / h
		if imageScale > 0 {
			w, h = w/imageScale, h/imageScale
		}
	}
	return imageMeasure{width: w, height: h, rawW: width, rawH: height}
}

type imageMeasure struct {
	width, height float32
	rawW, rawH    int
}

func (imageMeasure) Sizing() layout.LeafSizing {
	return layout.LeafSizingConstant
}

func (m imageMeasure) Measure(known layout.Size[float32], _ layout.Size[layout.AvailableSpace]) layout.Size[float32] {
	out := layout.Size[float32]{Width: m.width, Height: m.height}
	if !nan(known.Width) {
		out.Width = known.Width
	}
	if !nan(known.Height) {
		out.Height = known.Height
	}
	return out
}

func (imageMeasure) Baselines(layout.Size[float32]) layout.LeafBaselines {
	return layout.LeafBaselines{}
}

// fitRect places a w×h image in box according to fit.
func fitRect(box Rect, w, h int, fit ObjectFit) Rect {
	if fit == FitFill || w <= 0 || h <= 0 || box.Width <= 0 || box.Height <= 0 {
		return box
	}
	sx, sy := box.Width/float32(w), box.Height/float32(h)
	s := min(sx, sy)
	if fit == FitCover {
		s = max(sx, sy)
	}
	iw, ih := float32(w)*s, float32(h)*s
	return Rect{box.X + (box.Width-iw)/2, box.Y + (box.Height-ih)/2, iw, ih}
}
