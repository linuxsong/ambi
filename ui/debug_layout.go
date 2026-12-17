package ui

import (
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/linuxsong/ambi/internal/scene"
)

const debugLayoutEnv = "AMBI_DEBUG_LAYOUT"

// debugLayoutFlags selects optional visual layout overlays rendered in a
// top-level read-only pass after the window scene has been painted.
type debugLayoutFlags uint8

const debugLayoutOff debugLayoutFlags = 0

const (
	debugLayoutBounds debugLayoutFlags = 1 << iota
	debugLayoutClip
	debugLayoutZeroSize
	debugLayoutPadding

	debugLayoutDefault = debugLayoutBounds | debugLayoutClip | debugLayoutZeroSize
	debugLayoutAll     = debugLayoutDefault | debugLayoutPadding
)

const (
	debugPresentationalAlphaScale = float32(0.45)
	debugBorderPx                 = float32(1)
	debugZeroDotPx                = float32(4)
	debugZeroStripPx              = float32(2)
)

var (
	debugColorContainer = scene.Color{R: 0.00, G: 0.72, B: 0.90, A: 0.70}
	debugColorLeaf      = scene.Color{R: 0.90, G: 0.20, B: 0.65, A: 0.75}
	debugColorLayer     = scene.Color{R: 0.95, G: 0.78, B: 0.10, A: 0.85}
	debugColorClip      = scene.Color{R: 0.95, G: 0.55, B: 0.05, A: 0.85}
	debugColorZero      = scene.Color{R: 0.95, G: 0.15, B: 0.15, A: 0.90}
	debugColorPadding   = scene.Color{R: 0.20, G: 0.78, B: 0.35, A: 0.16}
)

// parseDebugLayoutEnv parses AMBI_DEBUG_LAYOUT into orthogonal overlay flags.
// Empty, "0", and "off" disable the overlay. Any unknown or malformed token
// disables the overlay and returns an explanatory error.
func parseDebugLayoutEnv(raw string) (debugLayoutFlags, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "0" || s == "off" {
		return debugLayoutOff, nil
	}
	var flags debugLayoutFlags
	for part := range strings.SplitSeq(s, ",") {
		tok := strings.TrimSpace(part)
		switch tok {
		case "bounds":
			flags |= debugLayoutBounds
		case "clip":
			flags |= debugLayoutClip
		case "zero":
			flags |= debugLayoutZeroSize
		case "padding":
			flags |= debugLayoutPadding
		case "1":
			flags |= debugLayoutDefault
		case "all", "box":
			flags |= debugLayoutAll
		default:
			return debugLayoutOff, fmt.Errorf(
				"ui: invalid %s=%q (unknown token %q; valid values: 0, off, 1, all, box, bounds, clip, zero, padding)",
				debugLayoutEnv, raw, tok,
			)
		}
	}
	return flags, nil
}

// resolveDebugLayoutEnv reads AMBI_DEBUG_LAYOUT for a new window runtime and
// reports invalid values once per app without blocking startup.
func resolveDebugLayoutEnv(app *App) debugLayoutFlags {
	raw, ok := os.LookupEnv(debugLayoutEnv)
	if !ok {
		return debugLayoutOff
	}
	flags, err := parseDebugLayoutEnv(raw)
	if err != nil {
		if app != nil {
			if app.debugLayoutWarned != raw {
				app.debugLayoutWarned = raw
				app.reportError(err)
			}
		} else {
			var nilApp *App
			nilApp.reportError(err)
		}
		return debugLayoutOff
	}
	return flags
}

// paintDebugLayout draws the top-level read-only layout debug overlay directly
// into sc using plain scene.Quad primitives. It never modifies nodes, scene
// clips, layers, or builder state.
func (b *builder) paintDebugLayout(sc *scene.Scene) {
	if b.f.root == nil {
		return
	}
	flags := b.w.debugLayout
	winClip := Rect{0, 0, b.f.width, b.f.height}
	for _, c := range b.f.root.children {
		b.paintDebugLayoutNode(sc, c, flags, Point{}, Point{}, winClip, Rect{}, false, nil)
	}
	for _, l := range b.lifted {
		if b.hasPrivateAncestor(l.n) {
			continue
		}
		b.paintDebugLayoutNode(sc, l.n, flags, l.shift, Point{}, winClip, Rect{}, b.hasPresentationalAncestor(l.n), l.n)
	}
}

