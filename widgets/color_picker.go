package widgets

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/linuxsong/ambi/core"
)

const (
	colorPickerWidth      float32 = 256
	colorPickerAreaHeight float32 = 160
	colorPickerTrackSize  float32 = 20
	colorPickerThumbSize  float32 = 14
	colorPickerSVSize             = 64
	colorPickerAlphaMaxW          = 512
	colorPickerAlphaMaxH          = 32
)

type colorPickerKind uint8

const (
	colorPickerArea colorPickerKind = iota
	colorPickerHue
	colorPickerAlpha
)

type colorPickerTextKind uint8

const (
	colorPickerTextHex colorPickerTextKind = iota
	colorPickerTextR
	colorPickerTextG
	colorPickerTextB
	colorPickerTextA
	colorPickerTextCount
)

var colorPickerTextIDs = [colorPickerTextCount]string{"hex", "r", "g", "b", "a"}

// ColorSwatch declares one selectable color and its accessible label.
type ColorSwatch struct {
	Color core.Color
	Label string
}

// ColorPickerElement configures a controlled sRGB color picker.
type ColorPickerElement struct {
	common      commonConfig
	value       core.Color
	onChange    func(*core.Cx, core.Color)
	onChangeEnd func(*core.Cx, core.Color)
	alpha       bool
	showPreview bool
	swatches    []ColorSwatch
	label       string
	hasLabel    bool
	disabled    bool
	readOnly    bool
}

type colorPickerProps struct {
	common      commonConfig
	value       core.Color
	onChange    func(*core.Cx, core.Color)
	onChangeEnd func(*core.Cx, core.Color)
	alpha       bool
	showPreview bool
	swatches    []ColorSwatch
	label       string
	hasLabel    bool
	disabled    bool
	readOnly    bool
}

// ColorPicker returns a controlled sRGB color picker displaying value.
func ColorPicker(value core.Color) *ColorPickerElement {
	return &ColorPickerElement{value: value, showPreview: true}
}

// OnChange sets the callback invoked for each distinct color request.
func (e *ColorPickerElement) OnChange(fn func(*core.Cx, core.Color)) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.onChange = fn
	return e
}

// OnChangeEnd sets the callback invoked when a discrete edit or normal drag completes.
func (e *ColorPickerElement) OnChangeEnd(fn func(*core.Cx, core.Color)) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.onChangeEnd = fn
	return e
}

// Alpha controls whether alpha editing and input are present.
func (e *ColorPickerElement) Alpha(enabled bool) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.alpha = enabled
	return e
}

// ShowPreview controls whether the origin/current color preview is present.
func (e *ColorPickerElement) ShowPreview(show bool) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.showPreview = show
	return e
}

// Swatches replaces the ordered swatch list. Duplicate colors are preserved.
func (e *ColorPickerElement) Swatches(swatches ...ColorSwatch) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.swatches = append(e.swatches[:0], swatches...)
	return e
}

// Label sets the root accessible label. An explicit empty label is preserved.
func (e *ColorPickerElement) Label(label string) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.label = label
	e.hasLabel = true
	return e
}

// Disabled disables all picker controls and removes them from focus order.
func (e *ColorPickerElement) Disabled(disabled bool) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

// ReadOnly keeps controls focusable while blocking edits.
func (e *ColorPickerElement) ReadOnly(readOnly bool) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.readOnly = readOnly
	return e
}

// Style appends custom styles onto the picker root.
func (e *ColorPickerElement) Style(styles ...core.Style) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.common.addStyles(styles)
	return e
}

// Paint attaches dynamic paint-only bindings onto the picker root.
func (e *ColorPickerElement) Paint(b core.PaintBindings) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.common.setPaint(b)
	return e
}

// Ref binds r to the picker root node.
func (e *ColorPickerElement) Ref(r *core.Ref) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.common.setRef(r)
	return e
}

// Private marks the picker root as privacy-sensitive.
func (e *ColorPickerElement) Private() *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.common.setPrivate()
	return e
}

// ID sets the explicit external node ID on the picker root.
func (e *ColorPickerElement) ID(id string) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.common.setID(id)
	return e
}

// ScopeID establishes a descendant semantic path namespace on the picker shell.
func (e *ColorPickerElement) ScopeID(scope string) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.common.setScopeID(scope)
	return e
}

// Key sets the explicit reconciliation key on the picker shell.
func (e *ColorPickerElement) Key(key string) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.common.setKey(key)
	return e
}

// GlobalKey sets the cross-parent migration key on the picker shell.
func (e *ColorPickerElement) GlobalKey(key core.GlobalKey) *ColorPickerElement {
	if e == nil {
		return nil
	}
	e.common.setGlobalKey(key)
	return e
}

type colorObservation struct {
	raw      core.Color
	resolved core.ResolvedColor
	theme    core.Theme
	alpha    bool
	disabled bool
	readOnly bool
}

type colorGesture struct {
	kind          colorPickerKind
	startExternal core.Color
	startRGB      core.ResolvedColor
	startH        float32
	startS        float32
	downCommitSeq uint64
	theme         core.Theme
	alpha         bool
	onChange      func(*core.Cx, core.Color)
	onChangeEnd   func(*core.Cx, core.Color)
}

type colorPublication struct {
	lastRequest core.ResolvedColor
	published   bool
}

type colorTextField struct {
	state      *core.TextFieldState
	ref        *core.Ref
	dirty      bool
	invalid    bool
	syncEpoch  uint64
	discardGen uint64
}

type colorTextures struct {
	svHue    int
	svBuffer *core.ImageBuffer

	alphaRGB  [3]uint8
	alphaW    int
	alphaH    int
	alphaCell int
	alphaRTL  bool
	alphaBuf  *core.ImageBuffer
}

type colorPickerComp struct {
	props      core.ReadSource[colorPickerProps]
	rev        *core.State[uint64]
	observed   *colorObservation
	commitSeq  uint64
	commitRev  uint64
	retainedH  float32
	retainedS  float32
	origin     core.Color
	originInit bool

	drag        pointerDragSession
	gesture     colorGesture
	publication colorPublication
	texts       [colorPickerTextCount]colorTextField
	textures    colorTextures
	unmounted   bool
}

type colorProjection struct {
	obs       colorObservation
	v         float32
	displayH  float32
	displayS  float32
	retainedH float32
	retainedS float32
	origin    core.Color
	originSet bool
	epochs    [colorPickerTextCount]uint64
	invalid   [colorPickerTextCount]bool
	discards  [colorPickerTextCount]uint64
	canonical [colorPickerTextCount]string
}

