package ui

import (
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

// RoleSpinButton is the role of a NumberField.
const RoleSpinButton Role = "spinbutton"

// NumberFieldElement edits a number as text. Create it with NumberField().
type NumberFieldElement struct {
	base
	value, min, max, step float64
	precision             int
	readOnly              bool
	onChange              func(cx *Cx, value float64)
	locale                *Locale
}

func (*NumberFieldElement) isElement() {}

// NumberField returns a field editing a number, with step buttons beside
// it. Like a Slider it does not change by itself: handle OnChange and
// render the new value. The user edits the text freely; it becomes a
// number on Enter, when the field loses focus and when stepping. Input is
// normalized (Unicode decimal digits, full-width signs/punctuation) and
// parsed according to the locale's decimal and grouping symbols first, then
// in machine format ('.' decimal, optional exponent); text that is not a
// number is reverted. Up and Down step, Page Up and Page Down step ten
// times, and Home and End go to the minimum and maximum when set (else
// they move the caret).
//
// To Agents and accessibility it is a spin button: Value uses machine
// format ('.' decimal, no grouping), ValueText holds the localized display
// text when it differs from Value, set_value takes machine format clamped
// to the range, and assistive technologies' increment and decrement step.
// The step buttons are not semantic nodes, as in browsers.
func NumberField(id string, value float64) *NumberFieldElement {
	return &NumberFieldElement{base: base{id: id}, value: value, min: math.Inf(-1), max: math.Inf(1), step: 1, precision: -1}
}

// Min sets the smallest value (default none).
func (f *NumberFieldElement) Min(min float64) *NumberFieldElement { f.min = min; return f }

// Max sets the largest value (default none).
func (f *NumberFieldElement) Max(max float64) *NumberFieldElement { f.max = max; return f }

// Step sets what one step adds or subtracts (default 1; ignored unless
// positive and finite).
func (f *NumberFieldElement) Step(step float64) *NumberFieldElement {
	if step > 0 && finite64(step) {
		f.step = step
	}
	return f
}

// Precision rounds values to digits after the point and shows exactly that
// many (default -1: as many as the value needs).
func (f *NumberFieldElement) Precision(digits int) *NumberFieldElement {
	f.precision = digits
	return f
}

// OnChange runs fn with a new value: entered, stepped or set by an Agent.
func (f *NumberFieldElement) OnChange(fn func(cx *Cx, value float64)) *NumberFieldElement {
	f.onChange = fn
	return f
}

// ReadOnly shows the value selectable and copyable but not editable, and
// hides the step buttons.
func (f *NumberFieldElement) ReadOnly(readOnly bool) *NumberFieldElement {
	f.readOnly = readOnly
	return f
}

// Disabled makes the field non-interactive.
func (f *NumberFieldElement) Disabled(disabled bool) *NumberFieldElement {
	f.disabled = disabled
	return f
}

// Label sets the semantic label.
func (f *NumberFieldElement) Label(label string) *NumberFieldElement {
	f.label, f.hasLabel = label, true
	return f
}

// Invalid marks the number field as having failed validation.
func (f *NumberFieldElement) Invalid(invalid bool) *NumberFieldElement {
	f.setInvalid(invalid)
	return f
}

// Locale sets the regional settings the field formats and parses with
// (default App.SystemLocale).
func (f *NumberFieldElement) Locale(l Locale) *NumberFieldElement {
	l = l.clone()
	f.locale = &l
	return f
}

// numberCodec isolates locale-aware number parsing, formatting, and semantic
// derivation behind an interface populated only by NumberFieldElement.lowerFrame,
// so programs that do not use NumberField drop all locale/CLDR/Unicode Nd code
// at link time.
type numberCodec interface {
	format(v float64, precision int, fmt numberFormat) string
	parse(s string, fmt numberFormat) (float64, bool)
	semanticValues(nf *numberSpec, text string) (value, valueText string)
}

type localeNumberCodec struct{}

func (localeNumberCodec) format(v float64, precision int, fmt numberFormat) string {
	return formatNumberDisplay(v, precision, fmt)
}

func (localeNumberCodec) parse(s string, fmt numberFormat) (float64, bool) {
	return parseLocaleNumber(s, fmt)
}

func (localeNumberCodec) semanticValues(nf *numberSpec, text string) (value, valueText string) {
	if nf.edited {
		if v, ok := parseLocaleNumber(text, nf.fmt); ok {
			value = formatNumberMachine(v, -1)
			display := formatNumberDisplay(v, -1, nf.fmt)
			if display != value {
				valueText = display
			}
			return value, valueText
		}
	}
	value = nf.formatMachine(nf.value)
	display := nf.format(nf.value)
	if display != value {
		valueText = display
	}
	return value, valueText
}

// numberSpec makes a text field a number field.
type numberSpec struct {
	value, min, max, step float64
	precision             int
	onChange              func(cx *Cx, value float64)
	state                 *numberState
	fmt                   numberFormat
	codec                 numberCodec
	edited                bool
	rowStyleID            string
}

// numberState is the text a number field shows: the user's while it or its
// menu has focus and the text has been edited, else the value's.
type numberState struct {
	text      string
	draftBase string  // original formatted text, empty only before the first format
	shown     float64 // the value text was last set from
	edited    bool    // an edit (including undo) occurred since the last format
}

func (ns *numberState) reset(value float64, text string) {
	ns.shown, ns.text, ns.draftBase, ns.edited = value, text, text, false
}

func (ns *numberState) changed() bool {
	return ns.edited && ns.text != ns.draftBase
}

// shownValue is the value the field's text was last set from: the app's
// value when the field was built, or the value a step or commit reported
// since (the app's answer arrives with the next build).
func (nf *numberSpec) shownValue() float64 {
	if nf.state != nil && nf.state.draftBase != "" {
		return nf.state.shown
	}
	return nf.value
}

func sameNumber(a, b float64) bool {
	return a == b || (math.IsNaN(a) && math.IsNaN(b))
}

func formatNumberMachine(v float64, precision int) string {
	if v == 0 {
		v = 0 // no "-0"
	}
	return strconv.FormatFloat(v, 'f', precision, 64)
}

func formatNumberDisplay(v float64, precision int, fmt numberFormat) string {
	s := formatNumberMachine(v, precision)
	if fmt.decimal == "" || fmt.decimal == "." {
		return s
	}
	i := strings.IndexByte(s, '.')
	if i < 0 {
		return s
	}
	return s[:i] + fmt.decimal + s[i+1:]
}

func (nf *numberSpec) format(v float64) string {
	if nf.codec != nil {
		return nf.codec.format(v, nf.precision, nf.fmt)
	}
	return formatNumberMachine(v, nf.precision)
}

func (nf *numberSpec) formatMachine(v float64) string {
	return formatNumberMachine(v, nf.precision)
}

func (nf *numberSpec) parse(s string) (float64, bool) {
	if nf.codec != nil {
		return nf.codec.parse(s, nf.fmt)
	}
	return parseNumber(s)
}

func (nf *numberSpec) semanticValues(text string) (value, valueText string) {
	if nf.codec != nil {
		return nf.codec.semanticValues(nf, text)
	}
	return nf.formatMachine(nf.value), ""
}

// fit rounds v to the precision and clamps it to the range.
func (nf *numberSpec) fit(v float64) float64 {
	if nf.precision >= 0 {
		v = roundDigits(v, nf.precision)
	}
	return max(nf.min, min(nf.max, v))
}

// parseNumber reads a machine-format number (used by Agent set_value and as
// the fallback after locale parsing): digits with an optional sign, '.' and
// exponent; no infinities, NaN or hex.
func parseNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.Trim(s, "0123456789.eE+-") != "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && !math.IsInf(v, 0) && !math.IsNaN(v)
}

