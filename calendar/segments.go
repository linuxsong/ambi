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
	raw    string // only inactive, unparsed text; must be "" whenever set == true
}

type activeBuffer struct {
	part cldr.DateField
	text string // empty means no active buffer
}

type segmentAppliedMode struct {
	twelve      bool
	showSeconds bool
	amText      string
	pmText      string
}

type draftInvalidReason uint8

const (
	invalidNone draftInvalidReason = iota
	invalidIncomplete
	invalidDate
	invalidOutOfRange
	invalidInvertedRange
	invalidUnavailable
)

type evalOutcome uint8

const (
	outcomeValid evalOutcome = iota
	outcomeEmpty
	outcomeIncomplete
	outcomeInvalid
)

type segmentDraft [cldr.Period + 1]segmentValue

func (d *segmentDraft) set(part cldr.DateField, number int) {
	d[part] = segmentValue{number: number, set: true}
}

func (d *segmentDraft) setRaw(part cldr.DateField, raw string) {
	d[part] = segmentValue{raw: raw}
}

func (d *segmentDraft) clear(part cldr.DateField) {
	d[part] = segmentValue{}
}

type segmentFieldState struct {
	draft         segmentDraft
	activeBuf     activeBuffer
	external      string
	committed     string
	appliedMode   segmentAppliedMode
	invalidReason draftInvalidReason
}

func (s segmentFieldState) hasSelectedPeriodBuffer() bool {
	return s.activeBuf.part == cldr.Period && s.draft[cldr.Period].set && s.activeBuf.text != ""
}

func (s segmentFieldState) hasActiveNumericPrefix() bool {
	return s.activeBuf.text != "" && s.activeBuf.part != cldr.Period && s.draft[s.activeBuf.part].set
}

func (s segmentFieldState) activeTextFor(part cldr.DateField) string {
	if s.activeBuf.part == part {
		return s.activeBuf.text
	}
	return ""
}

type evaluation struct {
	outcome       evalOutcome
	canonicalWire string
	invalidReason draftInvalidReason
}

type visibleDraftSummary struct {
	needed              int
	setCount            int
	anyUnresolved       bool
	fullWidthOutOfRange bool
}

type enterRepeatState struct {
	key      core.Keystroke
	consumed bool
	valid    bool
}

// segmentAdapter defines the value-kind operations consumed by segmentEngine.
// TimeField and DateField plug into the same engine with pure evaluation and
// explicit commit/draft callbacks.
type segmentAdapter struct {
	fromISO            func(iso string, mode segmentAppliedMode) segmentDraft
	parsePaste         func(text string, mode segmentAppliedMode) (segmentDraft, bool)
	partBounds         func(part cldr.DateField, mode segmentAppliedMode) (lo, hi, digits int)
	convertHourCycle   func(state segmentFieldState, cfg segmentConfig) segmentFieldState
	convertSeconds     func(state segmentFieldState, cfg segmentConfig) segmentFieldState
	evaluate           func(cfg segmentConfig, state segmentFieldState, exposeIncomplete bool) evaluation
	onCommit           func(cx *core.Cx, canonicalWire string)
	onDraftChange      func(cx *core.Cx, pending bool)
	onBeforeAcceptEdit func(cx *core.Cx)
	resolveConfig      func(cx *core.Cx) segmentConfig
}

type segmentConfig struct {
	dates    cldr.DateData
	tokens   []dateformat.SegmentToken
	mode     segmentAppliedMode
	readOnly bool
	disabled bool
	external string
}

type segmentEngine struct {
	adapter             segmentAdapter
	state               *core.State[segmentFieldState]
	refs                [cldr.Period + 1]*core.Ref
	enterRepeat         enterRepeatState
	lastNotifiedPending bool
}

