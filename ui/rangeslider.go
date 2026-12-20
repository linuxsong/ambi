package ui

// RangeSliderElement picks a range of numbers with two thumbs. Create it with
// RangeSlider().
type RangeSliderElement struct {
	base
	start, end, min, max, step float32
	vertical                   bool
	startLabel, endLabel       string
	onChange                   func(cx *Cx, start, end float32)
	onChangeEnd                func(cx *Cx, start, end float32)
}

func (*RangeSliderElement) isElement() {}

// RangeSlider returns a horizontal slider (see Vertical) with two thumbs
// showing the range [start, end] in [min, max] (swapped if start > end).
// Like Slider it is controlled: handle OnChange and store both values.
//
//	ui.RangeSlider("price", v.low, v.high, 0, 1000).Step(10).Label("Price").
//		OnChange(func(cx *ui.Cx, start, end float32) { v.low, v.high = start, end })
//
// The thumbs (IDs "start" and "end" inside the range slider) are separate
// sliders in Tab order, each limited by the other: they may meet but not
// cross. A focused thumb follows arrow keys (Page Up/Down for tenths,
// Home/End go to its limits) and Agents set_value a number on it. A press
// on the track drags the nearest thumb; on thumbs that meet, the first
// move picks one (toward the minimum: start, toward the maximum: end).
// The default minimum is 60 on the track axis. Set Width (Height for a
// vertical slider) to override it, or MinWidth(0) (MinHeight(0) for a
// vertical slider) to let the parent size it below that minimum.
func RangeSlider(id string, start, end, min, max float32) *RangeSliderElement {
	return &RangeSliderElement{base: base{id: id}, start: start, end: end, min: min, max: max}
}

// Step snaps values to multiples of step above min (0: continuous, with
// arrow keys moving 1% of the range).
func (s *RangeSliderElement) Step(step float32) *RangeSliderElement {
	s.step = finiteOr(step, s.step)
	return s
}

// Vertical lays the range slider out from bottom (min) to top (max). The
// start thumb, below, stays first in Tab order.
func (s *RangeSliderElement) Vertical() *RangeSliderElement { s.vertical = true; return s }

// OnChange runs fn with the new range (start <= end) while the user drags
// or presses keys.
func (s *RangeSliderElement) OnChange(fn func(cx *Cx, start, end float32)) *RangeSliderElement {
	s.onChange = fn
	return s
}

// OnChangeEnd runs fn with the range when the user ends a change, as
// SliderElement.OnChangeEnd does: on release after pressing the range slider,
// and after each key press, Agent set_value or assistive-technology step on
// a thumb.
func (s *RangeSliderElement) OnChangeEnd(fn func(cx *Cx, start, end float32)) *RangeSliderElement {
	s.onChangeEnd = fn
	return s
}

// Disabled makes both thumbs non-interactive.
func (s *RangeSliderElement) Disabled(disabled bool) *RangeSliderElement {
	s.disabled = disabled
	return s
}

// Label sets the semantic label of the group holding the thumbs. It also
// begins the thumbs' default labels ("Price start", "Price end").
func (s *RangeSliderElement) Label(label string) *RangeSliderElement {
	s.label, s.hasLabel = label, true
	return s
}

// Invalid marks the range slider as having failed validation.
func (s *RangeSliderElement) Invalid(invalid bool) *RangeSliderElement {
	s.setInvalid(invalid)
	return s
}

// ThumbLabels sets the thumbs' semantic labels. An empty one keeps the
// default: "Start" or "End", after the Label if set.
func (s *RangeSliderElement) ThumbLabels(start, end string) *RangeSliderElement {
	s.startLabel, s.endLabel = start, end
	return s
}

// The thumb a range slider's pointer drag moves, kept in its elemState.thumb
// from press to release.
const (
	rangeThumbNone uint8 = iota
	rangeThumbStart
	rangeThumbEnd
	rangeThumbUndecided // pressed where both are equally near: the first move picks
)

// rangeThumbIDs are the IDs of the thumbs inside a range slider.
var rangeThumbIDs = [2]string{"start", "end"}

func snapRangeValue(v float32, i int, base [2]float32, lo, hi, step float32) float32 {
	if i == 0 {
		return snapSliderValue(v, lo, lo, base[1], step)
	}
	return snapSliderValue(v, lo, base[0], hi, step)
}

