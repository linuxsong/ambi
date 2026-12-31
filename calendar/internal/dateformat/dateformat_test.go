package dateformat_test

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/internal/cldr"
)

func TestFormatDateAndAppendNumber(t *testing.T) {
	t.Parallel()

	en := cldr.DateLocale("en-US")
	zh := cldr.DateLocale("zh-CN")
	de := cldr.DateLocale("de-DE")

	if got := dateformat.FormatDate(2026, time.December, 30, time.Wednesday, en, cldr.NumericDate); got == "" {
		t.Fatal("en-US numeric date must not be empty")
	}
	if got := dateformat.FormatDate(2026, time.December, 30, time.Wednesday, en, cldr.MonthYear); got != "December 2026" {
		t.Fatalf("en-US MonthYear = %q, want %q", got, "December 2026")
	}
	if got := dateformat.FormatDate(2026, time.December, 30, time.Wednesday, zh, cldr.FullDate); got == "" {
		t.Fatal("zh-CN full date must not be empty")
	}
	if got := dateformat.FormatDate(2026, time.December, 30, time.Wednesday, de, cldr.NumericDate); got == "" {
		t.Fatal("de-DE numeric date must not be empty")
	}

	var buf [16]byte
	if got := string(dateformat.AppendNumber(buf[:0], 7, 4)); got != "0007" {
		t.Fatalf("AppendNumber(7, 4) = %q, want 0007", got)
	}
}

func TestParseSegmentPatternAndQuotes(t *testing.T) {
	t.Parallel()

	tokens := dateformat.ParseSegmentPattern("HH':'mm''ss 'UTC' a")
	if len(tokens) == 0 {
		t.Fatal("expected non-empty tokens")
	}
	foundLiteral := false
	foundPeriod := false
	for _, tok := range tokens {
		if tok.Width == 0 && tok.Literal == ":" {
			foundLiteral = true
		}
		if tok.Width > 0 && tok.Part == cldr.Period {
			foundPeriod = true
		}
	}
	if !foundLiteral || !foundPeriod {
		t.Fatalf("unexpected tokens: %+v", tokens)
	}
}

func TestNormalizePasteAndParsePattern(t *testing.T) {
	t.Parallel()

	raw := "\u200e09:30\u202fPM\u200f"
	if got := dateformat.NormalizePasteText(raw); got != "09:30 PM" {
		t.Fatalf("NormalizePasteText = %q, want %q", got, "09:30 PM")
	}

	en := cldr.DateLocale("en-US")
	tokens := dateformat.ParseSegmentPattern(en.Pattern(cldr.Time12))
	bounds := func(part cldr.DateField) (int, int, int) {
		switch part {
		case cldr.Hour:
			return 1, 12, 2
		case cldr.Period:
			return 1, 2, 1
		default:
			return 0, 59, 2
		}
	}
	values, set, ok := dateformat.ParsePattern(raw, tokens, en, bounds)
	if !ok {
		t.Fatalf("ParsePattern(%q) failed for tokens %+v", raw, tokens)
	}
	if !set[cldr.Hour] || values[cldr.Hour] != 9 || !set[cldr.Minute] || values[cldr.Minute] != 30 || !set[cldr.Period] || values[cldr.Period] != 2 {
		t.Fatalf("unexpected values=%v set=%v", values, set)
	}
	if _, _, ok := dateformat.ParsePattern("13:30 PM", tokens, en, bounds); ok {
		t.Fatal("expected out-of-range 12h hour to fail ParsePattern")
	}
	if _, _, ok := dateformat.ParsePattern("09:30 PM extra", tokens, en, bounds); ok {
		t.Fatal("expected trailing characters to fail ParsePattern")
	}
}
