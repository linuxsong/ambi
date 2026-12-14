package ui

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestUnicodeNdDigitRanges(t *testing.T) {
	for _, r := range unicode.Nd.R16 {
		if r.Stride != 1 || (r.Hi-r.Lo+1)%10 != 0 {
			t.Fatalf("unexpected Nd R16 range: %#v", r)
		}
	}
	for _, r := range unicode.Nd.R32 {
		if r.Stride != 1 || (r.Hi-r.Lo+1)%10 != 0 {
			t.Fatalf("unexpected Nd R32 range: %#v", r)
		}
	}

	var count, ranges int
	var prev rune = -2
	for r := rune(0); r <= unicode.MaxRune; r++ {
		wantND := unicode.Is(unicode.Nd, r)
		d, gotND := unicodeDecimalDigit(r)
		if gotND != wantND {
			t.Fatalf("unicodeDecimalDigit(%U) ok=%v, want %v", r, gotND, wantND)
		}
		if wantND {
			count++
			if r != prev+1 {
				ranges++
				if d != '0' {
					t.Fatalf("range start %U gave digit %q, want '0'", r, d)
				}
			}
			prev = r
		}
	}
	if count == 0 || ranges == 0 {
		t.Fatalf("unexpected Nd totals: count=%d ranges=%d", count, ranges)
	}
	for _, tc := range []struct {
		r    rune
		want byte
	}{
		{'0', '0'}, {'9', '9'},
		{'٠', '0'}, {'٥', '5'}, {'٩', '9'}, // Arabic-Indic
		{'۰', '0'}, {'۵', '5'}, {'۹', '9'}, // Extended Arabic-Indic
		{'０', '0'}, {'５', '5'}, // Fullwidth (BMP)
		{'𝟎', '0'}, {'𝟗', '9'}, // Mathematical Bold (non-BMP R32)
	} {
		if got, ok := unicodeDecimalDigit(tc.r); !ok || got != tc.want {
			t.Errorf("unicodeDecimalDigit(%U) = (%q, %v), want (%q, true)", tc.r, got, ok, tc.want)
		}
	}
}

