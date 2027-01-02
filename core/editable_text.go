package core

import (
	"math"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// LineLimitsKind selects single-line or multi-line layout for EditableText.
type LineLimitsKind uint8

const (
	// LineLimitsSingle renders EditableText on a single horizontally scrollable line.
	LineLimitsSingle LineLimitsKind = iota
	// LineLimitsMulti renders EditableText with soft wrapping and hard line breaks.
	LineLimitsMulti
)

// LineLimits configures the row behavior and height bounds of an EditableText.
type LineLimits struct {
	Kind    LineLimitsKind
	MinRows int
	MaxRows int
}

// SingleLine returns single-line limits.
func SingleLine() LineLimits {
	return LineLimits{Kind: LineLimitsSingle, MinRows: 1, MaxRows: 1}
}

// MultiLine returns multi-line limits clamped so minRows >= 1 and, when maxRows > 0,
// maxRows >= minRows.
func MultiLine(minRows, maxRows int) LineLimits {
	if minRows < 1 {
		minRows = 1
	}
	if maxRows > 0 && maxRows < minRows {
		maxRows = minRows
	}
	return LineLimits{Kind: LineLimitsMulti, MinRows: minRows, MaxRows: maxRows}
}

func (l LineLimits) isMulti() bool { return l.Kind == LineLimitsMulti }

// PasteEvent carries clipboard text delivered to EditableTextSpec.OnPaste and DivElement.OnPaste.
type PasteEvent struct {
	Text string
}

// EditEndEvent reports the end of a focused editing session.
// Changed reports whether the user edited the text during the ending focus session
// (programmatic mutations do not set Changed).
// Disabled reports that the session ended while the field (or an ancestor) was
// physically disabled (flagDisabled); controls that commit draft input on blur
// should discard/revert the draft rather than commit when Disabled is true.
type EditEndEvent struct {
	Changed  bool
	Disabled bool
}

// ControlledTextMode selects how EditableText synchronizes EditableTextSpec.Controlled
// into EditableTextSpec.State.
type ControlledTextMode uint8

const (
	// ControlledTextNone disables controlled synchronization (default zero value).
	ControlledTextNone ControlledTextMode = iota
	// ControlledTextStrict converges State to Controlled.Text on every frame whenever
	// State's text or strict-edit baseline diverges from Controlled.Text.
	ControlledTextStrict
	// ControlledTextExternal synchronizes Controlled.Text on initial controlled mount
	// (or state swap) and whenever Controlled.Text or Controlled.Epoch changes from
	// the last committed controlled snapshot, preserving intermediate user edits.
	ControlledTextExternal
)

// ControlledText declares controlled text synchronization for an EditableText.
// Its zero value leaves the field uncontrolled with zero overhead.
type ControlledText struct {
	Mode  ControlledTextMode
	Text  string
	Epoch uint64
}

// EditableTextSpec configures an EditableText element.
type EditableTextSpec struct {
	State             *TextFieldState
	LineLimits        LineLimits
	ReadOnly          bool
	AcceptsTab        bool
	Placeholder       string
	InputFilter       InputFilter
	ScrollController  *ScrollController
	OnScroll          func(cx *Cx, info ScrollInfo)
	ScrollChain       ScrollChainBehavior
	Secure            bool // Durable secret identity: gates Copy/Cut, IME, AX, Agent, Inspect.
	RevealText        bool // Visual-only plaintext echo while the field is effectively secure (via Spec.Secure or Semantics.Secure); ignored otherwise. Use Private() for remote screenshot masking.
	OnChange          func(cx *Cx, text string)
	OnSelectionChange func(cx *Cx, sel TextSelection)
	OnSubmit          func(cx *Cx)
	OnEditEnd         func(cx *Cx, ev EditEndEvent)
	OnPaste           func(cx *Cx, ev PasteEvent) bool
	Controlled        ControlledText
}

// EditableTextElement describes an editable text leaf node backed by *TextFieldState.
type EditableTextElement struct {
	spec      EditableTextSpec
	style     styleChain
	paint     *PaintBindings
	ref       *Ref
	id        string
	scopeID   string
	key       string
	hasKey    bool
	globalKey GlobalKey
	disabled  bool
	private   bool
	interact  *divInteract
}

func (*EditableTextElement) isElement() {}

func (e *EditableTextElement) isNilElem() bool { return e == nil }

// EditableText constructs an editable text element configured by spec.
func EditableText(spec EditableTextSpec) *EditableTextElement {
	return &EditableTextElement{spec: spec}
}

// Style appends immutable styles left-to-right onto e, skipping zero styles.
func (e *EditableTextElement) Style(styles ...Style) *EditableTextElement {
	if e == nil {
		return nil
	}
	for _, s := range styles {
		e.style.appendStyle(s)
	}
	return e
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (e *EditableTextElement) Paint(b PaintBindings) *EditableTextElement {
	if e == nil {
		return nil
	}
	if b.isEmpty() {
		e.paint = nil
		return e
	}
	cp := b
	e.paint = &cp
	return e
}

// Ref binds r to the reconciled NodeID of this element.
func (e *EditableTextElement) Ref(r *Ref) *EditableTextElement {
	if e == nil {
		return nil
	}
	e.ref = r
	return e
}

// ID sets the explicit external node ID of this element.
func (e *EditableTextElement) ID(id string) *EditableTextElement {
	if e == nil {
		return nil
	}
	e.id = id
	return e
}

// ScopeID establishes a descendant semantic path namespace on this element.
func (e *EditableTextElement) ScopeID(scope string) *EditableTextElement {
	if e == nil {
		return nil
	}
	e.scopeID = scope
	return e
}

// Key sets the explicit reconciliation key of this element.
func (e *EditableTextElement) Key(key string) *EditableTextElement {
	if e == nil {
		return nil
	}
	e.key = key
	e.hasKey = true
	return e
}

// GlobalKey sets the cross-parent migration key of this element.
func (e *EditableTextElement) GlobalKey(key GlobalKey) *EditableTextElement {
	if e == nil {
		return nil
	}
	e.globalKey = key
	return e
}

// Disabled marks this element as disabled.
func (e *EditableTextElement) Disabled(disabled bool) *EditableTextElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// Private marks this element as privacy-sensitive.
func (e *EditableTextElement) Private() *EditableTextElement {
	if e == nil {
		return nil
	}
	e.private = true
	return e
}

// OnKeyDown attaches a key-down handler invoked before built-in text editing keys.
func (e *EditableTextElement) OnKeyDown(fn KeyHandler) *EditableTextElement {
	if e == nil {
		return nil
	}
	if fn == nil {
		if e.interact != nil {
			e.interact.onKeyDown = nil
		}
		return e
	}
	if e.interact == nil {
		e.interact = &divInteract{}
	}
	e.interact.onKeyDown = fn
	return e
}

var (
	_ Element           = (*EditableTextElement)(nil)
	_ nilCheckable      = (*EditableTextElement)(nil)
	_ layout.SizingLeaf = (*editableLeaf)(nil)
)

type editableLayoutKey struct {
	scale      float32
	maxWidthPx float32
	rtl        bool
	multiLine  bool
	obscured   bool
	fontSize   float32
	lineHeight float32
	weight     Weight
	lang       langID
	family     familyID
	env        textLayoutEnvSig
}

type editableResolvedSig struct {
	state               *TextFieldState
	textRev             uint64
	sel                 TextSelection
	aff                 text.Affinity
	activeFocus         bool
	contentW            float32
	contentH            float32
	padBoxW             float32
	padBoxH             float32
	padV                float32
	scale               float32
	textAlign           Align
	rtl                 bool
	hidden              bool
	redacted            bool
	multiLine           bool
	obscured            bool
	hasPlaceholder      bool
	preeditActive       bool
	preeditRev          uint64
	preeditSelStart     int
	preeditSelEnd       int
	preeditHasSelection bool
	env                 textLayoutEnvSig
}

type editablePreeditLayout struct {
	doc              string
	baseRev          uint64
	baseSel          TextSelection
	preeditRev       uint64
	layoutKey        editableLayoutKey
	para             *text.Paragraph
	breakMap         []lineBreakEntry
	blocks           *text.Blocks
	committedScrollX float32
	frameScrollX     float32
}

// matchesBase reports whether pe was composed over state's current document and
// selection, which is what keeps its scroll offset and glyph geometry reusable.
func (pe *editablePreeditLayout) matchesBase(state *TextFieldState) bool {
	return pe != nil && state != nil && pe.baseRev == state.textRev && pe.baseSel == state.sel
}

func (pe *editablePreeditLayout) matches(state *TextFieldState, comp imeCompView, wantKey editableLayoutKey, multi bool) bool {
	if !comp.active || !pe.matchesBase(state) || pe.preeditRev != comp.rev || pe.layoutKey != wantKey {
		return false
	}
	if multi {
		return pe.blocks != nil
	}
	return pe.para != nil
}

type editablePreferredX struct {
	x        float32 // logical pixels (scale-independent across DPI changes)
	valid    bool
	textRev  uint64        // TextFieldState.textRev baseline
	sel      TextSelection // TextFieldState.sel baseline
	affinity text.Affinity // TextFieldState.affinity baseline
	env      textLayoutEnvSig
}

// editableCold stores editable layout caches and unpublished frame state.
type editableCold struct {
	state             *TextFieldState
	committedState    *TextFieldState
	spec              EditableTextSpec
	controlledTracked bool
	controlledState   *TextFieldState
	lastControlled    ControlledText
	strictBase        strictFrameBaseline
	proj              editableFrameProjection

	declaredSecure  bool
	publishedSecure bool // released only by commitEditableProjection
	obscured        bool
	secureGen       uint64 // advances on every declaredSecure change

	fontSize         float32
	lineHeight       float32
	weight           Weight
	textAlign        Align
	lang             langID
	family           familyID
	color            ResolvedColor
	selectionColor   ResolvedColor
	caretColor       ResolvedColor
	placeholderColor ResolvedColor
	redacted         bool
	textScaleFixed   bool

	para            *text.Paragraph
	placeholderPara *text.Paragraph
	blocks          *text.Blocks
	breakMap        []lineBreakEntry
	layoutTextRev   uint64
	layoutKey       editableLayoutKey
	placeholderKey  editableLayoutKey
	placeholderText string
	leaf            *editableLeaf
	preedit         *editablePreeditLayout

	// committedScrollX is published solely by commitEditableFrames (and reset
	// symmetrically when swapping state in reconcileEditableText).
	committedScrollX float32
	frameScrollX     float32
	preferredX       editablePreferredX
	resolved         bool
	resolvedSig      editableResolvedSig
}

// singleLineHitLayout selects the presented single-line layout of state's
// document: the resolved paragraph, or, between a composition commit and the
// next frame, the preedit layout that already shows the same text. It returns a
// nil paragraph when neither matches.
func (ec *editableCold) singleLineHitLayout(state *TextFieldState) (para *text.Paragraph, breakMap []lineBreakEntry, scrollX float32) {
	if ec.para != nil && len(ec.para.Lines) > 0 && ec.layoutTextRev == state.textRev {
		return ec.para, ec.breakMap, ec.committedScrollX
	}
	if pe := ec.preedit; pe != nil && pe.para != nil && len(pe.para.Lines) > 0 && pe.doc == state.text {
		return pe.para, pe.breakMap, pe.committedScrollX
	}
	return nil, nil, 0
}

func (ec *editableCold) effectiveMultiLine() bool {
	return ec != nil && ec.spec.LineLimits.isMulti()
}

func editableMultiLineScrollEligible(n *RenderNode) bool {
	return n != nil && n.kind == kindEditableText && n.flags&flagRedacted == 0 && n.editableCold().effectiveMultiLine()
}

func editableWrapWidthPx(contentW, scale float32) float32 {
	if !(contentW > 0) || !isFinite(contentW) || !(scale > 0) || !isFinite(scale) {
		return 1
	}
	return max(float32(math.Floor(float64(contentW)*float64(scale)+1e-4)), 1)
}

func (ec *editableCold) clearPreferredX() {
	ec.preferredX = editablePreferredX{}
}

func (ec *editableCold) activePreferredX() (float32, bool) {
	if !ec.preferredX.valid || ec.state == nil {
		return 0, false
	}
	if ec.preferredX.textRev != ec.state.textRev ||
		ec.preferredX.sel != ec.state.sel ||
		ec.preferredX.affinity != ec.state.affinity ||
		(ec.resolved && ec.preferredX.env != ec.resolvedSig.env) {
		ec.clearPreferredX()
		return 0, false
	}
	return ec.preferredX.x, true
}

func (ec *editableCold) setPreferredX(logicalX float32, env textLayoutEnvSig) {
	ec.preferredX = editablePreferredX{
		x:        logicalX,
		valid:    true,
		textRev:  ec.state.textRev,
		sel:      ec.state.sel,
		affinity: ec.state.affinity,
		env:      env,
	}
}

// candidateObscured is the obscured state of the frame being built.
func (ec *editableCold) candidateObscured() bool {
	return ec.declaredSecure && !ec.spec.RevealText
}

// protectedObscured is the obscured state after a frame failed before publish.
// A reveal declared without a secure declaration must not expose the field that
// is still on screen.
func (ec *editableCold) protectedObscured() bool {
	return (ec.declaredSecure || ec.publishedSecure) && !(ec.declaredSecure && ec.spec.RevealText)
}

func (ec *editableCold) setObscured(t *treeStore, n *RenderNode, want bool) {
	if ec.obscured == want {
		return
	}
	ec.obscured = want
	ec.invalidateObscuredVisualState(t, n)
}

func (ec *editableCold) invalidateObscuredVisualState(t *treeStore, n *RenderNode) {
	ec.clearLayoutCache()
	ec.resolved = false
	ec.resolvedSig = editableResolvedSig{}
	ec.clearPreferredX()
	t.editableNeedsResolve = true
	t.markDirty(n, dirtyLayout|dirtyPaint)
	if t.layout != nil && n.layoutID != invalidLayoutID {
		t.layout.MarkDirty(n.layoutID)
	}
	if !t.arena.isVerifyArena && t.win != nil {
		t.win.input.invalidateEditablePointerForNode(n.id)
	}
}

// syncSecureDeclaration settles the secure and obscured state of a reconciled
// node once its semantics and spec are current.
func (ec *editableCold) syncSecureDeclaration(t *treeStore, n *RenderNode) {
	nowDeclared := editableDeclaredSecure(n)
	if ec.declaredSecure == nowDeclared {
		ec.setObscured(t, n, ec.candidateObscured())
		return
	}
	ec.declaredSecure = nowDeclared
	ec.obscured = ec.candidateObscured()
	ec.secureGen++
	ec.invalidateObscuredVisualState(t, n)
	t.imeNeedsResolve = true
	t.markDirty(n, dirtyStyle|dirtySemantics|dirtySummary)
	if !t.arena.isVerifyArena && t.win != nil {
		t.win.invalidateIMEForNodeConfigChange(t, n.id)
		t.win.invalidateActiveEditPasteForNode(n.id)
	}
}

func (ec *editableCold) clearLayoutCache() {
	ec.para = nil
	ec.placeholderPara = nil
	ec.blocks = nil
	ec.breakMap = nil
	ec.preedit = nil
	ec.layoutTextRev = 0
	ec.layoutKey = editableLayoutKey{}
	ec.placeholderKey = editableLayoutKey{}
	ec.placeholderText = ""
}

func (ec *editableCold) buildTextStyle(scale float32, rtl bool, env textLayoutEnvSig) text.Style {
	scale = normalizeScale(scale)
	fontSize := effectiveNodeFontSize(ec.fontSize, env)
	var fam, lang string
	if ec.family != 0 {
		fam = ec.family.String()
	}
	if ec.lang != 0 {
		lang = ec.lang.String()
	}
	w := text.Weight(ec.weight)
	if w == 0 {
		w = text.WeightRegular
	}
	return text.Style{
		Size:                fontSize * scale,
		Weight:              w,
		Mono:                ec.family == monoGenericID && monoGenericID != 0,
		BoldText:            env.boldText,
		FallbackRightToLeft: rtl,
		Scale:               scale,
		Lang:                lang,
		Family:              fam,
	}
}

func (ec *editableCold) lineHeightPx(scale float32, env textLayoutEnvSig) float32 {
	if ec.lineHeight > 0 && isFinite(ec.lineHeight) {
		px := effectiveNodeFontSize(ec.fontSize, env) * ec.lineHeight * normalizeScale(scale)
		if isFinite(px) && px > 0 {
			return px
		}
	}
	return 0
}

func (ec *editableCold) logicalLineHeight(fonts *text.FontSystem, scale float32, rtl bool, env textLayoutEnvSig) float32 {
	scale = normalizeScale(scale)
	if lh := ec.lineHeightPx(scale, env); lh > 0 {
		return lh / scale
	}
	if fonts == nil {
		return effectiveNodeFontSize(ec.fontSize, env)
	}
	m := fonts.Metrics(ec.buildTextStyle(scale, rtl, env))
	return m.LineHeight / scale
}

func (ec *editableCold) metricsChanged(prev editableCold) bool {
	return ec.fontSize != prev.fontSize ||
		ec.lineHeight != prev.lineHeight ||
		ec.weight != prev.weight ||
		ec.textAlign != prev.textAlign ||
		ec.lang != prev.lang ||
		ec.family != prev.family ||
		ec.redacted != prev.redacted ||
		ec.textScaleFixed != prev.textScaleFixed
}

func (ec *editableCold) colorsChanged(prev editableCold) bool {
	return ec.color != prev.color ||
		ec.selectionColor != prev.selectionColor ||
		ec.caretColor != prev.caretColor ||
		ec.placeholderColor != prev.placeholderColor
}

func (ec *editableCold) makeLayoutKey(scale, maxWidthPx float32, rtl, multi bool, env textLayoutEnvSig) editableLayoutKey {
	return editableLayoutKey{
		scale:      scale,
		maxWidthPx: maxWidthPx,
		rtl:        rtl,
		multiLine:  multi,
		obscured:   ec.obscured,
		fontSize:   ec.fontSize,
		lineHeight: ec.lineHeight,
		weight:     ec.weight,
		lang:       ec.lang,
		family:     ec.family,
		env:        env,
	}
}

func (ec *editableCold) ensureSingleLineLayout(fonts *text.FontSystem, scale float32, rtl bool, env textLayoutEnvSig) *text.Paragraph {
	if fonts == nil || ec.state == nil {
		return nil
	}
	v := ec.frameDocView()
	scale = normalizeScale(scale)
	key := ec.makeLayoutKey(scale, 0, rtl, false, env)
	if ec.para != nil && ec.layoutTextRev == v.textRev && ec.layoutKey == key {
		return ec.para
	}
	proj, breakMap := projectSingleLine(v.text, ec.obscured)
	st := ec.buildTextStyle(scale, rtl, env)
	opt := text.LayoutOptions{
		MaxWidth:            0,
		Wrap:                false,
		NoHangTrailingSpace: true,
		LineHeight:          ec.lineHeightPx(scale, env),
	}
	ec.para = fonts.Layout(proj, st, opt)
	ec.blocks = nil
	ec.breakMap = breakMap
	ec.layoutTextRev = v.textRev
	ec.layoutKey = key
	ec.resolved = false
	return ec.para
}

func foldEditDiffs(diffs []editDiffEntry) (start, oldEnd, newEnd int) {
	start, oldEnd, newEnd = diffs[0].start, diffs[0].oldEnd, diffs[0].newEnd
	for _, d := range diffs[1:] {
		if d.start < start {
			start = d.start
		}
		if d.oldEnd > newEnd {
			oldEnd += d.oldEnd - newEnd
			newEnd = d.newEnd
		} else {
			newEnd += d.newEnd - d.oldEnd
		}
	}
	return start, oldEnd, newEnd
}

func (ec *editableCold) ensureMultiLineLayout(fonts *text.FontSystem, maxWidthPx, scale float32, rtl bool, env textLayoutEnvSig) *text.Blocks {
	if fonts == nil || ec.state == nil {
		return nil
	}
	v := ec.frameDocView()
	scale = normalizeScale(scale)
	if !(maxWidthPx > 0) || !isFinite(maxWidthPx) {
		maxWidthPx = 0
	}
	key := ec.makeLayoutKey(scale, maxWidthPx, rtl, true, env)
	if ec.blocks != nil && ec.layoutKey == key {
		if ec.layoutTextRev == v.textRev {
			return ec.blocks
		}
		if !v.projected {
			if diffs, count, ok := ec.state.diffsSince(ec.layoutTextRev); ok && count > 0 {
				start, oldEnd, newEnd := foldEditDiffs(diffs[:count])
				ec.blocks.Update(v.text, nil, start, oldEnd, newEnd)
				ec.layoutTextRev = v.textRev
				ec.resolved = false
				return ec.blocks
			}
		}
	}
	st := ec.buildTextStyle(scale, rtl, env)
	opt := text.LayoutOptions{
		MaxWidth:   maxWidthPx,
		Wrap:       true,
		LineHeight: ec.lineHeightPx(scale, env),
	}
	if ec.blocks != nil {
		ec.blocks.Reset(v.text, nil, st, opt)
	} else {
		ec.blocks = fonts.NewBlocks(v.text, nil, st, opt)
	}
	ec.para = nil
	ec.breakMap = nil
	ec.layoutTextRev = v.textRev
	ec.layoutKey = key
	ec.resolved = false
	return ec.blocks
}

func (ec *editableCold) ensurePlaceholderLayout(fonts *text.FontSystem, maxWidthPx, scale float32, rtl, preeditActive bool, env textLayoutEnvSig) *text.Paragraph {
	if fonts == nil || ec.state == nil || ec.frameDocView().text != "" || preeditActive || ec.spec.Placeholder == "" {
		ec.placeholderPara = nil
		ec.placeholderText = ""
		ec.placeholderKey = editableLayoutKey{}
		return nil
	}
	scale = normalizeScale(scale)
	multi := ec.effectiveMultiLine()
	if !multi {
		maxWidthPx = 0
	}
	key := ec.makeLayoutKey(scale, maxWidthPx, rtl, multi, env)
	if ec.placeholderPara != nil && ec.placeholderText == ec.spec.Placeholder && ec.placeholderKey == key {
		return ec.placeholderPara
	}
	st := ec.buildTextStyle(scale, rtl, env)
	opt := text.LayoutOptions{
		MaxWidth:   maxWidthPx,
		Wrap:       multi,
		LineHeight: ec.lineHeightPx(scale, env),
	}
	ec.placeholderPara = fonts.Layout(ec.spec.Placeholder, st, opt)
	ec.placeholderText = ec.spec.Placeholder
	ec.placeholderKey = key
	return ec.placeholderPara
}

type editableLeaf struct {
	pipeline *framePipeline
	nodeID   NodeID
}

func (l *editableLeaf) Sizing() layout.LeafSizing {
	return layout.LeafSizingHeightForWidth
}

func (n *RenderNode) editableCold() *editableCold {
	if n == nil || n.cold == nil {
		return nil
	}
	return n.cold.editable
}

func (p *framePipeline) hasEditableNodes() bool {
	return p != nil && p.tree != nil && p.tree.editableNodeCount > 0
}

func (l *editableLeaf) Measure(known layout.Size[float32], available layout.Size[layout.AvailableSpace]) layout.Size[float32] {
	if l == nil || l.pipeline == nil || l.pipeline.tree == nil || l.pipeline.fonts == nil {
		return layout.Size[float32]{}
	}
	n := l.pipeline.tree.arena.resolve(l.nodeID)
	ec := n.editableCold()
	if ec == nil {
		return layout.Size[float32]{}
	}
	app := l.pipeline.tree.app
	trackPhase := l.pipeline.shouldTrackPhase()
	var prevPhase framePhase
	if trackPhase {
		prevPhase = app.phase
		app.phase = phaseMeasure
	}
	defer func() {
		r := recover()
		if trackPhase {
			app.phase = prevPhase
			app.exitDeferralScope(r == nil)
		}
		if r != nil {
			if isUncatchablePanic(r) {
				panic(r)
			}
			panic(phaseErrorPanic{nodeID: l.nodeID, err: recoveredToError(r)})
		}
	}()
	if ec.redacted || ec.state == nil {
		var w, h float32
		if isKnownDim(known.Width) {
			w = known.Width
		}
		if isKnownDim(known.Height) {
			h = known.Height
		}
		return layout.Size[float32]{Width: w, Height: h}
	}
	if isKnownDim(known.Width) && isKnownDim(known.Height) {
		return layout.Size[float32]{Width: known.Width, Height: known.Height}
	}
	scale := normalizeScale(l.pipeline.layoutScale)
	rtl := n.effectiveLayoutDir() == LayoutDirectionRightToLeft
	if ec.spec.LineLimits.isMulti() {
		return l.measureMultiLine(ec, known, available, scale, rtl)
	}
	return l.measureSingleLine(ec, known, scale, rtl)
}

func isKnownDim(v float32) bool {
	return !math.IsNaN(float64(v)) && isFinite(v) && v >= 0
}

func (l *editableLeaf) measureSingleLine(ec *editableCold, known layout.Size[float32], scale float32, rtl bool) layout.Size[float32] {
	env := l.pipeline.textLayoutEnv(ec.textScaleFixed)
	para := ec.ensureSingleLineLayout(l.pipeline.fonts, scale, rtl, env)
	lineH := ec.logicalLineHeight(l.pipeline.fonts, scale, rtl, env)
	var w, h float32
	if para != nil {
		w = float32(math.Ceil(float64(para.Width / scale)))
		h = float32(math.Ceil(float64(para.Height / scale)))
	}
	if ec.frameDocView().text == "" {
		w = 0
		if h == 0 {
			h = float32(math.Ceil(float64(lineH)))
		}
	} else {
		w += 1
	}
	if isKnownDim(known.Width) {
		w = known.Width
	}
	if isKnownDim(known.Height) {
		h = known.Height
	}
	return layout.Size[float32]{Width: w, Height: h}
}

func resolveEditableMultiWidthPx(knownW float32, availW layout.AvailableSpace, scale float32) float32 {
	if isKnownDim(knownW) {
		return editableWrapWidthPx(knownW, scale)
	}
	switch availW.Kind {
	case layout.AvailableDefinite:
		return editableWrapWidthPx(availW.Value, scale)
	case layout.AvailableMinContent:
		return 1
	default:
		return 0
	}
}

func (l *editableLeaf) measureMultiLine(ec *editableCold, known layout.Size[float32], available layout.Size[layout.AvailableSpace], scale float32, rtl bool) layout.Size[float32] {
	env := l.pipeline.textLayoutEnv(ec.textScaleFixed)
	maxWidthPx := resolveEditableMultiWidthPx(known.Width, available.Width, scale)
	blocks := ec.ensureMultiLineLayout(l.pipeline.fonts, maxWidthPx, scale, rtl, env)
	lineH := ec.logicalLineHeight(l.pipeline.fonts, scale, rtl, env)
	rows := 1
	var w float32
	if blocks != nil {
		w = float32(math.Ceil(float64(blocks.Width() / scale)))
		rows = blocks.LineCount()
		if _, _, virtual := blocks.LineOf(len(ec.frameDocView().text), text.AffinityStrong); virtual {
			rows++
		}
		if blh := blocks.LineHeight(); blh > 0 {
			lineH = blh / scale
		}
	}
	minRows := max(ec.spec.LineLimits.MinRows, 1)
	if rows < minRows {
		rows = minRows
	}
	if maxRows := ec.spec.LineLimits.MaxRows; maxRows > 0 && rows > maxRows {
		rows = maxRows
	}
	h := float32(math.Ceil(float64(float32(rows) * lineH)))
	if isKnownDim(known.Width) {
		w = known.Width
	}
	if isKnownDim(known.Height) {
		h = known.Height
	}
	return layout.Size[float32]{Width: w, Height: h}
}

func (l *editableLeaf) Baselines(content layout.Size[float32]) layout.LeafBaselines {
	if l == nil || l.pipeline == nil || l.pipeline.tree == nil || l.pipeline.fonts == nil {
		return layout.LeafBaselines{}
	}
	n := l.pipeline.tree.arena.resolve(l.nodeID)
	ec := n.editableCold()
	if ec == nil || ec.redacted || ec.state == nil {
		return layout.LeafBaselines{}
	}
	scale := normalizeScale(l.pipeline.layoutScale)
	rtl := n.effectiveLayoutDir() == LayoutDirectionRightToLeft
	env := l.pipeline.textLayoutEnv(ec.textScaleFixed)
	// Compute strut baseline live (matching internal/text/layout.go) instead of
	// reading mutable cached layouts that may come from a different scale/frame.
	m := l.pipeline.fonts.Metrics(ec.buildTextStyle(scale, rtl, env))
	lh := ec.lineHeightPx(scale, env)
	if lh <= 0 {
		lh = m.LineHeight
	}
	if !(lh > 0) || !isFinite(lh) {
		return layout.LeafBaselines{}
	}
	b := ((lh-(m.Ascent+m.Descent))/2 + m.Ascent) / scale
	if !(b > 0) || !isFinite(b) {
		return layout.LeafBaselines{}
	}
	if b > content.Height && content.Height > 0 {
		b = content.Height
	}
	return layout.LeafBaselines{First: b, Last: b, HasFirst: true, HasLast: true}
}

func (p *framePipeline) ensureEditableLeaf(n *RenderNode) layout.SizingLeaf {
	if n.cold != nil && n.cold.editable != nil && n.cold.editable.leaf != nil {
		return n.cold.editable.leaf
	}
	leaf := &editableLeaf{pipeline: p, nodeID: n.id}
	if n.cold != nil && n.cold.editable != nil {
		n.cold.editable.leaf = leaf
	}
	return leaf
}

func (p *framePipeline) windowActive() bool {
	if p == nil || p.tree == nil {
		return true
	}
	if p.verifyOnly {
		return p.tree.verifyWindowActive
	}
	if p.win != nil {
		return p.win.active
	}
	return true
}

func editablePaddingAndContentRect(n *RenderNode) (padBox, contentRect Rect, pad [4]float32) {
	rs, _ := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	pad = resolvedPadding(rs, dir)
	border := resolvedBorderWidths(rs, dir)
	padBox = paddingBoxRect(n.bounds, border)
	contentRect = Rect{
		X:      padBox.X + pad[3],
		Y:      padBox.Y + pad[0],
		Width:  max(0, padBox.Width-pad[3]-pad[1]),
		Height: max(0, padBox.Height-pad[0]-pad[2]),
	}
	return padBox, contentRect, pad
}

func editableContentRect(n *RenderNode) Rect {
	_, contentRect, _ := editablePaddingAndContentRect(n)
	return contentRect
}

func clampF32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func computeSingleLineScrollX(
	line *text.Line,
	projFocus int,
	aff text.Affinity,
	baseScroll float32,
	contentRect Rect,
	scale float32,
	textAlign Align,
	activeFocus, hidden, redacted bool,
) (originX, frameScrollX float32) {
	contentW := max(contentRect.Width, 0)
	caretX := line.CaretXAffinity(projFocus, aff) / scale
	extentMin := min(0, line.InkLeft/scale)
	extentMax := max(line.Width/scale, line.InkRight/scale)
	textW := extentMax - extentMin
	availForText := max(0, contentW-1)
	if textW <= availForText {
		alignOff := alignedLineOffsetX(availForText, textW, textAlign, line.RightToLeft)
		return contentRect.X + alignOff - extentMin, 0
	}
	if !activeFocus || hidden || redacted {
		if line.RightToLeft {
			return contentRect.X + contentW - extentMax, 0
		}
		return contentRect.X - extentMin, 0
	}
	caretPos := caretX - extentMin
	maxScroll := textW - availForText
	scroll := baseScroll
	if contentW <= 1 {
		scroll = clampF32(caretPos, 0, maxScroll)
	} else {
		if caretPos-scroll < 0 {
			scroll = caretPos
		}
		if caretPos-scroll+1 > contentW {
			scroll = caretPos + 1 - contentW
		}
		scroll = clampF32(scroll, 0, maxScroll)
	}
	return contentRect.X - extentMin - scroll, scroll
}

// singleLineMaxScrollX returns the largest scroll computeSingleLineScrollX can
// settle on for line in a field contentW logical pixels wide.
func singleLineMaxScrollX(line *text.Line, contentW, scale float32) float32 {
	textW := max(line.Width/scale, line.InkRight/scale) - min(0, line.InkLeft/scale)
	return max(0, textW-max(0, contentW-1))
}

func singleLineOriginX(line *text.Line, contentRect Rect, scale float32, textAlign Align, focused bool, frameScrollX float32) float32 {
	contentW := max(contentRect.Width, 0)
	extentMin := min(0, line.InkLeft/scale)
	extentMax := max(line.Width/scale, line.InkRight/scale)
	textW := extentMax - extentMin
	availForText := max(0, contentW-1)
	if textW <= availForText {
		alignOff := alignedLineOffsetX(availForText, textW, textAlign, line.RightToLeft)
		return contentRect.X + alignOff - extentMin
	}
	if !focused {
		if line.RightToLeft {
			return contentRect.X + contentW - extentMax
		}
		return contentRect.X - extentMin
	}
	return contentRect.X - extentMin - frameScrollX
}

func (p *framePipeline) resolveEditableLayer(scopeRoot *RenderNode, layerID NodeID) {
	if layerID.Valid() {
		p.resolveEditableOverlayChildren(scopeRoot, p.tree.presentedScale)
		return
	}
	p.resolveEditableInSubtree(scopeRoot, p.tree.presentedScale)
}

func (p *framePipeline) resolveEditableOverlayChildren(ovNode *RenderNode, scale float32) {
	if !p.hasEditableNodes() || ovNode == nil || ovNode.flags&flagDead != 0 {
		return
	}
	scale = normalizeScale(scale)
	for _, ch := range ovNode.children {
		p.resolveEditableInSubtree(ch, scale)
	}
}

func (p *framePipeline) resolveEditableOverlay(ovNode *RenderNode, scale float32) {
	if !p.hasEditableNodes() || ovNode == nil || ovNode.flags&flagDead != 0 {
		return
	}
	ov := ovNode.overlayCold()
	if ov == nil || ov.state != overlayActive {
		return
	}
	p.resolveEditableOverlayChildren(ovNode, scale)
}

func (p *framePipeline) resolveEditableOverlays(scale float32) {
	if !p.hasEditableNodes() || len(p.tree.overlays) == 0 {
		return
	}
	scale = normalizeScale(scale)
	for _, ovID := range p.tree.overlays {
		p.resolveEditableOverlay(p.tree.arena.resolve(ovID), scale)
	}
}

func (p *framePipeline) resolveEditableInSubtree(n *RenderNode, scale float32) {
	if !p.hasEditableNodes() {
		return
	}
	if n.skipMainLayer() {
		return
	}
	if n.kind == kindEditableText {
		p.resolveSingleEditable(n, scale)
		return
	}
	for _, ch := range n.children {
		p.resolveEditableInSubtree(ch, scale)
	}
}

func (p *framePipeline) composingNodeID() NodeID {
	if p.verifyOnly {
		return p.tree.verifyIME.nodeID
	}
	if p.win == nil {
		return 0
	}
	return p.win.ime.comp.nodeID
}

// resolveComposingEditable re-resolves the composing node when overlay
// processing changed whether it may show its preedit: layers resolve their
// editables before publishOverlayOrder settles activeModalID and ownership, so
// a modal opened this frame is only visible to canReceiveFocus from here on. The
// overlay layers are already settled, so the dirt this adds to one is settled here.
func (p *framePipeline) resolveComposingEditable(root *RenderNode, st *presentRestartState) {
	if !p.hasEditableNodes() {
		return
	}
	n := p.tree.arena.resolve(p.composingNodeID())
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	ec := n.editableCold()
	if ec == nil || !ec.resolved || ec.resolvedSig.preeditActive == p.activeIMEView(n).active {
		return
	}
	p.resolveSingleEditable(n, st.scale)
	p.render.visualStale = true
	if p.settleOverlayEditableReveal(st, n) {
		clearOverlaySubDirty(root)
		p.restorePendingOverlayPostLayoutSubDirty()
	}
}

func (p *framePipeline) resolveSingleEditable(n *RenderNode, scale float32) {
	ec := n.editableCold()
	if ec == nil {
		return
	}
	hidden := n.flags&flagHidden != 0
	if hidden || ec.redacted || ec.state == nil {
		ec.clearLayoutCache()
		ec.frameScrollX = 0
		ec.resolved = false
		ec.resolvedSig = editableResolvedSig{}
		return
	}
	v := ec.frameDocView()
	scale = normalizeScale(scale)
	padBox, contentRect, pad := editablePaddingAndContentRect(n)
	rtl := n.effectiveLayoutDir() == LayoutDirectionRightToLeft
	focused := n.flags&flagHasFocus != 0
	activeFocus := focused && p.windowActive()
	multi := ec.effectiveMultiLine()
	comp := p.activeIMEView(n)
	preeditActive := comp.active
	hasPlaceholder := v.text == "" && !preeditActive && ec.spec.Placeholder != ""
	maxWidthPx := float32(0)
	if multi {
		maxWidthPx = editableWrapWidthPx(contentRect.Width, scale)
	}
	env := p.textLayoutEnv(ec.textScaleFixed)
	if ec.preferredX.valid && ec.preferredX.env != env {
		ec.clearPreferredX()
	}
	wantKey := ec.makeLayoutKey(scale, maxWidthPx, rtl, multi, env)
	sig := editableResolvedSig{
		state:               ec.state,
		textRev:             v.textRev,
		sel:                 v.sel,
		aff:                 v.aff,
		activeFocus:         activeFocus,
		contentW:            contentRect.Width,
		contentH:            contentRect.Height,
		padBoxW:             padBox.Width,
		padBoxH:             padBox.Height,
		padV:                pad[0] + pad[2],
		scale:               scale,
		textAlign:           ec.textAlign,
		rtl:                 rtl,
		hidden:              hidden,
		redacted:            ec.redacted,
		multiLine:           multi,
		obscured:            ec.obscured,
		hasPlaceholder:      hasPlaceholder,
		preeditActive:       preeditActive,
		preeditRev:          comp.rev,
		preeditSelStart:     comp.selStart,
		preeditSelEnd:       comp.selEnd,
		preeditHasSelection: comp.hasSelection,
		env:                 env,
	}
	layoutFresh := ec.layoutTextRev == v.textRev && ec.layoutKey == wantKey &&
		((multi && ec.blocks != nil) || (!multi && ec.para != nil))
	placeholderFresh := (!hasPlaceholder && ec.placeholderPara == nil) ||
		(hasPlaceholder && ec.placeholderPara != nil && ec.placeholderText == ec.spec.Placeholder && ec.placeholderKey == wantKey)
	preeditFresh := (!preeditActive && ec.preedit == nil) ||
		(preeditActive && ec.preedit.matches(ec.state, comp, wantKey, multi))
	scrollFresh := !multi || n.flags&flagScrollable == 0 ||
		(n.scrollCold() != nil && n.scrollCold().hasPrevMax && n.scrollCold().prevScale == scale)
	if ec.resolved && ec.resolvedSig == sig && layoutFresh && placeholderFresh && preeditFresh && scrollFresh {
		return
	}
	if ec.resolved && ec.resolvedSig.preeditActive != preeditActive {
		p.tree.markDirty(n, dirtyPaint)
	}
	if multi {
		ec.ensureMultiLineLayout(p.fonts, maxWidthPx, scale, rtl, env)
		ec.frameScrollX = 0
		if preeditActive {
			p.resolveMultiLinePreedit(ec, comp, wantKey, maxWidthPx, scale, rtl, env)
		} else {
			ec.preedit = nil
		}
		if n.flags&flagScrollable != 0 {
			p.syncPlacedEditableScrollMetrics(n, scale)
		}
	} else {
		p.resolveSingleLineEditable(ec, comp, wantKey, contentRect, scale, rtl, activeFocus, hidden, env)
	}
	ec.ensurePlaceholderLayout(p.fonts, maxWidthPx, scale, rtl, preeditActive, env)
	ec.resolved = true
	ec.resolvedSig = sig
}

func (p *framePipeline) resolveSingleLineEditable(
	ec *editableCold,
	comp imeCompView,
	wantKey editableLayoutKey,
	contentRect Rect,
	scale float32,
	rtl, activeFocus, hidden bool,
	env textLayoutEnvSig,
) {
	v := ec.frameDocView()
	para := ec.ensureSingleLineLayout(p.fonts, scale, rtl, env)
	if !comp.active {
		ec.preedit = nil
		if para != nil && len(para.Lines) > 0 {
			projFocus := origToProjOffset(v.sel.Focus, ec.breakMap)
			_, ec.frameScrollX = computeSingleLineScrollX(
				&para.Lines[0],
				projFocus,
				v.aff,
				ec.committedScrollX,
				contentRect,
				scale,
				ec.textAlign,
				activeFocus,
				hidden,
				ec.redacted,
			)
		} else {
			ec.frameScrollX = 0
		}
		return
	}
	if p.fonts == nil {
		return
	}
	// Preserve committed frameScrollX untouched while computing preedit scroll independently.
	ec.frameScrollX = ec.committedScrollX
	pe := ec.preedit
	if pe == nil {
		pe = &editablePreeditLayout{}
		ec.preedit = pe
	}
	if !pe.matchesBase(ec.state) {
		pe.committedScrollX = ec.committedScrollX
	}
	if !pe.matches(ec.state, comp, wantKey, false) {
		doc := composeIMEText(v.text, v.sel, comp.text)
		proj, bm := projectSingleLine(doc, ec.obscured)
		st := ec.buildTextStyle(scale, rtl, env)
		opt := text.LayoutOptions{
			MaxWidth:            0,
			Wrap:                false,
			NoHangTrailingSpace: true,
			LineHeight:          ec.lineHeightPx(scale, env),
		}
		pe.doc = doc
		pe.baseRev = v.textRev
		pe.baseSel = v.sel
		pe.preeditRev = comp.rev
		pe.layoutKey = wantKey
		pe.para = p.fonts.Layout(proj, st, opt)
		pe.breakMap = bm
		pe.blocks = nil
	}
	if pe.para != nil && len(pe.para.Lines) > 0 {
		caretOff := v.sel.Range().Start + comp.selEnd
		projFocus := origToProjOffset(caretOff, pe.breakMap)
		_, pe.frameScrollX = computeSingleLineScrollX(
			&pe.para.Lines[0],
			projFocus,
			text.AffinityStrong,
			pe.committedScrollX,
			contentRect,
			scale,
			ec.textAlign,
			activeFocus,
			hidden,
			ec.redacted,
		)
	} else {
		pe.frameScrollX = 0
	}
}

func (p *framePipeline) resolveMultiLinePreedit(
	ec *editableCold,
	comp imeCompView,
	wantKey editableLayoutKey,
	maxWidthPx, scale float32,
	rtl bool,
	env textLayoutEnvSig,
) {
	if p.fonts == nil {
		return
	}
	doc := composeIMEText(ec.state.text, ec.state.sel, comp.text)
	rng := ec.state.sel.Range()
	pe := ec.preedit
	if pe.matchesBase(ec.state) && pe.layoutKey == wantKey && pe.blocks != nil {
		if pe.preeditRev == comp.rev {
			return
		}
		oldPreeditLen := len(pe.doc) - (len(ec.state.text) - (rng.End - rng.Start))
		if oldPreeditLen >= 0 && rng.Start+oldPreeditLen <= len(pe.doc) {
			pe.blocks.Update(doc, nil, rng.Start, rng.Start+oldPreeditLen, rng.Start+len(comp.text))
			pe.doc = doc
			pe.preeditRev = comp.rev
			return
		}
	}
	var blocks *text.Blocks
	if ec.blocks != nil && ec.layoutTextRev == ec.state.textRev && ec.layoutKey == wantKey {
		blocks = ec.blocks.Clone()
		blocks.Update(doc, nil, rng.Start, rng.End, rng.Start+len(comp.text))
	} else {
		st := ec.buildTextStyle(scale, rtl, env)
		opt := text.LayoutOptions{
			MaxWidth:   maxWidthPx,
			Wrap:       true,
			LineHeight: ec.lineHeightPx(scale, env),
		}
		blocks = p.fonts.NewBlocks(doc, nil, st, opt)
	}
	ec.preedit = &editablePreeditLayout{
		doc:        doc,
		baseRev:    ec.state.textRev,
		baseSel:    ec.state.sel,
		preeditRev: comp.rev,
		layoutKey:  wantKey,
		blocks:     blocks,
	}
}

// commitEditableFrames is the sole publisher of editableCold.committedScrollX
// and clears treeStore.editableNeedsResolve unconditionally on non-verify frames.
func (p *framePipeline) commitEditableFrames(skipPaint bool) {
	if p == nil || p.verifyOnly || p.tree == nil {
		return
	}
	p.tree.editableNeedsResolve = false
	if len(p.tree.textFieldHosts) == 0 {
		return
	}
	for _, entry := range p.tree.textFieldHosts {
		n := p.tree.arena.resolve(entry.nodeID)
		if n == nil || n.flags&flagDead != 0 || n.cold == nil || n.cold.editable == nil {
			continue
		}
		ec := n.cold.editable
		p.commitEditableProjection(ec, entry, skipPaint)
		ec.committedScrollX = ec.frameScrollX
		if ec.preedit != nil {
			ec.preedit.committedScrollX = ec.preedit.frameScrollX
		}
	}
}

func (p *framePipeline) syncEditableStyle(n *RenderNode, rs *resolvedStyle, ctx inheritedStyleCtx, effMask inheritedDirtyMask, dirChanged bool) {
	if n.cold == nil || n.cold.editable == nil {
		return
	}
	ec := n.cold.editable
	prev := *ec
	ec.fontSize = ctx.fontSize
	ec.lineHeight = ctx.lineHeight
	ec.weight = ctx.weight
	ec.textAlign = ctx.textAlign
	ec.lang = ctx.lang
	ec.family = ctx.family
	ec.textScaleFixed = ctx.textScaleFixed
	ec.color = ctx.textColor.Resolve(ctx.theme)
	ec.caretColor = ec.color
	ec.placeholderColor = ColorTextMuted.Resolve(ctx.theme)
	selColor := ColorSelection.Resolve(ctx.theme)
	if n.flags&flagHasFocus == 0 || !p.windowActive() {
		selColor = ColorSelectionInactive.Resolve(ctx.theme)
	}
	ec.selectionColor = selColor
	ec.redacted = n.flags&flagRedacted != 0
	_ = rs
	metricsDirty := ec.metricsChanged(prev) || dirChanged || (effMask&inhTheme != 0 && (ec.fontSize != prev.fontSize || ec.family != prev.family))
	if metricsDirty {
		ec.clearLayoutCache()
		ec.clearPreferredX()
		ec.resolved = false
		if n.layoutID != invalidLayoutID && p.tree.layout != nil {
			p.tree.layout.MarkDirty(n.layoutID)
		}
		p.tree.editableNeedsResolve = true
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		return
	}
	if ec.colorsChanged(prev) {
		p.tree.markDirty(n, dirtyPaint)
	}
}

func (ec *editableCold) lineShiftFunc(availW, scale float32) func(*text.Line) float32 {
	scale = normalizeScale(scale)
	invScale := 1 / scale
	return func(l *text.Line) float32 {
		return alignedLineOffsetX(availW, l.Width*invScale, ec.textAlign, l.RightToLeft) * scale
	}
}

func (p *framePipeline) paintEditableTextNode(sc *scene.Scene, n *RenderNode, scale float32) {
	ec := n.editableCold()
	if ec == nil || ec.redacted || n.flags&flagHidden != 0 || ec.state == nil {
		return
	}
	scale = normalizeScale(scale)
	invScale := 1 / scale
	focused := n.flags&flagHasFocus != 0 && p.windowActive()
	comp := p.activeIMEView(n)
	if ec.effectiveMultiLine() {
		padBox, contentRect, pad := editablePaddingAndContentRect(n)
		if padBox.Empty() {
			return
		}
		if n.flags&flagPrivate != 0 && sc.PrivateDepth() > 0 {
			sc.AddPrivateMask(toSceneRect(padBox))
		}
		var scrollY float32
		if scroll := n.scrollCold(); scroll != nil {
			scrollY = scroll.presentedScrollShift(scale).Y
		}
		p.paintEditableMultiLine(sc, ec, comp, padBox, contentRect, pad, scrollY, scale, invScale, focused)
		return
	}
	contentRect := editableContentRect(n)
	if contentRect.Empty() {
		return
	}
	sc.PushClip(toSceneRect(contentRect))
	defer sc.PopClip()
	if n.flags&flagPrivate != 0 && sc.PrivateDepth() > 0 {
		sc.AddPrivateMask(toSceneRect(contentRect))
	}
	p.paintEditableSingleLine(sc, ec, comp, contentRect, scale, invScale, focused)
}

func emptyEditableCaretX(contentRect Rect, align Align, para *text.Paragraph, fallbackRTL bool) float32 {
	rtl := fallbackRTL
	if para != nil && len(para.Lines) > 0 {
		rtl = para.Lines[0].RightToLeft
	}
	avail := max(0, contentRect.Width-1)
	return contentRect.X + alignedLineOffsetX(avail, 0, align, rtl)
}

func (p *framePipeline) paintEditableSingleLine(sc *scene.Scene, ec *editableCold, comp imeCompView, contentRect Rect, scale, invScale float32, focused bool) {
	v := ec.frameDocView()
	preeditActive := comp.active && ec.preedit != nil && ec.preedit.para != nil && len(ec.preedit.para.Lines) > 0
	if v.text == "" && !preeditActive {
		if ec.placeholderPara != nil {
			paintParagraphLines(sc, ec.placeholderPara, contentRect.X, contentRect.Y, max(0, contentRect.Width-1), ec.textAlign, invScale, toSceneColor(ec.placeholderColor))
		}
		if focused && ec.caretColor.A > 0 {
			lineH := ec.logicalLineHeight(p.fonts, scale, ec.resolvedSig.rtl, p.textLayoutEnv(ec.textScaleFixed))
			x := emptyEditableCaretX(contentRect, ec.textAlign, ec.placeholderPara, ec.resolvedSig.rtl)
			sc.AddQuad(scene.Quad{
				Bounds: scene.Rect{X: x, Y: contentRect.Y, W: 1, H: lineH},
				Fill:   toSceneColor(ec.caretColor),
			})
		}
		return
	}
	var line *text.Line
	var breakMap []lineBreakEntry
	var scrollX float32
	if preeditActive {
		line = &ec.preedit.para.Lines[0]
		breakMap = ec.preedit.breakMap
		scrollX = ec.preedit.frameScrollX
	} else {
		if ec.para == nil || len(ec.para.Lines) == 0 {
			return
		}
		line = &ec.para.Lines[0]
		breakMap = ec.breakMap
		scrollX = ec.frameScrollX
	}
	originX := singleLineOriginX(line, contentRect, scale, ec.textAlign, focused, scrollX)
	topY := contentRect.Y + line.Top()*invScale
	lineH := line.Height * invScale
	if preeditActive {
		paintSingleLinePreeditHighlights(sc, ec, comp, line, breakMap, originX, topY, lineH, invScale)
	} else if !v.sel.Collapsed() && ec.selectionColor.A > 0 {
		rng := v.sel.Range()
		ps := origToProjOffset(rng.Start, breakMap)
		pe := origToProjOffset(rng.End, breakMap)
		paintLineRangeQuads(sc, line, ps, pe, originX, topY, lineH, invScale, toSceneColor(ec.selectionColor))
	}
	paintLineGlyphs(sc, line, originX, contentRect.Y+line.Baseline*invScale, invScale, toSceneColor(ec.color))
	if preeditActive {
		paintSingleLinePreeditUnderlines(sc, ec, comp, line, breakMap, originX, topY, lineH, invScale)
	}
	if focused && ec.caretColor.A > 0 && (!preeditActive || comp.hasSelection) {
		caretOff, caretAff := imeCaretAnchorView(v, comp)
		projFocus := origToProjOffset(caretOff, breakMap)
		caretX := originX + line.CaretXAffinity(projFocus, caretAff)*invScale
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: caretX, Y: topY, W: 1, H: lineH},
			Fill:   toSceneColor(ec.caretColor),
		})
	}
}