func newColorPickerComp(ic *core.InitContext, props core.ReadSource[colorPickerProps]) *colorPickerComp {
	c := &colorPickerComp{
		props: props,
		rev:   core.NewState[uint64](0),
	}
	for i := range c.texts {
		c.texts[i].state = core.NewTextFieldState("")
		c.texts[i].ref = core.NewRef()
	}
	core.Effect(ic, func(cx *core.Cx) func() {
		p := c.props.Get(cx)
		p.readOnly = fieldReadOnly(cx, p.readOnly)
		if invalidated := c.dragInvalidated(cx, &p); c.drag.active && invalidated {
			c.cancelDrag(cx)
		}
		return nil
	})
	return c
}

// colorCommitProps carries one Build's projection to the post-commit phase.
type colorCommitProps struct {
	projection colorProjection
	rev        uint64
	seq        uint64
}

// colorPickerCommitter is a zero-visual child that persists the projection of
// its picker only after the frame that built it has committed. Each new commit
// sequence mounts a fresh instance: mount Effects run only for committed frames,
// whereas an update Effect queued by a failed frame would still run later.
type colorPickerCommitter struct{}

func (colorPickerCommitter) Build(*core.Cx) core.Element { return nil }

func (c *colorPickerComp) newCommitter(ic *core.InitContext, props core.ReadSource[colorCommitProps]) colorPickerCommitter {
	core.Effect(ic, func(cx *core.Cx) func() {
		p := props.Get(cx)
		c.commitSeq, c.commitRev = p.seq, p.rev
		c.commitProjection(p.projection)
		return nil
	})
	return colorPickerCommitter{}
}

func (c *colorPickerComp) buildCommitter(projection colorProjection, rev uint64) core.Element {
	seq := c.commitSeq
	if c.observed == nil || *c.observed != projection.obs || c.commitRev != rev {
		seq++
	}
	return core.MountWith(colorCommitProps{projection: projection, rev: rev, seq: seq}, c.newCommitter).
		Key(strconv.FormatUint(seq, 10))
}

func (c *colorPickerComp) OnUnmount() {
	c.unmounted = true
	c.drag.finish()
	c.gesture = colorGesture{}
	c.publication = colorPublication{}
	c.textures = colorTextures{}
}

func (c *colorPickerComp) peekProps(cx *core.Cx) colorPickerProps {
	p := c.props.Peek()
	p.readOnly = fieldReadOnly(cx, p.readOnly)
	return p
}

// dragInvalidated reports whether the gesture snapshot no longer matches the
// current configuration. It always reads Theme so Effects stay subscribed.
func (c *colorPickerComp) dragInvalidated(cx *core.Cx, p *colorPickerProps) bool {
	theme := cx.Theme()
	return p.disabled || p.readOnly || p.alpha != c.gesture.alpha || *theme != c.gesture.theme
}

func (c *colorPickerComp) editingBlocked(p *colorPickerProps) bool {
	return p.disabled || p.readOnly || c.drag.active
}

func clampColor01(v float32) float32 {
	if math.IsNaN(float64(v)) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func colorChannelByte(v float32) uint8 {
	return uint8(math.Round(float64(clampColor01(v)) * 255))
}

func canonicalColorText(kind colorPickerTextKind, rgb core.ResolvedColor, alpha bool) string {
	if kind == colorPickerTextHex {
		if alpha {
			return rgb.HexAlphaString()
		}
		return rgb.HexString()
	}
	switch kind {
	case colorPickerTextR:
		return strconv.Itoa(int(colorChannelByte(rgb.R)))
	case colorPickerTextG:
		return strconv.Itoa(int(colorChannelByte(rgb.G)))
	case colorPickerTextB:
		return strconv.Itoa(int(colorChannelByte(rgb.B)))
	case colorPickerTextHex, colorPickerTextCount:
		return ""
	case colorPickerTextA:
		return strconv.Itoa(int(colorChannelByte(rgb.A)))
	}
	return ""
}

func (c *colorPickerComp) computeProjection(p *colorPickerProps, theme *core.Theme, readOnly bool) colorProjection {
	rgb := p.value.Resolve(theme)
	if !p.alpha {
		rgb.A = 1
	}
	displayH, displayS, v := colorView(rgb, c.retainedH, c.retainedS)
	retainedS := c.retainedS
	if displayS > 0 {
		retainedS = displayS
	}
	projection := colorProjection{
		obs: colorObservation{
			raw: p.value, resolved: rgb, theme: *theme,
			alpha: p.alpha, disabled: p.disabled, readOnly: readOnly,
		},
		v:        v,
		displayH: displayH, displayS: displayS,
		retainedH: displayH, retainedS: retainedS,
		origin: c.origin, originSet: c.originInit,
	}
	if !projection.originSet {
		projection.origin = p.value
		projection.originSet = true
	}
	for i := range c.texts {
		projection.epochs[i] = c.texts[i].syncEpoch
		projection.invalid[i] = c.texts[i].invalid
		projection.discards[i] = c.texts[i].discardGen
		projection.canonical[i] = canonicalColorText(colorPickerTextKind(i), rgb, p.alpha)
	}
	old := c.observed
	resetText := old == nil || old.raw != projection.obs.raw || old.resolved != rgb || old.alpha != p.alpha || old.disabled != p.disabled || old.readOnly != readOnly
	if resetText {
		for i := range c.texts {
			projection.epochs[i]++
			projection.invalid[i] = false
			if old != nil && ((!old.disabled && p.disabled) || (!old.readOnly && readOnly)) {
				projection.discards[i]++
			}
		}
	}
	return projection
}

func (c *colorPickerComp) commitProjection(projection colorProjection) {
	obs := projection.obs
	c.observed = &obs
	c.retainedH = projection.retainedH
	c.retainedS = projection.retainedS
	c.origin = projection.origin
	c.originInit = projection.originSet
	for i := range c.texts {
		if c.texts[i].syncEpoch != projection.epochs[i] {
			c.texts[i].dirty = false
		}
		c.texts[i].syncEpoch = projection.epochs[i]
		c.texts[i].invalid = projection.invalid[i]
		c.texts[i].discardGen = projection.discards[i]
	}
	if !obs.alpha {
		c.textures.alphaBuf = nil
	}
}

func (c *colorPickerComp) bumpRev() {
	c.rev.Set(c.rev.Peek() + 1)
}

func parseColorText(kind colorPickerTextKind, raw string, current core.ResolvedColor, alpha bool) (core.ResolvedColor, bool) {
	raw = strings.TrimSpace(raw)
	if kind == colorPickerTextHex {
		digits := strings.TrimPrefix(raw, "#")
		if len(digits) != 3 && len(digits) != 6 && !(alpha && len(digits) == 8) {
			return core.ResolvedColor{}, false
		}
		parsed, err := core.ParseHex(digits)
		if err != nil {
			return core.ResolvedColor{}, false
		}
		rgb := parsed.Resolve(nil)
		if !alpha {
			rgb.A = 1
		}
		return rgb, true
	}
	if raw == "" {
		return core.ResolvedColor{}, false
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return core.ResolvedColor{}, false
		}
	}
	n, err := strconv.ParseUint(raw, 10, 8)
	if err != nil {
		return core.ResolvedColor{}, false
	}
	next := current
	value := float32(n) / 255
	switch kind {
	case colorPickerTextR:
		next.R = value
	case colorPickerTextG:
		next.G = value
	case colorPickerTextB:
		next.B = value
	case colorPickerTextA:
		if !alpha {
			return core.ResolvedColor{}, false
		}
		next.A = value
	case colorPickerTextHex, colorPickerTextCount:
		return core.ResolvedColor{}, false
	}
	return next, true
}

