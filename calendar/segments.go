package calendar

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
)

type segmentValue struct {
	number int
	set    bool
}

type segmentDraft [cldr.Period + 1]segmentValue

func (d *segmentDraft) set(part cldr.DateField, number int) {
	d[part] = segmentValue{number: number, set: true}
}

type segmentFieldState struct {
	draft        segmentDraft
	external     string
	committed    string
	typed        string
	periodPrefix string
	edit         cldr.DateField
	typing       bool
	invalid      bool
	twelve       bool
}

type pendingSegmentInput struct {
	part  cldr.DateField
	text  string
	valid bool
}

func (p *pendingSegmentInput) set(part cldr.DateField, text string) {
	p.part = part
	p.text = text
	p.valid = true
}

func (p *pendingSegmentInput) take(part cldr.DateField) (string, bool) {
	if !p.valid || p.part != part {
		return "", false
	}
	text := p.text
	*p = pendingSegmentInput{}
	return text, true
}

func (p *pendingSegmentInput) clear(part cldr.DateField) {
	if p.valid && p.part == part {
		*p = pendingSegmentInput{}
	}
}

// segmentAdapter defines the value-kind operations consumed by segmentEngine.
// TimeField uses timeAdapter now, and M2.5b-2 DateField/DateRangeField can
// plug into the same engine without changing segment input logic.
type segmentAdapter struct {
	fromISO     func(iso string, twelve bool) segmentDraft
	parsePaste  func(text string, twelve bool) (segmentDraft, bool)
	partBounds  func(part cldr.DateField, twelve bool) (lo, hi, digits int)
	convertMode func(state segmentFieldState, nextTwelve bool) segmentFieldState
	evaluate    func(cx *core.Cx, state segmentFieldState, count, needed int, blur bool) segmentFieldState
	canEdit     func() bool
}

type segmentConfig struct {
	dates    cldr.DateData
	tokens   []dateformat.SegmentToken
	twelve   bool
	readOnly bool
	disabled bool
	external string
}

type segmentEngine struct {
	adapter segmentAdapter
	state   *core.State[segmentFieldState]
	fields  [cldr.Period + 1]*core.TextFieldState
	refs    [cldr.Period + 1]*core.Ref
	pending pendingSegmentInput
}

func newSegmentEngine(adapter segmentAdapter, initial segmentConfig) segmentEngine {
	st := reconcileSegmentState(segmentFieldState{}, false, initial.external, initial.twelve, adapter)
	eng := segmentEngine{
		adapter: adapter,
		state:   core.NewState(st),
	}
	for i := range eng.fields {
		eng.fields[i] = core.NewTextFieldState("")
		eng.refs[i] = core.NewRef()
	}
	for _, tok := range initial.tokens {
		if tok.Width == 0 {
			continue
		}
		display := segmentDisplayText(initial.dates, tok, st)
		eng.fields[tok.Part].SetText(display)
		eng.fields[tok.Part].SetSelection(core.CollapsedSelection(len(display)))
		eng.fields[tok.Part].ClearHistory()
	}
	return eng
}

func reconcileSegmentState(
	state segmentFieldState,
	exists bool,
	external string,
	twelve bool,
	adapter segmentAdapter,
) segmentFieldState {
	if !exists || state.external != external {
		if !exists || state.committed != external {
			state.draft = adapter.fromISO(external, twelve)
			state.committed = external
			state.invalid = false
			state.typing = false
			state.periodPrefix = ""
			state.twelve = twelve
		}
		state.external = external
	}
	if state.twelve != twelve {
		state = adapter.convertMode(state, twelve)
	}
	return state
}

func segmentDisplayValue(dates cldr.DateData, token dateformat.SegmentToken, value segmentValue) string {
	if !value.set {
		return ""
	}
	if token.Part == cldr.Period {
		return dates.DayPeriod(value.number == 2)
	}
	var buf [8]byte
	return string(dateformat.AppendNumber(buf[:0], value.number, token.Width))
}

func segmentDisplayText(dates cldr.DateData, token dateformat.SegmentToken, state segmentFieldState) string {
	value := state.draft[token.Part]
	if token.Part == cldr.Period && !value.set {
		return state.periodPrefix
	}
	return segmentDisplayValue(dates, token, value)
}

func formatSegmentDraft(dates cldr.DateData, tokens []dateformat.SegmentToken, draft segmentDraft) string {
	var text strings.Builder
	for _, token := range tokens {
		if token.Width == 0 {
			text.WriteString(token.Literal)
		} else {
			text.WriteString(segmentDisplayValue(dates, token, draft[token.Part]))
		}
	}
	return text.String()
}