func newSegmentEngine(adapter segmentAdapter, initial segmentConfig) segmentEngine {
	st := segmentFieldState{
		draft:       adapter.fromISO(initial.external, initial.mode),
		external:    initial.external,
		committed:   initial.external,
		appliedMode: initial.mode,
	}
	eng := segmentEngine{
		adapter: adapter,
		state:   core.NewState(st),
	}
	for i := range eng.refs {
		eng.refs[i] = core.NewRef()
	}
	return eng
}

func isAllZeros(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] != '0' {
			return false
		}
	}
	return true
}

func isLeadingZeroFallback(state segmentFieldState, part cldr.DateField, lo, digits int) bool {
	return part != cldr.Period &&
		digits == 2 &&
		lo > 0 &&
		state.activeBuf.part == part &&
		isAllZeros(state.activeBuf.text) &&
		state.draft[part].set
}

func segmentUnresolvedText(state segmentFieldState, part cldr.DateField, lo, digits int) string {
	if part == cldr.Period {
		if state.draft[cldr.Period].set {
			return ""
		}
		if text := state.activeTextFor(cldr.Period); text != "" {
			return text
		}
		return state.draft[cldr.Period].raw
	}
	if isLeadingZeroFallback(state, part, lo, digits) {
		return state.activeBuf.text
	}
	if !state.draft[part].set {
		if text := state.activeTextFor(part); text != "" {
			return text
		}
	}
	return state.draft[part].raw
}