func paintLineRangeQuads(sc *scene.Scene, line *text.Line, ps, pe int, originX, topY, h, invScale float32, col scene.Color) {
	if ps >= pe || col.A <= 0 {
		return
	}
	var extBuf [16]text.Extent
	for _, ext := range line.AppendRangeExtents(extBuf[:0], ps, pe) {
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{
				X: originX + ext.Left*invScale,
				Y: topY,
				W: (ext.Right - ext.Left) * invScale,
				H: h,
			},
			Fill: col,
		})
	}
}

func paintSingleLinePreeditHighlights(sc *scene.Scene, ec *editableCold, comp imeCompView, line *text.Line, breakMap []lineBreakEntry, originX, topY, lineH, invScale float32) {
	if ec.selectionColor.A <= 0 {
		return
	}
	markStart := ec.state.sel.Range().Start
	selCol := toSceneColor(ec.selectionColor)
	paintedSelected := false
	for _, cl := range comp.clauses {
		if cl.Style != platform.PreeditClauseSelected {
			continue
		}
		ps := origToProjOffset(markStart+cl.Start, breakMap)
		pe := origToProjOffset(markStart+cl.End, breakMap)
		paintLineRangeQuads(sc, line, ps, pe, originX, topY, lineH, invScale, selCol)
		paintedSelected = true
	}
	if !paintedSelected && comp.hasSelection && comp.selStart < comp.selEnd {
		ps := origToProjOffset(markStart+comp.selStart, breakMap)
		pe := origToProjOffset(markStart+comp.selEnd, breakMap)
		paintLineRangeQuads(sc, line, ps, pe, originX, topY, lineH, invScale, selCol)
	}
}

