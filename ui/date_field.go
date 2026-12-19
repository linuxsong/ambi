package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/cldr"
)

const (
	// RoleDateField identifies a segmented date input.
	RoleDateField Role = "datefield"
	// RoleTimeField identifies a segmented time input.
	RoleTimeField Role = "timefield"
)

// DateFieldElement edits a civil Gregorian date one segment at a time.
type DateFieldElement struct {
	base
	value, min, max Date
	locale          *Locale
	firstWeekday    *time.Weekday
	onChange        func(*Cx, Date)
	unavailable     func(Date) bool
	readOnly        bool
	hideCalendar    bool
}

func (*DateFieldElement) isElement() {}

// DateField creates a field whose date segments follow the regional format.
// Render the new value reported by OnChange. A zero value shows empty segments.
func DateField(id string, value Date) *DateFieldElement {
	return &DateFieldElement{base: base{id: id}, value: value}
}

// OnChange reports a valid date or a cleared field.
func (f *DateFieldElement) OnChange(fn func(cx *Cx, value Date)) *DateFieldElement {
	f.onChange = fn
	return f
}

// CalendarButton controls whether the field shows its calendar button.
func (f *DateFieldElement) CalendarButton(show bool) *DateFieldElement {
	f.hideCalendar = !show
	return f
}

// Min sets the earliest permitted date. Zero leaves the limit open.
func (f *DateFieldElement) Min(d Date) *DateFieldElement { f.min = d; return f }

// Max sets the latest permitted date. Zero leaves the limit open.
func (f *DateFieldElement) Max(d Date) *DateFieldElement { f.max = d; return f }

// Unavailable marks dates the user cannot choose.
func (f *DateFieldElement) Unavailable(fn func(d Date) bool) *DateFieldElement {
	f.unavailable = fn
	return f
}

// Locale overrides the system locale for this field.
func (f *DateFieldElement) Locale(l Locale) *DateFieldElement {
	l = l.clone()
	f.locale = &l
	return f
}

// FirstWeekday overrides the first weekday of the field's calendar.
func (f *DateFieldElement) FirstWeekday(d time.Weekday) *DateFieldElement {
	f.firstWeekday = &d
	return f
}

// Label sets the semantic name of the field.
func (f *DateFieldElement) Label(label string) *DateFieldElement {
	f.label, f.hasLabel = label, true
	return f
}

// ReadOnly keeps the segments selectable without allowing edits.
func (f *DateFieldElement) ReadOnly(readOnly bool) *DateFieldElement { f.readOnly = readOnly; return f }

// Disabled disables interaction with the field.
func (f *DateFieldElement) Disabled(disabled bool) *DateFieldElement { f.disabled = disabled; return f }

// Invalid marks the date field as having failed validation.
func (f *DateFieldElement) Invalid(invalid bool) *DateFieldElement { f.setInvalid(invalid); return f }

// TimeFieldElement edits a local clock time one segment at a time.
type TimeFieldElement struct {
	base
	value, min, max       TimeOfDay
	locale                *Locale
	hourCycle             HourCycle
	onChange              func(*Cx, TimeOfDay)
	readOnly, showSeconds bool
}

func (*TimeFieldElement) isElement() {}

// TimeField creates a field whose time segments follow the regional format.
// Render the new value reported by OnChange. A zero value shows empty segments.
func TimeField(id string, value TimeOfDay) *TimeFieldElement {
	return &TimeFieldElement{base: base{id: id}, value: value}
}

// OnChange reports a valid time or a cleared field.
func (f *TimeFieldElement) OnChange(fn func(cx *Cx, value TimeOfDay)) *TimeFieldElement {
	f.onChange = fn
	return f
}

// ShowSeconds adds the seconds segment. Edits without that segment set seconds to zero.
func (f *TimeFieldElement) ShowSeconds(show bool) *TimeFieldElement { f.showSeconds = show; return f }

// HourCycle overrides the locale's clock convention.
func (f *TimeFieldElement) HourCycle(c HourCycle) *TimeFieldElement { f.hourCycle = c; return f }

// Min sets the earliest permitted time. Zero leaves the limit open.
func (f *TimeFieldElement) Min(t TimeOfDay) *TimeFieldElement { f.min = t; return f }

// Max sets the latest permitted time. Zero leaves the limit open.
func (f *TimeFieldElement) Max(t TimeOfDay) *TimeFieldElement { f.max = t; return f }

// Locale overrides the system locale for this field.
func (f *TimeFieldElement) Locale(l Locale) *TimeFieldElement {
	l = l.clone()
	f.locale = &l
	return f
}

// Label sets the semantic name of the field.
func (f *TimeFieldElement) Label(label string) *TimeFieldElement {
	f.label, f.hasLabel = label, true
	return f
}

