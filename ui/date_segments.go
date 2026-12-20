package ui

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/cldr"
)

// dateSegmentInput is the cold input and range data of a drawn field segment.
type dateSegmentInput struct {
	text         func(*Cx, string)
	leave        func(*Cx, string, *[]postCommitEvent)
	lower, upper float64
}

type segmentValue struct {
	number int
	set    bool
}

type segmentDraft [cldr.Period + 1]segmentValue

func (d *segmentDraft) set(part cldr.DateField, number int) {
	d[part] = segmentValue{number: number, set: true}
}

type segmentFieldState struct {
	draft               segmentDraft
	popupDate           Date
	external, committed string
	lastFocus           string
	typed, periodPrefix string
	edit                cldr.DateField
	typing              bool
	invalid, twelve     bool
	pendingBlur         bool // A button or popup took focus from a segment.
}

type segmentedField struct {
	full               string
	storage            *elemState
	date               *DateFieldElement
	clock              *TimeFieldElement
	dates              cldr.DateData
	tokens             []segmentToken
	readOnly, disabled bool
	twelve, seconds    bool
	rangeRoot          string
	rangeChange        func(cx *Cx, d Date, hasInput, blur bool, dst *[]postCommitEvent) bool
	rangeStepGroup     func(cx *Cx, delta int)
	rangePaste         func(cx *Cx, text string) bool
	rangeHasOnChange   func() bool
	rangeCommitted     func() string
	fontSize           float32
	textScale          float32
	metrics            controlMetrics
	hideEmptyHint      bool
}

func (f *segmentedField) isDateKind() bool {
	return f.date != nil || f.rangeChange != nil
}

func (f *segmentedField) state() segmentFieldState { return f.storage.comp.(segmentFieldState) }

func (f *segmentedField) lower(b *builder, rootBase base, role Role, value string) *DivElement {
	root := &DivElement{base: rootBase}
	root.Role(role)
	if root.id == "" {
		b.errorf("%s needs an ID", role)
		return root
	}
	f.storage = b.state(f.full)
	state, exists := f.storage.comp.(segmentFieldState)
	before := state
	if !exists || state.external != value {
		if !exists || state.committed != value {
			state.draft = f.fromISO(value)
			state.committed = value
			state.invalid, state.typing, state.pendingBlur = false, false, false
			state.periodPrefix = ""
			state.twelve = f.twelve
		}
		state.external = value
	}
	if state.twelve != f.twelve {
		var committed TimeOfDay
		if state.committed != "" {
			committed, _ = ParseTimeOfDay(state.committed)
		}
		if state.draft == timeSegments(committed, state.twelve) {
			state.draft = timeSegments(committed, f.twelve)
		} else if hour := state.draft[cldr.Hour]; hour.set {
			if f.twelve {
				hour.number, state.draft[cldr.Period] = twelveHour(hour.number)
			} else if period := state.draft[cldr.Period]; period.set {
				hour.number = hour.number%12 + 12*(period.number-1)
			}
			state.draft[cldr.Hour] = hour
		}
		if !f.twelve {
			state.draft[cldr.Period] = segmentValue{}
		}
		state.twelve, state.typing = f.twelve, false
		state.periodPrefix = ""
	}
	for _, token := range f.tokens {
		if token.width != 0 {
			id := f.segmentID(token.part)
			if b.w.focus == id {
				state.lastFocus = id
				break
			}
		}
	}
	if !exists || before != state {
		f.storage.comp = state
	}

	attrs := root.ownAttrs()
	attrs.value = state.committed
	if f.clock != nil && !f.seconds && len(attrs.value) == len(time.TimeOnly) {
		attrs.value = attrs.value[:5]
	}
	if f.rangeRoot == "" && state.committed != "" {
		attrs.valueText = f.format(f.fromISO(state.committed))
	}
	attrs.invalid = attrs.invalid || state.invalid
	attrs.semReadOnly = f.readOnly
	if f.rangeRoot == "" && !f.readOnly && !f.disabled {
		attrs.valueActions = &valueActions{set: f.setWireValue}
	}
	m := f.metrics
	if m.baseHeight <= 0 {
		m = effectiveMetrics(b.th, ControlSizeRegular, f.textScale)
	}
	def := &Style{}
	if f.rangeRoot != "" {
		def.Row().AlignItems(Center).Gap(1)
	} else {
		def.Row().AlignItems(Center).Gap(1).PaddingX(4).
			MinHeight(m.minHeight).Radius(m.radius).Border(1, invalidBorderColor(b.th, attrs.invalid)).
			Background(b.th.Surface).TextColor(b.th.Text).AlignSelf(Start).applyControlBodyDefaults(m.fontSize)
	}
	root.defaults = def
	str := b.appStrings()
	for _, token := range f.tokens {
		if token.width == 0 {
			lit := Text(token.literal)
			if f.hideEmptyHint {
				lit.TextColor(Transparent)
			}
			sep := Div().Child(lit)
			sep.attrs().exposure = semanticHidden
			root.Child(sep)
			continue
		}
		root.Child(f.segment(b.th, str, token, state))
	}
	return root
}

