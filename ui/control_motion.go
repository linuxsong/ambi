package ui

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type controlDecoration uint8

const (
	decorationNone controlDecoration = iota
	decorationSwitchTrack
	decorationTabIndicator
	decorationGNOMECaptionButton
	decorationWindowBorder
	decorationButtonSpinner
)

// A control's animated geometry lives in logical units relative to its own
// box. Only switches also have a color channel. Static controls take their
// value from the laid-out node and need no entry in the frame.
type controlMotion struct {
	geometry channel
	color    channel
}

func (b *builder) decorationTiming(s *Style, duration time.Duration) timing {
	tm := styleTiming(s, b.th, b.th.EasingStandard)
	if s.set[0]&sTransition == 0 {
		tm.dur = duration
	}
	return tm
}

func (b *builder) keepControlMotion(id string, motion controlMotion, moving bool, wakeAt time.Time) {
	if (!moving && wakeAt.IsZero()) || b.uncull {
		return
	}
	if b.f.controlMotions == nil {
		b.f.controlMotions = make(map[string]controlMotion)
	}
	b.f.controlMotions[id] = motion
	if moving {
		b.paintMoving = true
	} else {
		b.noteDelayWake(wakeAt)
	}
}

func (b *builder) paintSwitchTrack(sc *scene.Scene, track *node, opacity float32) {
	control := b.f.parent(track)
	target := vec4{float32(control.checked)}
	position, fill := target, track.style.bg
	prev := b.w.presented
	if control.id != "" && prev != nil && b.motionMode != platform.MotionInstant {
		if old := prev.byID.get(control.id); old != nil && len(old.children) != 0 &&
			old.children[0].decoration == decorationSwitchTrack {
			motion, active := prev.controlMotions[control.id]
			oldTrack := old.children[0]
			if (active || old.checked != control.checked || oldTrack.style.bg != fill) &&
				prev.onScreen(oldTrack) && b.visibleDecoration(sc, track.bounds) {
				if !active {
					motion.geometry.snap(vec4{float32(old.checked)}, b.now)
					motion.color.snap(colorVec(oldTrack.style.bg), b.now)
				}
				tm := b.decorationTiming(&control.style, b.th.durationFast())
				color, colorState := motion.color.update(colorVec(fill), b.now, tm, colorEps)
				fill = vecColor(color)
				var geomState channelState
				if b.motionMode != platform.MotionFull || track.ts.layoutDirection != oldTrack.ts.layoutDirection {
					motion.geometry.snap(target, b.now)
				} else {
					position, geomState = motion.geometry.update(target, b.now, tm, layoutEps)
				}
				moving := colorState == channelMoving || geomState == channelMoving
				var wakeAt time.Time
				if !moving {
					if colorState == channelDelayed {
						wakeAt = earlierTime(wakeAt, motion.color.start)
					}
					if geomState == channelDelayed {
						wakeAt = earlierTime(wakeAt, motion.geometry.start)
					}
				}
				b.keepControlMotion(control.id, motion, moving, wakeAt)
			}
		}
	}
	ls := track.zoom * b.scale
	quad := scene.Quad{Bounds: b.phys(track.bounds), Fill: toSceneColor(fill, opacity), Radii: scene.UniformRadii(pillRadius)}
	if track.style.borderW[0] > 0 && track.style.borderC.A > 0 {
		quad.BorderColor = toSceneColor(track.style.borderC, opacity)
		quad.BorderWidth = track.style.borderW[0] * ls
	}
	sc.AddQuad(quad)
	p := b.phys(track.contentBox())
	round := func(v float32) float32 { return float32(math.Round(float64(v))) }
	knob := max(0, p.H)
	start, end := round(p.X), round(p.X+p.W-knob)
	startWidth, endWidth := round(p.X+knob)-start, round(p.X+p.W)-end
	fraction := clamp01(position[0])
	if track.ts.layoutDirection == LayoutDirectionRightToLeft {
		fraction = 1 - fraction
	}
	x, y := start+(end-start)*fraction, round(p.Y)
	w, h := startWidth+(endWidth-startWidth)*fraction, round(p.Y+knob)-y
	box := scene.Rect{X: x, Y: y, W: w, H: h}
	shadow := box
	shadow.X += shadowSmPreset.Offset.X * ls
	shadow.Y += shadowSmPreset.Offset.Y * ls
	sc.AddShadow(scene.Shadow{Bounds: shadow, Radii: scene.UniformRadii(pillRadius), Blur: shadowSmPreset.Blur * ls, Color: toSceneColor(shadowSmPreset.Color, opacity)})
	sc.AddQuad(scene.Quad{Bounds: box, Fill: toSceneColor(b.th.Knob, opacity), Radii: scene.UniformRadii(pillRadius)})
}

// tabIndicatorTarget is in the TabList's content coordinates, where its tabs
// are (ADR-096). Scrolling the bar moves both ends of the animation with
// their tabs.
func tabIndicatorTarget(bar *node, options tabIndicatorOptions) (vec4, bool) {
	if bar == nil || bar.isHidden() || bar.decoration != decorationTabIndicator {
		return vec4{}, false
	}
	pos := options.position
	if !options.hasPosition {
		if options.vertical {
			pos = TabIndicatorEnd
		} else {
			pos = TabIndicatorBottom
		}
	}
	for _, tab := range bar.children {
		if !tab.selected || tab.isHidden() {
			continue
		}
		if pos == TabIndicatorTop || pos == TabIndicatorBottom {
			return tabIndicatorHorizontalTarget(bar, tab, options, pos)
		}
		return tabIndicatorVerticalTarget(bar, tab, options, pos)
	}
	return vec4{}, false
}

