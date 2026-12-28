package localedata

import (
	"slices"
	"strings"
	"time"
)

// Note: preferences_gen.go is generated alongside internal/cldr/date_locale_gen.go
// by internal/cldr/date_locale.go's //go:generate directive to avoid downloading
// the pinned CLDR archive twice.

const world = "001"

type territoryPreference struct {
	tag          string
	firstWeekday time.Weekday
	hourCycle    int
}

type likelyTerritory struct {
	tag    string
	region string
}

// FirstWeekday returns the territory's first day of the week.
func FirstWeekday(regionalFormat string) time.Weekday {
	_, region := formatTerritory(regionalFormat)
	return territoryOrWorld(region).firstWeekday
}

// HourCycle returns the locale's preferred hour cycle, either 12 or 24.
func HourCycle(regionalFormat string) int {
	language, region := formatTerritory(regionalFormat)
	if preference, ok := findTerritory(language + "-" + region); ok {
		return preference.hourCycle
	}
	return territoryOrWorld(region).hourCycle
}

func territoryOrWorld(tag string) territoryPreference {
	if preference, ok := findTerritory(tag); ok {
		return preference
	}
	preference, _ := findTerritory(world)
	return preference
}

func findTerritory(tag string) (territoryPreference, bool) {
	index, ok := slices.BinarySearchFunc(territoryPreferences[:], tag, func(entry territoryPreference, key string) int {
		return strings.Compare(entry.tag, key)
	})
	if !ok {
		return territoryPreference{}, false
	}
	return territoryPreferences[index], true
}

func formatTerritory(regionalFormat string) (language, region string) {
	language, suffix, _ := strings.Cut(NormalizeTag(regionalFormat), "-")
	part, suffix, _ := strings.Cut(suffix, "-")
	likely := language
	if len(part) == 4 && between(part, 'a', 'z') {
		likely = language + "-" + part
		part, _, _ = strings.Cut(suffix, "-")
	}
	if len(part) == 2 && between(part, 'a', 'z') || len(part) == 3 && between(part, '0', '9') {
		return language, part
	}
	if region, ok := inferTerritory(likely); ok {
		return language, region
	}
	if likely != language {
		if region, ok := inferTerritory(language); ok {
			return language, region
		}
	}
	return language, world
}

func inferTerritory(tag string) (string, bool) {
	index, ok := slices.BinarySearchFunc(likelyTerritories[:], tag, func(entry likelyTerritory, key string) int {
		return strings.Compare(entry.tag, key)
	})
	if !ok {
		return "", false
	}
	return likelyTerritories[index].region, true
}

func between(value string, low, high byte) bool {
	for i := range len(value) {
		if value[i] < low || value[i] > high {
			return false
		}
	}
	return true
}