func (f *segmentedField) segment(th *Theme, str *Strings, token segmentToken, state segmentFieldState) *DivElement {
	part := token.part
	name := segmentNames[part]
	value := state.draft[part]
	text := f.displayValue(token, value)
	if part == cldr.Period && !value.set {
		text = state.periodPrefix
	}
	lo, hi, digits := f.partBounds(part)
	placeholder := strings.Repeat("–", max(2, token.width))
	if f.hideEmptyHint && !value.set && text == "" {
		placeholder = ""
	}
	segFontSize := f.fontSize
	if segFontSize <= 0 {
		segFontSize = th.FontSize
	}
	if f.textScale > 0 {
		segFontSize *= f.textScale
	}
	width := float32(digits)*segFontSize*0.68 + 8
	if part == cldr.Period {
		width = float32(max(2, utf8.RuneCountInString(f.dates.DayPeriod(false)), utf8.RuneCountInString(f.dates.DayPeriod(true))))*segFontSize + 8
	}
	segBg := th.Surface
	if f.rangeRoot != "" {
		segBg = Transparent
	}
	m := f.metrics
	if m.baseHeight <= 0 {
		m = effectiveMetrics(th, ControlSizeRegular, f.textScale)
	}
	segHeightScale := max(float32(1), f.textScale)
	field := TextField(name, text).Label(f.dates.FieldName(part)).Placeholder(placeholder).
		ReadOnly(f.readOnly).Width(width).MinWidth(0).PaddingX(3).Border(0, th.Border).
		Height(roundControlPx((m.baseHeight - 4) * segHeightScale)).Background(segBg).Radius(th.RadiusSmall).
		FocusStyle(func(s *Style) { s.Background(th.Selection) }).
		OnPaste(func(cx *Cx, _ DataFormat) bool {
			if !f.readOnly && !f.disabled {
				s, _ := cx.App().readClipboard()
				if f.rangePaste == nil || !f.rangePaste(cx, s) {
					f.paste(cx, s)
				}
			}
			return true
		}).lower(th)
	clearTypographyDefaults(field.defaults)
	field.role = RoleSpinButton
	field.tf.onKey = func(cx *Cx, event KeyEvent) bool { return f.key(cx, part, event) }
	a := field.attrs()
	a.dateSegment = &dateSegmentInput{
		text:  func(cx *Cx, text string) { f.typeText(cx, part, text) },
		leave: func(cx *Cx, next string, dst *[]postCommitEvent) { f.leave(cx, part, next, dst) },
		lower: float64(lo), upper: float64(hi),
	}
	if !f.readOnly && !f.disabled {
		a.valueActions = &valueActions{
			set: func(cx *Cx, value string) bool {
				number, err := strconv.Atoi(value)
				return err == nil && f.setPart(cx, part, number)
			},
			step: func(cx *Cx, by int) { f.step(cx, part, by) },
		}
	}
	a.valueText = str.EmptyDate
	if value.set {
		a.value, a.valueText = strconv.Itoa(value.number), f.displayValue(token, value)
		if part == cldr.Month && value.number >= 1 && value.number <= 12 {
			a.valueText = f.dates.MonthName(time.Month(value.number), cldr.Wide, true)
		}
	}
	return field
}

