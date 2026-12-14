package ui

import (
	"math"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// IconName is a built-in vector icon. Values 1..255 index a generated table
// of shapes and RTL behavior; every value boxes into IconSource without
// allocating. The zero value means no icon. The constants are generated into
// icon_gen.go.
type IconName uint32

func (IconName) isIconSource() {}

// iconInfo describes one IconName value; the zero value draws nothing.
type iconInfo struct {
	shape      text.Icon
	autoMirror bool
}

// IconElement shows a vector icon (built-in IconName, SVGIcon, or PathIcon).
// Create it with Icon().
type IconElement struct {
	base
	source              IconSource
	onError             func(cx *Cx, err error)
	renderingMode       IconRenderingMode
	hasRenderingMode    bool
	mirrorInRightToLeft bool
}

func (*IconElement) isElement() {}

// Icon returns an icon element for any IconSource (built-in IconName,
// SVGIcon, or PathIcon). Like text, it takes its size from FontSize and its
// color from TextColor (in template mode or for currentColor). Passing nil or
// a zero source renders nothing.
func Icon(source IconSource) *IconElement {
	return &IconElement{source: normalizeIconSource(source)}
}

// ID names the icon.
func (e *IconElement) ID(id string) *IconElement { e.id = id; return e }

// Label sets the text reported to Agents and accessibility.
func (e *IconElement) Label(label string) *IconElement { e.label, e.hasLabel = label, true; return e }

// RenderingMode overrides the source's rendering mode on this element.
func (e *IconElement) RenderingMode(mode IconRenderingMode) *IconElement {
	e.renderingMode, e.hasRenderingMode = mode, true
	return e
}

// OnError is called when a custom SVG or path source is invalid or fails to load.
func (e *IconElement) OnError(fn func(cx *Cx, err error)) *IconElement {
	e.onError = fn
	return e
}

// MirrorInRightToLeft flips the icon's drawing within its square in RTL.
// Icons that already mirror in RTL are flipped only once.
func (e *IconElement) MirrorInRightToLeft() *IconElement {
	e.mirrorInRightToLeft = true
	return e
}

func (b *builder) buildIcon(e *IconElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	src := normalizeIconSource(e.source)
	n := b.newNode(nodeBuild{kind: kindIcon, owner: owner, checked: -1, disabled: disabled}, parent)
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
	n.role, n.label, n.hasLabel = RoleImage, e.label, e.hasLabel
	b.trackMotion(n)
	if n.hasPaintBindings() {
		b.slotOf(n)
	}

	var hasBinding bool
	var binding vectorIconBinding
	switch s := src.(type) {
	case IconName:
		var info iconInfo
		if s < IconName(len(iconInfos)) {
			info = iconInfos[s]
		}
		mirror := e.mirrorInRightToLeft || info.autoMirror
		n.icon = uint32(info.shape)
		if mirror && n.ts.layoutDirection == LayoutDirectionRightToLeft {
			n.iconFlags |= iconFlagMirrored
		}
	case SVGIcon, PathIcon:
		binding = b.snapshotVectorIcon(s, e.onError, owner)
		hasBinding = true
		n.iconFlags |= iconFlagCustom
		n.icon = binding.handle
		if e.mirrorInRightToLeft && n.ts.layoutDirection == LayoutDirectionRightToLeft {
			n.iconFlags |= iconFlagMirrored
		}
		mode := IconRenderingTemplate
		switch sv := s.(type) {
		case SVGIcon:
			mode = sv.key.mode
		case PathIcon:
			mode = sv.key.mode
		}
		if e.hasRenderingMode {
			mode = e.renderingMode
		}
		if mode == IconRenderingOriginal {
			n.iconFlags |= iconFlagOriginal
		}
	}

	n.lid = b.layoutNode(n, toLayoutStyle(&n.style, n.ts.layoutDirection), iconMeasure{size: n.ts.size})
	if hasBinding {
		b.recordVectorIcon(n, binding)
	}
	return n
}

type iconMeasure struct {
	size float32
}

func (m iconMeasure) Sizing() layout.LeafSizing {
	return layout.LeafSizingConstant
}

func (m iconMeasure) Measure(known layout.Size[float32], _ layout.Size[layout.AvailableSpace]) layout.Size[float32] {
	out := layout.Size[float32]{Width: m.size, Height: m.size}
	if !nan(known.Width) {
		out.Width = known.Width
	}
	if !nan(known.Height) {
		out.Height = known.Height
	}
	return out
}

func (iconMeasure) Baselines(layout.Size[float32]) layout.LeafBaselines {
	return layout.LeafBaselines{}
}

// paintIcon centers built-in icons in the content box and renders custom vector
// icons as cached monochrome coverage masks (IconRenderingTemplate) or
// premultiplied RGBA images (IconRenderingOriginal).
func (b *builder) paintIcon(sc *scene.Scene, n *node, opacity float32) {
	if n.icon == 0 {
		return
	}
	cb := n.contentBox()
	size := n.zoom * n.ts.size
	textColor := b.effectiveTextColor(n)
	col := toSceneColor(textColor, opacity)
	if n.iconFlags&iconFlagCustom == 0 {
		x, y := cb.X+(cb.Width-size)/2, cb.Y+(cb.Height-size)/2
		// Like addGlyphs, skip icons clearly outside the clip (ownInk).
		if c := b.cullRect(sc); !c.overlaps(hitExtent{x - size, y - size, x + 2*size, y + 2*size}) {
			return
		}
		sc.AddGlyph(scene.Glyph{
			Key:   text.IconGlyphKey(text.Icon(n.icon), size*b.scale, n.iconFlags&iconFlagMirrored != 0),
			X:     x * b.scale,
			Y:     y * b.scale,
			Color: col,
		})
		return
	}

	original := n.iconFlags&iconFlagOriginal != 0
	if b.w == nil || b.w.app == nil || !(opacity > 0) || (!original && !(col.A > 0)) {
		return
	}
	logX, logY, logW, logH := cb.X+(cb.Width-size)/2, cb.Y+(cb.Height-size)/2, size, size
	if (n.style.width.kind != lenAuto || n.style.height.kind != lenAuto) && cb.Width > 0 && cb.Height > 0 {
		logX, logY, logW, logH = cb.X, cb.Y, cb.Width, cb.Height
	}
	if !(logW > 0 && logH > 0) {
		return
	}
	if c := b.cullRect(sc); !c.overlaps(hitExtent{logX - 2, logY - 2, logX + logW + 2, logY + logH + 2}) {
		return
	}
	xf := sc.Transform()
	origin := xf.Apply(scene.Point{X: logX * b.scale, Y: logY * b.scale})
	origin.X = float32(math.Round(float64(origin.X)))
	origin.Y = float32(math.Round(float64(origin.Y)))
	physW := int(math.Round(float64(logW * b.scale * xf.Scale)))
	physH := int(math.Round(float64(logH * b.scale * xf.Scale)))
	if physW <= 0 || physH <= 0 {
		return
	}
	if xf != scene.Identity {
		sc.SetTransform(scene.Identity)
		defer sc.SetTransform(xf)
	}
	physCull := sc.CurrentClip()
	mirrored := n.iconFlags&iconFlagMirrored != 0
	if original {
		b.w.app.icons.emitOriginal(sc, n.icon, origin, physW, physH, mirrored, physCull, toSceneColor(textColor, 1), opacity)
		return
	}
	b.w.app.icons.emitMasks(sc, n.icon, origin, physW, physH, mirrored, physCull, col)
}

// semIcon describes an icon; unnamed, unlabeled icons are decorative.
func semIcon(n *node) *agent.Node {
	if n.id == "" && !n.hasLabel {
		return nil
	}
	return &agent.Node{ID: n.id, Role: string(RoleImage), Label: n.label, Bounds: rectArray(n.bounds)}
}
