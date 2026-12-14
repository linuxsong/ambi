package ui

// TextFrom creates a text element whose string content is read from src and
// updated locally when src notifies, without re-rendering enclosing Observed
// views or re-running sibling builders. A nil or typed-nil src creates an empty
// static text element.
func TextFrom(src Source[string]) *TextElement {
	e := &TextElement{}
	if isNilSource(src) {
		return e
	}
	e.sem = &semAttrs{textBind: &textBinding{el: e, src: src}}
	return e
}

// TextFunc creates a text element whose string content is computed by fn
// using the supplied FrameClock and updated locally when any observable source
// read inside fn changes. Passing a nil fn panics so the frame rolls back
// cleanly without losing the previous frame.
func TextFunc(fn func(at FrameClock) string) *TextElement {
	if fn == nil {
		panic("ui: TextFunc function is nil")
	}
	e := &TextElement{}
	e.sem = &semAttrs{textBind: &textBinding{el: e, fn: fn}}
	return e
}

// Observe creates an inline local observation boundary around build.
//
// Inside an Observed view (or a skipped Memo / Observed subtree), observable
// sources (Value, Derived, KeySelector) read during build invalidate and
// rebuild only this inline subtree along the path without re-rendering the
// enclosing view. When the enclosing view re-renders, a fresh closure runs
// again so captured Go variables stay current. Passing a nil build panics.
func Observe(build func(cx *Cx) Element) Element {
	if build == nil {
		panic("ui: Observe build function is nil")
	}
	return &observeEl{build: build}
}

// textBinding is the component boundary owned by TextFrom / TextFunc elements.
// Keeping it out of *TextElement's inline fields preserves static TextElement size.
type textBinding struct {
	el  *TextElement
	src Source[string]
	fn  func(FrameClock) string
}

func (*textBinding) isElement() {}
func (*textBinding) component() {}

func (tb *textBinding) Build(cx *Cx) Element {
	var text string
	if tb.src != nil {
		text = tb.src.readSource(cx)
	} else {
		text = tb.fn(cx)
	}
	return &resolvedTextEl{el: tb.el, text: text}
}

// resolvedTextEl carries the resolved string for tb.el without cloning the
// 696-byte TextElement or mutating tb.el in place.
type resolvedTextEl struct {
	el   *TextElement
	text string
}

func (*resolvedTextEl) isElement() {}

type observeEl struct {
	build func(cx *Cx) Element
}

func (*observeEl) isElement() {}
func (*observeEl) component() {}

func (o *observeEl) Build(cx *Cx) Element {
	return o.build(cx)
}

func hasNonTextBindSem(a *semAttrs) bool {
	c := *a
	c.textBind = nil
	return c != (semAttrs{})
}
