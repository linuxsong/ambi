package calendar

import (
	"strconv"
	"strings"
	"unicode"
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
	draft     segmentDraft
	external  string
	committed string
	typed     string
	edit      cldr.DateField
	typing    bool
	invalid   bool
	twelve    bool
	rev       uint64
}

func (s segmentFieldState) pendingPeriodPrefix() string {
	if !s.draft[cldr.Period].set && s.edit == cldr.Period {
		return s.typed
	}
	return ""
}

func (s segmentFieldState) hasSelectedPeriodBuffer() bool {
	return s.edit == cldr.Period && s.draft[cldr.Period].set && s.typed != ""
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
	adapter   segmentAdapter
	state     *core.State[segmentFieldState]
	synced    segmentFieldState
	hasSynced bool
	refs      [cldr.Period + 1]*core.Ref
}

func newSegmentEngine(adapter segmentAdapter, initial segmentConfig) segmentEngine {
	st := reconcileSegmentState(segmentFieldState{}, false, initial.external, initial.twelve, adapter)
	eng := segmentEngine{
		adapter:   adapter,
		state:     core.NewState(st),
		synced:    st,
		hasSynced: true,
	}
	for i := range eng.refs {
		eng.refs[i] = core.NewRef()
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
			state.typed = ""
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
		return state.pendingPeriodPrefix()
	}
	if state.typing && state.edit == token.Part && state.typed != "" && !value.set {
		return state.typed
	}
	if state.typing && state.edit == token.Part && state.typed != "" && strings.TrimLeft(state.typed, "0") == "" && token.Part != cldr.Period {
		return state.typed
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

func (e *segmentEngine) baseState(raw segmentFieldState) segmentFieldState {
	if e.hasSynced && e.synced.rev == raw.rev {
		return e.synced
	}
	return raw
}

// syncExternal records the committed reconciliation snapshot for the current
// state revision without calling State.Set, avoiding a redundant rebuild frame
// after Build has already reconciled the new external props or locale.
func (e *segmentEngine) syncExternal(cfg segmentConfig) {
	raw := e.state.Peek()
	next := reconcileSegmentState(e.baseState(raw), true, cfg.external, cfg.twelve, e.adapter)
	if !e.editable(cfg) && next.hasSelectedPeriodBuffer() {
		next.typed = ""
	}
	next.rev = raw.rev
	e.synced = next
	e.hasSynced = true
}

func (e *segmentEngine) save(next segmentFieldState) {
	raw := e.state.Peek()
	cur := e.baseState(raw)
	next.rev = cur.rev
	if next == cur {
		return
	}
	next.rev = raw.rev + 1
	e.state.Set(next)
}

func (e *segmentEngine) currentState(cfg segmentConfig) segmentFieldState {
	return reconcileSegmentState(e.baseState(e.state.Peek()), true, cfg.external, cfg.twelve, e.adapter)
}

func (e *segmentEngine) editable(cfg segmentConfig) bool {
	return e.adapter.canEdit() && !cfg.readOnly && !cfg.disabled
}

func isASCIIDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func normalizePeriodText(s string) string {
	return strings.ToLower(dateformat.NormalizePasteText(s))
}

func stripPeriodPunctSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPunct(r) || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func matchPeriodPrefix(dates cldr.DateData, cand string) (am, pm bool) {
	if cand == "" {
		return false, false
	}
	amText := normalizePeriodText(dates.DayPeriod(false))
	pmText := normalizePeriodText(dates.DayPeriod(true))
	am = strings.HasPrefix(amText, cand)
	pm = strings.HasPrefix(pmText, cand)
	if am || pm {
		return am, pm
	}
	cs := stripPeriodPunctSpace(cand)
	if cs == "" {
		return false, false
	}
	am = strings.HasPrefix(stripPeriodPunctSpace(amText), cs)
	pm = strings.HasPrefix(stripPeriodPunctSpace(pmText), cs)
	return am, pm
}

func exactPeriodMatch(dates cldr.DateData, prefix string) (int, bool) {
	if prefix == "" {
		return 0, false
	}
	am := normalizePeriodText(dates.DayPeriod(false))
	pm := normalizePeriodText(dates.DayPeriod(true))
	cand := normalizePeriodText(prefix)
	isAM := am != "" && cand == am
	isPM := pm != "" && cand == pm
	if !isAM && !isPM {
		am = stripPeriodPunctSpace(am)
		pm = stripPeriodPunctSpace(pm)
		cand = stripPeriodPunctSpace(cand)
		if cand != "" {
			isAM = am != "" && cand == am
			isPM = pm != "" && cand == pm
		}
	}
	if isAM == isPM {
		return 0, false
	}
	if isAM {
		return 1, true
	}
	return 2, true
}

func (e *segmentEngine) resolveExactPeriod(state segmentFieldState, dates cldr.DateData) (segmentFieldState, bool) {
	pick, ok := exactPeriodMatch(dates, state.pendingPeriodPrefix())
	if !ok {
		return state, false
	}
	state.draft.set(cldr.Period, pick)
	state.typed = ""
	state.typing = false
	return state, true
}

func (e *segmentEngine) focus(cfg segmentConfig, part cldr.DateField) {
	if part != cldr.Period || !e.editable(cfg) {
		return
	}
	state := e.currentState(cfg)
	if state.hasSelectedPeriodBuffer() {
		state.typed = ""
		e.save(state)
	}
}

func (e *segmentEngine) typeText(cx *core.Cx, cfg segmentConfig, part cldr.DateField, input string) {
	if !e.editable(cfg) || input == "" {
		return
	}
	state := e.currentState(cfg)
	if part == cldr.Period {
		e.typePeriod(cx, cfg, state, input)
		return
	}
	if !state.typing || state.edit != part {
		state.typed = ""
	}
	state.typing = true
	state.edit = part
	state.invalid = false
	if !isASCIIDigits(input) {
		return
	}
	lo, hi, digits := e.adapter.partBounds(part, cfg.twelve)
	state.typed += input
	if len(state.typed) > digits {
		return
	}
	number, err := strconv.Atoi(state.typed)
	if err != nil || number > hi {
		return
	}
	complete := len(state.typed) == digits || number*10 > hi
	if complete && number < lo {
		// Reject impossible values like "00" in 12-hour mode without storing a ghost zero.
		state.typed = ""
		state.typing = false
		e.save(state)
		return
	}
	if !complete && number < lo {
		// Keep leading zero as pending text without writing an invalid numeric value into draft.
		e.save(state)
		return
	}
	state.draft.set(part, number)
	if complete {
		state.typing = false
		next := e.evaluate(cx, cfg, state, false)
		e.save(next)
		e.move(cx, cfg, part, 1)
		return
	}
	e.save(state)
}

func (e *segmentEngine) typePeriod(cx *core.Cx, cfg segmentConfig, state segmentFieldState, input string) {
	normIn := normalizePeriodText(input)
	if normIn == "" {
		return
	}
	prefix := ""
	if state.edit == cldr.Period {
		prefix = state.typed
	}
	cand := prefix + normIn
	am, pm := matchPeriodPrefix(cfg.dates, cand)
	if !am && !pm && prefix != "" {
		cand = normIn
		am, pm = matchPeriodPrefix(cfg.dates, cand)
	}
	if !am && !pm {
		return
	}
	state.edit = cldr.Period
	state.invalid = false
	if am && pm {
		state.draft[cldr.Period] = segmentValue{}
		state.typed = cand
		state.typing = true
		e.save(state)
		return
	}
	pick := 1
	if pm {
		pick = 2
	}
	state.draft.set(cldr.Period, pick)
	state.typing = false
	state.typed = ""
	next := e.evaluate(cx, cfg, state, false)
	next.edit = cldr.Period
	next.typed = cand
	next.typing = false
	e.save(next)
	e.move(cx, cfg, cldr.Period, 1)
}

func (e *segmentEngine) keyDown(cx *core.Cx, cfg segmentConfig, part cldr.DateField, ev core.KeyEvent) bool {
	if ev.Modifiers != core.ModifierNone {
		return false
	}
	key := logicalHorizontalKey(cx.LayoutDirection(), ev.Key)
	if key == core.KeyLeft || key == core.KeyRight {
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
		delta := 1
		if ev.Key == core.KeyDown {
			delta = -1
		}
		e.step(cx, cfg, part, delta)
	case core.KeyBackspace, core.KeyDelete:
		e.erase(cx, cfg, part, ev.Key == core.KeyDelete)
	case core.KeyEnter:
		return e.commitOnEnter(cx, cfg)
	default:
		return false
	}
	return true
}

func (e *segmentEngine) commitOnEnter(cx *core.Cx, cfg segmentConfig) bool {
	state := e.currentState(cfg)
	if resolved, ok := e.resolveExactPeriod(state, cfg.dates); ok {
		next := e.evaluate(cx, cfg, resolved, false)
		e.save(next)
		return true
	}
	if !state.typing {
		return false
	}
	state.typing = false
	next := e.evaluate(cx, cfg, state, false)
	e.save(next)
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
	hasPending := (part == cldr.Period && state.pendingPeriodPrefix() != "") ||
		(part != cldr.Period && state.typing && state.edit == part && state.typed != "")
	if !clearAll && !value.set && !hasPending {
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
	if part != cldr.Period && len(text) > 0 {
		lo, _, _ := e.adapter.partBounds(part, cfg.twelve)
		if number, err := strconv.Atoi(text); err == nil && number >= lo {
			state.draft.set(part, number)
		}
	}
	next := e.evaluate(cx, cfg, state, false)
	// A shorter number can already be valid. Committing it clears typing and typed,
	// so restore them while focus remains on this segment so the next digit extends it.
	if state.typing && part != cldr.Period && cx.FocusedNode() == e.refs[part].NodeID() {
		if !next.typing && next.edit == part {
			next.typing = true
			next.typed = text
		}
	}
	e.save(next)
}

func eraseSourceText(state segmentFieldState, part cldr.DateField, value segmentValue, clearAll bool) string {
	if clearAll {
		return ""
	}
	if part == cldr.Period {
		return state.pendingPeriodPrefix()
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
	if state.edit == part {
		state.typed = ""
	}
	state.draft.set(part, nextVal)
	next := e.evaluate(cx, cfg, state, false)
	e.save(next)
}

func (e *segmentEngine) setPart(cx *core.Cx, cfg segmentConfig, part cldr.DateField, number int) bool {
	lo, hi, _ := e.adapter.partBounds(part, cfg.twelve)
	if !e.editable(cfg) || number < lo || number > hi {
		return false
	}
	state := e.currentState(cfg)
	state.typing = false
	if state.edit == part {
		state.typed = ""
	}
	state.draft.set(part, number)
	next := e.evaluate(cx, cfg, state, false)
	if next.invalid {
		return false
	}
	e.save(next)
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
	state.typed = ""
	next := e.evaluate(cx, cfg, state, false)
	if next.invalid {
		return true
	}
	e.save(next)
	return true
}

func (e *segmentEngine) blur(cx *core.Cx, cfg segmentConfig) {
	if !e.editable(cfg) {
		return
	}
	inside := e.containsNode(cfg, cx.FocusedNode())
	state := e.currentState(cfg)
	if !state.typing && state.typed == "" && !state.invalid && state.draft == e.adapter.fromISO(state.committed, cfg.twelve) {
		return
	}
	if resolved, ok := e.resolveExactPeriod(state, cfg.dates); ok {
		state = resolved
	}
	state.typing = false
	if state.edit != cldr.Period || state.draft[cldr.Period].set {
		state.typed = ""
	}
	next := e.evaluate(cx, cfg, state, !inside)
	e.save(next)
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