func preeditClauseUnderlineThickness(style platform.PreeditClauseStyle) float32 {
	switch style {
	case platform.PreeditClauseSelected:
		return 2
	case platform.PreeditClauseConverted:
		return 1.5
	default:
		return 1
	}
}

func paintSingleLinePreeditUnderlines(sc *scene.Scene, ec *editableCold, comp imeCompView, line *text.Line, breakMap []lineBreakEntry, originX, topY, lineH, invScale float32) {
	if ec.color.A <= 0 || comp.text == "" {
		return
	}
	markStart := ec.state.sel.Range().Start
	col := toSceneColor(ec.color)
	if len(comp.clauses) == 0 {
		ps := origToProjOffset(markStart, breakMap)
		pe := origToProjOffset(markStart+len(comp.text), breakMap)
		paintLineRangeQuads(sc, line, ps, pe, originX, topY+max(0, lineH-1), 1, invScale, col)
		return
	}
	for _, cl := range comp.clauses {
		thick := preeditClauseUnderlineThickness(cl.Style)
		ps := origToProjOffset(markStart+cl.Start, breakMap)
		pe := origToProjOffset(markStart+cl.End, breakMap)
		paintLineRangeQuads(sc, line, ps, pe, originX, topY+max(0, lineH-thick), thick, invScale, col)
	}
}