func quantizedColorEqual(a, b core.ResolvedColor, alpha bool) bool {
	if colorChannelByte(a.R) != colorChannelByte(b.R) || colorChannelByte(a.G) != colorChannelByte(b.G) || colorChannelByte(a.B) != colorChannelByte(b.B) {
		return false
	}
	return !alpha || colorChannelByte(a.A) == colorChannelByte(b.A)
}

func (c *colorPickerComp) currentRGB(cx *core.Cx, p *colorPickerProps) core.ResolvedColor {
	rgb := p.value.Resolve(cx.Theme())
	if !p.alpha {
		rgb.A = 1
	}
	return rgb
}

func (c *colorPickerComp) resetText(kind colorPickerTextKind, discard bool) {
	field := &c.texts[kind]
	field.dirty = false
	field.invalid = false
	field.syncEpoch++
	if discard {
		field.discardGen++
	}
}

func (c *colorPickerComp) callDiscrete(cx *core.Cx, p *colorPickerProps, candidate core.Color, changed bool) {
	if changed && p.onChange != nil {
		p.onChange(cx, candidate)
	}
	if !c.unmounted && p.onChangeEnd != nil {
		p.onChangeEnd(cx, candidate)
	}
}

func (c *colorPickerComp) commitText(cx *core.Cx, kind colorPickerTextKind, raw string) bool {
	p := c.peekProps(cx)
	field := &c.texts[kind]
	current := c.currentRGB(cx, &p)
	next, ok := parseColorText(kind, raw, current, p.alpha)
	if !ok {
		field.invalid = true
		c.bumpRev()
		return false
	}
	candidate := next.Color()
	changed := next != current
	if quantizedColorEqual(next, current, p.alpha) {
		candidate = p.value
		changed = false
	}
	c.resetText(kind, false)
	c.bumpRev()
	c.callDiscrete(cx, &p, candidate, changed)
	return true
}

func (c *colorPickerComp) handleTextInput(cx *core.Cx, kind colorPickerTextKind, generation uint64, text string) {
	p := c.peekProps(cx)
	field := &c.texts[kind]
	if field.discardGen != generation || c.editingBlocked(&p) || field.ref.NodeID() != cx.FocusedNode() {
		c.resetText(kind, true)
		c.bumpRev()
		return
	}
	wasInvalid := field.invalid
	field.dirty = true
	field.invalid = false
	if wasInvalid {
		c.bumpRev()
	}
	_ = text
}

func (c *colorPickerComp) handleTextEnd(cx *core.Cx, kind colorPickerTextKind, generation uint64) {
	p := c.peekProps(cx)
	field := &c.texts[kind]
	if p.disabled || p.readOnly || c.drag.active || field.discardGen != generation {
		return
	}
	if field.dirty {
		c.commitText(cx, kind, field.state.PeekText())
	}
}

func (c *colorPickerComp) handleTextKey(cx *core.Cx, ev core.KeyEvent, kind colorPickerTextKind) bool {
	if c.drag.active {
		return false
	}
	if ev.Modifiers != core.ModifierNone {
		return false
	}
	if ev.Key == core.KeyEscape {
		field := &c.texts[kind]
		if !field.dirty && !field.invalid {
			return false
		}
		c.resetText(kind, true)
		c.bumpRev()
		return true
	}
	if kind == colorPickerTextHex || (ev.Key != core.KeyUp && ev.Key != core.KeyDown) {
		return false
	}
	c.stepText(cx, kind, ev.Key == core.KeyUp)
	return true
}

func (c *colorPickerComp) stepText(cx *core.Cx, kind colorPickerTextKind, increment bool) {
	p := c.peekProps(cx)
	if c.editingBlocked(&p) {
		return
	}
	field := &c.texts[kind]
	raw := field.state.PeekText()
	current := c.currentRGB(cx, &p)
	base, ok := parseColorText(kind, raw, current, p.alpha)
	if !ok {
		field.invalid = true
		c.bumpRev()
		return
	}
	var n int
	switch kind {
	case colorPickerTextR:
		n = int(colorChannelByte(base.R))
	case colorPickerTextG:
		n = int(colorChannelByte(base.G))
	case colorPickerTextB:
		n = int(colorChannelByte(base.B))
	case colorPickerTextA:
		n = int(colorChannelByte(base.A))
	case colorPickerTextHex, colorPickerTextCount:
		return
	}
	if increment {
		n++
	} else {
		n--
	}
	n = max(0, min(255, n))
	c.commitText(cx, kind, strconv.Itoa(n))
}

func (c *colorPickerComp) setTextValue(cx *core.Cx, kind colorPickerTextKind, raw string) bool {
	p := c.peekProps(cx)
	if c.editingBlocked(&p) {
		return false
	}
	current := c.currentRGB(cx, &p)
	if _, ok := parseColorText(kind, raw, current, p.alpha); !ok {
		return false
	}
	return c.commitText(cx, kind, raw)
}

func (c *colorPickerComp) commitSwatch(cx *core.Cx, candidate core.Color) {
	p := c.peekProps(cx)
	if c.editingBlocked(&p) {
		return
	}
	if !p.alpha {
		candidate = candidate.WithAlpha(1)
	}
	c.callDiscrete(cx, &p, candidate, candidate != p.value)
}

func colorView(rgb core.ResolvedColor, retainedH, retainedS float32) (h, s, v float32) {
	h, s, v = rgb.HSV()
	if v == 0 {
		h, s = retainedH, retainedS
	} else if s == 0 || (h == 0 && retainedH == 360) {
		h = retainedH
	}
	return h, s, v
}

// dragBaseRGB returns the Down seed until a later frame commits, because props
// cannot reflect text settled during Down before then.
func (c *colorPickerComp) dragBaseRGB(cx *core.Cx, p *colorPickerProps) core.ResolvedColor {
	if c.commitSeq == c.gesture.downCommitSeq {
		return c.gesture.startRGB
	}
	return c.currentRGB(cx, p)
}