func (b *builder) hasPrivateAncestor(n *node) bool {
	for p := b.f.parent(n); p != nil; p = b.f.parent(p) {
		if p.private {
			return true
		}
	}
	return false
}

func (b *builder) hasPresentationalAncestor(n *node) bool {
	for p := b.f.parent(n); p != nil; p = b.f.parent(p) {
		if p.presentational {
			return true
		}
	}
	return false
}

func (b *builder) paintDebugLayoutNode(
	sc *scene.Scene,
	n *node,
	flags debugLayoutFlags,
	shift Point,
	flip Point,
	visClip Rect,
	parentBox Rect,
	inPresentational bool,
	lifting *node,
) {
	if n == nil || n.isHidden() || n.decoration == decorationWindowBorder {
		return
	}
	winClip := Rect{0, 0, b.f.width, b.f.height}
	if n.windowSpace() {
		shift = Point{}
		flip = Point{}
		visClip = winClip
		parentBox = Rect{}
	}

	fx, moving := b.f.motionOf(n)
	if fx.lift && n != lifting {
		return
	}

	nodeShift := shift
	childFlip := flip
	if moving && fx.moves() {
		d := fx.shift
		if fx.flip {
			d.X += fx.layout.X - flip.X
			d.Y += fx.layout.Y - flip.Y
			childFlip = fx.layout
		}
		nodeShift = nodeShift.add(d)
	}

	var bounds, padBox, contentBox Rect
	if moving && fx.sized {
		bounds, padBox, contentBox = nodeBoxesWithSize(n, fx.size.Width, fx.size.Height)
	} else {
		bounds = n.bounds
		padBox = n.paddingBox()
		contentBox = n.contentBox()
	}
	bounds = bounds.translate(nodeShift)
	padBox = padBox.translate(nodeShift)
	contentBox = contentBox.translate(nodeShift)

	if !n.windowSpace() && n.order&orderForced == 0 && !(moving && fx.moves()) && !n.ink.empty() && n.ink.bounded() {
		inkWin := hitExtent{
			x0: n.ink.x0 + nodeShift.X,
			y0: n.ink.y0 + nodeShift.Y,
			x1: n.ink.x1 + nodeShift.X,
			y1: n.ink.y1 + nodeShift.Y,
		}
		clipExt := hitExtent{
			x0: visClip.X,
			y0: visClip.Y,
			x1: visClip.X + visClip.Width,
			y1: visClip.Y + visClip.Height,
		}
		if !inkWin.overlaps(clipExt) && !rectOverlapsClip(bounds, visClip) {
			return
		}
	}

	hasOverflowClip := n.style.overflowX != overflowVisible || n.style.overflowY != overflowVisible
	hasClipBox := n.scrollable || hasOverflowClip
	dim := inPresentational || n.presentational

	if flags&debugLayoutPadding != 0 && !n.private && n.style.padding != ([4]float32{}) && !padBox.Empty() {
		emitDebugPadding(sc, padBox, contentBox, visClip, b.scale)
	}

	nextParentBox := parentBox
	deferLayerBorder := false
	if bounds.Empty() {
		if flags&debugLayoutZeroSize != 0 {
			emitDebugZeroSize(sc, bounds, visClip, b.scale)
		}
	} else if flags&debugLayoutBounds != 0 {
		if n.windowSpace() && !n.private {
			deferLayerBorder = true
			nextParentBox = bounds
		} else {
			duplicateWrapper := n.kind == kindDiv &&
				n.id == "" &&
				!hasClipBox &&
				!n.windowSpace() &&
				!n.private &&
				n.style.padding == ([4]float32{}) &&
				!parentBox.Empty() &&
				bounds == parentBox
			if !duplicateWrapper {
				emitDebugBorder(sc, bounds, visClip, b.scale, debugBoundsColor(n, dim))
				nextParentBox = bounds
			}
		}
	}

	if n.private {
		return
	}

	if len(n.children) > 0 && n.kind != kindText {
		if n.transform.Scale != 0 {
			childFlip = Point{}
		}

		childVisClip := visClip
		childShift := nodeShift
		if n.plainScroller() {
			childVisClip = visClip.Intersect(padBox)
			childShift = nodeShift.add(n.scrollShift())
		} else if hasOverflowClip || n.kind == kindTextField {
			childVisClip = visClip.Intersect(padBox)
		}
		if !childVisClip.Empty() {
			kids := n.children
			lo, hi := 0, len(kids)
			if n.order&orderForced == 0 {
				if order := n.order & orderMask; order != orderNone {
					childCull := hitExtent{
						x0: childVisClip.X - childShift.X,
						y0: childVisClip.Y - childShift.Y,
						x1: childVisClip.X + childVisClip.Width - childShift.X,
						y1: childVisClip.Y + childVisClip.Height - childShift.Y,
					}
					lo, hi = searchInk(kids, order, childCull)
				}
			}
			for _, c := range kids[lo:hi] {
				b.paintDebugLayoutNode(sc, c, flags, childShift, childFlip, childVisClip, nextParentBox, dim, lifting)
			}
		}
	}

	// Emit layer root and clip viewport borders in post-order so flush-edge
	// children (such as zero-padding List/Tree rows) never cover them.
	if deferLayerBorder {
		emitDebugBorder(sc, bounds, visClip, b.scale, debugBoundsColor(n, dim))
	}
	if flags&debugLayoutClip != 0 && hasClipBox && !padBox.Empty() {
		emitDebugBorder(sc, padBox, visClip, b.scale, debugColorClip)
	}
}