func (s *RangeSliderElement) rangeDragHandler(full string, drag *sliderDragState, cur [2]float32, lo, hi, fs, fe, knob float32) func(cx *Cx, e DragEvent) {
	return func(cx *Cx, e DragEvent) {
		st := cx.w.state(full)
		at, span, delta := sliderAxisWithKnob(e, s.vertical, cx.LayoutDirection(), knob)
		var dragState *sliderDragState
		var tok gestureToken
		var picked uint8
		switch e.Phase {
		case DragStart:
			tok = cx.w.interact.activeTokenFor(full)
			st.thumb = rangeThumbNone
			drag.token = tok
			drag.values = cur
			drag.onEndRange = s.onChangeEnd
			st.comp = drag
			cx.w.interact.bindSliderUnlock(tok, drag, true)
			if span > 0 && hi > lo {
				st.thumb = pickRangeThumbWithKnob(at, knob/2+fs*span, knob/2+fe*span, knob)
			}
			picked = st.thumb
			if picked == rangeThumbStart || picked == rangeThumbEnd {
				cx.w.setFocus(joinID(full, rangeThumbIDs[picked-rangeThumbStart]), false)
				if !canContinueControlGesture(cx.w, tok) {
					return
				}
			}
			dragState = drag
		case DragEnd:
			if upDrag, upThumb, upTok, ok := cx.w.interact.normalUpSlider(full); ok && upDrag == drag {
				dragState, picked, tok = upDrag, upThumb, upTok
			} else if st.comp == drag {
				dragState, picked, tok = drag, st.thumb, drag.token
				st.thumb = rangeThumbNone
				st.clearSliderDrag()
			} else {
				return
			}
			if !canContinueControlGesture(cx.w, tok) {
				return
			}
			if picked == rangeThumbUndecided && delta != 0 {
				picked = rangeThumbEnd
				if delta < 0 {
					picked = rangeThumbStart
				}
				cx.w.setFocus(joinID(full, rangeThumbIDs[picked-rangeThumbStart]), false)
				if !canContinueControlGesture(cx.w, tok) {
					return
				}
			}
		default:
			if st.comp != drag || !canContinueControlGesture(cx.w, drag.token) {
				return
			}
			dragState, tok = drag, drag.token
			dragState.onEndRange = s.onChangeEnd
			if st.thumb == rangeThumbUndecided && delta != 0 {
				st.thumb = rangeThumbEnd
				if delta < 0 {
					st.thumb = rangeThumbStart
				}
				cx.w.setFocus(joinID(full, rangeThumbIDs[st.thumb-rangeThumbStart]), false)
				if !canContinueControlGesture(cx.w, tok) {
					return
				}
			}
			picked = st.thumb
		}
		if e.Phase != DragStart {
			if picked == rangeThumbStart {
				dragState.values[1] = cur[1]
				if span <= 0 {
					dragState.values[0] = max(lo, min(cur[1], dragState.values[0]))
				}
			} else if picked == rangeThumbEnd {
				dragState.values[0] = cur[0]
				if span <= 0 {
					dragState.values[1] = min(hi, max(cur[0], dragState.values[1]))
				}
			} else {
				dragState.values = cur
			}
		}
		if (picked == rangeThumbStart || picked == rangeThumbEnd) && span > 0 {
			i := int(picked - rangeThumbStart)
			v := snapRangeValue(sliderPointerValueWithKnob(at, span, lo, hi, knob), i, dragState.values, lo, hi, s.step)
			if v != dragState.values[i] {
				dragState.values[i] = v
				if s.onChange != nil {
					s.onChange(cx, dragState.values[0], dragState.values[1])
				}
			}
		}
		if e.Phase == DragEnd {
			if !canContinueControlGesture(cx.w, tok) {
				return
			}
			final := dragState.values
			if s.onChangeEnd != nil {
				s.onChangeEnd(cx, final[0], final[1])
			}
		}
	}
}