func (e *segmentEngine) syncExternal(cfg segmentConfig) segmentFieldState {
	cur := e.state.Peek()
	next := reconcileSegmentState(cur, true, cfg.external, cfg.twelve, e.adapter)
	if next != cur {
		e.state.Set(next)
	}
	e.syncTextFields(cfg, next)
	return next
}

func (e *segmentEngine) syncTextFields(cfg segmentConfig, state segmentFieldState) {
	for _, tok := range cfg.tokens {
		if tok.Width == 0 {
			continue
		}
		display := segmentDisplayText(cfg.dates, tok, state)
		tf := e.fields[tok.Part]
		if tf.PeekText() != display {
			tf.SetText(display)
			tf.SetSelection(core.CollapsedSelection(len(display)))
			tf.ClearHistory()
		}
	}
}

func (e *segmentEngine) save(cfg segmentConfig, next segmentFieldState) {
	e.state.Set(next)
	e.syncTextFields(cfg, next)
}

func (e *segmentEngine) currentState(cfg segmentConfig) segmentFieldState {
	return reconcileSegmentState(e.state.Peek(), true, cfg.external, cfg.twelve, e.adapter)
}

func (e *segmentEngine) editable(cfg segmentConfig) bool {
	return e.adapter.canEdit() && !cfg.readOnly && !cfg.disabled
}

func (e *segmentEngine) canAcceptInput(cfg segmentConfig, part cldr.DateField, input string) bool {
	if !e.editable(cfg) || input == "" {
		return false
	}
	state := e.currentState(cfg)
	if part == cldr.Period {
		prefix := ""
		if state.typing && state.edit == part {
			prefix = state.periodPrefix
		}
		candidate := strings.ToLower(prefix + input)
		am := strings.HasPrefix(strings.ToLower(cfg.dates.DayPeriod(false)), candidate)
		pm := strings.HasPrefix(strings.ToLower(cfg.dates.DayPeriod(true)), candidate)
		return am || pm
	}
	if !isASCIIDigits(input) {
		return false
	}
	_, hi, digits := e.adapter.partBounds(part, cfg.twelve)
	typed := ""
	if state.typing && state.edit == part {
		typed = state.typed
	}
	next := typed + input
	if len(next) > digits {
		return false
	}
	number, err := strconv.Atoi(next)
	return err == nil && number <= hi
}

func isASCIIDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func (e *segmentEngine) inputFilter(cfg segmentConfig, part cldr.DateField) core.InputFilter {
	return func(ch core.TextEditChange) (string, core.TextSelection, bool) {
		if !e.canAcceptInput(cfg, part, ch.Inserted) {
			return "", ch.OldSelection, false
		}
		e.pending.set(part, ch.Inserted)
		if ch.NewText != ch.OldText {
			return ch.NewText, ch.NewSelection, true
		}
		// Flip the caret between endpoints so EditableText always fires
		// OnSelectionChange when the typed text equals OldText.
		return ch.OldText, alternateSelection(ch.OldText, ch.OldSelection), true
	}
}

func alternateSelection(text string, sel core.TextSelection) core.TextSelection {
	start := core.CollapsedSelection(0)
	if sel != start {
		return start
	}
	return core.CollapsedSelection(len(text))
}

func (e *segmentEngine) consumePending(cx *core.Cx, cfg segmentConfig, part cldr.DateField) {
	input, ok := e.pending.take(part)
	if !ok {
		return
	}
	e.typeText(cx, cfg, part, input)
}

func (e *segmentEngine) typeText(cx *core.Cx, cfg segmentConfig, part cldr.DateField, input string) {
	if !e.editable(cfg) || input == "" {
		return
	}
	state := e.currentState(cfg)
	if !state.typing || state.edit != part {
		state.typed = ""
	}
	state.typing = true
	state.edit = part
	state.invalid = false
	if part == cldr.Period {
		e.typePeriod(cx, cfg, state, input)
		return
	}
	if !isASCIIDigits(input) {
		e.syncTextFields(cfg, state)
		return
	}
	_, hi, digits := e.adapter.partBounds(part, cfg.twelve)
	state.typed += input
	if len(state.typed) > digits {
		e.syncTextFields(cfg, state)
		return
	}
	number, err := strconv.Atoi(state.typed)
	if err != nil || number > hi {
		e.syncTextFields(cfg, state)
		return
	}
	state.draft.set(part, number)
	if len(state.typed) == digits || number*10 > hi {
		state.typing = false
		next := e.evaluate(cx, cfg, state, false)
		e.save(cfg, next)
		e.move(cx, cfg, part, 1)
		return
	}
	e.save(cfg, state)
}

