package cldr

import (
	"testing"
	"time"
)

func TestLocalePreferences(t *testing.T) {
	for _, test := range []struct {
		tag   string
		first time.Weekday
		cycle int
	}{
		{"de-DE", time.Monday, 24},
		{"en-US", time.Sunday, 12},
		{"en-GB-u-fw-sun-hc-h12", time.Monday, 24},
		{"ar-AE", time.Monday, 12},
		{"zh-TW", time.Sunday, 12},
		{"zh-Hant", time.Sunday, 12},
		{"fr-Latn-CA", time.Sunday, 24},
		{"en-001", time.Monday, 12},
		{"en-ZZ", time.Monday, 24},
		{"qaa", time.Monday, 24},
		{"", time.Monday, 24},
	} {
		if first, cycle := FirstWeekday(test.tag), HourCycle(test.tag); first != test.first || cycle != test.cycle {
			t.Errorf("%q: got %v/%d, want %v/%d", test.tag, first, cycle, test.first, test.cycle)
		}
	}
}

func TestLocaleDateResources(t *testing.T) {
	if got := DateLocale("zh-TW"); got != DateLocale("zh-Hant") || got == DateLocale("zh-Hans") {
		t.Fatalf("zh-TW date profile = %v, want zh-Hant profile %v", got, DateLocale("zh-Hant"))
	}
	if got := DateLocale("en-Latn-GB"); got != DateLocale("en-GB") || got == DateLocale("en-US") {
		t.Fatalf("en-Latn-GB date profile = %v, want en-GB profile %v", got, DateLocale("en-GB"))
	}
	if got := DateLocale("qaa-ZZ"); got != DateLocale("en") {
		t.Fatalf("unknown date profile = %v, want English profile", got)
	}
	ru := DateLocale("ru-RU")
	if format, standAlone := ru.MonthName(time.November, Wide, false), ru.MonthName(time.November, Wide, true); format != "ноября" || standAlone != "ноябрь" {
		t.Errorf("Russian month names = %q, %q", format, standAlone)
	}
	zh := DateLocale("zh-TW")
	if saturday := zh.WeekdayName(time.Saturday, Wide, false); saturday != "星期六" {
		t.Errorf("Traditional Chinese Saturday = %q", saturday)
	}
	if pm, pattern := zh.DayPeriod(true), zh.Pattern(Time12); pm != "下午" || pattern != "Bh:mm" {
		t.Errorf("Traditional Chinese PM and time pattern = %q, %q", pm, pattern)
	}
	de := DateLocale("de-DE")
	if field, today := de.FieldName(Year), de.Today(); field != "Jahr" || today != "heute" {
		t.Errorf("German year field and today = %q, %q", field, today)
	}
}

func TestLocaleInferredScriptAliases(t *testing.T) {
	for _, pair := range [][2]string{
		{"pt-FR", "pt-Latn-FR"}, {"es-JP", "es-Latn-JP"},
		{"zh-SG", "zh-Hans-SG"}, {"zh-HK", "zh-Hant-HK"},
		{"sr-BA", "sr-Cyrl-BA"}, {"sr-ME", "sr-Latn-ME"},
		{"mn-CN", "mn-Mong-CN"}, {"uz-AF", "uz-Arab-AF"}, {"uz-CN", "uz-Cyrl-CN"},
	} {
		a, b := pair[0], pair[1]
		if DateLocale(a) != DateLocale(b) || NumberSymbols(a) != NumberSymbols(b) {
			t.Errorf("%s and %s resolved to different locale data", a, b)
		}
	}
	if DateLocale("zh-SG").Pattern(NumericDate) != "y年M月d日" || DateLocale("zh-HK") == DateLocale("zh-Hans-HK") {
		t.Error("lost regional date pattern or explicit non-default script")
	}
	if NumberSymbols("pt-FR") != NumberSymbols("pt-PT") || NumberSymbols("pt-FR") == NumberSymbols("pt") {
		t.Error("pt-FR must inherit Portuguese numbers from pt-PT")
	}
}

func TestLocaleUnderscoreAndSuffixNormalization(t *testing.T) {
	for _, pair := range [][2]string{
		{"zh_CN", "zh-CN"},
		{"en_US", "en-US"},
		{"en_GB.UTF-8", "en-GB"},
		{"de_DE", "de-DE"},
		{"  fr_CA  ", "fr-CA"},
		{"zh-Hans_CN@calendar=chinese", "zh-Hans-CN"},
	} {
		a, b := pair[0], pair[1]
		if DateLocale(a) != DateLocale(b) {
			t.Errorf("DateLocale(%q) = %v, want %v (%q)", a, DateLocale(a), DateLocale(b), b)
		}
		if NumberSymbols(a) != NumberSymbols(b) {
			t.Errorf("NumberSymbols(%q) = %+v, want %+v (%q)", a, NumberSymbols(a), NumberSymbols(b), b)
		}
		if FirstWeekday(a) != FirstWeekday(b) || HourCycle(a) != HourCycle(b) {
			t.Errorf("preferences(%q) = %v/%d, want %v/%d (%q)",
				a, FirstWeekday(a), HourCycle(a), FirstWeekday(b), HourCycle(b), b)
		}
	}
}

func TestDateDataOutOfBounds(t *testing.T) {
	d := DateLocale("en-US")
	if got := DateData(len(dateProfiles) + 100).Pattern(NumericDate); got != "" {
		t.Fatalf("out-of-range DateData Pattern = %q, want empty", got)
	}
	if got := DateData(len(dateProfiles) + 100).Today(); got != "" {
		t.Fatalf("out-of-range DateData Today = %q, want empty", got)
	}
	if got := d.Pattern(datePatternCount); got != "" {
		t.Fatalf("out-of-range Pattern = %q, want empty", got)
	}
	if got := d.FieldName(dateFieldCount); got != "" {
		t.Fatalf("out-of-range FieldName = %q, want empty", got)
	}
	if got := d.EraName(NameWidth(99)); got != "" {
		t.Fatalf("out-of-range EraName = %q, want empty", got)
	}
	if got := d.MonthName(0, Wide, false); got != "" {
		t.Fatalf("month 0 = %q, want empty", got)
	}
	if got := d.MonthName(13, Wide, true); got != "" {
		t.Fatalf("month 13 = %q, want empty", got)
	}
	if got := d.MonthName(time.January, NameWidth(99), false); got != "" {
		t.Fatalf("out-of-range MonthName width = %q, want empty", got)
	}
	if got := d.WeekdayName(time.Weekday(-1), Wide, false); got != "" {
		t.Fatalf("weekday -1 = %q, want empty", got)
	}
	if got := d.WeekdayName(time.Weekday(7), Short, true); got != "" {
		t.Fatalf("weekday 7 = %q, want empty", got)
	}
	if got := d.WeekdayName(time.Monday, NameWidth(99), false); got != "" {
		t.Fatalf("out-of-range WeekdayName width = %q, want empty", got)
	}
}