func TestNumberFieldLocaleInput(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := 99.0
		changes := 0
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				NumberField("n", val).Width(200).
					OnChange(func(_ *Cx, v float64) { val = v; changes++ }),
			)
		}))

		cases := []struct {
			tag     string
			input   string
			wantOK  bool
			wantVal float64
		}{
			{"en-US", "1,234.5", true, 1234.5},
			{"en-US", "1,5", false, 0},
			{"de-DE", "1,5", true, 1.5},
			{"de-DE", "1.234,5", true, 1234.5},
			{"de-DE", "1.5", true, 1.5},
			{"de-DE", "1.500", true, 1500},
			{"pt-FR", "1.500", true, 1.5},
			{"pt-Latn-FR", "1.500", true, 1.5},
			{"fr-FR", "1 234,5", true, 1234.5},
			{"fr-FR", "1\u00a0234,5", true, 1234.5},
			{"fr-FR", "1\u202f234,5", true, 1234.5},
			{"fr-FR", "1\u2009234,5", true, 1234.5},
			{"de-CH", "1’234.5", true, 1234.5},
			{"de-CH", "1'234.5", true, 1234.5},
			{"hi-IN", "12,34,567.8", true, 1234567.8},
			{"hi-IN", "1,234,567.8", true, 1234567.8},
			{"ar-EG", "١٫٥", true, 1.5},
			{"ar-EG", "١٬٢٣٤٫٥", true, 1234.5},
			{"ja-JP", "１．５", true, 1.5},
			{"de-DE", "\u200e−１，５\u200f", true, -1.5},
			{"de-DE", "＋２．５e１", true, 25},
			{"de-DE", "1,5e2", false, 0},
			{"en-US", "0x10", false, 0},
			{"en-US", "Inf", false, 0},
			{"en-US", "NaN", false, 0},
			{"de-DE", ",5", true, 0.5},
			{"de-DE", ".500", true, 0.5},
			{"de-DE", "1,2,3", false, 0},
			{"de-DE", "1,,5", false, 0},
		}

		for _, tc := range cases {
			h.SetSystemLocale(Locale{RegionalFormat: tc.tag})
			val = 99
			h.do(func() { h.w.invalidate(h.w.root) })
			h.Settle()

			before := changes
			h.Focus("root/n")
			must(t, h.Press("mod-a"))
			h.Type(tc.input)
			must(t, h.Press("enter"))
			if tc.wantOK {
				if val != tc.wantVal || changes != before+1 {
					t.Errorf("%s %q: val=%v changes=%d, want %v (+1)", tc.tag, tc.input, val, changes-before, tc.wantVal)
				}
			} else {
				if val != 99 || changes != before {
					t.Errorf("%s %q: unexpectedly committed val=%v", tc.tag, tc.input, val)
				}
			}
			// Leave focus so next case resets text cleanly.
			h.Focus("")
		}

		// Stepping from localized draft in de-DE increments from parsed value.
		h.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
		val = 10
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		h.Focus("root/n")
		must(t, h.Press("mod-a"))
		h.Type("1,5")
		must(t, h.Press("up"))
		if val != 2.5 {
			t.Fatalf("step from localized draft 1,5 gave %v, want 2.5", val)
		}
		if txt, _, _ := h.FieldText("root/n"); txt != "2,5" {
			t.Fatalf("after step text = %q, want \"2,5\"", txt)
		}
		noErrors(t, h)
	})

	// Boundary tests for parseWithNumberFormat inline buffers:
	// stackBuf cap=64 / cap+1=65, and groupLens cap=16 / cap+1=17..18.
	enFmt := (Locale{RegionalFormat: "en-US"}).resolveNumberFormat()
	// len(s)+1 == 64 (len(s) == 63) and len(s)+1 == 65 (len(s) == 64)
	s63 := "1." + strings.Repeat("0", 61)
	s64 := "1." + strings.Repeat("0", 62)
	if v, ok := parseLocaleNumber(s63, enFmt); !ok || v != 1 {
		t.Fatalf("cap 64 parseLocaleNumber(%d bytes) = (%v, %v)", len(s63), v, ok)
	}
	if v, ok := parseLocaleNumber(s64, enFmt); !ok || v != 1 {
		t.Fatalf("cap+1 65 parseLocaleNumber(%d bytes) = (%v, %v)", len(s64), v, ok)
	}
	// groupLens cap=16 (15 commas) and cap+1=17/18 (16 and 17 commas)
	g16 := "1" + strings.Repeat(",000", 15) + ".5"
	g17 := "1" + strings.Repeat(",000", 16) + ".5"
	g18 := "1" + strings.Repeat(",000", 17)
	for _, tc := range []struct {
		in   string
		want float64
	}{
		{g16, 1e45},
		{g17, 1e48},
		{g18, 1e51},
	} {
		v, ok := parseLocaleNumber(tc.in, enFmt)
		if !ok || math.Abs(v-tc.want)/tc.want > 1e-12 {
			t.Fatalf("group boundary %q = (%v, %v), want %v", tc.in, v, ok, tc.want)
		}
	}
	if _, ok := parseLocaleNumber("1,234,", enFmt); ok {
		t.Fatal("trailing grouping separator \"1,234,\" unexpectedly parsed")
	}
	rightQuoteFmt := (Locale{RegionalFormat: "de-CH", GroupingSeparator: "\u2019", DecimalSeparator: "."}).resolveNumberFormat()
	if v, ok := parseLocaleNumber("1'234.5", rightQuoteFmt); !ok || v != 1234.5 {
		t.Fatalf("ASCII apostrophe with \\u2019 grouping = (%v, %v), want 1234.5", v, ok)
	}
	// Custom non-ASCII fullwidth separators must survive normalization intact.
	fwDecEn := (Locale{RegionalFormat: "en-US", DecimalSeparator: "，"}).resolveNumberFormat()
	if v, ok := parseLocaleNumber("2，500", fwDecEn); !ok || v != 2.5 {
		t.Fatalf("en-US custom fullwidth comma decimal \"2，500\" = (%v, %v), want 2.5", v, ok)
	}
	if v, ok := parseLocaleNumber("３，２５", fwDecEn); !ok || v != 3.25 {
		t.Fatalf("en-US custom fullwidth digits+decimal \"３，２５\" = (%v, %v), want 3.25", v, ok)
	}
	fwDotDe := (Locale{RegionalFormat: "de-DE", DecimalSeparator: "．"}).resolveNumberFormat()
	if v, ok := parseLocaleNumber("2．500", fwDotDe); !ok || v != 2.5 {
		t.Fatalf("de-DE custom fullwidth dot decimal \"2．500\" = (%v, %v), want 2.5", v, ok)
	}
	fwGrpEn := (Locale{RegionalFormat: "en-US", GroupingSeparator: "．"}).resolveNumberFormat()
	if v, ok := parseLocaleNumber("1．234.5", fwGrpEn); !ok || v != 1234.5 {
		t.Fatalf("en-US custom fullwidth dot grouping \"1．234.5\" = (%v, %v), want 1234.5", v, ok)
	}
	// P2-2: failed locale grouping with fullwidth grouping override falls back to generic fullwidth machine folding.
	if v, ok := parseLocaleNumber("１．５", fwGrpEn); !ok || v != 1.5 {
		t.Fatalf("fullwidth grouping \"１．５\" machine fallback = (%v, %v), want 1.5", v, ok)
	}
	if v, ok := parseLocaleNumber("１．５００", fwGrpEn); !ok || v != 1500 {
		t.Fatalf("fullwidth grouping valid group \"１．５００\" = (%v, %v), want 1500", v, ok)
	}
	if v, ok := parseLocaleNumber("1．5e2", fwGrpEn); !ok || v != 150 {
		t.Fatalf("fullwidth grouping \"1．5e2\" machine fallback = (%v, %v), want 150", v, ok)
	}

	// P1-1: ADR-062 §4.2 unconditional role aliases (U+066B decimal / U+066C grouping)
	// cannot be hijacked by conflicting Locale separator overrides or raw formats.
	badGrpArabic := (Locale{RegionalFormat: "en-US", GroupingSeparator: "\u066b"}).resolveNumberFormat()
	if v, ok := parseLocaleNumber("١٫٥٠٠", badGrpArabic); !ok || v != 1.5 {
		t.Fatalf("en-US with GroupingSeparator=\\u066b parsed ١٫٥٠٠ as (%v, %v), want 1.5", v, ok)
	}
	rawConflicted := numberFormat{
		decimal:         ".",
		grouping:        "\u066b",
		groupingPattern: platform.NumberGrouping{Kind: platform.NumberGroupingPattern, Sizes: [8]uint8{3}, Count: 1, RepeatLast: true},
	}
	if v, ok := parseLocaleNumber("١٫٥٠٠", rawConflicted); !ok || v != 1.5 {
		t.Fatalf("raw malformed grouping=\\u066b parsed ١٫٥٠٠ as (%v, %v), want 1.5", v, ok)
	}
	badDecArabic := (Locale{RegionalFormat: "en-US", DecimalSeparator: "\u066c"}).resolveNumberFormat()
	if v, ok := parseLocaleNumber("١٬٢٣٤٫٥", badDecArabic); !ok || v != 1234.5 {
		t.Fatalf("en-US with DecimalSeparator=\\u066c parsed ١٬٢٣٤٫٥ as (%v, %v), want 1234.5", v, ok)
	}
	if v, ok := parseLocaleNumber("١٬٥٠٠", badDecArabic); !ok || v != 1500 {
		t.Fatalf("en-US with DecimalSeparator=\\u066c parsed ١٬٥٠٠ as (%v, %v), want 1500", v, ok)
	}
}