func inspectVisibleDraft(
	cfg segmentConfig,
	state segmentFieldState,
	bounds func(cldr.DateField, segmentAppliedMode) (int, int, int),
) visibleDraftSummary {
	var summary visibleDraftSummary
	for _, tok := range cfg.tokens {
		if tok.Width == 0 {
			continue
		}
		summary.needed++
		lo, hi, digits := bounds(tok.Part, cfg.mode)
		raw := segmentUnresolvedText(state, tok.Part, lo, digits)
		if raw != "" {
			summary.anyUnresolved = true
			if tok.Part != cldr.Period && len(raw) == digits {
				if num, err := strconv.Atoi(raw); err != nil || num < lo || num > hi {
					summary.fullWidthOutOfRange = true
				}
			}
			continue
		}
		if state.draft[tok.Part].set {
			summary.setCount++
		}
	}
	return summary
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

func segmentDisplayText(
	dates cldr.DateData,
	token dateformat.SegmentToken,
	state segmentFieldState,
	lo int,
	digits int,
) string {
	if raw := segmentUnresolvedText(state, token.Part, lo, digits); raw != "" {
		return raw
	}
	return segmentDisplayValue(dates, token, state.draft[token.Part])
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

func formatSegmentDisplayDraft(
	dates cldr.DateData,
	tokens []dateformat.SegmentToken,
	state segmentFieldState,
	bounds func(cldr.DateField, segmentAppliedMode) (int, int, int),
) string {
	var text strings.Builder
	anyVisible := false
	for _, tok := range tokens {
		if tok.Width == 0 {
			text.WriteString(tok.Literal)
			continue
		}
		lo, _, digits := bounds(tok.Part, state.appliedMode)
		seg := segmentDisplayText(dates, tok, state, lo, digits)
		if seg == "" {
			text.WriteString(strings.Repeat("–", max(2, tok.Width)))
			continue
		}
		anyVisible = true
		text.WriteString(seg)
	}
	if !anyVisible {
		return ""
	}
	return text.String()
}

func (e *segmentEngine) editable(cfg segmentConfig) bool {
	return !cfg.readOnly && !cfg.disabled
}

func (e *segmentEngine) isPending(state segmentFieldState, cfg segmentConfig) bool {
	base := e.adapter.fromISO(state.committed, cfg.mode)
	for _, tok := range cfg.tokens {
		if tok.Width == 0 {
			continue
		}
		part := tok.Part
		lo, _, digits := e.adapter.partBounds(part, cfg.mode)
		if segmentUnresolvedText(state, part, lo, digits) != "" {
			return true
		}
		cur := state.draft[part]
		ref := base[part]
		if cur.set != ref.set || (cur.set && cur.number != ref.number) {
			return true
		}
	}
	return false
}

func (e *segmentEngine) isPendingForMode(state segmentFieldState, mode segmentAppliedMode) bool {
	base := e.adapter.fromISO(state.committed, mode)
	for part := cldr.Year; part <= cldr.Period; part++ {
		if part == cldr.Second && !mode.showSeconds {
			continue
		}
		if part == cldr.Period && !mode.twelve {
			continue
		}
		lo, _, digits := e.adapter.partBounds(part, mode)
		if digits == 0 {
			continue
		}
		if segmentUnresolvedText(state, part, lo, digits) != "" {
			return true
		}
		cur := state.draft[part]
		ref := base[part]
		if cur.set != ref.set || (cur.set && cur.number != ref.number) {
			return true
		}
	}
	return false
}

func (e *segmentEngine) hasUnresolvedInput(state segmentFieldState, cfg segmentConfig) bool {
	for _, tok := range cfg.tokens {
		if tok.Width == 0 {
			continue
		}
		lo, _, digits := e.adapter.partBounds(tok.Part, cfg.mode)
		if segmentUnresolvedText(state, tok.Part, lo, digits) != "" {
			return true
		}
	}
	return false
}

func (e *segmentEngine) hasActiveInput(state segmentFieldState, cfg segmentConfig) bool {
	return e.hasUnresolvedInput(state, cfg) || (state.activeBuf.text != "" && !state.hasSelectedPeriodBuffer())
}

func (e *segmentEngine) isStructurallyIncomplete(state segmentFieldState, cfg segmentConfig) bool {
	s := inspectVisibleDraft(cfg, state, e.adapter.partBounds)
	if s.fullWidthOutOfRange {
		return false
	}
	return s.anyUnresolved || (s.setCount > 0 && s.setCount < s.needed)
}

func (e *segmentEngine) invalidateEnterRepeat() {
	e.enterRepeat = enterRepeatState{}
}

// reconcileConfig applies pure external/configuration reconciliation in a fixed
// 6-stage order without mutating committed (except authoritative external value
// replacement), emitting callbacks, or calling Unavailable.
func (e *segmentEngine) reconcileConfig(state segmentFieldState, cfg segmentConfig) segmentFieldState {
	// Stage 1: External value change (authoritative replacement or echo).
	if state.external != cfg.external {
		if state.committed != cfg.external {
			return segmentFieldState{
				draft:         e.adapter.fromISO(cfg.external, cfg.mode),
				external:      cfg.external,
				committed:     cfg.external,
				appliedMode:   cfg.mode,
				invalidReason: invalidNone,
			}
		}
		state.external = cfg.external
	}

	beforeDraft := state.draft
	beforeBuf := state.activeBuf
	beforeMode := state.appliedMode
	wasPending := state.invalidReason != invalidNone && e.isPendingForMode(state, beforeMode)

	// Stage 2: HourCycle change (12h <-> 24h).
	if state.appliedMode.twelve != cfg.mode.twelve && e.adapter.convertHourCycle != nil {
		state = e.adapter.convertHourCycle(state, cfg)
	}

	// Stage 3: ShowSeconds change (true <-> false).
	if state.appliedMode.showSeconds != cfg.mode.showSeconds && e.adapter.convertSeconds != nil {
		state = e.adapter.convertSeconds(state, cfg)
	}

	// Stage 4: Locale / CLDR day-period vocabulary change.
	if cfg.mode.twelve && (state.appliedMode.amText != cfg.mode.amText || state.appliedMode.pmText != cfg.mode.pmText) {
		state = reconcilePeriodLocale(state, cfg.dates)
	}

	// Stage 5: Editability closure (!editable clears selected Period continuation buffer only).
	if !e.editable(cfg) && state.hasSelectedPeriodBuffer() {
		state.activeBuf = activeBuffer{}
	}

	// Stage 6: Persist appliedMode and clear invalidReason only when normalization
	// genuinely discarded a dirty draft or resolved an Incomplete structure.
	state.appliedMode = cfg.mode
	normalized := state.draft != beforeDraft || state.activeBuf != beforeBuf || state.appliedMode != beforeMode
	if normalized && state.invalidReason != invalidNone {
		if wasPending && !e.isPending(state, cfg) {
			state.invalidReason = invalidNone
		} else if state.invalidReason == invalidIncomplete && !e.isStructurallyIncomplete(state, cfg) {
			state.invalidReason = invalidNone
		}
	}
	return state
}

func reconcilePeriodLocale(state segmentFieldState, dates cldr.DateData) segmentFieldState {
	if state.draft[cldr.Period].set {
		if state.activeBuf.part == cldr.Period {
			state.activeBuf = activeBuffer{}
		}
		return state
	}
	pending := state.draft[cldr.Period].raw
	if text := state.activeTextFor(cldr.Period); text != "" {
		pending = text
		state.activeBuf = activeBuffer{}
	}
	if pending == "" {
		return state
	}
	norm := normalizePeriodText(pending)
	if pick, ok := exactPeriodMatch(dates, norm); ok {
		state.draft.set(cldr.Period, pick)
		return state
	}
	if am, pm := matchPeriodPrefix(dates, norm); am || pm {
		state.draft.setRaw(cldr.Period, pending)
		return state
	}
	state.draft.clear(cldr.Period)
	return state
}

// reconcileEffect persists configuration reconciliation and constraint
// revalidation in a single State.Set without ever committing or calling OnChange.
func (e *segmentEngine) reconcileEffect(cx *core.Cx, cfg segmentConfig) {
	raw := e.state.Peek()
	externalReplaced := raw.external != cfg.external && raw.committed != cfg.external
	next := e.reconcileConfig(raw, cfg)
	pending := e.isPending(next, cfg)
	needsEval := (pending && !next.hasActiveNumericPrefix()) ||
		next.invalidReason != invalidNone ||
		(!externalReplaced && pending && raw.invalidReason != invalidNone)
	if needsEval {
		ev := e.adapter.evaluate(cfg, next, next.invalidReason == invalidIncomplete)
		next.invalidReason = ev.invalidReason
	}
	if next != raw {
		if externalReplaced {
			e.invalidateEnterRepeat()
		}
		e.state.Set(next)
	}
	e.publishPendingWithConfig(cx, cfg)
}

func (e *segmentEngine) currentState(cfg segmentConfig) segmentFieldState {
	return e.reconcileConfig(e.state.Peek(), cfg)
}

func (e *segmentEngine) publishPending(cx *core.Cx) {
	if e.adapter.onDraftChange == nil || cx == nil {
		return
	}
	cfg := e.adapter.resolveConfig(cx)
	e.publishPendingWithConfig(cx, cfg)
}

func (e *segmentEngine) publishPendingWithConfig(cx *core.Cx, cfg segmentConfig) {
	if e.adapter.onDraftChange == nil || cx == nil {
		return
	}
	cur := e.reconcileConfig(e.state.Peek(), cfg)
	finalPending := e.isPending(cur, cfg)
	if finalPending == e.lastNotifiedPending {
		return
	}
	e.lastNotifiedPending = finalPending
	e.adapter.onDraftChange(cx, finalPending)
}

func (e *segmentEngine) notifyBeforeAcceptEdit(cx *core.Cx, closePopup bool) {
	if closePopup && e.adapter.onBeforeAcceptEdit != nil && cx != nil {
		e.adapter.onBeforeAcceptEdit(cx)
	}
}

func (e *segmentEngine) commitEvaluated(
	cx *core.Cx,
	cfg segmentConfig,
	cur segmentFieldState,
	next segmentFieldState,
	ev evaluation,
	closePopup bool,
	invalidateEnter bool,
) bool {
	next.invalidReason = ev.invalidReason
	committedChanged := false
	switch ev.outcome {
	case outcomeEmpty:
		next.draft = segmentDraft{}
		next.activeBuf = activeBuffer{}
		next.invalidReason = invalidNone
		if next.committed != "" {
			next.committed = ""
			committedChanged = true
		}
	case outcomeValid:
		next.draft = e.adapter.fromISO(ev.canonicalWire, cfg.mode)
		next.invalidReason = invalidNone
		if next.committed != ev.canonicalWire {
			next.committed = ev.canonicalWire
			committedChanged = true
		}
	case outcomeIncomplete, outcomeInvalid:
		// Retain draft and prior committed value.
	}
	if next == cur {
		return false
	}
	if invalidateEnter {
		e.invalidateEnterRepeat()
	}
	e.notifyBeforeAcceptEdit(cx, closePopup)
	e.state.Set(next)
	if committedChanged && e.adapter.onCommit != nil && cx != nil {
		e.adapter.onCommit(cx, next.committed)
	}
	e.publishPending(cx)
	return true
}

func (e *segmentEngine) saveDraftOnly(
	cx *core.Cx,
	cur segmentFieldState,
	next segmentFieldState,
) {
	if next == cur {
		return
	}
	e.invalidateEnterRepeat()
	e.notifyBeforeAcceptEdit(cx, true)
	e.state.Set(next)
	e.publishPending(cx)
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

func (e *segmentEngine) flushActiveBuffer(state segmentFieldState, cfg segmentConfig, resolvePeriod bool) segmentFieldState {
	if state.activeBuf.text == "" {
		if resolvePeriod && !state.draft[cldr.Period].set && state.draft[cldr.Period].raw != "" {
			if pick, ok := exactPeriodMatch(cfg.dates, state.draft[cldr.Period].raw); ok {
				state.draft.set(cldr.Period, pick)
			}
		}
		return state
	}
	part := state.activeBuf.part
	text := state.activeBuf.text
	state.activeBuf = activeBuffer{}
	if part == cldr.Period {
		if state.draft[cldr.Period].set {
			return state
		}
		if resolvePeriod {
			if pick, ok := exactPeriodMatch(cfg.dates, text); ok {
				state.draft.set(cldr.Period, pick)
				return state
			}
		}
		state.draft.setRaw(cldr.Period, text)
		return state
	}
	lo, _, digits := e.adapter.partBounds(part, cfg.mode)
	if isLeadingZeroFallback(segmentFieldState{
		draft:     state.draft,
		activeBuf: activeBuffer{part: part, text: text},
	}, part, lo, digits) || !state.draft[part].set {
		state.draft.setRaw(part, text)
	}
	return state
}

func (e *segmentEngine) focus(cfg segmentConfig, part cldr.DateField) {
	if !e.editable(cfg) {
		return
	}
	cur := e.currentState(cfg)
	next := cur
	if part == cldr.Period && next.hasSelectedPeriodBuffer() {
		next.activeBuf = activeBuffer{}
	}
	if !next.draft[part].set && next.draft[part].raw != "" {
		if next.activeBuf.text != "" && next.activeBuf.part != part {
			next = e.flushActiveBuffer(next, cfg, false)
		}
		next.activeBuf = activeBuffer{part: part, text: next.draft[part].raw}
		next.draft[part].raw = ""
	}
	if next != cur {
		e.state.Set(next)
	}
}

func (e *segmentEngine) typeText(cx *core.Cx, cfg segmentConfig, part cldr.DateField, input string) {
	if !e.editable(cfg) || input == "" {
		return
	}
	cur := e.currentState(cfg)
	if part == cldr.Period {
		e.typePeriod(cx, cfg, cur, input)
		return
	}
	if !isASCIIDigits(input) {
		return
	}
	prefix := cur.activeTextFor(part)
	if prefix == "" && !cur.draft[part].set {
		prefix = cur.draft[part].raw
	}
	lo, hi, digits := e.adapter.partBounds(part, cfg.mode)
	cand := prefix + input
	if len(cand) > digits {
		return
	}
	number, err := strconv.Atoi(cand)
	if err != nil || number > hi {
		return
	}

	next := cur
	if next.activeBuf.text != "" && next.activeBuf.part != part {
		next = e.flushActiveBuffer(next, cfg, false)
	}
	next.invalidReason = invalidNone
	complete := len(cand) == digits || (part != cldr.Year && number*10 > hi)

	if complete && number < lo {
		e.handleCompleteBelowMin(cx, cfg, cur, next, part, lo, digits, cand)
		return
	}
	if !complete {
		e.handleIncompleteDigits(cx, cur, next, part, lo, digits, number, cand)
		return
	}
	next.draft.set(part, number)
	next.activeBuf = activeBuffer{}
	ev := e.adapter.evaluate(cfg, next, false)
	if !e.commitEvaluated(cx, cfg, cur, next, ev, true, true) {
		e.invalidateEnterRepeat()
		e.notifyBeforeAcceptEdit(cx, true)
	}
	e.move(cx, cfg, part, 1)
}

func (e *segmentEngine) handleCompleteBelowMin(
	cx *core.Cx,
	cfg segmentConfig,
	cur segmentFieldState,
	next segmentFieldState,
	part cldr.DateField,
	lo int,
	digits int,
	cand string,
) {
	if part == cldr.Year {
		next.draft.clear(cldr.Year)
		next.activeBuf = activeBuffer{part: cldr.Year, text: cand}
		ev := e.adapter.evaluate(cfg, next, false)
		e.commitEvaluated(cx, cfg, cur, next, ev, true, true)
		return
	}
	if !isLeadingZeroFallback(cur, part, lo, digits) {
		next.draft.clear(part)
	}
	next.activeBuf = activeBuffer{}
	ev := e.adapter.evaluate(cfg, next, false)
	e.commitEvaluated(cx, cfg, cur, next, ev, true, true)
}

func (e *segmentEngine) handleIncompleteDigits(
	cx *core.Cx,
	cur segmentFieldState,
	next segmentFieldState,
	part cldr.DateField,
	lo int,
	digits int,
	number int,
	cand string,
) {
	if part == cldr.Year {
		next.draft.clear(cldr.Year)
		next.activeBuf = activeBuffer{part: cldr.Year, text: cand}
		e.saveDraftOnly(cx, cur, next)
		return
	}
	if number < lo {
		if digits != 2 || lo <= 0 || !cur.draft[part].set {
			next.draft.clear(part)
		}
		next.activeBuf = activeBuffer{part: part, text: cand}
		e.saveDraftOnly(cx, cur, next)
		return
	}
	next.draft.set(part, number)
	next.activeBuf = activeBuffer{part: part, text: cand}
	e.saveDraftOnly(cx, cur, next)
}

func (e *segmentEngine) typePeriod(cx *core.Cx, cfg segmentConfig, cur segmentFieldState, input string) {
	normIn := normalizePeriodText(input)
	if normIn == "" {
		return
	}
	prefix := cur.activeTextFor(cldr.Period)
	if prefix == "" && !cur.draft[cldr.Period].set {
		prefix = cur.draft[cldr.Period].raw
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
	next := cur
	if next.activeBuf.text != "" && next.activeBuf.part != cldr.Period {
		next = e.flushActiveBuffer(next, cfg, false)
	}
	next.invalidReason = invalidNone
	if am && pm {
		next.draft.clear(cldr.Period)
		next.activeBuf = activeBuffer{part: cldr.Period, text: cand}
		e.saveDraftOnly(cx, cur, next)
		return
	}
	pick := 1
	if pm {
		pick = 2
	}
	next.draft.set(cldr.Period, pick)
	next.activeBuf = activeBuffer{part: cldr.Period, text: cand}
	ev := e.adapter.evaluate(cfg, next, false)
	e.commitEvaluated(cx, cfg, cur, next, ev, true, true)
	e.move(cx, cfg, cldr.Period, 1)
}

func (e *segmentEngine) keyDown(cx *core.Cx, cfg segmentConfig, part cldr.DateField, ev core.KeyEvent) bool {
	if ev.Modifiers != core.ModifierNone {
		return false
	}
	if ev.Key == core.KeyEnter {
		return e.handleEnter(cx, cfg, ev)
	}
	e.invalidateEnterRepeat()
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
	default:
		return false
	}
	return true
}

func (e *segmentEngine) handleEnter(cx *core.Cx, cfg segmentConfig, ev core.KeyEvent) bool {
	if cfg.disabled {
		return false
	}
	ks := ev.Keystroke()
	if ev.Repeat {
		return e.enterRepeat.valid && e.enterRepeat.key == ks && e.enterRepeat.consumed
	}
	cur := e.currentState(cfg)
	dirty := e.isPending(cur, cfg) || e.hasActiveInput(cur, cfg)
	e.enterRepeat = enterRepeatState{
		key:      ks,
		consumed: dirty,
		valid:    true,
	}
	if !dirty {
		return false
	}
	if !e.editable(cfg) {
		return true
	}
	next := e.flushActiveBuffer(cur, cfg, true)
	res := e.adapter.evaluate(cfg, next, true)
	e.commitEvaluated(cx, cfg, cur, next, res, true, false)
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
	if cx == nil {
		return
	}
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
	if !e.editable(cfg) {
		return
	}
	cur := e.currentState(cfg)
	value := cur.draft[part]
	hasActive := cur.activeTextFor(part) != ""
	if !value.set && value.raw == "" && !hasActive {
		if !clearAll {
			e.move(cx, cfg, part, -1)
		}
		return
	}
	text := eraseSourceText(cur, part, value, clearAll)
	if len(text) > 0 {
		_, size := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-size]
	}

	next := cur
	if next.activeBuf.text != "" && next.activeBuf.part != part {
		next = e.flushActiveBuffer(next, cfg, false)
	}
	next.invalidReason = invalidNone
	if next.activeBuf.part == part {
		next.activeBuf = activeBuffer{}
	}
	next.draft.clear(part)

	lo, hi, digits := e.adapter.partBounds(part, cfg.mode)
	var parsedNum int
	parsedValid := false
	if text != "" {
		next.activeBuf = activeBuffer{part: part, text: text}
		if part != cldr.Period && part != cldr.Year {
			if num, err := strconv.Atoi(text); err == nil && num >= lo && num <= hi {
				next.draft.set(part, num)
				parsedNum = num
				parsedValid = true
			}
		}
	}

	ev := e.adapter.evaluate(cfg, next, false)
	if ev.outcome == outcomeValid {
		keepContinuation := part != cldr.Period &&
			part != cldr.Year &&
			parsedValid &&
			len(text) < digits &&
			parsedNum*10 <= hi &&
			cx != nil &&
			cx.FocusedNode() == e.refs[part].NodeID()
		if !keepContinuation && next.activeBuf.part == part {
			next.activeBuf = activeBuffer{}
		}
	}
	e.commitEvaluated(cx, cfg, cur, next, ev, true, true)
}

func eraseSourceText(state segmentFieldState, part cldr.DateField, value segmentValue, clearAll bool) string {
	if clearAll {
		return ""
	}
	if part == cldr.Period {
		if value.set {
			return ""
		}
		if text := state.activeTextFor(cldr.Period); text != "" {
			return text
		}
		return value.raw
	}
	if text := state.activeTextFor(part); text != "" {
		return text
	}
	if value.raw != "" {
		return value.raw
	}
	if value.set {
		if part == cldr.Year {
			var buf [8]byte
			return string(dateformat.AppendNumber(buf[:0], value.number, 4))
		}
		return strconv.Itoa(value.number)
	}
	return ""
}

func (e *segmentEngine) step(cx *core.Cx, cfg segmentConfig, part cldr.DateField, delta int) {
	if !e.editable(cfg) {
		return
	}
	cur := e.currentState(cfg)
	lo, hi, digits := e.adapter.partBounds(part, cfg.mode)
	nextVal := lo
	hasEffective := cur.draft[part].set && !isLeadingZeroFallback(cur, part, lo, digits)
	if hasEffective && cur.draft[part].number >= lo {
		nextVal = cur.draft[part].number + delta
	} else if delta < 0 {
		nextVal = hi
	}
	if nextVal < lo {
		nextVal = hi
	}
	if nextVal > hi {
		nextVal = lo
	}
	next := cur
	next.invalidReason = invalidNone
	if next.activeBuf.part == part {
		next.activeBuf = activeBuffer{}
	}
	next.draft.set(part, nextVal)
	ev := e.adapter.evaluate(cfg, next, false)
	e.commitEvaluated(cx, cfg, cur, next, ev, true, true)
}

func (e *segmentEngine) setPart(cx *core.Cx, cfg segmentConfig, part cldr.DateField, number int) bool {
	lo, hi, _ := e.adapter.partBounds(part, cfg.mode)
	if !e.editable(cfg) || number < lo || number > hi {
		return false
	}
	cur := e.currentState(cfg)
	next := cur
	next.invalidReason = invalidNone
	if next.activeBuf.part == part {
		next.activeBuf = activeBuffer{}
	}
	next.draft.set(part, number)
	ev := e.adapter.evaluate(cfg, next, false)
	if ev.outcome == outcomeInvalid {
		return false
	}
	e.commitEvaluated(cx, cfg, cur, next, ev, true, true)
	return true
}

func (e *segmentEngine) paste(cx *core.Cx, cfg segmentConfig, text string) bool {
	if !e.editable(cfg) {
		return true
	}
	trimmed := strings.TrimSpace(text)
	draft, ok := e.adapter.parsePaste(trimmed, cfg.mode)
	if !ok {
		boundsFn := func(part cldr.DateField) (int, int, int) {
			return e.adapter.partBounds(part, cfg.mode)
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
	cur := e.currentState(cfg)
	next := cur
	next.draft = draft
	next.activeBuf = activeBuffer{}
	next.invalidReason = invalidNone
	ev := e.adapter.evaluate(cfg, next, false)
	if ev.outcome == outcomeInvalid {
		return true
	}
	e.commitEvaluated(cx, cfg, cur, next, ev, true, true)
	return true
}

func (e *segmentEngine) blurToSegment(cx *core.Cx, cfg segmentConfig) {
	if !e.editable(cfg) {
		return
	}
	cur := e.currentState(cfg)
	next := e.flushActiveBuffer(cur, cfg, true)
	if next == cur && !e.isPending(cur, cfg) && cur.invalidReason == invalidNone {
		return
	}
	ev := e.adapter.evaluate(cfg, next, false)
	e.commitEvaluated(cx, cfg, cur, next, ev, false, false)
}

func (e *segmentEngine) leaveSegmentToButton(cfg segmentConfig) {
	if !e.editable(cfg) {
		return
	}
	cur := e.currentState(cfg)
	next := e.flushActiveBuffer(cur, cfg, false)
	if next != cur {
		e.state.Set(next)
	}
}

func (e *segmentEngine) settle(cx *core.Cx, cfg segmentConfig) {
	if !e.editable(cfg) {
		return
	}
	cur := e.currentState(cfg)
	next := e.flushActiveBuffer(cur, cfg, true)
	if next == cur && !e.isPending(next, cfg) && !e.hasUnresolvedInput(next, cfg) {
		return
	}
	ev := e.adapter.evaluate(cfg, next, true)
	e.commitEvaluated(cx, cfg, cur, next, ev, false, false)
}

func (e *segmentEngine) settleBlur(cx *core.Cx, cfg segmentConfig) {
	e.settle(cx, cfg)
}

func (e *segmentEngine) settlePopupOpen(cx *core.Cx, cfg segmentConfig) {
	e.settle(cx, cfg)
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