func (f *segmentedField) segmentID(part cldr.DateField) string {
	return joinID(f.full, segmentNames[part])
}

func (f *segmentedField) partBounds(part cldr.DateField) (lo, hi, digits int) {
	switch part {
	case cldr.Year:
		return 1, lastDateYear, 4
	case cldr.Month:
		return 1, 12, 2
	case cldr.Day:
		return 1, 31, 2
	case cldr.Hour:
		if f.twelve {
			return 1, 12, 2
		}
		return 0, 23, 2
	case cldr.Period:
		return 1, 2, 1
	default: // minute, second
		return 0, 59, 2
	}
}

func (f *segmentedField) typeText(cx *Cx, part cldr.DateField, input string) {
	if f.readOnly || f.disabled || input == "" {
		return
	}
	state := f.state()
	if !state.typing || state.edit != part {
		state.typed = ""
	}
	state.typing, state.edit = true, part
	state.invalid = false
	if part == cldr.Period {
		candidate := strings.ToLower(state.periodPrefix + input)
		am := strings.HasPrefix(strings.ToLower(f.dates.DayPeriod(false)), candidate)
		pm := strings.HasPrefix(strings.ToLower(f.dates.DayPeriod(true)), candidate)
		if !am && !pm {
			return
		}
		if am && pm {
			state.draft[part] = segmentValue{}
			state.periodPrefix = candidate
			f.save(cx, state)
			return
		}
		pick := 1
		if pm {
			pick = 2
		}
		state.draft.set(part, pick)
		state.periodPrefix = ""
		state.typing = false
		f.evaluate(cx, state, false, nil)
		f.move(cx, part, 1)
		return
	}
	for i := range len(input) {
		if input[i] < '0' || input[i] > '9' {
			return
		}
	}
	_, hi, digits := f.partBounds(part)
	state.typed += input
	if len(state.typed) > digits {
		return
	}
	number, _ := strconv.Atoi(state.typed)
	if number > hi {
		return
	}
	state.draft.set(part, number)
	if len(state.typed) == digits || number*10 > hi {
		state.typing = false
		f.evaluate(cx, state, false, nil)
		f.move(cx, part, 1)
		return
	}
	f.save(cx, state)
}

func (f *segmentedField) key(cx *Cx, part cldr.DateField, event KeyEvent) bool {
	if event.Mods != 0 {
		return false
	}
	switch cx.LayoutDirection().logicalHorizontalKey(event.Key) {
	case KeyLeft:
		f.move(cx, part, -1)
		return true
	case KeyRight:
		f.move(cx, part, 1)
		return true
	}
	if f.readOnly || f.disabled {
		return false
	}
	switch event.Key {
	case KeyUp, KeyDown:
		delta := 1
		if event.Key == KeyDown {
			delta = -1
		}
		f.step(cx, part, delta)
	case KeyBackspace, KeyDelete:
		f.erase(cx, part, event.Key == KeyDelete)
	case KeyEnter:
		state := f.state()
		if !state.typing {
			return false
		}
		state.typing = false
		f.evaluate(cx, state, false, nil)
	default:
		return false
	}
	return true
}