func TestNumberFieldCustomFullwidthDecimalStepAndParse(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := 1.5
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				NumberField("n", val).Precision(3).Width(200).
					OnChange(func(_ *Cx, v float64) { val = v }),
			)
		}))

		h.SetSystemLocale(Locale{RegionalFormat: "en-US", DecimalSeparator: "，"})
		if txt, _, _ := h.FieldText("root/n"); txt != "1，500" {
			t.Fatalf("display = %q, want \"1，500\"", txt)
		}

		// Stepping without prior edit must parse "1，500" as 1.5 -> 2.5, not 1500 -> 1501.
		h.Focus("root/n")
		must(t, h.Press("up"))
		if val != 2.5 {
			t.Fatalf("after Up on \"1，500\": val = %v, want 2.5", val)
		}
		if txt, _, _ := h.FieldText("root/n"); txt != "2，500" {
			t.Fatalf("after Up text = %q, want \"2，500\"", txt)
		}

		// Manual input with custom fullwidth decimal must parse as 2.5, not 2500.
		val = 9
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		must(t, h.Press("mod-a"))
		h.Type("2，500")
		must(t, h.Press("enter"))
		if val != 2.5 {
			t.Fatalf("after typing \"2，500\": val = %v, want 2.5", val)
		}
		noErrors(t, h)
	})
}