func (c *colorPickerComp) dragCandidate(cx *core.Cx, rgb core.ResolvedColor, kind colorPickerKind, ev core.PointerEvent) (core.ResolvedColor, float32, float32, bool) {
	_, s, v := colorView(rgb, c.retainedH, c.retainedS)
	retainedH, retainedS := c.retainedH, c.retainedS
	candidate := rgb
	switch kind {
	case colorPickerArea:
		w, hgt := ev.TargetSize.Width-colorPickerThumbSize, ev.TargetSize.Height-colorPickerThumbSize
		if w <= 0 || hgt <= 0 {
			return candidate, retainedH, retainedS, false
		}
		s = clampColor01((ev.LocalPosition.X - colorPickerThumbSize/2) / w)
		v = 1 - clampColor01((ev.LocalPosition.Y-colorPickerThumbSize/2)/hgt)
		if v == 0 {
			retainedS = s
		}
		if v == 0 || s == 0 {
			retainedH = c.gesture.startH
		}
		candidate = core.HSVA(c.gesture.startH, s, v, rgb.A).Resolve(cx.Theme())
	case colorPickerHue:
		span := ev.TargetSize.Width - colorPickerThumbSize
		if span <= 0 {
			return candidate, retainedH, retainedS, false
		}
		x := clampColor01((ev.LocalPosition.X - colorPickerThumbSize/2) / span)
		if cx.LayoutDirection() == core.LayoutDirectionRightToLeft {
			x = 1 - x
		}
		retainedH = x * 360
		candidate = core.HSVA(retainedH, s, v, rgb.A).Resolve(cx.Theme())
	case colorPickerAlpha:
		span := ev.TargetSize.Width - colorPickerThumbSize
		if span <= 0 {
			return candidate, retainedH, retainedS, false
		}
		a := clampColor01((ev.LocalPosition.X - colorPickerThumbSize/2) / span)
		if cx.LayoutDirection() == core.LayoutDirectionRightToLeft {
			a = 1 - a
		}
		candidate = rgb.WithAlpha(a)
	}
	return candidate, retainedH, retainedS, true
}

type colorTextPlan struct {
	candidate core.Color
	changed   bool
	onChange  func(*core.Cx, core.Color)
	onEnd     func(*core.Cx, core.Color)
}

func (c *colorPickerComp) settleTextsForDown(cx *core.Cx, p *colorPickerProps) (core.Color, []colorTextPlan) {
	plannedExternal := p.value
	current := c.currentRGB(cx, p)
	plans := make([]colorTextPlan, 0, colorPickerTextCount)
	for i := range colorPickerTextCount {
		if i == colorPickerTextA && !p.alpha {
			continue
		}
		field := &c.texts[i]
		if !field.dirty {
			continue
		}
		next, valid := parseColorText(i, field.state.PeekText(), current, p.alpha)
		if !valid {
			c.resetText(i, false)
			c.bumpRev()
			continue
		}
		candidate := next.Color()
		changed := next != current
		if quantizedColorEqual(next, current, p.alpha) {
			candidate = plannedExternal
			changed = false
		}
		c.resetText(i, false)
		c.bumpRev()
		if changed {
			current = next
			if p.onChange != nil {
				plannedExternal = candidate
			}
		}
		plans = append(plans, colorTextPlan{candidate: candidate, changed: changed, onChange: p.onChange, onEnd: p.onChangeEnd})
	}
	return plannedExternal, plans
}

func (c *colorPickerComp) handlePointer(cx *core.Cx, ev core.PointerEvent, kind colorPickerKind) bool {
	p := c.peekProps(cx)
	if c.drag.matchesPointer(ev) && (ev.Phase == core.PointerCancel || c.dragInvalidated(cx, &p)) {
		c.cancelDrag(cx)
		return true
	}
	switch ev.Phase {
	case core.PointerDown:
		return c.handleDown(cx, ev, kind, &p)
	case core.PointerMove:
		return c.handleMove(cx, ev, kind)
	case core.PointerUp:
		return c.handleUp(cx, ev, kind)
	default:
		return false
	}
}

func (c *colorPickerComp) handleDown(cx *core.Cx, ev core.PointerEvent, kind colorPickerKind, p *colorPickerProps) bool {
	if !shouldStartPrimaryDrag(ev, p.disabled, p.readOnly) || c.drag.active {
		return false
	}
	startExternal, plans := c.settleTextsForDown(cx, p)
	for _, plan := range plans {
		if plan.changed && plan.onChange != nil {
			plan.onChange(cx, plan.candidate)
		}
		if c.unmounted {
			return true
		}
		if plan.onEnd != nil {
			plan.onEnd(cx, plan.candidate)
		}
		if c.unmounted {
			return true
		}
	}
	latest := c.peekProps(cx)
	if latest.disabled || latest.readOnly || c.drag.active {
		return true
	}
	startRGB := startExternal.Resolve(cx.Theme())
	if !latest.alpha {
		startRGB.A = 1
	}
	startH, startS, _ := colorView(startRGB, c.retainedH, c.retainedS)
	if !c.drag.begin(cx, ev, c.handleLost) {
		return true
	}
	c.gesture = colorGesture{
		kind: kind, startExternal: startExternal, startRGB: startRGB,
		startH: startH, startS: startS, downCommitSeq: c.commitSeq, theme: *cx.Theme(), alpha: latest.alpha,
		onChange: latest.onChange, onChangeEnd: latest.onChangeEnd,
	}
	c.publication = colorPublication{lastRequest: startRGB}
	c.bumpRev()
	cx.Focus(ev.Target)
	candidate, retainedH, retainedS, ok := c.dragCandidate(cx, c.dragBaseRGB(cx, &latest), kind, ev)
	if ok {
		c.publishDrag(cx, candidate, retainedH, retainedS)
	}
	return true
}

func (c *colorPickerComp) publishDrag(cx *core.Cx, candidate core.ResolvedColor, retainedH, retainedS float32) {
	changed := candidate != c.publication.lastRequest
	retainedChanged := retainedH != c.retainedH || retainedS != c.retainedS
	if !changed && !retainedChanged {
		return
	}
	c.publication.lastRequest = candidate
	c.retainedH, c.retainedS = retainedH, retainedS
	c.bumpRev()
	if changed && c.gesture.onChange != nil {
		c.publication.published = true
		c.gesture.onChange(cx, candidate.Color())
	}
}

func (c *colorPickerComp) handleMove(cx *core.Cx, ev core.PointerEvent, kind colorPickerKind) bool {
	if !c.drag.matchesPointer(ev) || c.gesture.kind != kind {
		return false
	}
	p := c.peekProps(cx)
	candidate, retainedH, retainedS, ok := c.dragCandidate(cx, c.dragBaseRGB(cx, &p), kind, ev)
	if ok {
		c.publishDrag(cx, candidate, retainedH, retainedS)
	}
	return true
}

func (c *colorPickerComp) clearGesture() {
	c.gesture = colorGesture{}
	c.publication = colorPublication{}
}