func (p *framePipeline) paintEditableMultiLine(sc *scene.Scene, ec *editableCold, comp imeCompView, padBox, contentRect Rect, pad [4]float32, scrollY, scale, invScale float32, focused bool) {
	v := ec.frameDocView()
	textOriginY := padBox.Y + pad[0] - scrollY
	viewTopY := padBox.Y
	viewBottomY := padBox.Y + padBox.Height
	preeditActive := comp.active && ec.preedit != nil && ec.preedit.blocks != nil
	if v.text == "" && !preeditActive {
		if ec.placeholderPara != nil {
			paintParagraphLines(sc, ec.placeholderPara, contentRect.X, textOriginY, contentRect.Width, ec.textAlign, invScale, toSceneColor(ec.placeholderColor))
		}
		if focused && ec.caretColor.A > 0 {
			lineH := ec.logicalLineHeight(p.fonts, scale, ec.resolvedSig.rtl, p.textLayoutEnv(ec.textScaleFixed))
			if textOriginY+lineH > viewTopY && textOriginY < viewBottomY {
				x := emptyEditableCaretX(contentRect, ec.textAlign, ec.placeholderPara, ec.resolvedSig.rtl)
				sc.AddQuad(scene.Quad{
					Bounds: scene.Rect{X: x, Y: textOriginY, W: 1, H: lineH},
					Fill:   toSceneColor(ec.caretColor),
				})
			}
		}
		return
	}
	blocks := ec.blocks
	if preeditActive {
		blocks = ec.preedit.blocks
	}
	if blocks == nil {
		return
	}
	selRng := v.sel.Range()
	hasSel := !preeditActive && !v.sel.Collapsed() && ec.selectionColor.A > 0
	selCol := toSceneColor(ec.selectionColor)
	fgCol := toSceneColor(ec.color)
	availW := max(contentRect.Width, 0)
	startPx := max(float32(0), (viewTopY-textOriginY)*scale)
	startK, startLi := blocks.LineAtY(startPx)
	for bl := range blocks.LinesFrom(startK, startLi) {
		topY := textOriginY + bl.Top*invScale
		if topY >= viewBottomY {
			break
		}
		l := bl.Line
		lineH := l.Height * invScale
		originX := contentRect.X + alignedLineOffsetX(availW, l.Width*invScale, ec.textAlign, l.RightToLeft)
		if preeditActive {
			paintMultiLinePreeditHighlights(sc, ec, comp, bl, originX, topY, lineH, invScale)
		} else if hasSel {
			ls := bl.Start + l.Start
			le := bl.Start + l.End
			s := max(selRng.Start, ls) - bl.Start
			e := min(selRng.End, le) - bl.Start
			paintLineRangeQuads(sc, l, s, e, originX, topY, lineH, invScale, selCol)
		}
		paintLineGlyphs(sc, l, originX, textOriginY+bl.Baseline*invScale, invScale, fgCol)
		if preeditActive {
			paintMultiLinePreeditUnderlines(sc, ec, comp, bl, originX, topY, lineH, invScale)
		}
	}
	if focused && ec.caretColor.A > 0 && (!preeditActive || comp.hasSelection) {
		caretOff, caretAff := imeCaretAnchorView(v, comp)
		paintEditableMultiLineCaret(sc, ec, blocks, caretOff, caretAff, contentRect.X, availW, textOriginY, viewTopY, viewBottomY, scale, invScale)
	}
}