func (e *segmentEngine) typePeriod(cx *core.Cx, cfg segmentConfig, state segmentFieldState, input string) {
	candidate := strings.ToLower(state.periodPrefix + input)
	am := strings.HasPrefix(strings.ToLower(cfg.dates.DayPeriod(false)), candidate)
	pm := strings.HasPrefix(strings.ToLower(cfg.dates.DayPeriod(true)), candidate)
	if !am && !pm {
		e.syncTextFields(cfg, state)
		return
	}
	if am && pm {
		state.draft[cldr.Period] = segmentValue{}
		state.periodPrefix = candidate
		e.save(cfg, state)
		return
	}
	pick := 1
	if pm {
		pick = 2
	}
	state.draft.set(cldr.Period, pick)
	state.periodPrefix = ""
	state.typing = false
	next := e.evaluate(cx, cfg, state, false)
	e.save(cfg, next)
	e.move(cx, cfg, cldr.Period, 1)
}

func (e *segmentEngine) keyDown(cx *core.Cx, cfg segmentConfig, part cldr.DateField, ev core.KeyEvent) bool {
	if ev.Modifiers != core.ModifierNone {
		return false
	}
	key := logicalHorizontalKey(cx.LayoutDirection(), ev.Key)
	if key == core.KeyLeft || key == core.KeyRight {
		e.pending.clear(part)
		delta := 1
		if key == core.KeyLeft {
			delta = -1
		}
		e.move(cx, cfg, part, delta)
		return true
	}
	if !e.editable(cfg) {
		return false
	}
	switch ev.Key {
	case core.KeyUp, core.KeyDown:
		e.pending.clear(part)
		delta := 1
		if ev.Key == core.KeyDown {
			delta = -1
		}
		e.step(cx, cfg, part, delta)
	case core.KeyBackspace, core.KeyDelete:
		e.pending.clear(part)
		e.erase(cx, cfg, part, ev.Key == core.KeyDelete)
	case core.KeyEnter:
		e.pending.clear(part)
		state := e.currentState(cfg)
		if !state.typing {
			return false
		}
		state.typing = false
		next := e.evaluate(cx, cfg, state, false)
		e.save(cfg, next)
	default:
		return false
	}
	return true
}

func logicalHorizontalKey(dir core.LayoutDirection, key core.KeyName) core.KeyName {
	if dir != core.LayoutDirectionRightToLeft {
		return key
	}
	switch key {
	case core.KeyLeft:
		return core.KeyRight
	case core.KeyRight:
		return core.KeyLeft
	default:
		return key
	}
}

func (e *segmentEngine) move(cx *core.Cx, cfg segmentConfig, part cldr.DateField, delta int) {
	idx := -1
	for i, token := range cfg.tokens {
		if token.Width != 0 && token.Part == part {
			idx = i
			break
		}
	}
	for i := idx + delta; idx >= 0 && i >= 0 && i < len(cfg.tokens); i += delta {
		if cfg.tokens[i].Width != 0 {
			e.refs[cfg.tokens[i].Part].Focus(cx)
			return
		}
	}
}

func (e *segmentEngine) erase(cx *core.Cx, cfg segmentConfig, part cldr.DateField, clearAll bool) {
	state := e.currentState(cfg)
	value := state.draft[part]
	if !clearAll && !value.set && (part != cldr.Period || state.periodPrefix == "") {
		e.move(cx, cfg, part, -1)
		return
	}
	text := eraseSourceText(state, part, value, clearAll)
	if len(text) > 0 {
		_, size := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-size]
	}
	state.typing = len(text) > 0
	state.edit = part
	state.typed = text
	state.draft[part] = segmentValue{}
	if part == cldr.Period {
		state.periodPrefix = text
	} else if len(text) > 0 {
		number, _ := strconv.Atoi(text)
		state.draft.set(part, number)
	}
	next := e.evaluate(cx, cfg, state, false)
	// A shorter number can already be valid. Committing it clears typing,
	// but the next digit still extends the prefix while focus remains here.
	if state.typing && part != cldr.Period && cx.FocusedNode() == e.refs[part].NodeID() {
		if !next.typing && next.edit == part && next.typed == text {
			next.typing = true
		}
	}
	e.save(cfg, next)
}