func (c *colorPickerComp) handleUp(cx *core.Cx, ev core.PointerEvent, kind colorPickerKind) bool {
	if !c.drag.matchesPointer(ev) || c.gesture.kind != kind || ev.Button != core.PointerButtonPrimary {
		return false
	}
	p := c.peekProps(cx)
	gesture := c.gesture
	previous := c.publication.lastRequest
	final, retainedH, retainedS, ok := c.dragCandidate(cx, c.dragBaseRGB(cx, &p), kind, ev)
	if !ok {
		final = previous
	}
	c.retainedH, c.retainedS = retainedH, retainedS
	c.publication.lastRequest = final
	c.drag.release(cx)
	c.clearGesture()
	c.bumpRev()
	if final != previous && gesture.onChange != nil {
		gesture.onChange(cx, final.Color())
	}
	if !c.unmounted && gesture.onChangeEnd != nil {
		gesture.onChangeEnd(cx, final.Color())
	}
	return true
}

func (c *colorPickerComp) cancelDrag(cx *core.Cx) {
	c.drag.release(cx)
	c.clearGesture()
	c.bumpRev()
}

func (c *colorPickerComp) handleLost(cx *core.Cx, token uint64) {
	if !c.drag.matchesToken(token) {
		return
	}
	c.drag.finish()
	c.clearGesture()
	c.bumpRev()
}

func (c *colorPickerComp) handleEscape(cx *core.Cx) bool {
	gesture := c.gesture
	published := c.publication.published
	c.retainedH, c.retainedS = gesture.startH, gesture.startS
	c.drag.release(cx)
	c.clearGesture()
	c.bumpRev()
	if published && gesture.onChange != nil {
		gesture.onChange(cx, gesture.startExternal)
		return true
	}
	return false
}

func (c *colorPickerComp) handleSourceBlur(cx *core.Cx, kind colorPickerKind) {
	if c.drag.active && c.gesture.kind == kind {
		c.cancelDrag(cx)
	}
}

func (c *colorPickerComp) handleActiveKey(cx *core.Cx, ev core.KeyEvent) bool {
	if !c.drag.active {
		return false
	}
	p := c.peekProps(cx)
	if c.dragInvalidated(cx, &p) {
		c.cancelDrag(cx)
		return false
	}
	if ev.Key == core.KeyEscape && ev.Modifiers == core.ModifierNone {
		return c.handleEscape(cx)
	}
	return true
}

func (c *colorPickerComp) commitControlColor(cx *core.Cx, p *colorPickerProps, candidate core.ResolvedColor, retainedH, retainedS float32) {
	current := c.currentRGB(cx, p)
	c.retainedH, c.retainedS = retainedH, retainedS
	candidateColor := candidate.Color()
	c.callDiscrete(cx, p, candidateColor, candidate != current)
}

func (c *colorPickerComp) handleControlKey(cx *core.Cx, ev core.KeyEvent, kind colorPickerKind) bool {
	if c.drag.active {
		return false
	}
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return false
	}
	if ev.Modifiers != core.ModifierNone && ev.Modifiers != core.ModifierShift {
		return false
	}
	rgb := c.currentRGB(cx, &p)
	h, s, v := colorView(rgb, c.retainedH, c.retainedS)
	a := rgb.A
	step := float32(0.01)
	hueStep := float32(1)
	if ev.Modifiers == core.ModifierShift {
		step = 0.1
		hueStep = 15
	}
	rtl := cx.LayoutDirection() == core.LayoutDirectionRightToLeft
	recognized := true
	switch kind {
	case colorPickerArea:
		switch ev.Key {
		case core.KeyLeft:
			s -= step
		case core.KeyRight:
			s += step
		case core.KeyUp, core.KeyPageUp:
			if ev.Key == core.KeyPageUp {
				step = 0.1
			}
			v += step
		case core.KeyDown, core.KeyPageDown:
			if ev.Key == core.KeyPageDown {
				step = 0.1
			}
			v -= step
		case core.KeyHome:
			s = 0
		case core.KeyEnd:
			s = 1
		default:
			recognized = false
		}
		s, v = clampColor01(s), clampColor01(v)
	case colorPickerHue:
		switch ev.Key {
		case core.KeyLeft, core.KeyDown, core.KeyPageDown:
			delta := hueStep
			if ev.Key == core.KeyPageDown {
				delta = 15
			}
			if ev.Key == core.KeyLeft && rtl {
				delta = -delta
			}
			h -= delta
		case core.KeyRight, core.KeyUp, core.KeyPageUp:
			delta := hueStep
			if ev.Key == core.KeyPageUp {
				delta = 15
			}
			if ev.Key == core.KeyRight && rtl {
				delta = -delta
			}
			h += delta
		case core.KeyHome:
			h = 0
		case core.KeyEnd:
			h = 359
		default:
			recognized = false
		}
		h = max(0, min(359, h))
	case colorPickerAlpha:
		switch ev.Key {
		case core.KeyLeft, core.KeyDown, core.KeyPageDown:
			delta := step
			if ev.Key == core.KeyPageDown {
				delta = 0.1
			}
			if ev.Key == core.KeyLeft && rtl {
				delta = -delta
			}
			a -= delta
		case core.KeyRight, core.KeyUp, core.KeyPageUp:
			delta := step
			if ev.Key == core.KeyPageUp {
				delta = 0.1
			}
			if ev.Key == core.KeyRight && rtl {
				delta = -delta
			}
			a += delta
		case core.KeyHome:
			a = 0
		case core.KeyEnd:
			a = 1
		default:
			recognized = false
		}
		a = clampColor01(a)
	}
	if !recognized {
		return false
	}
	retainedH, retainedS := h, c.retainedS
	if kind == colorPickerArea && v == 0 {
		retainedS = s
	}
	var candidate core.ResolvedColor
	if kind == colorPickerAlpha {
		candidate = rgb.WithAlpha(a)
		retainedH = c.retainedH
	} else {
		candidate = core.HSVA(h, s, v, rgb.A).Resolve(cx.Theme())
	}
	c.bumpRev()
	c.commitControlColor(cx, &p, candidate, retainedH, retainedS)
	return true
}

func (c *colorPickerComp) semanticStep(cx *core.Cx, kind colorPickerKind, direction float32) {
	if c.drag.active {
		return
	}
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return
	}
	rgb := c.currentRGB(cx, &p)
	var candidate core.ResolvedColor
	retainedH, retainedS := c.retainedH, c.retainedS
	switch kind {
	case colorPickerHue:
		h, s, v := colorView(rgb, c.retainedH, c.retainedS)
		h = max(0, min(359, h+direction))
		retainedH = h
		candidate = core.HSVA(h, s, v, rgb.A).Resolve(cx.Theme())
	case colorPickerAlpha:
		candidate = rgb.WithAlpha(clampColor01(rgb.A + direction/100))
	case colorPickerArea:
		return
	}
	c.bumpRev()
	c.commitControlColor(cx, &p, candidate, retainedH, retainedS)
}