func (f *segmentedField) move(cx *Cx, part cldr.DateField, delta int) {
	i := -1
	for j, token := range f.tokens {
		if token.width != 0 && token.part == part {
			i = j
			break
		}
	}
	for j := i + delta; i >= 0 && j >= 0 && j < len(f.tokens); j += delta {
		if f.tokens[j].width != 0 {
			cx.Focus(f.segmentID(f.tokens[j].part))
			return
		}
	}
	if f.rangeStepGroup != nil {
		f.rangeStepGroup(cx, delta)
	}
}

func (f *segmentedField) erase(cx *Cx, part cldr.DateField, clear bool) {
	state := f.state()
	value := state.draft[part]
	if !clear && !value.set && (part != cldr.Period || state.periodPrefix == "") {
		f.move(cx, part, -1)
		return
	}
	text := ""
	if !clear {
		if part == cldr.Period {
			text = state.periodPrefix
		} else if state.typing && state.edit == part {
			text = state.typed
		} else if value.set {
			text = strconv.Itoa(value.number)
		}
	}
	if len(text) > 0 {
		_, size := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-size]
	}
	state.typing = len(text) > 0
	state.edit, state.typed = part, text
	state.draft[part] = segmentValue{}
	if part == cldr.Period {
		state.periodPrefix = text
	} else if len(text) > 0 {
		number, _ := strconv.Atoi(text)
		state.draft.set(part, number)
	}
	f.evaluate(cx, state, false, nil)
	// A shorter number can already be valid. Committing it clears typing,
	// but the next digit still extends the prefix unless OnChange moved focus.
	if state.typing && part != cldr.Period && cx.w.focus == f.segmentID(part) {
		current := f.state()
		if !current.typing && current.edit == part && current.typed == text {
			current.typing = true
			f.storage.comp = current
		}
	}
}

func (f *segmentedField) step(cx *Cx, part cldr.DateField, delta int) {
	state := f.state()
	lo, hi, _ := f.partBounds(part)
	next := lo
	if value := state.draft[part]; value.set && value.number >= lo {
		next = value.number + delta
	} else if delta < 0 {
		next = hi
	}
	if next < lo {
		next = hi
	}
	if next > hi {
		next = lo
	}
	state.typing = false
	if part == cldr.Period {
		state.periodPrefix = ""
	}
	state.draft.set(part, next)
	f.evaluate(cx, state, false, nil)
}

func (f *segmentedField) setPart(cx *Cx, part cldr.DateField, number int) bool {
	lo, hi, _ := f.partBounds(part)
	if f.readOnly || f.disabled || number < lo || number > hi {
		return false
	}
	state := f.state()
	state.typing = false
	if part == cldr.Period {
		state.periodPrefix = ""
	}
	state.draft.set(part, number)
	f.evaluate(cx, state, false, nil)
	return true
}

func (f *segmentedField) isSegment(id string) bool {
	if onOrIn(id, f.full) {
		for _, token := range f.tokens {
			if token.width != 0 && id == f.segmentID(token.part) {
				return true
			}
		}
		return false
	}
	return f.rangeRoot != "" && (strings.HasPrefix(id, f.rangeRoot+"/start/") || strings.HasPrefix(id, f.rangeRoot+"/end/"))
}

// Only segments receive leave events. Finish a deferred edit once the entire
// field loses focus, after popup focus restoration and outside the build.
func (b *builder) finishDateBlur(owner View, dir LayoutDirection, scope string, fields ...*segmentedField) {
	for _, f := range fields {
		state := f.state()
		if !state.pendingBlur {
			continue
		}
		if f.readOnly || f.disabled || f.isSegment(b.w.focus) {
			state.pendingBlur = false
			f.storage.comp = state
			continue
		}
		if b.w.focusIn(scope) || b.w.verifying() {
			return
		}
		// Consume the edit only after publication. A discarded build must
		// not lose it, and a second layout pass must not commit it twice.
		b.buildPostCommit = append(b.buildPostCommit, postCommitEvent{
			kind: postCommitFocusBlur, owner: owner, dir: dir, th: b.th, id: scope,
			onBlur: func(cx *Cx) bool {
				state, ok := f.storage.comp.(segmentFieldState)
				if !ok || !state.pendingBlur || cx.w.focusIn(scope) {
					return false
				}
				state.pendingBlur = false
				return f.finish(cx, state, true, nil)
			},
		})
		return
	}
}

