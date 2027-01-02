package calendar

import "github.com/linuxsong/ambi/core"

// Strings configures localized fallback labels for calendar controls.
// Empty fields fall back to the built-in English defaults when compiled via NewStrings.
type Strings struct {
	Calendar                   string
	CalendarYears              string
	CalendarUnavailable        string
	CalendarSelectableRange    string
	CalendarSelectableFrom     string
	CalendarSelectableUntil    string
	CalendarNoSelectableDates  string
	CalendarEarliestSelectable string
	CalendarLatestSelectable   string
	CalendarOutOfRange         string
	DateDraftIncomplete        string
	DateInvalidDay             string
	TimeDraftIncomplete        string
	ChooseDate                 string
	EmptyDate                  string
	DateRangePlaceholder       string
	Clear                      string
	Now                        string
	Done                       string
}

type stringSetData struct {
	calendar                   string
	calendarYears              string
	calendarUnavailable        string
	calendarSelectableRange    string
	calendarSelectableFrom     string
	calendarSelectableUntil    string
	calendarNoSelectableDates  string
	calendarEarliestSelectable string
	calendarLatestSelectable   string
	calendarOutOfRange         string
	dateDraftIncomplete        string
	dateInvalidDay             string
	timeDraftIncomplete        string
	chooseDate                 string
	emptyDate                  string
	dateRangePlaceholder       string
	clear                      string
	now                        string
	done                       string
}

var defaultStringSetData = &stringSetData{
	calendar:                   "Calendar",
	calendarYears:              "Years",
	calendarUnavailable:        "Unavailable",
	calendarSelectableRange:    "Selectable dates: {min} to {max}",
	calendarSelectableFrom:     "Selectable dates: from {min}",
	calendarSelectableUntil:    "Selectable dates: until {max}",
	calendarNoSelectableDates:  "No selectable dates",
	calendarEarliestSelectable: "Already at the earliest selectable date",
	calendarLatestSelectable:   "Already at the latest selectable date",
	calendarOutOfRange:         "Outside allowed range",
	dateDraftIncomplete:        "Incomplete date",
	dateInvalidDay:             "{monthYear} does not have {day} days",
	timeDraftIncomplete:        "Incomplete time",
	chooseDate:                 "Choose date",
	emptyDate:                  "Empty",
	dateRangePlaceholder:       "Start date – End date",
	clear:                      "Clear",
	now:                        "Now",
	done:                       "Done",
}

var defaultStringSet = StringSet{data: defaultStringSetData}

var stringsEnvKey = core.NewCustomEnvironmentKey(defaultStringSet, stringSetEqual)

// StringSet is an immutable handle carrying localized calendar strings across
// environment scopes. Its zero value behaves identically to NewStrings(DefaultStrings()).
type StringSet struct {
	data *stringSetData
}

func (s StringSet) resolved() *stringSetData {
	if s.data == nil {
		return defaultStringSetData
	}
	return s.data
}

func stringSetEqual(a, b StringSet) bool {
	da, db := a.resolved(), b.resolved()
	if da == db {
		return true
	}
	return *da == *db
}

// DefaultStrings returns a fresh copy of the default English calendar Strings configuration.
func DefaultStrings() Strings {
	return Strings{
		Calendar:                   defaultStringSetData.calendar,
		CalendarYears:              defaultStringSetData.calendarYears,
		CalendarUnavailable:        defaultStringSetData.calendarUnavailable,
		CalendarSelectableRange:    defaultStringSetData.calendarSelectableRange,
		CalendarSelectableFrom:     defaultStringSetData.calendarSelectableFrom,
		CalendarSelectableUntil:    defaultStringSetData.calendarSelectableUntil,
		CalendarNoSelectableDates:  defaultStringSetData.calendarNoSelectableDates,
		CalendarEarliestSelectable: defaultStringSetData.calendarEarliestSelectable,
		CalendarLatestSelectable:   defaultStringSetData.calendarLatestSelectable,
		CalendarOutOfRange:         defaultStringSetData.calendarOutOfRange,
		DateDraftIncomplete:        defaultStringSetData.dateDraftIncomplete,
		DateInvalidDay:             defaultStringSetData.dateInvalidDay,
		TimeDraftIncomplete:        defaultStringSetData.timeDraftIncomplete,
		ChooseDate:                 defaultStringSetData.chooseDate,
		EmptyDate:                  defaultStringSetData.emptyDate,
		DateRangePlaceholder:       defaultStringSetData.dateRangePlaceholder,
		Clear:                      defaultStringSetData.clear,
		Now:                        defaultStringSetData.now,
		Done:                       defaultStringSetData.done,
	}
}

func fillDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// NewStrings compiles s into an immutable StringSet handle. Empty fields fall
// back to the built-in English defaults.
func NewStrings(s Strings) StringSet {
	d := stringSetData{
		calendar:                   fillDefault(s.Calendar, defaultStringSetData.calendar),
		calendarYears:              fillDefault(s.CalendarYears, defaultStringSetData.calendarYears),
		calendarUnavailable:        fillDefault(s.CalendarUnavailable, defaultStringSetData.calendarUnavailable),
		calendarSelectableRange:    fillDefault(s.CalendarSelectableRange, defaultStringSetData.calendarSelectableRange),
		calendarSelectableFrom:     fillDefault(s.CalendarSelectableFrom, defaultStringSetData.calendarSelectableFrom),
		calendarSelectableUntil:    fillDefault(s.CalendarSelectableUntil, defaultStringSetData.calendarSelectableUntil),
		calendarNoSelectableDates:  fillDefault(s.CalendarNoSelectableDates, defaultStringSetData.calendarNoSelectableDates),
		calendarEarliestSelectable: fillDefault(s.CalendarEarliestSelectable, defaultStringSetData.calendarEarliestSelectable),
		calendarLatestSelectable:   fillDefault(s.CalendarLatestSelectable, defaultStringSetData.calendarLatestSelectable),
		calendarOutOfRange:         fillDefault(s.CalendarOutOfRange, defaultStringSetData.calendarOutOfRange),
		dateDraftIncomplete:        fillDefault(s.DateDraftIncomplete, defaultStringSetData.dateDraftIncomplete),
		dateInvalidDay:             fillDefault(s.DateInvalidDay, defaultStringSetData.dateInvalidDay),
		timeDraftIncomplete:        fillDefault(s.TimeDraftIncomplete, defaultStringSetData.timeDraftIncomplete),
		chooseDate:                 fillDefault(s.ChooseDate, defaultStringSetData.chooseDate),
		emptyDate:                  fillDefault(s.EmptyDate, defaultStringSetData.emptyDate),
		dateRangePlaceholder:       fillDefault(s.DateRangePlaceholder, defaultStringSetData.dateRangePlaceholder),
		clear:                      fillDefault(s.Clear, defaultStringSetData.clear),
		now:                        fillDefault(s.Now, defaultStringSetData.now),
		done:                       fillDefault(s.Done, defaultStringSetData.done),
	}
	if d == *defaultStringSetData {
		return defaultStringSet
	}
	return StringSet{data: &d}
}

// WithStrings overrides the active calendar StringSet for descendants of child
// without creating a RenderNode.
func WithStrings(s StringSet, child core.Element) core.Element {
	resolved, ok := core.SingleSlot(child)
	if !ok {
		return resolved
	}
	return core.WithEnvironment(stringsEnvKey, StringSet{data: s.resolved()}, resolved)
}

func readStrings(cx *core.Cx) *stringSetData {
	return core.ReadEnvironment(cx, stringsEnvKey).resolved()
}