func TestNumberFieldSameFrameMultiStep(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := 10.0
		var calls []float64
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				NumberField("n", val).Width(200).
					OnChange(func(_ *Cx, v float64) {
						calls = append(calls, v)
						val = v
					}),
			)
		}))

		h.Focus("root/n")
		h.do(func() {
			n := h.w.presented.byID.get("root/n")
			h.w.numberStep(n, 1)
			h.w.numberStep(n, 1)
			h.w.numberStep(n, -1)
			h.w.numberCommit(n)
		})
		wantCalls := []float64{11, 12, 11}
		if !slices.Equal(calls, wantCalls) {
			t.Fatalf("same-frame multi-step calls = %v, want %v", calls, wantCalls)
		}
		h.Settle()
		if val != 11 {
			t.Fatalf("after same-frame steps + commit: val = %v, want 11", val)
		}
		if txt, _, _ := h.FieldText("root/n"); txt != "11" {
			t.Fatalf("after same-frame steps + commit: text = %q, want \"11\"", txt)
		}

		// Same-frame multi-step with precision and de-DE formatting.
		precVal := 10.0
		var precCalls []float64
		h2 := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				NumberField("n", precVal).Precision(2).Step(0.1).Width(200).
					OnChange(func(_ *Cx, v float64) {
						precCalls = append(precCalls, v)
						precVal = v
					}),
			)
		}))
		h2.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
		h2.Focus("root/n")
		h2.do(func() {
			n := h2.w.presented.byID.get("root/n")
			h2.w.numberStep(n, 1)
			h2.w.numberStep(n, 1)
		})
		if want := []float64{10.1, 10.2}; !slices.Equal(precCalls, want) {
			t.Fatalf("same-frame localized multi-step calls = %v, want %v", precCalls, want)
		}
		h2.Settle()
		if txt, _, _ := h2.FieldText("root/n"); txt != "10,20" {
			t.Fatalf("after localized multi-step text = %q, want \"10,20\"", txt)
		}

		// Controlled field ignoring OnChange still reverts to app value on next frame.
		var ignoredCalls []float64
		h3 := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				NumberField("n", 10).Width(200).
					OnChange(func(_ *Cx, v float64) { ignoredCalls = append(ignoredCalls, v) }),
			)
		}))
		h3.Focus("root/n")
		h3.do(func() {
			n := h3.w.presented.byID.get("root/n")
			h3.w.numberStep(n, 1)
			h3.w.numberStep(n, 1)
		})
		if want := []float64{11, 12}; !slices.Equal(ignoredCalls, want) {
			t.Fatalf("controlled same-frame calls = %v, want %v", ignoredCalls, want)
		}
		h3.Settle()
		if txt, _, _ := h3.FieldText("root/n"); txt != "10" {
			t.Fatalf("controlled revert next frame text = %q, want \"10\"", txt)
		}

		// Step then edit back to the pre-step frame value ("10.0") + Enter
		// inside the SAME frame must compare against the stepped value the field
		// shows (11), not the stale frame prop (10), and still emit OnChange(10).
		modKeyVal := modKey()
		val = 10
		calls = nil
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		h.Focus("root/n")
		h.do(func() {
			n := h.w.presented.byID.get("root/n")
			h.w.numberStep(n, 1)
			h.w.key(platform.KeyEvent{Down: true, Key: "a", Mods: platform.Modifiers(modKeyVal)})
			h.w.textInput("10.0")
			h.w.key(platform.KeyEvent{Down: true, Key: string(KeyEnter)})
		})
		if want := []float64{11, 10}; !slices.Equal(calls, want) {
			t.Fatalf("same-frame step + edit back to 10.0 calls = %v, want %v", calls, want)
		}
		h.Settle()
		if val != 10 {
			t.Fatalf("after same-frame step + edit back to 10.0: val = %v, want 10", val)
		}
		if txt, _, _ := h.FieldText("root/n"); txt != "10" {
			t.Fatalf("after same-frame step + edit back to 10.0: text = %q, want \"10\"", txt)
		}

		// Controlled mode rejecting OnChange: after stepping dirties the frame,
		// Cmd+A leaves discreteInputPending set (or triggers an ADR-092 flush if
		// dispatched via KeyUp) so Enter compares against the reverted prop (10)
		// instead of stale stepped value 11 and emits only [11].
		for _, step := range []struct {
			name  string
			apply func()
		}{
			{
				name: "step",
				apply: func() {
					n := h3.w.presented.byID.get("root/n")
					h3.w.numberStep(n, 1)
				},
			},
			{
				name: "key-up",
				apply: func() {
					h3.w.key(platform.KeyEvent{Down: true, Key: string(KeyUp)})
				},
			},
		} {
			ignoredCalls = nil
			h3.Focus("root/n")
			h3.do(func() {
				step.apply()
				h3.w.key(platform.KeyEvent{Down: true, Key: "a", Mods: platform.Modifiers(modKeyVal)})
				h3.w.textInput("10.0")
				h3.w.key(platform.KeyEvent{Down: true, Key: string(KeyEnter)})
			})
			if want := []float64{11}; !slices.Equal(ignoredCalls, want) {
				t.Fatalf("controlled same-frame %s + edit back calls = %v, want %v", step.name, ignoredCalls, want)
			}
			h3.Settle()
			if txt, _, _ := h3.FieldText("root/n"); txt != "10" {
				t.Fatalf("controlled %s revert after edit back = %q, want \"10\"", step.name, txt)
			}
		}

		noErrors(t, h)
		noErrors(t, h2)
		noErrors(t, h3)
	})
}

func TestNumberFieldRestoredDraftAcrossLocales(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := 1.5
		var changes []float64
		h := headless(t, newView(func(*Cx) Element {
			return NumberField("n", val).Precision(3).OnChange(func(_ *Cx, v float64) {
				val = v
				changes = append(changes, v)
			})
		}))
		for _, undo := range []bool{true, false} {
			h.SetSystemLocale(Locale{RegionalFormat: "en-US"})
			h.Focus("n")
			must(t, h.Press("mod-a"))
			h.Type("2")
			if undo {
				must(t, h.Press("mod-z"))
				h.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
			} else {
				h.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
				must(t, h.Press("mod-a"))
				h.Type("1.500")
			}
			if n := h.Find("n"); n.Value != "1.500" || n.ValueText != "1,500" {
				t.Fatalf("restored draft (undo=%v): %+v", undo, n)
			}
			h.Focus("")
			if txt, _, _ := h.FieldText("n"); txt != "1,500" || len(changes) != 0 {
				t.Fatalf("blur (undo=%v): text %q, changes %v", undo, txt, changes)
			}
		}
		// A genuinely different draft still uses the new locale on blur.
		h.SetSystemLocale(Locale{RegionalFormat: "en-US"})
		h.Focus("n")
		must(t, h.Press("mod-a"))
		h.Type("2.500")
		h.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
		h.Focus("")
		if !slices.Equal(changes, []float64{2500}) {
			t.Fatalf("edited draft changes = %v, want [2500]", changes)
		}
		noErrors(t, h)
	})
}