func (c *colorPickerComp) semanticSet(cx *core.Cx, kind colorPickerKind, raw string) bool {
	if c.drag.active {
		return false
	}
	value, err := strconv.ParseFloat(raw, 32)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return false
	}
	p := c.peekProps(cx)
	if p.disabled || p.readOnly {
		return false
	}
	rgb := c.currentRGB(cx, &p)
	retainedH, retainedS := c.retainedH, c.retainedS
	var candidate core.ResolvedColor
	switch kind {
	case colorPickerHue:
		h := max(0, min(360, float32(value)))
		_, s, v := colorView(rgb, c.retainedH, c.retainedS)
		retainedH = h
		candidate = core.HSVA(h, s, v, rgb.A).Resolve(cx.Theme())
	case colorPickerAlpha:
		a := clampColor01(float32(value) / 100)
		candidate = rgb.WithAlpha(a)
	case colorPickerArea:
		return false
	}
	c.bumpRev()
	c.commitControlColor(cx, &p, candidate, retainedH, retainedS)
	return true
}

var (
	colorPickerRootStyle        = core.NewStyle().Column().Gap(8).Width(colorPickerWidth).Build()
	colorPickerAreaStyle        = core.NewStyle().WidthFull().Height(colorPickerAreaHeight).Build()
	colorPickerTrackStyle       = core.NewStyle().WidthFull().Height(colorPickerTrackSize).Build()
	colorPickerCanvasStyle      = core.NewStyle().WidthFull().HeightFull().Build()
	colorPickerInputRowStyle    = core.NewStyle().Row().Gap(4).AlignItems(core.Center).Build()
	colorPickerHexStyle         = core.NewStyle().Width(92).Height(28).Build()
	colorPickerChannelStyle     = core.NewStyle().Width(48).Height(28).Build()
	colorPickerSwatchesStyle    = core.NewStyle().Row().Gap(4).Build()
	colorPickerSwatchStyle      = core.NewStyle().Width(28).Height(28).Border(1, core.ColorBorder).Radius(4).Build()
	colorPickerPreviewStyle     = core.NewStyle().Row().Gap(8).Build()
	colorPickerPreviewItemStyle = core.NewStyle().Width(40).Height(28).Border(1, core.ColorBorder).Radius(4).Build()

	colorPickerHueOnce sync.Once
	colorPickerHueData [2]*core.ImageData
)

func rgba8(rgb core.ResolvedColor, alpha float32) color.RGBA {
	return color.RGBA{R: colorChannelByte(rgb.R), G: colorChannelByte(rgb.G), B: colorChannelByte(rgb.B), A: colorChannelByte(alpha)}
}

func makeColorPickerSV(h float32) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, colorPickerSVSize, colorPickerSVSize))
	for y := range colorPickerSVSize {
		v := 1 - float32(y)/float32(colorPickerSVSize-1)
		for x := range colorPickerSVSize {
			s := float32(x) / float32(colorPickerSVSize-1)
			img.SetRGBA(x, y, rgba8(core.HSV(h, s, v).Resolve(nil), 1))
		}
	}
	return img
}

func makeColorPickerHue(rtl bool) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 256, 1))
	for x := range 256 {
		at := x
		if rtl {
			at = 255 - x
		}
		h := float32(at) * 360 / 255
		img.SetRGBA(x, 0, rgba8(core.HSV(h, 1, 1).Resolve(nil), 1))
	}
	return img
}

func colorPickerHueImage(rtl bool) *core.ImageData {
	colorPickerHueOnce.Do(func() {
		colorPickerHueData[0] = core.NewImage(makeColorPickerHue(false))
		colorPickerHueData[1] = core.NewImage(makeColorPickerHue(true))
	})
	if rtl {
		return colorPickerHueData[1]
	}
	return colorPickerHueData[0]
}

func colorPickerSVKey(h float32) int {
	return int(math.Round(float64(h)*10)) % 3600
}

func (c *colorPickerComp) paintSV(p *core.Painter, h, s, v float32, current core.ResolvedColor) {
	key := colorPickerSVKey(h)
	if c.textures.svBuffer == nil {
		c.textures.svBuffer = core.NewImageBuffer(makeColorPickerSV(h))
		c.textures.svHue = key
	} else if c.textures.svHue != key {
		c.textures.svBuffer.Update(makeColorPickerSV(h))
		c.textures.svHue = key
	}
	bounds := p.Bounds()
	p.DrawImageBuffer(c.textures.svBuffer, bounds)
	x := colorPickerThumbSize/2 + s*max(0, bounds.Width-colorPickerThumbSize)
	y := colorPickerThumbSize/2 + (1-v)*max(0, bounds.Height-colorPickerThumbSize)
	p.FillCircle(x, y, colorPickerThumbSize/2-2, current.WithAlpha(1).Color())
	p.StrokeCircle(x, y, colorPickerThumbSize/2-1, core.Stroke{Width: 2}, core.RGB(0xffffff))
	p.StrokeCircle(x, y, colorPickerThumbSize/2-0.5, core.Stroke{Width: 1}, core.RGB(0x333333))
}

func (c *colorPickerComp) paintHue(p *core.Painter, h float32) {
	bounds := p.Bounds()
	rtl := p.LayoutDirection() == core.LayoutDirectionRightToLeft
	p.DrawImage(colorPickerHueImage(rtl), bounds)
	x := colorPickerThumbSize/2 + clampColor01(h/360)*max(0, bounds.Width-colorPickerThumbSize)
	if rtl {
		x = bounds.Width - x
	}
	p.FillRect(x-1, 0, 2, bounds.Height, core.RGB(0xffffff))
	p.StrokeRect(x-colorPickerThumbSize/2, 0.5, colorPickerThumbSize, bounds.Height-1, core.Stroke{Width: 1}, core.RGB(0x333333))
}

