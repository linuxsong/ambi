package ui

const formHorizontalBreakpoint float32 = 420

// FormLayout controls how Field elements inside a Form arrange their labels and controls.
type FormLayout uint8

const (
	// FormLayoutVertical stacks each field's label above its control (default).
	FormLayoutVertical FormLayout = iota
	// FormLayoutHorizontal places a fixed-width label beside its control,
	// falling back to vertical stacking in narrow containers.
	FormLayoutHorizontal
)

// FormElement is a semantic form container that publishes RoleForm, propagates
// Disabled, ReadOnly, Layout, and LabelWidth to descendant fields and inputs,
// and submits on unmodified Enter from single-line text inputs. Create it with Form().
type FormElement struct {
	base
	labelWidth    float32
	hasLabelWidth bool
	layout        FormLayout
	readOnly      bool
	onSubmit      func(cx *Cx)
	submitAction  ActionCall
	children      []Element
}

func (*FormElement) isElement() {}

// Form returns a semantic form container with the given ID.
// Call Label to expose the form as a landmark to assistive technologies.
func Form(id string) *FormElement {
	e := &FormElement{}
	e.id = id
	return e
}

// Label sets the form's accessible name. A non-empty label exposes RoleForm
// as an accessibility landmark.
func (e *FormElement) Label(label string) *FormElement {
	e.label, e.hasLabel = label, true
	return e
}

// Layout selects whether descendant Field elements stack vertically (default)
// or align in a two-column horizontal layout.
func (e *FormElement) Layout(layout FormLayout) *FormElement {
	if layout != FormLayoutHorizontal {
		layout = FormLayoutVertical
	}
	e.layout = layout
	return e
}

// LabelWidth sets the label column width in logical pixels for
// FormLayoutHorizontal (default 120). Non-positive or non-finite values fall
// back to the default width.
func (e *FormElement) LabelWidth(px float32) *FormElement {
	e.labelWidth = px
	e.hasLabelWidth = true
	return e
}

// Disabled disables every control in the form and prevents submission.
func (e *FormElement) Disabled(disabled bool) *FormElement {
	e.disabled = disabled
	return e
}

// ReadOnly makes every supported input control in the form read-only while
// keeping fields focusable and selectable.
func (e *FormElement) ReadOnly(readOnly bool) *FormElement {
	e.readOnly = readOnly
	return e
}

// OnSubmit runs fn when an unmodified Enter from a single-line input inside
// the form (excluding SearchField, multiline editors, buttons, and inputs
// with an open popup or their own submit handler) triggers implicit submission.
func (e *FormElement) OnSubmit(fn func(cx *Cx)) *FormElement {
	e.onSubmit = fn
	return e
}

// SubmitAction dispatches call when an unmodified Enter from a single-line
// input inside the form (excluding SearchField, multiline editors, buttons,
// and inputs with an open popup or their own submit handler) triggers implicit
// submission.
func (e *FormElement) SubmitAction(call ActionCall) *FormElement {
	e.submitAction = call
	return e
}

// Child appends child elements to the form; nil elements are skipped.
func (e *FormElement) Child(children ...Element) *FormElement {
	for _, c := range children {
		if c != nil && !isNilElement(c) {
			e.children = append(e.children, c)
		}
	}
	return e
}

type formLayoutState struct {
	narrow      bool
	relayoutGen uint64
	relayoutCnt uint8
}

type formLayoutTask struct {
	node    *node
	parent  *node
	storage *elemState
	inLayer bool
}

func formExplicitNarrow(s *Style) bool {
	if s.set[0]&sWidth != 0 && s.width.kind == lenPx && s.width.v < formHorizontalBreakpoint {
		return true
	}
	if s.set[0]&sMaxW != 0 && s.maxW.kind == lenPx && s.maxW.v < formHorizontalBreakpoint {
		return true
	}
	return false
}

func (b *builder) formInitialAvailWidth() float32 {
	if b.layoutAnchor != nil {
		return b.layerBounds().Width
	}
	if b.w != nil {
		return b.w.width
	}
	return formHorizontalBreakpoint
}