func TestNumberFieldLocaleDisplay(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := 3.1
		var perFieldLocale *Locale
		h := headless(t, newView(func(*Cx) Element {
			nf := NumberField("n", val).Precision(2).Width(200).
				OnChange(func(_ *Cx, v float64) { val = v })
			if perFieldLocale != nil {
				nf.Locale(*perFieldLocale)
			}
			return Div().ID("root").Column().Child(nf)
		}))

		h.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
		if txt, _, _ := h.FieldText("root/n"); txt != "3,10" {
			t.Fatalf("de-DE display = %q, want \"3,10\"", txt)
		}

		// Switching system locale updates unfocused display.
		h.SetSystemLocale(Locale{RegionalFormat: "en-US"})
		if txt, _, _ := h.FieldText("root/n"); txt != "3.10" {
			t.Fatalf("en-US display = %q, want \"3.10\"", txt)
		}

		// Negative zero renders without minus sign.
		val = math.Copysign(0, -1)
		h.do(func() { h.w.invalidate(h.w.root) })
		h.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
		if txt, _, _ := h.FieldText("root/n"); txt != "0,00" {
			t.Fatalf("-0 display = %q, want \"0,00\"", txt)
		}

		// User edit preserves draft across system locale change and commits with new locale.
		val = 1.5
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		h.Focus("root/n")
		must(t, h.Press("mod-a"))
		h.Type("2,75")
		h.SetSystemLocale(Locale{RegionalFormat: "fr-FR"})
		if txt, _, _ := h.FieldText("root/n"); txt != "2,75" {
			t.Fatalf("edited draft lost on locale change: %q", txt)
		}
		must(t, h.Press("enter"))
		if val != 2.75 {
			t.Fatalf("commit after locale change to fr-FR: val=%v, want 2.75", val)
		}

		// Per-field .Locale overrides SystemLocale and clones Languages.
		langs := []string{"de-CH"}
		l := Locale{Languages: langs, RegionalFormat: "en-US", DecimalSeparator: ";", GroupingSeparator: "_"}
		perFieldLocale = &l
		langs[0] = "xx" // must not alias cloned field locale
		val = 4.2
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		if txt, _, _ := h.FieldText("root/n"); txt != "4;20" {
			t.Fatalf("per-field custom decimal display = %q, want \"4;20\"", txt)
		}
		noErrors(t, h)
	})
}

func TestNumberFieldGrouping(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := 0.0
		var fieldLoc Locale
		h := headless(t, newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				NumberField("n", val).Locale(fieldLoc).Width(200).
					OnChange(func(_ *Cx, v float64) { val = v }),
			)
		}))

		runCases := func(name string, loc Locale, cases []struct {
			in      string
			wantOK  bool
			wantVal float64
		}) {
			t.Run(name, func(t *testing.T) {
				fieldLoc = loc
				for _, tc := range cases {
					val = -1
					h.do(func() { h.w.invalidate(h.w.root) })
					h.Settle()
					h.Focus("root/n")
					must(t, h.Press("mod-a"))
					h.Type(tc.in)
					must(t, h.Press("enter"))
					if tc.wantOK {
						if val != tc.wantVal {
							t.Errorf("%s %q: got %v, want %v", name, tc.in, val, tc.wantVal)
						}
					} else if val != -1 {
						t.Errorf("%s %q: unexpectedly accepted as %v", name, tc.in, val)
					}
					h.Focus("")
				}
			})
		}

		// Finite grouping 3;2: rightmost 3, next 2, remaining high digits in one ungrouped leftmost group.
		finite32 := Locale{
			RegionalFormat:       "en-US",
			sourceRegionalFormat: "en-US",
			hasNumberSource:      true,
			numberGrouping:       platform.ParseWindowsGrouping("3;2"),
		}
		runCases("finite-3;2", finite32, []struct {
			in      string
			wantOK  bool
			wantVal float64
		}{
			{"12345,67,890.5", true, 1234567890.5},
			{"12,345", true, 12345},
			{"1,234", true, 1234},
			{"12,345,67,890", false, 0}, // extra separator after finite sequence
			{"123,456", false, 0},       // leftmost group exceeds 2 before finite exhaustion
		})

		// Finite grouping 3: only rightmost 3 grouped.
		finite3 := Locale{
			RegionalFormat:       "en-US",
			sourceRegionalFormat: "en-US",
			hasNumberSource:      true,
			numberGrouping:       platform.ParseWindowsGrouping("3"),
		}
		runCases("finite-3", finite3, []struct {
			in      string
			wantOK  bool
			wantVal float64
		}{
			{"12345,678", true, 12345678},
			{"12,345,678", false, 0},
		})

		// Custom repeating 3;2;0 on en-US (not CLDR hi-IN) strictly rejects 3;0.
		repeat32 := Locale{
			RegionalFormat:       "en-US",
			sourceRegionalFormat: "en-US",
			hasNumberSource:      true,
			numberGrouping:       platform.ParseWindowsGrouping("3;2;0"),
		}
		runCases("custom-repeat-3;2;0", repeat32, []struct {
			in      string
			wantOK  bool
			wantVal float64
		}{
			{"12,34,567.8", true, 1234567.8},
			{"1,234,567.8", false, 0},
		})

		// Explicitly disabled grouping rejects grouping separators.
		disabled := Locale{
			RegionalFormat:       "en-US",
			sourceRegionalFormat: "en-US",
			hasNumberSource:      true,
			numberGrouping:       platform.ParseWindowsGrouping("0"),
		}
		runCases("disabled", disabled, []struct {
			in      string
			wantOK  bool
			wantVal float64
		}{
			{"1234.5", true, 1234.5},
			{"1,234.5", false, 0},
			{"1 234.5", false, 0},
		})

		// Invalid OS grouping pattern falls back to CLDR.
		invalidPat := Locale{
			RegionalFormat:       "en-US",
			sourceRegionalFormat: "en-US",
			hasNumberSource:      true,
			numberGrouping:       platform.NumberGrouping{Kind: platform.NumberGroupingPattern, Count: 0},
		}
		runCases("cldr-fallback", invalidPat, []struct {
			in      string
			wantOK  bool
			wantVal float64
		}{
			{"1,234.5", true, 1234.5},
			{",500", false, 0},
			{"1,,000", false, 0},
			{"1,.5", false, 0},
			{"1,234.567,8", false, 0},
		})
		noErrors(t, h)
	})
}

