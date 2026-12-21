// Package cldr provides the pinned Unicode CLDR data used by the date controls.
package cldr

import (
	"slices"
	"strings"
	"time"
)

//go:generate python3 ../gen/date_locale.py

// NameWidth selects one of the CLDR widths for a calendar name.
type NameWidth uint8

const (
	Wide NameWidth = iota
	Abbreviated
	Narrow
	Short
)

// DatePattern identifies a Gregorian CLDR pattern used by the controls.
type DatePattern uint8

const (
	NumericDate DatePattern = iota
	FullDate
	MonthYear
	Time12
	Time12Seconds
	Time24
	Time24Seconds
	datePatternCount
)

// DateField identifies a localized segment name.
type DateField uint8

const (
	Year DateField = iota
	Month
	Day
	Hour
	Minute
	Second
	Period
	dateFieldCount
)

// The generator writes each profile in this order. The two name contexts
// (format and stand-alone) each hold three month widths and four weekday widths.
const (
	periodOffset = int(datePatternCount)
	fieldOffset  = periodOffset + 2
	labelsOffset = fieldOffset + int(dateFieldCount)
	eraOffset    = labelsOffset + 3
	namesOffset  = eraOffset + 3
	monthNames   = 3 * 12
	weekdayNames = 4 * 7
	contextNames = monthNames + weekdayNames

	dateResourceCount = namesOffset + 2*contextNames
)

type localeProfile struct {
	tag     string
	profile DateData
}

// DateData is the Gregorian date resource set selected for a locale.
type DateData uint16

// normalizeTag canonicalizes a locale identifier for table lookups: it trims
// surrounding whitespace, strips optional "@..." keywords and ".charset"
// suffixes, replaces underscores with hyphens, and lowercases ASCII letters.
func normalizeTag(regionalFormat string) string {
	tag := strings.TrimSpace(regionalFormat)
	if i := strings.IndexAny(tag, "@."); i >= 0 {
		tag = tag[:i]
	}
	tag = strings.ReplaceAll(tag, "_", "-")
	return strings.ToLower(tag)
}

// DateLocale finds a locale's resolved Gregorian data. Missing tags fall
// back through parent tags, then to English.
func DateLocale(regionalFormat string) DateData {
	tag := normalizeTag(regionalFormat)
	for tag != "" {
		index, ok := slices.BinarySearchFunc(dateLocales[:], tag, func(entry localeProfile, key string) int {
			return strings.Compare(entry.tag, key)
		})
		if ok {
			return dateLocales[index].profile
		}
		end := strings.LastIndexByte(tag, '-')
		if end < 0 {
			break
		}
		tag = tag[:end]
	}
	return defaultDateProfile
}

func (d DateData) resource(offset int) string {
	if int(d) >= len(dateProfiles) || offset < 0 || offset >= len(dateProfiles[d]) {
		return ""
	}
	index := int(dateProfiles[d][offset])
	if index < 0 || index+1 >= len(dateStringOffsets) {
		return ""
	}
	start, end := int(dateStringOffsets[index]), int(dateStringOffsets[index+1])
	if start < 0 || end < start || end > len(dateStrings) {
		return ""
	}
	return dateStrings[start:end]
}

// Pattern returns a CLDR date or time pattern.
func (d DateData) Pattern(kind DatePattern) string {
	if kind >= datePatternCount {
		return ""
	}
	return d.resource(int(kind))
}

// FieldName returns the localized name of a field.
func (d DateData) FieldName(field DateField) string {
	if field >= dateFieldCount {
		return ""
	}
	return d.resource(fieldOffset + int(field))
}

// DayPeriod returns the localized AM or PM marker.
func (d DateData) DayPeriod(pm bool) string {
	if pm {
		return d.resource(periodOffset + 1)
	}
	return d.resource(periodOffset)
}

// Today returns the localized name of the current day relative to itself.
func (d DateData) Today() string { return d.resource(labelsOffset) }

// PreviousMonth returns the localized relative name of the preceding month.
func (d DateData) PreviousMonth() string { return d.resource(labelsOffset + 1) }

// NextMonth returns the localized relative name of the following month.
func (d DateData) NextMonth() string { return d.resource(labelsOffset + 2) }

// EraName returns the name of the Gregorian era for years 1 and later.
func (d DateData) EraName(width NameWidth) string {
	if width == Short {
		width = Abbreviated
	}
	if width > Narrow {
		return ""
	}
	return d.resource(eraOffset + int(width))
}

// MonthName returns the name of a month. CLDR months use Abbreviated for Short.
func (d DateData) MonthName(month time.Month, width NameWidth, standAlone bool) string {
	if month < time.January || month > time.December {
		return ""
	}
	if width == Short {
		width = Abbreviated
	}
	if width > Narrow {
		return ""
	}
	return d.resource(nameContext(standAlone) + int(width)*12 + int(month) - 1)
}

// WeekdayName returns the name of a weekday.
func (d DateData) WeekdayName(day time.Weekday, width NameWidth, standAlone bool) string {
	if day < time.Sunday || day > time.Saturday || width > Short {
		return ""
	}
	return d.resource(nameContext(standAlone) + monthNames + int(width)*7 + int(day))
}

func nameContext(standAlone bool) int {
	if standAlone {
		return namesOffset + contextNames
	}
	return namesOffset
}