func (c *colorPickerComp) paintAlpha(p *core.Painter, rgb core.ResolvedColor) {
	bounds := p.Bounds()
	sx, sy := p.PixelScale()
	w := max(1, min(colorPickerAlphaMaxW, int(math.Ceil(float64(bounds.Width*sx)))))
	h := max(1, min(colorPickerAlphaMaxH, int(math.Ceil(float64(bounds.Height*sy)))))
	rtl := p.LayoutDirection() == core.LayoutDirectionRightToLeft
	keyRGB := [3]uint8{colorChannelByte(rgb.R), colorChannelByte(rgb.G), colorChannelByte(rgb.B)}
	if c.textures.alphaBuf == nil || c.textures.alphaRGB != keyRGB || c.textures.alphaW != w || c.textures.alphaH != h || c.textures.alphaCell != 8 || c.textures.alphaRTL != rtl {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				at := x
				if rtl {
					at = w - 1 - x
				}
				a := float32(0)
				if w > 1 {
					a = float32(at) / float32(w-1)
				}
				base := float32(0.8)
				if (x/8+y/8)%2 == 0 {
					base = 0.55
				}
				pixel := core.ResolvedColor{
					R: rgb.R*a + base*(1-a),
					G: rgb.G*a + base*(1-a),
					B: rgb.B*a + base*(1-a),
					A: 1,
				}
				img.SetRGBA(x, y, rgba8(pixel, 1))
			}
		}
		if c.textures.alphaBuf == nil {
			c.textures.alphaBuf = core.NewImageBuffer(img)
		} else {
			c.textures.alphaBuf.Update(img)
		}
		c.textures.alphaRGB = keyRGB
		c.textures.alphaW, c.textures.alphaH, c.textures.alphaCell = w, h, 8
		c.textures.alphaRTL = rtl
	}
	p.DrawImageBuffer(c.textures.alphaBuf, bounds)
	x := colorPickerThumbSize/2 + clampColor01(rgb.A)*max(0, bounds.Width-colorPickerThumbSize)
	if rtl {
		x = bounds.Width - x
	}
	p.FillRect(x-1, 0, 2, bounds.Height, core.RGB(0xffffff))
	p.StrokeRect(x-colorPickerThumbSize/2, 0.5, colorPickerThumbSize, bounds.Height-1, core.Stroke{Width: 1}, core.RGB(0x333333))
}

func (c *colorPickerComp) buildControl(p *colorPickerProps, projection *colorProjection, kind colorPickerKind, strs *stringSetData) core.Element {
	rootID := p.common.ident.id
	var canvas *core.CanvasElement
	var sem *core.SemanticsBuilder
	switch kind {
	case colorPickerArea:
		h := projection.displayH
		if c.drag.active && c.gesture.kind == colorPickerArea {
			h = c.gesture.startH
		}
		canvas = core.Canvas(func(pt *core.Painter) {
			c.paintSV(pt, h, projection.displayS, projection.v, projection.obs.resolved)
		})
		valueText := fmt.Sprintf("%d%%, %d%%, %s", int(math.Round(float64(projection.displayS*100))), int(math.Round(float64(projection.v*100))), projection.obs.resolved.HexString())
		if strs.colorSaturationBrightness != nil {
			valueText = strs.colorSaturationBrightness(int(math.Round(float64(projection.displayS*100))), int(math.Round(float64(projection.v*100))), projection.obs.resolved.HexString())
		}
		sem = core.NewSemantics().Role(core.RoleSlider).Label(strs.colorArea).ValueText(valueText)
	case colorPickerHue:
		h := projection.displayH
		canvas = core.Canvas(func(pt *core.Painter) {
			c.paintHue(pt, h)
		})
		sem = core.NewSemantics().Role(core.RoleSlider).Label(strs.colorHue).
			Range(0, 360).Value(formatFloat32(projection.displayH)).
			ValueText(strs.degrees(int(math.Round(float64(projection.displayH)))))
	case colorPickerAlpha:
		rgb := projection.obs.resolved
		canvas = core.Canvas(func(pt *core.Painter) {
			c.paintAlpha(pt, rgb)
		})
		sem = core.NewSemantics().Role(core.RoleSlider).Label(strs.colorAlpha).
			Range(0, 100).Value(formatFloat32(rgb.A * 100)).
			ValueText(fmt.Sprintf("%d%%", int(math.Round(float64(rgb.A*100)))))
	}
	canvas.Style(colorPickerCanvasStyle)
	var d *core.DivElement
	switch kind {
	case colorPickerArea:
		d = core.Div(canvas).Style(colorPickerAreaStyle)
	case colorPickerHue, colorPickerAlpha:
		d = core.Div(canvas).Style(colorPickerTrackStyle)
	}
	if rootID != "" {
		switch kind {
		case colorPickerArea:
			d.ID("area")
		case colorPickerHue:
			d.ID("hue")
		case colorPickerAlpha:
			d.ID("alpha")
		}
	}
	d.Focusable(!p.disabled).Disabled(p.disabled).
		OnPointer(func(ecx *core.Cx, ev core.PointerEvent) bool { return c.handlePointer(ecx, ev, kind) }).
		OnKeyDown(func(ecx *core.Cx, ev core.KeyEvent) bool { return c.handleControlKey(ecx, ev, kind) }).
		OnBlur(func(ecx *core.Cx) { c.handleSourceBlur(ecx, kind) })
	sem.ReadOnly(p.readOnly).Disabled(p.disabled)
	if !p.disabled && !p.readOnly && kind != colorPickerArea {
		sem.OnIncrement(func(ecx *core.Cx) { c.semanticStep(ecx, kind, 1) }).
			OnDecrement(func(ecx *core.Cx) { c.semanticStep(ecx, kind, -1) }).
			OnSetValue(func(ecx *core.Cx, raw string) bool { return c.semanticSet(ecx, kind, raw) })
	}
	return core.WithSemantics(sem.Build(), d)
}

func (c *colorPickerComp) buildText(p *colorPickerProps, projection *colorProjection, kind colorPickerTextKind, label string) core.Element {
	field := &c.texts[kind]
	generation := projection.discards[kind]
	editable := core.EditableText(core.EditableTextSpec{
		State:      field.state,
		LineLimits: core.SingleLine(),
		ReadOnly:   p.readOnly,
		Controlled: core.ControlledText{
			Mode: core.ControlledTextExternal,
			Text: projection.canonical[kind], Epoch: projection.epochs[kind],
		},
		OnChange: func(cx *core.Cx, text string) {
			c.handleTextInput(cx, kind, generation, text)
		},
		OnSubmit: func(cx *core.Cx) {
			c.handleTextEnd(cx, kind, generation)
		},
		OnEditEnd: func(cx *core.Cx, ev core.EditEndEvent) {
			if ev.Changed || field.dirty {
				c.handleTextEnd(cx, kind, generation)
			}
		},
	})
	editable.Disabled(p.disabled).OnKeyDown(func(cx *core.Cx, ev core.KeyEvent) bool {
		return c.handleTextKey(cx, ev, kind)
	})
	editable.Ref(field.ref)
	if p.common.ident.id != "" {
		editable.ID(colorPickerTextIDs[kind])
	}
	if kind == colorPickerTextHex {
		editable.Style(colorPickerHexStyle)
	} else {
		editable.Style(colorPickerChannelStyle)
	}
	sem := core.NewSemantics().Label(label).Invalid(projection.invalid[kind]).ReadOnly(p.readOnly).Disabled(p.disabled)
	if kind == colorPickerTextHex {
		sem.Role(core.RoleTextField)
	} else {
		sem.Role(core.RoleSpinButton).Range(0, 255)
	}
	if !p.disabled && !p.readOnly {
		if kind != colorPickerTextHex {
			sem.OnIncrement(func(cx *core.Cx) { c.stepText(cx, kind, true) }).
				OnDecrement(func(cx *core.Cx) { c.stepText(cx, kind, false) })
		}
		sem.OnSetValue(func(cx *core.Cx, raw string) bool { return c.setTextValue(cx, kind, raw) })
	}
	return core.WithSemantics(sem.Build(), editable)
}