func TestNumberFieldAgentValue(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		val := 1.5
		prec := 2
		invalid := false
		withField := false
		changes := 0
		h := headless(t, newView(func(*Cx) Element {
			nf := NumberField("n", val).Precision(prec).Invalid(invalid).Width(200).
				OnChange(func(_ *Cx, v float64) { val = v; changes++ })
			if withField {
				return Div().ID("root").Column().Child(
					Field("Price", nf).Description("Enter price").Error("Out of range"),
				)
			}
			return Div().ID("root").Column().Child(nf)
		}))

		// Integer value has ValueText == "" even in de-DE.
		h.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
		val, prec = 42, -1
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		if n := h.Find("root/n"); n.Value != "42" || n.ValueText != "" {
			t.Fatalf("integer semantics = %+v, want Value=\"42\" ValueText=\"\"", n)
		}

		// Fractional value in de-DE keeps machine Value and localized ValueText.
		val, prec = 1.5, 2
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		if n := h.Find("root/n"); n.Value != "1.50" || n.ValueText != "1,50" {
			t.Fatalf("de-DE semantics = %+v, want Value=\"1.50\" ValueText=\"1,50\"", n)
		}

		// P0 check: .Invalid(true) and Field.Description/Error must NOT wipe ValueText.
		invalid = true
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		if n := h.Find("root/n"); n.Value != "1.50" || n.ValueText != "1,50" || !n.Invalid {
			t.Fatalf("Invalid(true) semantics = %+v, want ValueText=\"1,50\"", n)
		}
		withField, invalid = true, false
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		if n := h.Find("root/n"); n.Value != "1.50" || n.ValueText != "1,50" || n.Description != "Out of range" || !n.Invalid {
			t.Fatalf("Field Error semantics = %+v, want ValueText=\"1,50\" Description=\"Out of range\"", n)
		}
		withField = false
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()

		// In en-US, ValueText is omitted when identical to Value.
		h.SetSystemLocale(Locale{RegionalFormat: "en-US"})
		if n := h.Find("root/n"); n.Value != "1.50" || n.ValueText != "" {
			t.Fatalf("en-US semantics = %+v, want Value=\"1.50\" ValueText=\"\"", n)
		}

		// Editing valid localized, machine-fallback, and invalid drafts in de-DE.
		h.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
		h.Focus("root/n")
		must(t, h.Press("mod-a"))
		h.Type("2,75")
		if n := h.Find("root/n"); n.Value != "2.75" || n.ValueText != "2,75" {
			t.Fatalf("editing localized valid draft = %+v", n)
		}
		must(t, h.Press("mod-a"))
		h.Type("2.75")
		if n := h.Find("root/n"); n.Value != "2.75" || n.ValueText != "2,75" {
			t.Fatalf("editing machine draft in de-DE = %+v", n)
		}
		must(t, h.Press("mod-a"))
		h.Type("invalid")
		if n := h.Find("root/n"); n.Value != "1.50" || n.ValueText != "1,50" {
			t.Fatalf("editing invalid draft fallback = %+v", n)
		}
		h.Focus("")

		// Agent set_value accepts only machine format, never localized "2,75".
		c, rev := agentHello(t, h, agent.CapMutate)
		rawBad, _ := json.Marshal("2,75")
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/n", Op: agent.OpSetValue, Value: rawBad}); agent.ErrorCode(err) != agent.ErrBadRequest {
			t.Fatalf("Agent set_value \"2,75\" err = %v, want ErrBadRequest", err)
		}
		rawGood, _ := json.Marshal("3.25")
		if _, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: "root/n", Op: agent.OpSetValue, Value: rawGood}); err != nil || val != 3.25 {
			t.Fatalf("Agent set_value \"3.25\" err=%v val=%v", err, val)
		}
		if n := h.Find("root/n"); n.Value != "3.25" || n.ValueText != "3,25" {
			t.Fatalf("after Agent set_value semantics = %+v", n)
		}

		// Regression: unedited focus across locale switch must NOT reparse "1,500" as 1500.
		val, prec = 1.5, 3
		h.SetSystemLocale(Locale{RegionalFormat: "de-DE"})
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		if txt, _, _ := h.FieldText("root/n"); txt != "1,500" {
			t.Fatalf("initial de-DE precision 3 = %q", txt)
		}
		before := changes
		h.Focus("root/n")
		must(t, h.Press("home")) // unedited!
		h.SetSystemLocale(Locale{RegionalFormat: "en-US"})
		h.Focus("") // blur
		if val != 1.5 || changes != before {
			t.Fatalf("unedited focus across locale switch misparsed: val=%v changes=%d", val, changes-before)
		}
		if txt, _, _ := h.FieldText("root/n"); txt != "1.500" {
			t.Fatalf("after blur in en-US display = %q, want \"1.500\"", txt)
		}

		// Regression: NaN initial value must not reset user edits every frame.
		val, prec = math.NaN(), -1
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		h.Focus("root/n")
		must(t, h.Press("mod-a"))
		h.Type("42")
		h.do(func() { h.w.invalidate(h.w.root) })
		h.Settle()
		if txt, _, _ := h.FieldText("root/n"); txt != "42" {
			t.Fatalf("NaN field reset user draft to %q", txt)
		}
		must(t, h.Press("enter"))
		if val != 42 || !slices.Contains(h.Find("root/n").Actions, agent.OpSetValue) {
			t.Fatalf("NaN field commit failed: val=%v", val)
		}
		noErrors(t, h)
	})
}