func debugBoundsColor(n *node, dim bool) scene.Color {
	var col scene.Color
	switch {
	case n.windowSpace():
		col = debugColorLayer
	case n.kind == kindDiv:
		col = debugColorContainer
	default:
		col = debugColorLeaf
	}
	if dim {
		col.A *= debugPresentationalAlphaScale
	}
	return col
}

func nodeBoxesWithSize(n *node, w, h float32) (bounds, padBox, contentBox Rect) {
	bounds = Rect{n.bounds.X, n.bounds.Y, w, h}
	bw, k := n.style.borderW, n.zoom
	padBox = Rect{
		X:      bounds.X + k*bw[3],
		Y:      bounds.Y + k*bw[0],
		Width:  max(0, bounds.Width-k*(bw[3]+bw[1])),
		Height: max(0, bounds.Height-k*(bw[0]+bw[2])),
	}
	l, t, r, bt := n.contentInsets()
	contentBox = Rect{
		X:      bounds.X + k*l,
		Y:      bounds.Y + k*t,
		Width:  max(0, bounds.Width-k*(l+r)),
		Height: max(0, bounds.Height-k*(t+bt)),
	}
	return bounds, padBox, contentBox
}

func snapPhysRect(r Rect, scale float32) (x0, y0, x1, y1 float32) {
	x0 = float32(math.Round(float64(r.X * scale)))
	y0 = float32(math.Round(float64(r.Y * scale)))
	x1 = float32(math.Round(float64((r.X + r.Width) * scale)))
	y1 = float32(math.Round(float64((r.Y + r.Height) * scale)))
	return x0, y0, x1, y1
}

func rectOverlapsClip(r, clip Rect) bool {
	if clip.Empty() {
		return false
	}
	cx1, cy1 := clip.X+clip.Width, clip.Y+clip.Height
	if r.Width <= 0 && r.Height <= 0 {
		return r.X >= clip.X && r.X <= cx1 && r.Y >= clip.Y && r.Y <= cy1
	}
	if r.Width <= 0 {
		return r.X >= clip.X && r.X <= cx1 && r.Y+r.Height > clip.Y && r.Y < cy1
	}
	if r.Height <= 0 {
		return r.Y >= clip.Y && r.Y <= cy1 && r.X+r.Width > clip.X && r.X < cx1
	}
	return r.X < cx1 && r.X+r.Width > clip.X && r.Y < cy1 && r.Y+r.Height > clip.Y
}

func emitClippedFill(sc *scene.Scene, x0, y0, x1, y1, cx0, cy0, cx1, cy1 float32, col scene.Color) {
	ix0, iy0 := max(x0, cx0), max(y0, cy0)
	ix1, iy1 := min(x1, cx1), min(y1, cy1)
	if ix1 <= ix0 || iy1 <= iy0 {
		return
	}
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: ix0, Y: iy0, W: ix1 - ix0, H: iy1 - iy0},
		Fill:   col,
	})
}