func (f *segmentedField) leave(cx *Cx, part cldr.DateField, next string, dst *[]postCommitEvent) {
	if f.readOnly || f.disabled {
		return
	}
	state := f.state()
	state.lastFocus = f.segmentID(part)
	scope := f.full
	if f.rangeRoot != "" {
		scope = f.rangeRoot
	}
	inside := onOrIn(next, scope)
	state.pendingBlur = inside && !f.isSegment(next)
	if state.pendingBlur {
		f.storage.comp = state
		return
	}
	if f.finish(cx, state, !inside, dst) {
		cx.w.afterHandler(cx.view, causeEvent, scope)
	}
}

func (f *segmentedField) finish(cx *Cx, state segmentFieldState, blur bool, dst *[]postCommitEvent) bool {
	if f.rangeRoot == "" && !state.typing && state.periodPrefix == "" && !state.invalid && state.draft == f.fromISO(state.committed) {
		f.storage.comp = state
		return false
	}
	state.typing = false
	beforeCommitted := state.committed
	beforeRange := ""
	if f.rangeCommitted != nil {
		beforeRange = f.rangeCommitted()
	}
	f.evaluate(cx, state, blur, dst)
	committedChanged := f.state().committed != beforeCommitted
	if f.rangeCommitted != nil {
		committedChanged = f.rangeCommitted() != beforeRange
	}
	return dst == nil && committedChanged &&
		(f.date != nil && f.date.onChange != nil || f.clock != nil && f.clock.onChange != nil ||
			f.rangeHasOnChange != nil && f.rangeHasOnChange())
}

func (f *segmentedField) save(cx *Cx, state segmentFieldState) {
	f.storage.comp = state
	cx.w.markDirty()
}

func (f *segmentedField) evaluate(cx *Cx, state segmentFieldState, blur bool, dst *[]postCommitEvent) {
	count, needed := 0, 0
	for _, token := range f.tokens {
		if token.width == 0 {
			continue
		}
		needed++
		if state.draft[token.part].set {
			count++
		}
	}
	if count != 0 && count != needed || state.periodPrefix != "" {
		state.invalid = blur
		f.save(cx, state)
		if f.rangeChange != nil {
			f.rangeChange(cx, Date{}, true, blur, dst)
		}
		return
	}
	if f.isDateKind() {
		var date Date
		if count != 0 {
			date = f.draftDate(state.draft, blur)
			if date.IsZero() {
				state.invalid = blur
				f.save(cx, state)
				if f.rangeChange != nil {
					f.rangeChange(cx, Date{}, true, blur, dst)
				}
				return
			}
			if blur {
				state.draft.set(cldr.Day, date.Day())
			}
		}
		f.storage.comp = state
		if f.rangeChange != nil {
			if !f.rangeChange(cx, date, count != 0, blur, dst) {
				state = f.state()
				state.invalid = true
				f.save(cx, state)
			}
			return
		}
		if !f.date.setDateTo(cx, f.storage, f.full, date, dst) {
			state.invalid = true
			f.save(cx, state)
		}
		return
	}
	var clock TimeOfDay
	if count != 0 {
		clock = f.draftTime(state.draft)
		if clock.IsZero() {
			state.invalid = true
			f.save(cx, state)
			return
		}
	}
	f.storage.comp = state
	if !f.setTimeTo(cx, clock, dst) {
		state.invalid = true
		f.save(cx, state)
	}
}