// ReadOnly keeps the segments selectable without allowing edits.
func (f *TimeFieldElement) ReadOnly(readOnly bool) *TimeFieldElement { f.readOnly = readOnly; return f }

// Disabled disables interaction with the field.
func (f *TimeFieldElement) Disabled(disabled bool) *TimeFieldElement { f.disabled = disabled; return f }

// Invalid marks the time field as having failed validation.
func (f *TimeFieldElement) Invalid(invalid bool) *TimeFieldElement { f.setInvalid(invalid); return f }

func (f *DateFieldElement) lowerControl(b *builder, owner View, scope string, dir LayoutDirection, disabled bool) *DivElement {
	root, segments := f.lowerSegments(b, scope, disabled)
	if segments.storage != nil {
		b.finishDateBlur(owner, dir, segments.full, segments)
	}
	f.addCalendarPopup(b, root, segments)
	return root
}

func (f *DateFieldElement) lowerSegments(b *builder, scope string, disabled bool) (*DivElement, *segmentedField) {
	locale := b.w.app.locale
	if f.locale != nil {
		locale = *f.locale
	}
	m := b.controlMetrics(&f.style)
	segments := &segmentedField{
		full: joinID(scope, f.id), dates: cldr.DateLocale(locale.RegionalFormat), date: f,
		readOnly: f.readOnly || b.formReadOnly(), disabled: disabled || f.disabled,
		fontSize: resolveStaticFontSizeWithDefault(&f.style, b.th, m.fontSize), textScale: b.controlTextScale(&f.style),
		metrics: m,
	}
	segments.tokens = segmentPattern(segments.dates.Pattern(cldr.NumericDate))
	return segments.lower(b, f.base, RoleDateField, f.value.String()), segments
}

func (f *TimeFieldElement) lowerControl(b *builder, _ View, scope string, _ LayoutDirection, disabled bool) *DivElement {
	locale := b.w.app.locale
	if f.locale != nil {
		locale = *f.locale
	}
	if f.hourCycle != HourCycleDefault {
		locale.HourCycle = f.hourCycle
	}
	twelve := locale.ResolvedHourCycle() == HourCycle12
	pattern := cldr.Time24
	switch {
	case twelve && f.showSeconds:
		pattern = cldr.Time12Seconds
	case twelve:
		pattern = cldr.Time12
	case f.showSeconds:
		pattern = cldr.Time24Seconds
	}
	m := b.controlMetrics(&f.style)
	segments := &segmentedField{
		full: joinID(scope, f.id), dates: cldr.DateLocale(locale.RegionalFormat), clock: f,
		readOnly: f.readOnly || b.formReadOnly(), disabled: disabled || f.disabled, twelve: twelve, seconds: f.showSeconds,
		fontSize: resolveStaticFontSizeWithDefault(&f.style, b.th, m.fontSize), textScale: b.controlTextScale(&f.style),
		metrics: m,
	}
	segments.tokens = segmentPattern(segments.dates.Pattern(pattern))
	return segments.lower(b, f.base, RoleTimeField, f.value.String())
}

func (f *DateFieldElement) allowsDate(d Date) bool {
	return d.IsZero() || (f.min.IsZero() || d.Compare(f.min) >= 0) &&
		(f.max.IsZero() || d.Compare(f.max) <= 0) && (f.unavailable == nil || !f.unavailable(d))
}

// setDate replaces a partial draft with an accepted complete value.
func (f *DateFieldElement) setDate(cx *Cx, storage *elemState, full string, d Date) bool {
	return f.setDateTo(cx, storage, full, d, nil)
}

func (f *DateFieldElement) setDateTo(cx *Cx, storage *elemState, full string, d Date, dst *[]postCommitEvent) bool {
	if f.readOnly || f.disabled || !f.allowsDate(d) {
		return false
	}
	state := storage.comp.(segmentFieldState)
	state.draft = dateSegments(d)
	state.typing, state.invalid, state.pendingBlur = false, false, false
	state.periodPrefix = ""
	before := state.committed
	state.committed = d.String()
	storage.comp = state
	cx.w.markDirty()
	if before != state.committed && f.onChange != nil {
		onChange := f.onChange
		if full == "" {
			full = f.id
		}
		cx.w.enqueueOrRunDateChange(cx, full, dst, func(callCx *Cx) { onChange(callCx, d) })
	}
	return true
}

func (f *TimeFieldElement) allowsTime(t TimeOfDay) bool {
	return t.IsZero() || (f.min.IsZero() || t.Compare(f.min) >= 0) &&
		(f.max.IsZero() || t.Compare(f.max) <= 0)
}