func (c *colorPickerComp) buildSwatches(p *colorPickerProps, projection *colorProjection, strs *stringSetData) core.Element {
	children := make([]core.Element, 0, len(p.swatches))
	for i, swatch := range p.swatches {
		candidate := swatch.Color
		if !p.alpha {
			candidate = candidate.WithAlpha(1)
		}
		label := swatch.Label
		if label == "" {
			label = canonicalColorText(colorPickerTextHex, candidate.Resolve(&projection.obs.theme), p.alpha)
		}
		selected := candidate.Resolve(&projection.obs.theme) == projection.obs.resolved
		activate := func(cx *core.Cx) { c.commitSwatch(cx, candidate) }
		button := core.Div().Style(colorPickerSwatchStyle).
			Style(core.NewStyle().Background(candidate).Build()).
			Focusable(!p.disabled).Disabled(p.disabled)
		if !p.readOnly {
			button.OnClick(activate)
		}
		if p.common.ident.id != "" {
			button.ID(fmt.Sprintf("swatch-%d", i))
		}
		sem := core.NewSemantics().Role(core.RoleButton).Label(label).Selected(selected).ReadOnly(p.readOnly).Disabled(p.disabled)
		if !p.disabled && !p.readOnly {
			sem.OnActivate(activate)
		}
		child := core.WithSemantics(sem.Build(), button)
		if p.common.ident.id != "" {
			child = core.WithScopeID("swatches", child)
		}
		children = append(children, child)
	}
	d := core.Div(children...).Style(colorPickerSwatchesStyle)
	if p.common.ident.id != "" {
		d.ID("swatches")
	}
	sem := core.NewSemantics().Role(core.RoleGroup).Label(strs.colorSwatches)
	return core.WithSemantics(sem.Build(), d)
}

func (c *colorPickerComp) buildPreview(p *colorPickerProps, projection *colorProjection, strs *stringSetData) core.Element {
	origin := projection.origin
	if !p.alpha {
		origin = origin.WithAlpha(1)
	}
	activate := func(cx *core.Cx) { c.commitSwatch(cx, origin) }
	originButton := core.Div().Style(colorPickerPreviewItemStyle).
		Style(core.NewStyle().Background(origin).Build()).
		Focusable(!p.disabled).Disabled(p.disabled)
	if !p.readOnly {
		originButton.OnClick(activate)
	}
	current := core.Div().Style(colorPickerPreviewItemStyle).Style(core.NewStyle().Background(projection.obs.resolved.Color()).Build())
	if p.common.ident.id != "" {
		originButton.ID("origin")
		current.ID("current")
	}
	originSem := core.NewSemantics().Role(core.RoleButton).Label(strs.colorRestorePrevious).ReadOnly(p.readOnly).Disabled(p.disabled)
	if !p.disabled && !p.readOnly {
		originSem.OnActivate(activate)
	}
	originElement := core.WithSemantics(originSem.Build(), originButton)
	currentElement := core.WithSemantics(core.NewSemantics().Hidden(false).Build(), current)
	if p.common.ident.id != "" {
		originElement = core.WithScopeID("preview", originElement)
		currentElement = core.WithScopeID("preview", currentElement)
	}
	d := core.Div(originElement, currentElement).Style(colorPickerPreviewStyle)
	if p.common.ident.id != "" {
		d.ID("preview")
	}
	return d
}

func (c *colorPickerComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	fc := ReadFieldContext(cx)
	p.readOnly = fieldReadOnly(cx, p.readOnly)
	rev := c.rev.Get(cx)
	projection := c.computeProjection(&p, cx.Theme(), p.readOnly)
	strs := readStrings(cx)
	children := []core.Element{
		c.buildControl(&p, &projection, colorPickerArea, strs),
		c.buildControl(&p, &projection, colorPickerHue, strs),
	}
	if p.alpha {
		children = append(children, c.buildControl(&p, &projection, colorPickerAlpha, strs))
	}
	inputs := []core.Element{c.buildText(&p, &projection, colorPickerTextHex, strs.colorHex)}
	for _, item := range []struct {
		kind  colorPickerTextKind
		label string
	}{{colorPickerTextR, strs.colorRed}, {colorPickerTextG, strs.colorGreen}, {colorPickerTextB, strs.colorBlue}} {
		inputs = append(inputs, c.buildText(&p, &projection, item.kind, item.label))
	}
	if p.alpha {
		inputs = append(inputs, c.buildText(&p, &projection, colorPickerTextA, strs.colorAlpha))
	}
	children = append(children, core.Div(inputs...).Style(colorPickerInputRowStyle))
	if len(p.swatches) > 0 {
		children = append(children, c.buildSwatches(&p, &projection, strs))
	}
	if p.showPreview {
		children = append(children, c.buildPreview(&p, &projection, strs))
	}
	children = append(children, c.buildCommitter(projection, rev))
	var content core.Element = core.Column(children...)
	content = ClearFieldContext(core.OnKeyDown(c.handleActiveKey, content))
	if p.common.ident.id != "" {
		content = core.WithScopeID(p.common.ident.id, content)
	}
	root := applyRootVisual(core.Div(content).Disabled(p.disabled), colorPickerRootStyle, p.common)
	sem := core.NewSemantics().Role(core.RoleGroup).ReadOnly(p.readOnly).Disabled(p.disabled)
	if p.hasLabel {
		sem.Label(p.label)
	} else if fc.LabelRef == nil {
		sem.Label(strs.colorPicker)
	}
	fc.ApplyTo(sem, p.hasLabel)
	return core.WithSemantics(sem.Build(), root)
}

// Element freezes the picker builder into an immutable core.Element.
func (e *ColorPickerElement) Element() core.Element {
	if e == nil {
		return nil
	}
	p := colorPickerProps{
		common: e.common.freeze(), value: e.value,
		onChange: e.onChange, onChangeEnd: e.onChangeEnd,
		alpha: e.alpha, showPreview: e.showPreview,
		swatches: slices.Clone(e.swatches), label: e.label, hasLabel: e.hasLabel,
		disabled: e.disabled, readOnly: e.readOnly,
	}
	el := core.MountWith(p, newColorPickerComp)
	return applyShellIdentity(el, p.common.ident)
}