func paintMultiLinePreeditHighlights(sc *scene.Scene, ec *editableCold, comp imeCompView, bl text.BlockLine, originX, topY, lineH, invScale float32) {
	if ec.selectionColor.A <= 0 {
		return
	}
	markStart := ec.state.sel.Range().Start
	ls := bl.Start + bl.Line.Start
	le := bl.Start + bl.Line.End
	selCol := toSceneColor(ec.selectionColor)
	paintedSelected := false
	for _, cl := range comp.clauses {
		if cl.Style != platform.PreeditClauseSelected {
			continue
		}
		s := max(markStart+cl.Start, ls) - bl.Start
		e := min(markStart+cl.End, le) - bl.Start
		paintLineRangeQuads(sc, bl.Line, s, e, originX, topY, lineH, invScale, selCol)
		paintedSelected = true
	}
	if !paintedSelected && comp.hasSelection && comp.selStart < comp.selEnd {
		s := max(markStart+comp.selStart, ls) - bl.Start
		e := min(markStart+comp.selEnd, le) - bl.Start
		paintLineRangeQuads(sc, bl.Line, s, e, originX, topY, lineH, invScale, selCol)
	}
}

func paintMultiLinePreeditUnderlines(sc *scene.Scene, ec *editableCold, comp imeCompView, bl text.BlockLine, originX, topY, lineH, invScale float32) {
	if ec.color.A <= 0 || comp.text == "" {
		return
	}
	markStart := ec.state.sel.Range().Start
	ls := bl.Start + bl.Line.Start
	le := bl.Start + bl.Line.End
	col := toSceneColor(ec.color)
	if len(comp.clauses) == 0 {
		s := max(markStart, ls) - bl.Start
		e := min(markStart+len(comp.text), le) - bl.Start
		paintLineRangeQuads(sc, bl.Line, s, e, originX, topY+max(0, lineH-1), 1, invScale, col)
		return
	}
	for _, cl := range comp.clauses {
		thick := preeditClauseUnderlineThickness(cl.Style)
		s := max(markStart+cl.Start, ls) - bl.Start
		e := min(markStart+cl.End, le) - bl.Start
		paintLineRangeQuads(sc, bl.Line, s, e, originX, topY+max(0, lineH-thick), thick, invScale, col)
	}
}