// lowerRange builds the range slider.
func (s *RangeSliderElement) lowerRange(b *builder, scope string) *DivElement {
	if s.id == "" {
		b.errorf("RangeSlider under %q needs an ID", scope)
		return nil
	}
	th, full := b.th, joinID(scope, s.id)
	readOnly := b.formReadOnly()
	m := b.controlMetrics(&s.style)
	knobSize, crossSize := m.sliderKnob, m.sliderCross
	lo, hi := s.min, max(s.min, s.max)
	start := max(lo, min(hi, min(s.start, s.end)))
	end := max(lo, min(hi, max(s.start, s.end)))
	fs, fe := sliderFraction(start, lo, hi), sliderFraction(end, lo, hi)
	cur := [2]float32{start, end}
	set := func(cx *Cx, i int, v float32) {
		next := cur
		next[i] = snapRangeValue(v, i, cur, lo, hi, s.step)
		if next[i] != cur[i] && s.onChange != nil {
			s.onChange(cx, next[0], next[1])
		}
		if s.onChangeEnd != nil {
			s.onChangeEnd(cx, next[0], next[1])
		}
	}

	str := b.appStrings()
	labels := [2]string{s.startLabel, s.endLabel}
	if labels[0] == "" {
		labels[0] = str.RangeSliderStart(s.label)
	}
	if labels[1] == "" {
		labels[1] = str.RangeSliderEnd(s.label)
	}
	invalid := s.isInvalid()
	knobBorder, fillColor := th.BorderStrong, th.Accent
	if invalid {
		knobBorder, fillColor = th.Danger, th.Danger
	}
	orient := sliderOrient(s.vertical)
	thumb := func(i int, value, low, high float32) *DivElement {
		k := Div().ID(rangeThumbIDs[i]).Role(RoleSlider).Focusable().Label(labels[i]).
			Size(knobSize).Shrink(0).Radius(pillRadius).Background(th.Knob).Border(1, knobBorder).Shadow(shadowSmPreset)
		attrs := k.ownAttrs()
		attrs.orientation = orient
		k.slider = &sliderSpec{value: value, min: low, max: high, step: s.step, rangeThumb: true}
		if readOnly {
			attrs.semReadOnly = true
			return k
		}
		k.slider.set = func(cx *Cx, v float32, relative bool) {
			if relative {
				v = cur[i] + v*sliderStep(lo, hi, s.step)
			}
			set(cx, i, v)
		}
		if i == 0 {
			k.slider.onEndRange = s.onChangeEnd
		}
		k.onKeyDown = func(cx *Cx, e KeyEvent) bool {
			// Home and End reach the other thumb at most (APG multi-thumb slider).
			v, ok := sliderKey(e, cur[i], lo, hi, s.step, s.vertical, cx.LayoutDirection())
			if ok {
				set(cx, i, v)
			}
			return ok
		}
		return k
	}

	d := &DivElement{base: s.base}
	d.role = RoleGroup
	if readOnly {
		d.ownAttrs().semReadOnly = true
	}
	d.defaults = sliderStyleWithCross(s.vertical, crossSize, readOnly)
	d.defStates = stateStyles{
		disabled: []func(*Style){func(s *Style) { s.Opacity(0.5).Cursor(CursorDefault) }},
	}
	if !readOnly {
		drag := sliderDragFor(b, full, true)
		d.onDrag = s.rangeDragHandler(full, drag, cur, lo, hi, fs, fe, knobSize)
	}

	// As in Slider, a thumb's center is at its fraction of the length less
	// one knob: the end knob's negative margin toward the start lets the
	// knobs overlap when the values meet, so both follow the same mapping
	// as the pointer.
	startThumb, endThumb := thumb(0, start, lo, end), thumb(1, end, start, hi)
	if s.vertical {
		endThumb.MarginBottom(-knobSize)
	} else {
		endThumb.MarginStart(-knobSize)
	}
	d.children = []Element{
		sliderTrack(fs, th.Border, s.vertical).Radius(pillRadius),
		startThumb,
		sliderTrack(fe-fs, fillColor, s.vertical),
		endThumb,
		sliderTrack(1-fe, th.Border, s.vertical).Radius(pillRadius),
	}
	return d
}

// pickRangeThumb returns the thumb a press at x along the value axis
// drags, given the thumbs' centers: the nearer one, or by side when they
// meet and x is off their knob. Otherwise (on the knob of thumbs that meet, or halfway between
// them) the first move decides.
func pickRangeThumb(x, start, end float32) uint8 {
	return pickRangeThumbWithKnob(x, start, end, sliderKnob)
}

func pickRangeThumbWithKnob(x, start, end, knob float32) uint8 {
	ds, de := absDiff(x, start), absDiff(x, end)
	switch {
	case ds < de:
		return rangeThumbStart
	case de < ds:
		return rangeThumbEnd
	case x < start-knob/2:
		return rangeThumbStart
	case x > end+knob/2:
		return rangeThumbEnd
	}
	return rangeThumbUndecided
}