func (b *builder) buildForm(e *FormElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	d := &DivElement{base: e.base}
	d.role = RoleForm
	def := &Style{}
	def.Column().Gap(12)
	d.defaults = def
	d.children = e.children

	inLayer := b.layoutAnchor != nil
	formFullID := ""
	if e.id != "" {
		formFullID = joinID(scope, e.id)
	}
	if e.onSubmit != nil || e.submitAction != nil {
		onSubmit, submitAction := e.onSubmit, e.submitAction
		d.onKeyDown = func(cx *Cx, ev KeyEvent) bool {
			return handleFormKeyDown(cx, ev, formFullID, inLayer, onSubmit, submitAction)
		}
	}

	effLayout := e.layout
	var storage *elemState
	if effLayout == FormLayoutHorizontal {
		if formExplicitNarrow(&e.style) {
			effLayout = FormLayoutVertical
		} else if formFullID != "" {
			b.noViewReuse()
			storage = b.state(formFullID)
			fs, ok := storage.comp.(formLayoutState)
			if !ok {
				fs.narrow = b.formInitialAvailWidth() < formHorizontalBreakpoint
				storage.comp = fs
			}
			if fs.narrow {
				effLayout = FormLayoutVertical
			}
		} else if b.formInitialAvailWidth() < formHorizontalBreakpoint {
			effLayout = FormLayoutVertical
		}
	}

	labelW := defaultFormLabelWidth
	if e.hasLabelWidth && e.labelWidth > 0 && finite(e.labelWidth) {
		labelW = e.labelWidth
	}
	effReadOnly := b.formReadOnly() || e.readOnly

	prevCtx := b.ctx
	b.ctx = b.withFormContext(effLayout, labelW, effReadOnly)
	n := b.buildDiv(d, parent, owner, scope, ts, disabled)
	b.ctx = prevCtx

	if n == nil {
		return nil
	}
	if !n.hidden && e.submitAction != nil {
		b.mountActionCall(e.submitAction)
	}
	if storage != nil {
		s := b.fieldScratch()
		s.formLayouts = append(s.formLayouts, formLayoutTask{
			node:    n,
			parent:  parent,
			storage: storage,
			inLayer: b.layoutAnchor != nil,
		})
	}
	return n
}

func (b *builder) formLayoutCount() int {
	if b.fields == nil {
		return 0
	}
	return len(b.fields.formLayouts)
}

func (b *builder) truncateFormLayouts(start int) {
	if b.fields == nil || start >= len(b.fields.formLayouts) {
		return
	}
	clear(b.fields.formLayouts[start:])
	b.fields.formLayouts = b.fields.formLayouts[:start]
}

func (b *builder) measureFormLayouts(final bool) {
	b.measureFormLayoutsRange(0, final)
}

func (b *builder) measureFormLayoutsRange(start int, final bool) {
	if b.fields == nil || start >= len(b.fields.formLayouts) {
		return
	}
	for i := start; i < len(b.fields.formLayouts); i++ {
		task := b.fields.formLayouts[i]
		fn := task.node
		if fn == nil || fn.isHidden() || task.storage == nil {
			continue
		}
		st, ok := task.storage.comp.(formLayoutState)
		if !ok {
			continue
		}
		if st.relayoutGen != b.w.gen {
			st.relayoutGen = b.w.gen
			st.relayoutCnt = 0
		}
		availW := formAvailWidth(b, fn, task.parent, task.inLayer)
		wantNarrow := availW < formHorizontalBreakpoint
		if wantNarrow != st.narrow && st.relayoutCnt < 2 {
			st.narrow = wantNarrow
			st.relayoutCnt++
			task.storage.comp = st
			if final {
				b.w.markDirty()
			} else {
				b.relayout = true
			}
		}
	}
}

func formAvailWidth(b *builder, fn, parent *node, inLayer bool) float32 {
	if fn.style.set[0]&sWidth != 0 && fn.style.width.kind == lenPx && fn.style.width.v > 0 {
		return fn.style.width.v
	}
	if !inLayer {
		return rangeCalendarAvailWidth(b, fn, parent, 0)
	}
	avail := b.popupAvailableWidth()
	capped := avail
	chrome := fn.style.margin[1] + fn.style.margin[3]
	for cur := parent; cur != nil; cur = b.f.parent(cur) {
		chrome += cur.style.padding[1] + cur.style.padding[3] + cur.style.borderW[1] + cur.style.borderW[3]
		if cur.style.set[0]&sWidth != 0 && cur.style.width.kind == lenPx && cur.lid != 0 {
			capped = min(capped, max(0, b.tree.Layout(cur.lid).Size.Width-chrome))
		} else if cur.style.set[0]&sMaxW != 0 && cur.style.maxW.kind == lenPx {
			capped = min(capped, max(0, cur.style.maxW.v-chrome))
		}
		if cur.layer != nil {
			break
		}
		chrome += cur.style.margin[1] + cur.style.margin[3]
	}
	avail = min(capped, max(0, avail-chrome))
	if fn.style.set[0]&sMaxW != 0 && fn.style.maxW.kind == lenPx && fn.style.maxW.v < avail {
		avail = max(0, fn.style.maxW.v)
	}
	return avail
}