func paintEditableMultiLineCaret(sc *scene.Scene, ec *editableCold, blocks *text.Blocks, focus int, aff text.Affinity, contentX, availW, textOriginY, viewTopY, viewBottomY, scale, invScale float32) {
	k, li, virtual := blocks.LineOf(focus, aff)
	caretTopPx, caretHPx := blocks.CaretLine(focus, aff)
	topY := textOriginY + caretTopPx*invScale
	caretH := caretHPx * invScale
	if topY+caretH <= viewTopY || topY >= viewBottomY {
		return
	}
	var cxPx float32
	if virtual {
		cxPx = alignedLineOffsetX(availW, 0, ec.textAlign, blocks.EmptyRightToLeft()) * scale
	} else {
		para, paraStart, _ := blocks.Paragraph(k)
		l := &para.Lines[li]
		lineOff := alignedLineOffsetX(availW, l.Width*invScale, ec.textAlign, l.RightToLeft) * scale
		cxPx = lineOff + l.CaretXAffinity(focus-paraStart, aff)
	}
	caretX := clampF32(contentX+cxPx*invScale, contentX, contentX+max(0, availW-1))
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: caretX, Y: topY, W: 1, H: caretH},
		Fill:   toSceneColor(ec.caretColor),
	})
}

func paintParagraphLines(sc *scene.Scene, para *text.Paragraph, contentX, contentY, contentW float32, align Align, invScale float32, col scene.Color) {
	if para == nil || col.A <= 0 {
		return
	}
	availW := max(contentW, 0)
	for i := range para.Lines {
		l := &para.Lines[i]
		originX := contentX + alignedLineOffsetX(availW, l.Width*invScale, align, l.RightToLeft)
		paintLineGlyphs(sc, l, originX, contentY+l.Baseline*invScale, invScale, col)
	}
}

