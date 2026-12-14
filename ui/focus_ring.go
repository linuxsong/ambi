package ui

import (
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// A virtual collection can show an item cursor inside its focus ring.
type focusRingIDs struct {
	focus, cursor string
}

func (r focusRingIDs) contains(id string) bool {
	return id != "" && (r.focus == id || r.cursor == id)
}

type focusRingFade struct {
	rings focusRingIDs
	alpha channel
}

type focusRingFrame struct {
	shown  focusRingIDs
	fading *focusRingFade
}

func (b *builder) prepareFocusRings() {
	f, w := b.f, b.w
	f.focusRings = focusRingFrame{}
	shown := &f.focusRings.shown
	if w.focusVisible && w.focus != "" {
		if n := f.byID.get(w.focus); n != nil && n.focusable && !n.isHidden() {
			if n.role == RoleLink || n.hasTextClick() || n.kind != kindTextField && !n.selectable {
				shown.focus = n.id
			}
			shown.cursor = focusedCursorID(n)
			if l := n.list; shown.cursor != "" && l != nil && l.grid == nil && !l.selectable && l.activate != nil {
				shown.focus = ""
			}
		}
	}
	p := w.presented
	if p == nil || b.motionMode == platform.MotionInstant {
		return
	}
	lost := p.focusRings.shown
	if shown.contains(lost.focus) || f.byID.get(lost.focus) == nil {
		lost.focus = ""
	}
	if shown.contains(lost.cursor) || f.byID.get(lost.cursor) == nil {
		lost.cursor = ""
	}
	if lost != (focusRingIDs{}) {
		fade := &focusRingFade{rings: lost}
		th := b.th
		if len(f.themeScopes) > 0 {
			lostID := lost.focus
			if lostID == "" {
				lostID = lost.cursor
			}
			if lostNode := f.byID.get(lostID); lostNode != nil {
				th = f.effectiveTheme(lostNode, th)
			}
		}
		fade.alpha.retarget(vec4{1}, vec4{}, vec4{}, b.now,
			timing{curve: curve{ease: th.EasingExit, dur: th.durationFast()}}, colorEps)
		f.focusRings.fading = fade
	} else if fade := p.focusRings.fading; fade != nil {
		if _, _, st := fade.alpha.value(b.now); st == channelMoving {
			f.focusRings.fading = fade
		}
	}
}

func (b *builder) paintFocusRing(sc *scene.Scene, n *node, s *Style, opacity float32) {
	if n.id == "" {
		return
	}
	rings, fade := b.f.focusRings.shown, false
	if !rings.contains(n.id) {
		old := b.f.focusRings.fading
		if old == nil || !old.rings.contains(n.id) {
			return
		}
		alpha, _, _ := old.alpha.value(b.now)
		opacity *= clamp01(alpha[0])
		rings, fade = old.rings, true
	}
	k, ls := n.zoom, n.zoom*b.scale
	before := len(sc.Quads)
	add := func(r Rect, radii [4]float32, width float32) {
		sc.AddQuad(scene.Quad{
			Bounds:      b.phys(r),
			BorderColor: toSceneColor(b.th.Focus, opacity),
			BorderWidth: width * ls,
			Radii:       scene.ScaleRadii(radii, b.scale),
		})
	}
	switch {
	case n.role == RoleLink:
		for _, r := range n.hits {
			add(Rect{r.X - k, r.Y, r.Width + 2*k, r.Height}, scene.UniformRadii(3*k), 2)
		}
	case rings.cursor == n.id:
		r := n.bounds // The list clips the ring inside its row.
		add(Rect{r.X + k, r.Y + k, r.Width - 2*k, r.Height - 2*k}, n.normalizedOuterRadii(s), 2)
	case n.role == RoleSeparator && n.slider != nil:
		r := n.bounds // Keep the Split divider ring clear of its neighboring panes.
		add(Rect{r.X + k, r.Y + k, r.Width - 2*k, r.Height - 2*k}, [4]float32{}, 1)
	default:
		r := n.bounds
		outer := n.normalizedOuterRadii(s)
		var ringR [4]float32
		for i, v := range outer {
			ringR[i] = v + 2*k
		}
		add(Rect{r.X - 2*k, r.Y - 2*k, r.Width + 4*k, r.Height + 4*k}, ringR, 2)
	}
	if fade && !b.uncull && b.th.Focus.A > 0 && len(sc.Quads) > before {
		b.paintMoving = true
	}
}

// focusedCursorID identifies the published cursor of a focused collection.
func focusedCursorID(n *node) string {
	l := n.list
	if l != nil && l.grid != nil {
		return l.grid.focusID
	}
	if l == nil || l.cursorRow < 0 {
		return ""
	}
	for _, c := range n.children {
		for _, row := range c.children {
			if a := row.attrs; a != nil && a.row && a.index == l.cursorRow {
				return row.id
			}
		}
	}
	return ""
}