func TestRawNumberFormatArabicSeparatorRoles(t *testing.T) {
	// Even when raw numberFormat structs bypass Locale validation, ADR-062 §4.2
	// role aliases hold unconditionally: U+066C and spaces are always grouping,
	// and U+066B is always decimal.
	pat3 := platform.NumberGrouping{Kind: platform.NumberGroupingPattern, Sizes: [8]uint8{3}, Count: 1, RepeatLast: true}
	fmt1 := numberFormat{
		decimal:         "\u066c",
		grouping:        ",",
		groupingPattern: pat3,
	}
	if v, ok := parseLocaleNumber("1\u066c234", fmt1); !ok || v != 1234 {
		t.Fatalf("parseLocaleNumber(1\\u066c234, raw decimal=\\u066c) = (%v, %v), want (1234, true)", v, ok)
	}
	if v, ok := parseLocaleNumber("1\u066c5", fmt1); ok {
		t.Fatalf("parseLocaleNumber(1\\u066c5, raw decimal=\\u066c) = (%v, true), want rejected", v)
	}
	if v, ok := parseLocaleNumber("1\u066c234\u066b5", fmt1); !ok || v != 1234.5 {
		t.Fatalf("parseLocaleNumber(1\\u066c234\\u066b5, raw decimal=\\u066c) = (%v, %v), want (1234.5, true)", v, ok)
	}

	fmt2 := numberFormat{
		decimal:         " ",
		grouping:        "\u066b",
		groupingPattern: pat3,
	}
	if v, ok := parseLocaleNumber("1 234\u066b5", fmt2); !ok || v != 1234.5 {
		t.Fatalf("parseLocaleNumber(1 234\\u066b5, raw space/\\u066b) = (%v, %v), want (1234.5, true)", v, ok)
	}
	if v, ok := parseLocaleNumber("1\u066b234", fmt2); !ok || v != 1.234 {
		t.Fatalf("parseLocaleNumber(1\\u066b234, raw grouping=\\u066b) = (%v, %v), want (1.234, true)", v, ok)
	}

	fmt3 := numberFormat{
		decimal:         "\u066c",
		grouping:        "\u066b",
		groupingPattern: pat3,
	}
	if v, ok := parseLocaleNumber("1\u066c234\u066b5", fmt3); !ok || v != 1234.5 {
		t.Fatalf("parseLocaleNumber(1\\u066c234\\u066b5, swapped) = (%v, %v), want (1234.5, true)", v, ok)
	}
}

