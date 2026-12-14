package ui

import (
	"strconv"
	"testing"
)

// BenchmarkNumberFieldFrame measures a full-frame rebuild of a view with 50
// unfocused NumberFields (ADR-062 §6).
func BenchmarkNumberFieldFrame(b *testing.B) {
	var values [50]float64
	for i := range values {
		values[i] = float64(i)*1.25 + 0.5
	}
	v := newView(func(*Cx) Element {
		col := Div().ID("form").Column().SizeFull().Gap(4).OverflowYScroll()
		for i, value := range values {
			col.Child(NumberField("n-"+strconv.Itoa(i), value).Precision(2).
				OnChange(func(_ *Cx, next float64) { values[i] = next }))
		}
		return col
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 600, ManualClock: true})
	defer h.Close()
	h.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
	if h.Find("form/n-0") == nil || h.Find("form/n-49") == nil {
		b.Fatalf("number form did not build all fields: %v", h.Errors())
	}
	benchmarkDateFrames(b, func(int) {
		h.do(func() {
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})
	})
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

var benchNumberParseSink float64

// BenchmarkNumberFieldParse measures locale-aware parsing across ADR-062 §4.2 inputs.
func BenchmarkNumberFieldParse(b *testing.B) {
	inputs := []struct {
		name string
		tag  string
		raw  string
		want float64
	}{
		{"en-US-grouped", "en-US", "1,234.5", 1234.5},
		{"de-DE-decimal", "de-DE", "1,5", 1.5},
		{"de-DE-grouped", "de-DE", "1.234,5", 1234.5},
		{"de-DE-fallback", "de-DE", "1.5", 1.5},
		{"fr-FR-space", "fr-FR", "1 234,5", 1234.5},
		{"de-CH-apostrophe", "de-CH", "1’234.5", 1234.5},
		{"hi-IN-lakh", "hi-IN", "12,34,567.8", 1234567.8},
		{"ar-EG-arabic-digits", "ar-EG", "١٫٥", 1.5},
		{"ja-JP-fullwidth", "ja-JP", "１．５", 1.5},
	}
	for _, tc := range inputs {
		fmtCfg := (Locale{RegionalFormat: tc.tag}).resolveNumberFormat()
		if v, ok := parseLocaleNumber(tc.raw, fmtCfg); !ok || v != tc.want {
			b.Fatalf("precheck parseLocaleNumber(%q, %s) = (%v, %v), want %v", tc.raw, tc.tag, v, ok, tc.want)
		}
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var sum float64
			for i := 0; i < b.N; i++ {
				v, ok := parseLocaleNumber(tc.raw, fmtCfg)
				if !ok || v != tc.want {
					b.Fatalf("parseLocaleNumber(%q) = (%v, %v), want %v", tc.raw, v, ok, tc.want)
				}
				sum += v
			}
			benchNumberParseSink = sum
		})
	}
}