func paintLineGlyphs(sc *scene.Scene, line *text.Line, originX, baseY, invScale float32, col scene.Color) {
	if len(line.Glyphs) == 0 || col.A <= 0 {
		return
	}
	buf := sc.GlyphBufferN(len(line.Glyphs))
	for _, g := range line.Glyphs {
		buf = append(buf, scene.Glyph{
			Key: scene.GlyphKey{
				Face:  g.Face,
				Glyph: g.ID,
				Size:  g.Size * invScale,
			},
			X:     originX + g.X*invScale,
			Y:     baseY + g.Y*invScale,
			Color: col,
		})
	}
	sc.AddGlyphs(buf)
}

func buildInspectEditableText(n *RenderNode, ec *editableCold, fallbackEnv textLayoutEnvSig) *corebridge.InspectText {
	redacted := ec.redacted || (n != nil && n.flags&flagRedacted != 0) || editableIsSecure(n)
	env := fallbackEnv
	if ec.resolved {
		env = ec.resolvedSig.env
	}
	fontSize := ec.fontSize
	if fontSize > 0 && isFinite(fontSize) {
		fontSize = effectiveNodeFontSize(fontSize, env)
	}
	out := &corebridge.InspectText{
		Redacted: redacted,
		FontSize: fontSize,
	}
	if !redacted && ec.state != nil {
		out.Content = ec.frameDocView().text
	}
	if ec.effectiveMultiLine() && ec.blocks != nil {
		out.Lines = ec.blocks.LineCount()
		if sc := ec.resolvedSig.scale; sc > 0 {
			out.LineHeight = ec.blocks.LineHeight() / sc
		}
	} else if ec.para != nil {
		out.Lines = len(ec.para.Lines)
		if sc := ec.resolvedSig.scale; sc > 0 {
			out.LineHeight = ec.para.LineHeight / sc
		}
	} else if ec.lineHeight > 0 && ec.fontSize > 0 {
		out.LineHeight = fontSize * ec.lineHeight
	}
	return out
}