func parseLocaleNumber(s string, fmt numberFormat) (float64, bool) {
	norm, preserved := normalizeNumberInput(s, fmt)
	if norm == "" {
		return 0, false
	}
	if v, ok := parseWithNumberFormat(norm, fmt); ok {
		return v, true
	}
	if preserved {
		// Retry machine format with generic fullwidth folding so a fullwidth
		// grouping override (such as '．') cannot block fallback parsing of "１．５".
		norm, _ = normalizeNumberInput(s, numberFormat{})
	}
	return parseNumber(norm)
}

func normalizeNumberInput(s string, fmt numberFormat) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	needsChange := false
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			needsChange = true
			break
		}
	}
	if !needsChange {
		return s, false
	}
	var b strings.Builder
	b.Grow(len(s))
	preserved := false
	for i := 0; i < len(s); {
		// Preserve literal active decimal/grouping separators before fullwidth folding
		// so custom non-ASCII separators (such as fullwidth '，' or '．') are not
		// rewritten into a conflicting separator role.
		keepLen := 0
		if fmt.decimal != "" && strings.HasPrefix(s[i:], fmt.decimal) {
			keepLen = len(fmt.decimal)
		}
		if fmt.grouping != "" && len(fmt.grouping) > keepLen && strings.HasPrefix(s[i:], fmt.grouping) {
			keepLen = len(fmt.grouping)
		}
		if keepLen > 0 {
			preserved = true
			b.WriteString(s[i : i+keepLen])
			i += keepLen
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch r {
		case '\u200e', '\u200f', '\u061c':
			continue
		case '\u2212', '\uff0d':
			b.WriteByte('-')
		case '\uff0b':
			b.WriteByte('+')
		case '\uff0e':
			b.WriteByte('.')
		case '\uff0c':
			b.WriteByte(',')
		default:
			if d, ok := unicodeDecimalDigit(r); ok {
				b.WriteByte(d)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return strings.TrimSpace(b.String()), preserved
}

func unicodeDecimalDigit(r rune) (byte, bool) {
	if r >= '0' && r <= '9' {
		return byte(r), true
	}
	if r < utf8.RuneSelf {
		return 0, false
	}
	if r <= 0xffff {
		u := uint16(r)
		lo, hi := 0, len(unicode.Nd.R16)
		for lo < hi {
			mid := lo + (hi-lo)/2
			rng := unicode.Nd.R16[mid]
			if u < rng.Lo {
				hi = mid
			} else if u > rng.Hi {
				lo = mid + 1
			} else {
				return '0' + byte((u-rng.Lo)%10), true
			}
		}
		return 0, false
	}
	u := uint32(r)
	lo, hi := 0, len(unicode.Nd.R32)
	for lo < hi {
		mid := lo + (hi-lo)/2
		rng := unicode.Nd.R32[mid]
		if u < rng.Lo {
			hi = mid
		} else if u > rng.Hi {
			lo = mid + 1
		} else {
			return '0' + byte((u-rng.Lo)%10), true
		}
	}
	return 0, false
}

func parseWithNumberFormat(s string, fmt numberFormat) (float64, bool) {
	if s == "" {
		return 0, false
	}
	var sign byte
	if s[0] == '+' || s[0] == '-' {
		sign = s[0]
		s = s[1:]
		if s == "" {
			return 0, false
		}
	}

	var stackBuf [64]byte
	var clean []byte
	if len(s)+1 <= len(stackBuf) {
		clean = stackBuf[:0]
	} else {
		clean = make([]byte, 0, len(s)+1)
	}
	if sign != 0 {
		clean = append(clean, sign)
	}

	var groupLens [16]int
	groupCount := 0
	var overflowGroups []int
	curGroupLen := 0
	hasGrouping := false
	hasDecimal := false
	intDigits := 0
	fracDigits := 0

	pushGroup := func(n int) {
		if overflowGroups != nil {
			overflowGroups = append(overflowGroups, n)
			return
		}
		if groupCount < len(groupLens) {
			groupLens[groupCount] = n
			groupCount++
			return
		}
		overflowGroups = make([]int, len(groupLens)+1)
		copy(overflowGroups, groupLens[:])
		overflowGroups[len(groupLens)] = n
	}

	i := 0
	for i < len(s) {
		b := s[i]
		if b >= '0' && b <= '9' {
			clean = append(clean, b)
			if hasDecimal {
				fracDigits++
			} else {
				curGroupLen++
				intDigits++
			}
			i++
			continue
		}
		decLen := matchDecimalSeparator(s[i:], fmt)
		grpLen := 0
		if !hasDecimal && fmt.groupingPattern.Kind != platform.NumberGroupingDisabled {
			grpLen = matchGroupingSeparator(s[i:], fmt)
		}
		if decLen > 0 && decLen >= grpLen {
			if hasDecimal {
				return 0, false
			}
			if hasGrouping {
				if curGroupLen == 0 {
					return 0, false
				}
				pushGroup(curGroupLen)
				curGroupLen = 0
			}
			hasDecimal = true
			clean = append(clean, '.')
			i += decLen
			continue
		}
		if grpLen > 0 {
			if curGroupLen == 0 {
				return 0, false
			}
			hasGrouping = true
			pushGroup(curGroupLen)
			curGroupLen = 0
			i += grpLen
			continue
		}
		return 0, false
	}

	if intDigits+fracDigits == 0 {
		return 0, false
	}
	if hasGrouping {
		if !hasDecimal {
			if curGroupLen == 0 {
				return 0, false
			}
			pushGroup(curGroupLen)
		}
		groups := groupLens[:groupCount]
		if overflowGroups != nil {
			groups = overflowGroups
		}
		if !validParsedGroups(groups, fmt.groupingPattern, fmt.cldrThreeTwo) {
			return 0, false
		}
	}

	v, err := strconv.ParseFloat(string(clean), 64)
	if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, false
	}
	return v, true
}

func isFixedGroupingSeparator(s string) bool {
	for _, r := range s {
		if r == '\u066c' || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func matchDecimalSeparator(s string, fmt numberFormat) int {
	// Longest-prefix match across valid decimal candidates (fixed U+066B alias
	// and fmt.decimal when it does not collide with fixed grouping aliases).
	best := 0
	if strings.HasPrefix(s, "\u066b") {
		best = len("\u066b")
	}
	if fmt.decimal != "" && !isFixedGroupingSeparator(fmt.decimal) &&
		len(fmt.decimal) > best && strings.HasPrefix(s, fmt.decimal) {
		best = len(fmt.decimal)
	}
	return best
}

func matchGroupingSeparator(s string, fmt numberFormat) int {
	// U+066B is unconditionally a decimal alias per ADR-062 §4.2, never grouping.
	if strings.HasPrefix(s, "\u066b") {
		return 0
	}
	// Longest-prefix match across valid grouping candidates (U+066C, spaces,
	// fmt.grouping, and apostrophe equivalence) so multi-rune separators such
	// as "   " win over single-rune aliases.
	best := 0
	for _, sep := range [...]string{" ", "\u00a0", "\u202f", "\u2009", "\u066c"} {
		if len(sep) > best && strings.HasPrefix(s, sep) {
			best = len(sep)
		}
	}
	if fmt.grouping != "" && !strings.ContainsRune(fmt.grouping, '\u066b') &&
		(fmt.grouping != fmt.decimal || isFixedGroupingSeparator(fmt.decimal)) &&
		len(fmt.grouping) > best && strings.HasPrefix(s, fmt.grouping) {
		best = len(fmt.grouping)
	}
	if (fmt.grouping == "'" || fmt.grouping == "\u2019") && fmt.decimal != "'" && fmt.decimal != "\u2019" {
		if 1 > best && strings.HasPrefix(s, "'") {
			best = 1
		}
		if len("\u2019") > best && strings.HasPrefix(s, "\u2019") {
			best = len("\u2019")
		}
	}
	return best
}

func validParsedGroups(groups []int, pat platform.NumberGrouping, cldrThreeTwo bool) bool {
	if matchesGroupingPattern(groups, pat) {
		return true
	}
	if cldrThreeTwo {
		return matchesGroupingPattern(groups, platform.NumberGrouping{
			Kind:       platform.NumberGroupingPattern,
			Sizes:      [8]uint8{3},
			Count:      1,
			RepeatLast: true,
		})
	}
	return false
}

func matchesGroupingPattern(groups []int, pat platform.NumberGrouping) bool {
	if pat.Kind != platform.NumberGroupingPattern || pat.Count == 0 || len(groups) <= 1 {
		return false
	}
	for k := len(groups) - 1; k >= 0; k-- {
		idx := len(groups) - 1 - k
		if !pat.RepeatLast && idx >= int(pat.Count) {
			return k == 0 && groups[0] >= 1
		}
		want := int(pat.Sizes[min(idx, int(pat.Count)-1)])
		if k > 0 {
			if groups[k] != want {
				return false
			}
		} else if groups[0] < 1 || groups[0] > want {
			return false
		}
	}
	return true
}

// decimals returns the number of digits after the point v needs.
func decimals(v float64) int {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return len(s) - i - 1
	}
	return 0
}

func roundDigits(v float64, digits int) float64 {
	r, err := strconv.ParseFloat(strconv.FormatFloat(v, 'f', digits, 64), 64)
	if err != nil {
		return v
	}
	return r
}

func (f *NumberFieldElement) lowerFrame(b *builder, scope string) (*DivElement, bool) {
	th := b.th
	full := joinID(scope, f.id)
	ns := &numberState{}
	if f.id != "" {
		st := b.w.state(full)
		if s, ok := st.comp.(*numberState); ok {
			ns = s
		} else {
			st.comp = ns
		}
	}
	locale := b.w.app.locale
	if f.locale != nil {
		locale = *f.locale
	}
	spec := &numberSpec{
		value: f.value, min: f.min, max: max(f.min, f.max), step: f.step,
		precision: f.precision, onChange: f.onChange, state: ns,
		fmt:   locale.resolveNumberFormat(),
		codec: localeNumberCodec{},
	}
	// The field's own menu (Paste) edits the text the user left. Text the
	// user has not edited is formatted again, so a regional format change
	// never parses it with the new symbols (ADR-062 §4.3).
	editing := f.id != "" && (b.w.focus == full || onOrIn(b.w.focus, joinID(full, "menu")))
	if !sameNumber(ns.shown, f.value) || !editing || !ns.changed() {
		ns.reset(f.value, spec.format(f.value))
	}
	spec.edited = ns.edited

	// The field gets the identity and semantics (and a Field's label);
	// the row around it gets the style setters and paint bindings.
	fb := f.base
	fb.style, fb.st = Style{}, stateStyles{}
	var paint *paintBindings
	if fb.sem != nil && fb.sem.paint != nil {
		paint = fb.sem.paint
		c := *fb.sem
		c.paint = nil
		fb.sem = &c
	}
	readOnly := f.readOnly || b.formReadOnly()
	m := b.controlMetrics(&f.style)
	ctrlScale := m.scale
	field := (&TextFieldElement{base: fb, value: ns.text, readOnly: readOnly}).lowerWithMetrics(th, ns.text, nil, m, false)
	clearTypographyDefaults(field.defaults)
	field.role = RoleSpinButton
	field.tf.number = spec
	field.Grow(1).MinWidth(0).HeightAuto()
	if f.id != "" && !noStateStyles(&f.st) {
		// The anonymous row reads the field's state, never its paint style.
		spec.rowStyleID = full
		if len(f.st.hover) != 0 || len(f.st.active) != 0 {
			field.flags |= divHoverFullFrame
		}
		if len(f.st.active) != 0 {
			field.ActiveStyle(nil) // subscribe to press/release without styling the field
		}
	}

	d := &DivElement{base: base{style: f.style, st: f.st, disabled: f.disabled}}
	if paint != nil {
		d.attrs().paint = paint
	}
	def := &Style{}
	def.Row().AlignItems(Stretch).Gap(4).Height(m.minHeight).Width(120 * ctrlScale).Shrink(0).applyControlBodyDefaults(m.fontSize)
	d.defaults = def
	d.flags |= divSingleLineTextControl | divSingleLineInnerBorder
	d.children = []Element{field}
	if readOnly || f.id == "" {
		return d, false
	}
	stepButton := func(suffix string, icon IconName, steps float64) *DivElement {
		return Div().ID(f.id + "-" + suffix).Grow(1).AlignItems(Center).JustifyContent(Center).
			Cursor(CursorPointer).HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			ActiveStyle(func(s *Style) { s.Background(th.SurfaceActive) }).
			OnClick(func(cx *Cx) {
				if n := cx.w.presented.byID.get(full); n != nil && n.kind == kindTextField && n.tf.number != nil && !n.disabled {
					cx.w.setFocus(full, false)
					cx.w.numberStep(n, steps)
				}
			}).
			Child(Icon(icon).FontSize(10).TextColor(th.TextMuted))
	}
	stepper := Div().Column().Width(20).Shrink(0).Radius(m.radius).Border(1, th.Border).Background(th.Surface).
		OverflowHidden()
	// Keep the draft focused on press, then step only on click. The hidden
	// wrapper's busy boundary stops the focus search at the stepper even
	// inside a focusable row. The two buttons still handle their own clicks.
	stepper.sem = &semAttrs{exposure: semanticHidden, labelFor: full, busy: true}
	if f.disabled {
		stepper.Opacity(0.6) // as the field
	}
	stepper.Child(
		stepButton("increment", IconChevronUp, 1),
		Div().Height(1).Background(th.Border),
		stepButton("decrement", IconChevronDown, -1),
	)
	d.children = append(d.children, stepper)
	return d, false
}

// numberRowStyleID returns the state source of a NumberField's outer row.
func (d *DivElement) numberRowStyleID() string {
	if d.flags&divSingleLineInnerBorder != 0 && len(d.children) != 0 {
		if field, ok := d.children[0].(*DivElement); ok && field.tf != nil && field.tf.number != nil {
			return field.tf.number.rowStyleID
		}
	}
	return ""
}

// numberKey handles the keys that step number field n (unmodified) and
// reports whether it used e. Enter commits the text and is not used, so
// the field submits as text fields do.
func (w *windowRuntime) numberKey(n *node, e KeyEvent) bool {
	nf := n.tf.number
	switch e.Key {
	case KeyUp:
		w.numberStep(n, 1)
	case KeyDown:
		w.numberStep(n, -1)
	case KeyPageUp:
		w.numberStep(n, 10)
	case KeyPageDown:
		w.numberStep(n, -10)
	case KeyHome, KeyEnd:
		bound := nf.min
		if e.Key == KeyEnd {
			bound = nf.max
		}
		if math.IsInf(bound, 0) {
			return false // moves the caret
		}
		w.numberSet(n, bound)
	case KeyEnter:
		w.numberCommit(n)
		return false
	default:
		return false
	}
	return true
}

// numberStep adds steps steps to the number in field n's text (or to its
// value when the text is not a number).
func (w *windowRuntime) numberStep(n *node, steps float64) {
	// Accessibility steps must respect the same preedit lock as AXSetValue.
	if w.composing && w.focus == n.id {
		return
	}
	nf := n.tf.number
	text := n.value
	if ns := nf.state; ns != nil {
		text = ns.text
		if ns.edited && text == ns.draftBase {
			text = nf.format(ns.shown) // restored before a rebuild under the new locale
		}
	}
	from, ok := nf.parse(text)
	if !ok {
		from = nf.shownValue()
	}
	next := from + steps*nf.step
	if !finite64(next) {
		return
	}
	// Rounded to the decimals of the step and the start: 0.1 + 0.2 is 0.3.
	w.numberSet(n, roundDigits(next, max(decimals(nf.step), decimals(from))))
}

// numberCommit makes the text of number field n its value; text that is
// not a number reverts.
func (w *windowRuntime) numberCommit(n *node) {
	w.numberCommitTo(n, nil)
}

func (w *windowRuntime) numberCommitTo(n *node, dst *[]postCommitEvent) {
	nf := n.tf.number
	text := n.value
	if nf.state != nil {
		text = nf.state.text
	}
	expected := nf.format(nf.shownValue())
	// Never parse restored text with new symbols or round an unedited value.
	if text != expected && (nf.state == nil || nf.state.changed()) {
		if v, ok := nf.parse(text); ok {
			w.numberSetTo(n, v, dst)
			return
		}
	}
	if nf.state != nil {
		nf.state.reset(nf.state.shown, expected)
	}
	if text != expected {
		if st := w.states[n.id]; st != nil && st.edit != nil {
			st.edit.reset(expected)
		}
		w.refreshField(n, causeEvent)
	}
}

// numberSet shows v, rounded and clamped, in number field n and reports it
// when it differs from the value the field showed.
func (w *windowRuntime) numberSet(n *node, v float64) {
	w.numberSetTo(n, v, nil)
}

func (w *windowRuntime) numberSetTo(n *node, v float64, dst *[]postCommitEvent) {
	nf := n.tf.number
	prev := nf.shownValue()
	v = nf.fit(v)
	if !finite64(v) {
		return
	}
	formatted := nf.format(v)
	if nf.state != nil {
		nf.state.reset(v, formatted)
	}
	if st := w.states[n.id]; st != nil && st.edit != nil {
		st.edit.reset(formatted)
	}
	queued := false
	if !sameNumber(v, prev) && nf.onChange != nil {
		if dst != nil {
			*dst = append(*dst, postCommitEvent{
				kind:      postCommitNumberChange,
				id:        n.id,
				owner:     n.owner,
				dir:       n.ts.layoutDirection,
				th:        w.nodeTheme(n),
				onNumber:  nf.onChange,
				numberVal: v,
			})
			queued = true
		} else {
			nf.onChange(w.nodeContext(n), v)
		}
	}
	if queued {
		// Defer view invalidation until postCommitNumberChange runs afterHandler at
		// boundary 3 so a build-time relayout pass does not clear dirty first.
		w.markDirty()
	} else {
		w.refreshField(n, causeEvent)
	}
}