func isFormImplicitSubmitControl(n *node) bool {
	if n == nil || n.disabled || n.kind != kindTextField || n.tf == nil {
		return false
	}
	return !n.tf.multiline && n.tf.editor == nil && n.role != RoleSearchBox
}

// hasOpenPopupAboveNode reports whether an interactive (non-passThrough) layer
// sits above the top-level root subtree (main window or enclosing overlay
// layer) containing target.
func hasOpenPopupAboveNode(f *frame, target *node) bool {
	if f == nil || f.root == nil || target == nil {
		return false
	}
	top := f.enclosingLayer(target)
	if top == nil {
		top = target
		for p := f.parent(top); p != nil && p != f.root; p = f.parent(p) {
			top = p
		}
	}
	hostIdx := -1
	for i, c := range f.root.children {
		if c == top {
			hostIdx = i
			break
		}
	}
	if hostIdx < 0 {
		return false
	}
	for i := hostIdx + 1; i < len(f.root.children); i++ {
		c := f.root.children[i]
		if c.layer != nil && !c.layer.passThrough && !c.isHidden() {
			return true
		}
	}
	return false
}

func formContainsFocusInSameLayer(f *frame, fn *node, formFullID string, inLayer bool) bool {
	fnLayer := f.enclosingLayer(fn)
	if formFullID != "" {
		formNode := f.byID.get(formFullID)
		return formNode != nil && fnLayer == f.enclosingLayer(formNode)
	}
	if !inLayer {
		return fnLayer == nil
	}
	if fnLayer == nil {
		return false
	}
	for cur := fn; cur != nil; cur = f.parent(cur) {
		if cur.role == RoleForm && cur.onKeyDown != nil {
			return true
		}
		if cur == fnLayer {
			break
		}
	}
	return false
}

func handleFormKeyDown(cx *Cx, ev KeyEvent, formFullID string, inLayer bool, onSubmit func(cx *Cx), submitAction ActionCall) bool {
	if ev.Key != KeyEnter || ev.Mods != 0 || cx == nil || cx.w == nil || cx.w.composing || cx.w.presented == nil {
		return false
	}
	f := cx.w.presented
	fn := cx.w.focusedNode()
	if !isFormImplicitSubmitControl(fn) || !formContainsFocusInSameLayer(f, fn, formFullID, inLayer) || hasOpenPopupAboveNode(f, fn) {
		return false
	}
	if onSubmit != nil {
		onSubmit(cx)
	}
	if submitAction != nil {
		_ = cx.Dispatch(submitAction)
	}
	return true
}

// FocusFirstInvalid moves keyboard focus to the first invalid focusable control
// within the presented subtree of formID (a full ID, e.g. from cx.ID) and
// reports whether such a control was found.
func (cx *Cx) FocusFirstInvalid(formID string) bool {
	if cx == nil || cx.w == nil || cx.w.rechecking || cx.w.detached || cx.w.presented == nil || formID == "" {
		return false
	}
	f := cx.w.presented
	root := f.byID.get(formID)
	if root == nil || root.isHidden() || root.disabled || f.blocked(root) {
		return false
	}
	target := findFirstInvalidFocusable(f, root)
	if target == nil || target.id == "" {
		return false
	}
	cx.Focus(target.id)
	return true
}

func findFirstInvalidFocusable(f *frame, n *node) *node {
	if n == nil || n.isHidden() || n.disabled || f.blocked(n) {
		return nil
	}
	if n.attrs != nil && n.attrs.invalid {
		if target := focusableInvalidTarget(f, n); target != nil {
			return target
		}
	}
	for _, c := range n.children {
		if target := findFirstInvalidFocusable(f, c); target != nil {
			return target
		}
	}
	return nil
}

func focusableInvalidTarget(f *frame, n *node) *node {
	if n.takesFocus() && n.id != "" {
		return n
	}
	if n.sub&subFocus == 0 {
		return nil
	}
	var first *node
	f.eachFocusIn(n, rovingFilter{}, nil, func(m *node) bool {
		if m.id != "" {
			first = m
			return false
		}
		return true
	})
	return first
}
