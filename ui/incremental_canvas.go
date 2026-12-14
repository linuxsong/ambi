package ui

import (
	"fmt"
	"reflect"

	"github.com/linuxsong/ambi/internal/scene"
)

type verifiedCanvas struct {
	before, after        *scene.Scene
	bounds               Rect
	scale, zoom, opacity float32
	ts                   textStyle
	moving               bool
}

// canvasTextStyle is the text style a Canvas paints with: the built one,
// with the painted text color (Painter.DrawText's default).
func (b *builder) canvasTextStyle(n *node) textStyle {
	ts := n.ts
	ts.color = b.effectiveTextColor(n)
	return ts
}

// verifyCanvas replays the output of application drawing code. The input
// display list is checked before replay, so replay cannot hide differences
// in earlier drawing. Node geometry is checked by compareFrames as usual.
func (b *builder) verifyCanvas(p *Painter) {
	r := verifyValue(b.w, fmt.Sprintf("Canvas:%s:%v", p.n.id, p.n.bounds), func() verifiedCanvas {
		before := p.sc.Clone()
		p.n.canvas(p)
		return verifiedCanvas{before: before, after: p.sc.Clone(), bounds: p.n.bounds, scale: b.scale, zoom: p.n.zoom, opacity: p.opacity, ts: b.canvasTextStyle(p.n), moving: p.moving}
	})
	if b.w.verifying() {
		if r.bounds != p.n.bounds || r.scale != b.scale || r.zoom != p.n.zoom || r.opacity != p.opacity || r.ts != b.canvasTextStyle(p.n) {
			b.errorf("incremental verification: %s.Canvas input: bounds, scale, zoom, opacity or text style differs", p.n.id)
			return
		}
		if d := firstFrameDifference(reflect.ValueOf(p.sc), reflect.ValueOf(r.before), "scene before Canvas"); d != "" {
			b.errorf("incremental verification: %s.%s", p.n.id, d)
			return
		}
		*p.sc = *r.after.Clone()
		p.moving = r.moving
	}
}