func emitDebugBorder(sc *scene.Scene, r, visClip Rect, scale float32, col scene.Color) {
	if r.Empty() || visClip.Empty() {
		return
	}
	cx0, cy0, cx1, cy1 := snapPhysRect(visClip, scale)
	if cx1 <= cx0 || cy1 <= cy0 {
		return
	}
	x0, y0, x1, y1 := snapPhysRect(r, scale)
	if x1 <= x0 {
		x1 = x0 + debugBorderPx
	}
	if y1 <= y0 {
		y1 = y0 + debugBorderPx
	}
	if x1 <= cx0 || x0 >= cx1 || y1 <= cy0 || y0 >= cy1 {
		return
	}
	// Sub-2px thin boxes degrade an inside border stroke; fill directly instead.
	if x1-x0 < 2*debugBorderPx || y1-y0 < 2*debugBorderPx {
		emitClippedFill(sc, x0, y0, x1, y1, cx0, cy0, cx1, cy1, col)
		return
	}
	// Fast path: fully inside the visible clip uses a single inside-border quad.
	if x0 >= cx0 && y0 >= cy0 && x1 <= cx1 && y1 <= cy1 {
		sc.AddQuad(scene.Quad{
			Bounds:      scene.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0},
			BorderColor: col,
			BorderWidth: debugBorderPx,
		})
		return
	}
	// Partially clipped: intersect each of the 4 edges independently so clipped
	// sides never draw synthetic closing strokes along the clip boundary.
	emitClippedFill(sc, x0, y0, x1, y0+debugBorderPx, cx0, cy0, cx1, cy1, col)
	emitClippedFill(sc, x0, y1-debugBorderPx, x1, y1, cx0, cy0, cx1, cy1, col)
	emitClippedFill(sc, x0, y0+debugBorderPx, x0+debugBorderPx, y1-debugBorderPx, cx0, cy0, cx1, cy1, col)
	emitClippedFill(sc, x1-debugBorderPx, y0+debugBorderPx, x1, y1-debugBorderPx, cx0, cy0, cx1, cy1, col)
}

func emitDebugZeroSize(sc *scene.Scene, r, visClip Rect, scale float32) {
	if !rectOverlapsClip(r, visClip) {
		return
	}
	cx0, cy0, cx1, cy1 := snapPhysRect(visClip, scale)
	if cx1 <= cx0 || cy1 <= cy0 {
		return
	}
	x0, y0, x1, y1 := snapPhysRect(r, scale)
	switch {
	case r.Width <= 0 && r.Height <= 0:
		x := min(x0, cx1-debugZeroDotPx)
		y := min(y0, cy1-debugZeroDotPx)
		x = max(x, cx0)
		y = max(y, cy0)
		emitClippedFill(sc, x, y, x+debugZeroDotPx, y+debugZeroDotPx, cx0, cy0, cx1, cy1, debugColorZero)
	case r.Height <= 0:
		if x1 <= x0 {
			x1 = x0 + debugBorderPx
		}
		y := min(y0, cy1-debugZeroStripPx)
		y = max(y, cy0)
		emitClippedFill(sc, x0, y, x1, y+debugZeroStripPx, cx0, cy0, cx1, cy1, debugColorZero)
	default: // r.Width <= 0
		if y1 <= y0 {
			y1 = y0 + debugBorderPx
		}
		x := min(x0, cx1-debugZeroStripPx)
		x = max(x, cx0)
		emitClippedFill(sc, x, y0, x+debugZeroStripPx, y1, cx0, cy0, cx1, cy1, debugColorZero)
	}
}

func emitDebugPadding(sc *scene.Scene, padBox, contentBox, visClip Rect, scale float32) {
	if padBox.Empty() || visClip.Empty() {
		return
	}
	cx0, cy0, cx1, cy1 := snapPhysRect(visClip, scale)
	if cx1 <= cx0 || cy1 <= cy0 {
		return
	}
	px0, py0, px1, py1 := snapPhysRect(padBox, scale)
	if px1 <= cx0 || px0 >= cx1 || py1 <= cy0 || py0 >= cy1 {
		return
	}
	ix0, iy0, ix1, iy1 := snapPhysRect(contentBox, scale)
	ix0 = clampf(ix0, px0, px1)
	iy0 = clampf(iy0, py0, py1)
	ix1 = clampf(ix1, ix0, px1)
	iy1 = clampf(iy1, iy0, py1)

	emitClippedFill(sc, px0, py0, px1, iy0, cx0, cy0, cx1, cy1, debugColorPadding)
	emitClippedFill(sc, px0, iy1, px1, py1, cx0, cy0, cx1, cy1, debugColorPadding)
	emitClippedFill(sc, px0, iy0, ix0, iy1, cx0, cy0, cx1, cy1, debugColorPadding)
	emitClippedFill(sc, ix1, iy0, px1, iy1, cx0, cy0, cx1, cy1, debugColorPadding)
}