func eraseSourceText(state segmentFieldState, part cldr.DateField, value segmentValue, clearAll bool) string {
	if clearAll {
		return ""
	}
	if part == cldr.Period {
		return state.periodPrefix
	}
	if state.typing && state.edit == part {
		return state.typed
	}
	if value.set {
		return strconv.Itoa(value.number)
	}
	return ""
}

func (e *segmentEngine) step(cx *core.Cx, cfg segmentConfig, part cldr.DateField, delta int) {
	if !e.editable(cfg) {
		return
	}
	state := e.currentState(cfg)
	lo, hi, _ := e.adapter.partBounds(part, cfg.twelve)
	nextVal := lo
	if value := state.draft[part]; value.set && value.number >= lo {
		nextVal = value.number + delta
	} else if delta < 0 {
		nextVal = hi
	}
	if nextVal < lo {
		nextVal = hi
	}
	if nextVal > hi {
		nextVal = lo
	}
	state.typing = false
	if part == cldr.Period {
		state.periodPrefix = ""
	}
	state.draft.set(part, nextVal)
	next := e.evaluate(cx, cfg, state, false)
	e.save(cfg, next)
}

func (e *segmentEngine) setPart(cx *core.Cx, cfg segmentConfig, part cldr.DateField, number int) bool {
	lo, hi, _ := e.adapter.partBounds(part, cfg.twelve)
	if !e.editable(cfg) || number < lo || number > hi {
		return false
	}
	state := e.currentState(cfg)
	state.typing = false
	if part == cldr.Period {
		state.periodPrefix = ""
	}
	state.draft.set(part, number)
	next := e.evaluate(cx, cfg, state, false)
	e.save(cfg, next)
	return true
}

func (e *segmentEngine) paste(cx *core.Cx, cfg segmentConfig, text string) bool {
	if !e.editable(cfg) {
		return true
	}
	trimmed := strings.TrimSpace(text)
	draft, ok := e.adapter.parsePaste(trimmed, cfg.twelve)
	if !ok {
		boundsFn := func(part cldr.DateField) (int, int, int) {
			return e.adapter.partBounds(part, cfg.twelve)
		}
		values, set, matched := dateformat.ParsePattern(trimmed, cfg.tokens, cfg.dates, boundsFn)
		if !matched {
			return true
		}
		for i := range values {
			if set[i] {
				draft[i] = segmentValue{number: values[i], set: true}
			}
		}
	}
	state := e.currentState(cfg)
	state.draft = draft
	state.typing = false
	state.periodPrefix = ""
	next := e.evaluate(cx, cfg, state, false)
	if next.invalid {
		return true
	}
	e.save(cfg, next)
	return true
}

func (e *segmentEngine) editEnd(cx *core.Cx, cfg segmentConfig, part cldr.DateField) {
	e.pending.clear(part)
	if !e.editable(cfg) {
		return
	}
	focused := cx.FocusedNode()
	inside := e.containsNode(cfg, focused)
	state := e.currentState(cfg)
	if !state.typing && state.periodPrefix == "" && !state.invalid && state.draft == e.adapter.fromISO(state.committed, cfg.twelve) {
		return
	}
	state.typing = false
	next := e.evaluate(cx, cfg, state, !inside)
	e.save(cfg, next)
}

func (e *segmentEngine) containsNode(cfg segmentConfig, id core.NodeID) bool {
	if id == 0 {
		return false
	}
	for _, tok := range cfg.tokens {
		if tok.Width != 0 && e.refs[tok.Part].NodeID() == id {
			return true
		}
	}
	return false
}

func (e *segmentEngine) evaluate(cx *core.Cx, cfg segmentConfig, state segmentFieldState, blur bool) segmentFieldState {
	count, needed := 0, 0
	for _, tok := range cfg.tokens {
		if tok.Width == 0 {
			continue
		}
		needed++
		if state.draft[tok.Part].set {
			count++
		}
	}
	return e.adapter.evaluate(cx, state, count, needed, blur)
}

func segmentWidth(dates cldr.DateData, token dateformat.SegmentToken, digits int, fontSize, textScale float32) float32 {
	segFont := fontSize
	if textScale > 0 {
		segFont *= textScale
	}
	if token.Part == cldr.Period {
		widthChars := max(
			2,
			utf8.RuneCountInString(dates.DayPeriod(false)),
			utf8.RuneCountInString(dates.DayPeriod(true)),
		)
		return float32(widthChars)*segFont + 8
	}
	return float32(digits)*segFont*0.68 + 8
}