func TestNumberFieldSameFrameStepThenEditBeforeRebuild(t *testing.T) {
	inModesWith(t, HeadlessOptions{Width: 320, Height: 160}, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var val Value[float64]
		val.Set(10)
		h := headless(t, newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				NumberField("n", val.Get(cx)).Step(1).Precision(0).Width(200).
					OnChange(func(_ *Cx, v float64) { val.Set(v) }),
			)
		}))

		h.Focus("root/n")
		// In the same frame (before any rebuild runs), step 10 -> 11 and then edit "12".
		h.do(func() {
			n := h.w.presented.byID.get("root/n")
			h.w.numberStep(n, 1)
			h.w.key(platform.KeyEvent{Down: true, Key: string(KeyBackspace)})
			h.w.key(platform.KeyEvent{Down: true, Key: string(KeyBackspace)})
			h.w.textInput("12")
		})
		// Frame rebuild carries f.value=11 (the stepped value the field shows) and must keep the active draft "12".
		h.Settle()
		if txt, _, _ := h.FieldText("root/n"); txt != "12" {
			t.Fatalf("draft wiped on frame rebuild after same-frame step+edit: got %q, want \"12\"", txt)
		}
		must(t, h.Press("enter"))
		var got float64
		h.do(func() { got = val.Get(h.w.nodeContext(h.w.presented.root)) })
		if got != 12 {
			t.Fatalf("value after Enter commit = %v, want 12", got)
		}
		if txt, _, _ := h.FieldText("root/n"); txt != "12" {
			t.Fatalf("text after Enter commit = %q, want \"12\"", txt)
		}

		// Conversely, if an external mutation replaces the value with something
		// distinct from the stepped value in that same frame, the draft resets.
		h.do(func() {
			n := h.w.presented.byID.get("root/n")
			h.w.numberStep(n, 1) // 12 -> 13
			h.w.key(platform.KeyEvent{Down: true, Key: string(KeyBackspace)})
			h.w.key(platform.KeyEvent{Down: true, Key: string(KeyBackspace)})
			h.w.textInput("14")
			val.Set(99) // distinct external mutation
		})
		h.Settle()
		if txt, _, _ := h.FieldText("root/n"); txt != "99" {
			t.Fatalf("external overwrite did not reset draft: got %q, want \"99\"", txt)
		}
		noErrors(t, h)
	})
}

func TestNumberFieldMultiCharSameRoleLongestMatch(t *testing.T) {
	// 1. Direct parser check: longest prefix within same role beats single-rune
	// aliases (3-space grouping vs 1-space alias; "٫:" decimal vs "٫" alias).
	pat3 := platform.NumberGrouping{Kind: platform.NumberGroupingPattern, Sizes: [8]uint8{3}, Count: 1, RepeatLast: true}
	fmtSpace3 := numberFormat{decimal: ".", grouping: "   ", groupingPattern: pat3}
	if v, ok := parseLocaleNumber("1   234.5", fmtSpace3); !ok || v != 1234.5 {
		t.Fatalf("parseLocaleNumber(1   234.5, grouping=3 spaces) = (%v, %v), want (1234.5, true)", v, ok)
	}
	fmtArabColon := numberFormat{decimal: "\u066b:", grouping: ",", groupingPattern: pat3}
	if v, ok := parseLocaleNumber("1\u066b:5", fmtArabColon); !ok || v != 1.5 {
		t.Fatalf("parseLocaleNumber(1\\u066b:5, decimal=\\u066b:) = (%v, %v), want (1.5, true)", v, ok)
	}
	if v, ok := parseLocaleNumber("1\u066b5", fmtArabColon); !ok || v != 1.5 {
		t.Fatalf("parseLocaleNumber(1\\u066b5, decimal alias) = (%v, %v), want (1.5, true)", v, ok)
	}

	// 2. End-to-end UI round-trip for GroupingSeparator="   " and DecimalSeparator="٫:".
	inModesWith(t, HeadlessOptions{Width: 360, Height: 200}, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		var val float64
		loc := Value[Locale]{}
		loc.Set(Locale{Languages: []string{"en-US"}, RegionalFormat: "en-US", GroupingSeparator: "   "})
		h := headless(t, newView(func(cx *Cx) Element {
			l := loc.Get(cx)
			return Div().ID("root").Column().Child(
				NumberField("n", val).Locale(l).Width(220).
					OnChange(func(_ *Cx, v float64) { val = v }),
			)
		}))

		h.Focus("root/n")
		must(t, h.Press("mod-a"))
		h.Type("1   234.5")
		must(t, h.Press("enter"))
		if val != 1234.5 {
			t.Fatalf("3-space grouping round-trip val = %v, want 1234.5", val)
		}
		if txt, _, _ := h.FieldText("root/n"); txt != "1234.5" {
			t.Fatalf("3-space grouping display = %q, want \"1234.5\"", txt)
		}
		if sem := h.Find("root/n"); sem == nil || sem.Value != "1234.5" {
			t.Fatalf("3-space grouping semantics = %+v, want Value \"1234.5\"", sem)
		}

		h.do(func() {
			loc.Set(Locale{Languages: []string{"en-US"}, RegionalFormat: "en-US", DecimalSeparator: "\u066b:", GroupingSeparator: ","})
		})
		h.Settle()
		h.Focus("root/n")
		must(t, h.Press("mod-a"))
		h.Type("1\u066b:5")
		must(t, h.Press("enter"))
		if val != 1.5 {
			t.Fatalf("\\u066b: decimal round-trip val = %v, want 1.5", val)
		}
		if txt, _, _ := h.FieldText("root/n"); txt != "1\u066b:5" {
			t.Fatalf("\\u066b: decimal display = %q, want \"1\\u066b:5\"", txt)
		}

		// Arabic digits + "٫:" through normalizeNumberInput literal preservation.
		must(t, h.Press("mod-a"))
		h.Type("٢\u066b:٧٥")
		must(t, h.Press("enter"))
		if val != 2.75 {
			t.Fatalf("Arabic digits + \\u066b: val = %v, want 2.75", val)
		}
		noErrors(t, h)
	})
}