// setWireValue replaces the field's draft with a complete ISO value.
func (f *segmentedField) setWireValue(cx *Cx, value string) bool {
	if f.date != nil {
		if value == "" {
			return f.date.setDate(cx, f.storage, f.full, Date{})
		}
		date, err := ParseDate(value)
		return err == nil && f.date.setDate(cx, f.storage, f.full, date)
	}
	if value == "" {
		return f.setTime(cx, TimeOfDay{})
	}
	width := len("15:04")
	if f.seconds {
		width = len(time.TimeOnly)
	}
	if len(value) != width {
		return false
	}
	clock, err := ParseTimeOfDay(value)
	return err == nil && f.setTime(cx, clock)
}

func (f *segmentedField) setTime(cx *Cx, clock TimeOfDay) bool {
	return f.setTimeTo(cx, clock, nil)
}

func (f *segmentedField) setTimeTo(cx *Cx, clock TimeOfDay, dst *[]postCommitEvent) bool {
	if f.clock == nil || f.readOnly || f.disabled {
		return false
	}
	if !clock.IsZero() && !f.seconds {
		clock = TimeOf(clock.Hour(), clock.Minute(), 0)
	}
	if !f.clock.allowsTime(clock) {
		return false
	}
	state := f.state()
	state.draft = timeSegments(clock, f.twelve)
	state.typing, state.invalid = false, false
	state.periodPrefix = ""
	before := state.committed
	state.committed = clock.String()
	f.save(cx, state)
	if before != state.committed && f.clock.onChange != nil {
		onChange := f.clock.onChange
		cx.w.enqueueOrRunDateChange(cx, f.full, dst, func(callCx *Cx) { onChange(callCx, clock) })
	}
	return true
}

func (f *segmentedField) draftDate(d segmentDraft, normalize bool) Date {
	year, month, day := d[cldr.Year].number, d[cldr.Month].number, d[cldr.Day].number
	if year < 1 || month < 1 || month > 12 || day < 1 || day > 31 {
		return Date{}
	}
	last := DateOf(year, time.Month(month)+1, 0).Day()
	if day > last && !normalize {
		return Date{}
	}
	return DateOf(year, time.Month(month), min(day, last))
}

func (f *segmentedField) draftTime(d segmentDraft) TimeOfDay {
	hour, minute := d[cldr.Hour].number, d[cldr.Minute].number
	second := 0
	if f.seconds {
		second = d[cldr.Second].number
	}
	if f.twelve {
		period := d[cldr.Period].number
		if hour < 1 || hour > 12 || period < 1 || period > 2 {
			return TimeOfDay{}
		}
		hour = hour%12 + 12*(period-1)
	}
	return TimeOf(hour, minute, second)
}

func dateSegments(date Date) segmentDraft {
	var draft segmentDraft
	if !date.IsZero() {
		draft.set(cldr.Year, date.Year())
		draft.set(cldr.Month, int(date.Month()))
		draft.set(cldr.Day, date.Day())
	}
	return draft
}

func timeSegments(clock TimeOfDay, twelve bool) segmentDraft {
	var draft segmentDraft
	if !clock.IsZero() {
		hour := clock.Hour()
		if twelve {
			h, period := twelveHour(hour)
			hour, draft[cldr.Period] = h, period
		}
		draft.set(cldr.Hour, hour)
		draft.set(cldr.Minute, clock.Minute())
		draft.set(cldr.Second, clock.Second())
	}
	return draft
}

func twelveHour(hour int) (int, segmentValue) {
	return (hour+11)%12 + 1, segmentValue{number: hour/12 + 1, set: true}
}

func (f *segmentedField) fromISO(iso string) segmentDraft {
	if iso == "" {
		return segmentDraft{}
	}
	if f.isDateKind() {
		d, _ := ParseDate(iso)
		return dateSegments(d)
	}
	t, _ := ParseTimeOfDay(iso)
	return timeSegments(t, f.twelve)
}