func tabIndicatorHorizontalTarget(bar, tab *node, options tabIndicatorOptions, pos TabIndicatorPosition) (vec4, bool) {
	box := tab.bounds
	thickness := float32(2)
	if options.hasThickness {
		thickness = options.thickness
	}
	thickness = min(thickness, box.Height/bar.zoom)
	if thickness <= 0 {
		return vec4{}, false
	}
	if options.width == TabIndicatorContentWidth {
		inner := tab.contentBox()
		left, right := inner.X+inner.Width, inner.X
		for _, part := range tab.children {
			if !part.isHidden() && part.role != RoleButton && part.bounds.Width > 0 {
				left = min(left, part.bounds.X)
				right = max(right, part.bounds.X+part.bounds.Width)
			}
		}
		box.X = max(inner.X, left)
		box.Width = min(inner.X+inner.Width, right) - box.X
	}
	if box.Width <= 0 {
		return vec4{}, false
	}
	y := (box.Y - bar.bounds.Y) / bar.zoom
	if pos != TabIndicatorTop {
		y = (box.Y+box.Height-bar.bounds.Y)/bar.zoom - thickness
	}
	return vec4{(box.X - bar.bounds.X) / bar.zoom, box.Width / bar.zoom, y, thickness}, true
}

func tabIndicatorVerticalTarget(bar, tab *node, options tabIndicatorOptions, pos TabIndicatorPosition) (vec4, bool) {
	box := tab.bounds
	thickness := float32(2)
	if options.hasThickness {
		thickness = options.thickness
	}
	thickness = min(thickness, box.Width/bar.zoom)
	if thickness <= 0 {
		return vec4{}, false
	}
	if options.width == TabIndicatorContentWidth {
		inner := tab.contentBox()
		top, bottom := inner.Y+inner.Height, inner.Y
		for _, part := range tab.children {
			if !part.isHidden() && part.role != RoleButton && part.bounds.Height > 0 {
				top = min(top, part.bounds.Y)
				bottom = max(bottom, part.bounds.Y+part.bounds.Height)
			}
		}
		box.Y = max(inner.Y, top)
		box.Height = min(inner.Y+inner.Height, bottom) - box.Y
	}
	if box.Height <= 0 {
		return vec4{}, false
	}
	isRTL := bar.ts.layoutDirection == LayoutDirectionRightToLeft
	onRight := (pos == TabIndicatorEnd) != isRTL
	x := (box.X - bar.bounds.X) / bar.zoom
	if onRight {
		x = (box.X+box.Width-bar.bounds.X)/bar.zoom - thickness
	}
	return vec4{x, thickness, (box.Y - bar.bounds.Y) / bar.zoom, box.Height / bar.zoom}, true
}

func (b *builder) paintTabIndicator(sc *scene.Scene, bar *node, opacity float32) {
	options := b.f.tabIndicators[bar.nodeBuild]
	target, ok := tabIndicatorTarget(bar, options)
	if !ok {
		return
	}
	value := target
	if prev := b.w.presented; prev != nil && b.motionMode == platform.MotionFull {
		value = b.stepTabIndicatorMotion(sc, bar, prev, options, target)
	}
	color := b.th.Accent
	if options.hasColor {
		color = options.color
	}
	sc.AddQuad(scene.Quad{Bounds: b.phys(tabIndicatorBox(bar, value)), Fill: toSceneColor(color, opacity),
		Radii: scene.UniformRadii(options.radius * bar.zoom * b.scale)})
}

func (b *builder) stepTabIndicatorMotion(sc *scene.Scene, bar *node, prev *frame, options tabIndicatorOptions, target vec4) vec4 {
	motion, active := prev.controlMotions[bar.id]
	old := prev.byID.get(bar.id)
	if old == nil || old.ts.layoutDirection != bar.ts.layoutDirection ||
		(!active && old == bar) || prev.tabIndicators[old.nodeBuild] != options {
		return target
	}
	from, found := tabIndicatorTarget(old, options)
	if !found || (!active && from == target) || !prev.onScreen(old) || !b.visibleDecoration(sc, bar.bounds) {
		return target
	}
	if !active {
		motion.geometry.snap(from, b.now)
	}
	tm := b.decorationTiming(&bar.style, b.th.durationMedium())
	value, st := motion.geometry.update(target, b.now, tm, layoutEps)
	if st == channelIdle {
		return value
	}
	sweep := tabIndicatorBox(bar, value).union(tabIndicatorBox(bar, target))
	if b.visibleDecoration(sc, sweep) {
		var wakeAt time.Time
		if st == channelDelayed {
			wakeAt = motion.geometry.start
		}
		b.keepControlMotion(bar.id, motion, st == channelMoving, wakeAt)
	}
	return value
}

// tabIndicatorBox maps a tabIndicatorTarget value to the bar's own space.
func tabIndicatorBox(bar *node, value vec4) Rect {
	k, d := bar.zoom, bar.scrollShift()
	return Rect{bar.bounds.X + value[0]*k + d.X, bar.bounds.Y + value[2]*k + d.Y, max(0, value[1]) * k, max(0, value[3]) * k}
}

func (b *builder) visibleDecoration(sc *scene.Scene, box Rect) bool {
	return !sc.CurrentClip().Intersect(b.phys(box)).Empty()
}
