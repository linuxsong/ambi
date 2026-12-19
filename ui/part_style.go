package ui

import "slices"

// PartStyle customizes a named internal part of a built-in control.
// Nil callbacks leave framework defaults intact.
// Data and semantic states (Base, Checked, Selected, Highlighted) apply during
// lowering above defaults; interaction states (Hover, Active, Focus, Disabled)
// attach to stateStyles so transitions stay on the style-only restyle path.
type PartStyle struct {
	Base        func(*Style) // always applied to the part above framework defaults
	Selected    func(*Style) // applied when the part is semantically selected
	Highlighted func(*Style) // applied when keyboard or pointer highlight is on the part
	Checked     func(*Style) // applied when checked or mixed
	Hover       func(*Style) // attached to HoverStyle
	Active      func(*Style) // attached to ActiveStyle
	Focus       func(*Style) // attached to FocusStyle
	Disabled    func(*Style) // attached to DisabledStyle
}

type partStyleFlags uint8

const (
	partSelected partStyleFlags = 1 << iota
	partHighlighted
	partChecked
	partSkipHover
	partSkipDisabled
)

func (p PartStyle) isZero() bool {
	return p.Base == nil && p.Selected == nil && p.Highlighted == nil && p.Checked == nil &&
		p.Hover == nil && p.Active == nil && p.Focus == nil && p.Disabled == nil
}

// evalPartStyle evaluates fn on top of base, checking purity when w is active.
func evalPartStyle(w *windowRuntime, key string, base Style, fn func(*Style)) Style {
	if fn == nil {
		return base
	}
	if w == nil {
		s := base
		fn(&s)
		return s
	}
	return verifyPureValue(w, key, func() Style {
		s := base
		fn(&s)
		return s
	})
}

// preparePartStates builds shared interaction callback slices for ps once so
// repeated control items (such as tabs) do not allocate per item.
func preparePartStates(ps PartStyle, flags partStyleFlags) stateStyles {
	var st stateStyles
	if ps.Hover != nil && flags&partSkipHover == 0 {
		st.hover = []func(*Style){ps.Hover}
	}
	if ps.Active != nil {
		st.active = []func(*Style){ps.Active}
	}
	if ps.Focus != nil {
		st.focus = []func(*Style){ps.Focus}
	}
	if ps.Disabled != nil && flags&partSkipDisabled == 0 {
		st.disabled = []func(*Style){ps.Disabled}
	}
	return st
}

// preparedPartStyle holds evaluated build-time declarations and shared
// interaction callback slices for a control sub-part.
type preparedPartStyle struct {
	base   Style
	states stateStyles
}

func preparePartStyle(w *windowRuntime, key string, ps PartStyle, flags partStyleFlags) preparedPartStyle {
	if ps.isZero() {
		return preparedPartStyle{}
	}
	s := evalPartStyle(w, key, Style{}, ps.Base)
	if flags&partChecked != 0 {
		s = evalPartStyle(w, key+" checked", s, ps.Checked)
	}
	if flags&partSelected != 0 {
		s = evalPartStyle(w, key+" selected", s, ps.Selected)
	}
	if flags&partHighlighted != 0 {
		s = evalPartStyle(w, key+" highlighted", s, ps.Highlighted)
	}
	return preparedPartStyle{
		base:   s,
		states: preparePartStates(ps, flags),
	}
}

func appendStateSlice(dst, src []func(*Style)) []func(*Style) {
	if len(src) == 0 {
		return dst
	}
	if len(dst) == 0 {
		return slices.Clip(src)
	}
	return append(dst, src...)
}

func (p preparedPartStyle) applyTo(el *DivElement) {
	if p.base.set != ([2]uint64{}) {
		if el.style.set == ([2]uint64{}) {
			el.style = p.base
		} else {
			el.style.apply(&p.base)
		}
	}
	el.st.hover = appendStateSlice(el.st.hover, p.states.hover)
	el.st.active = appendStateSlice(el.st.active, p.states.active)
	el.st.focus = appendStateSlice(el.st.focus, p.states.focus)
	el.st.disabled = appendStateSlice(el.st.disabled, p.states.disabled)
}

// applyPartStyle evaluates ps in order Base -> Checked -> Selected -> Highlighted
// into el.style (above el.defaults) and attaches Hover/Active/Focus/Disabled
// onto el.st (above el.defStates).
func applyPartStyle(w *windowRuntime, key string, el *DivElement, ps PartStyle, flags partStyleFlags) {
	if ps.isZero() {
		return
	}
	preparePartStyle(w, key, ps, flags).applyTo(el)
}
