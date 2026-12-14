package win32

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestCFHTMLRoundTripAndUTF8Offsets(t *testing.T) {
	// Multi-byte UTF-8 (CJK + 4-byte emoji): offsets must count UTF-8 bytes,
	// not UTF-16 code units or runes.
	frag := `<p data-emoji="😀">中文 <b>加粗</b> &amp; café 🚀</p>`
	encoded, err := encodeCFHTML(frag)
	if err != nil {
		t.Fatalf("encodeCFHTML error: %v", err)
	}
	if encoded[len(encoded)-1] != 0 {
		t.Fatal("encodeCFHTML output missing trailing NUL")
	}
	got, err := parseCFHTML(encoded)
	if err != nil {
		t.Fatalf("parseCFHTML error: %v", err)
	}
	if got != frag {
		t.Fatalf("parseCFHTML = %q, want %q", got, frag)
	}

	// Prefix text containing multi-byte UTF-8 before <!--StartFragment--> ensures
	// StartFragment / EndFragment verify UTF-8 byte arithmetic directly.
	body := "<html><head><title>标题😀</title></head><body><!--StartFragment--><span>内容🚀</span><!--EndFragment--></body></html>"
	hdrFmt := "Version:0.9\r\nStartHTML:%010d\r\nEndHTML:%010d\r\nStartFragment:%010d\r\nEndFragment:%010d\r\n"
	hdrLen := len(fmt.Sprintf(hdrFmt, 0, 0, 0, 0))
	sFrag := hdrLen + strings.Index(body, "<span>")
	eFrag := hdrLen + strings.Index(body, "<!--EndFragment-->")
	custom := fmt.Sprintf(hdrFmt, hdrLen, hdrLen+len(body), sFrag, eFrag) + body
	if gotCustom, err := parseCFHTML([]byte(custom)); err != nil || gotCustom != "<span>内容🚀</span>" {
		t.Fatalf("parseCFHTML(UTF-8 prefix offsets) = (%q, %v)", gotCustom, err)
	}

	// Empty fragment and NUL sanitization.
	emptyEnc, err := encodeCFHTML("")
	if err != nil {
		t.Fatalf("encodeCFHTML(empty) error: %v", err)
	}
	if gotEmpty, err := parseCFHTML(emptyEnc); err != nil || gotEmpty != "" {
		t.Fatalf("parseCFHTML(empty) = (%q, %v)", gotEmpty, err)
	}

	nulEnc, err := encodeCFHTML("a\x00b")
	if err != nil {
		t.Fatalf("encodeCFHTML(nul) error: %v", err)
	}
	if gotNul, err := parseCFHTML(nulEnc); err != nil || gotNul != "ab" {
		t.Fatalf("parseCFHTML(nul) = (%q, %v)", gotNul, err)
	}
}

func TestCFHTMLVariantsAnd16MiBLimits(t *testing.T) {
	// LF line endings, SourceURL header, and -1 HTML context bounds.
	lfPayload := "Version:0.9\nStartHTML:-1\nEndHTML:-1\nStartFragment:63\nEndFragment:73\nSourceURL:https://example.com\n"
	// Compute exact offsets to avoid brittle manual counting.
	fragPart := "<b>hi!</b>"
	prefix := "Version:0.9\nStartHTML:-1\nEndHTML:-1\nSourceURL:https://example.com\n"
	hdr := fmt.Sprintf("%sStartFragment:%06d\nEndFragment:%06d\n", prefix, len(prefix)+len("StartFragment:000000\nEndFragment:000000\n"), len(prefix)+len("StartFragment:000000\nEndFragment:000000\n")+len(fragPart))
	_ = lfPayload
	got, err := parseCFHTML([]byte(hdr + fragPart + "\x00extra"))
	if err != nil || got != fragPart {
		t.Fatalf("parseCFHTML(LF + -1 HTML + NUL) = (%q, %v)", got, err)
	}

	// StartHTML/EndHTML only without StartFragment/EndFragment falls back to fragment markers.
	markersOnly := "<html><body><!--StartFragment--><i>mid</i><!--EndFragment--></body></html>"
	mh := fmt.Sprintf("Version:0.9\r\nStartHTML:%05d\r\nEndHTML:%05d\r\n", len("Version:0.9\r\nStartHTML:00000\r\nEndHTML:00000\r\n"), len("Version:0.9\r\nStartHTML:00000\r\nEndHTML:00000\r\n")+len(markersOnly))
	if got, err := parseCFHTML([]byte(mh + markersOnly)); err != nil || got != "<i>mid</i>" {
		t.Fatalf("parseCFHTML(markers fallback) = (%q, %v)", got, err)
	}

	// StartHTML:-1 with no blank line before the HTML payload and a >8KiB SourceURL header.
	longURL := "https://example.com/" + strings.Repeat("a", 9000)
	longPrefix := "Version:0.9\r\nStartHTML:-1\r\nEndHTML:-1\r\nSourceURL:" + longURL + "\r\n"
	longBody := "<p>long-header</p>"
	lhdrLen := len(longPrefix) + len("StartFragment:0000000000\r\nEndFragment:0000000000\r\n")
	lhdr := fmt.Sprintf("%sStartFragment:%010d\r\nEndFragment:%010d\r\n", longPrefix, lhdrLen, lhdrLen+len(longBody))
	if gotLong, err := parseCFHTML([]byte(lhdr + longBody)); err != nil || gotLong != longBody {
		t.Fatalf("parseCFHTML(>8KiB header + -1 HTML) = (%q, %v)", gotLong, err)
	}

	// StartHTML:-1 followed directly by plain text without '<' must not treat the body as header lines.
	plainFrag := "plain text without tags"
	plainPrefix := "Version:0.9\r\nStartHTML:-1\r\nEndHTML:-1\r\n"
	phdrLen := len(plainPrefix) + len("StartFragment:0000000000\r\nEndFragment:0000000000\r\n")
	phdr := fmt.Sprintf("%sStartFragment:%010d\r\nEndFragment:%010d\r\n", plainPrefix, phdrLen, phdrLen+len(plainFrag))
	if gotPlain, err := parseCFHTML([]byte(phdr + plainFrag)); err != nil || gotPlain != plainFrag {
		t.Fatalf("parseCFHTML(-1 HTML + untagged text) = (%q, %v)", gotPlain, err)
	}

	// Exact 16 MiB fragment succeeds; 16 MiB + 1 fails on both encode and decode.
	exact := strings.Repeat("x", platform.MaxDataPackageBytes)
	encExact, err := encodeCFHTML(exact)
	if err != nil {
		t.Fatalf("encodeCFHTML(exact 16MiB) error: %v", err)
	}
	decExact, err := parseCFHTML(encExact)
	if err != nil || len(decExact) != platform.MaxDataPackageBytes {
		t.Fatalf("parseCFHTML(exact 16MiB) = (%d, %v)", len(decExact), err)
	}
	if _, err := encodeCFHTML(exact + "y"); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("encodeCFHTML(16MiB+1) = %v, want ErrDataTooLarge", err)
	}

	// Craft a valid CF_HTML header pointing to MaxDataPackageBytes+1 fragment.
	overFrag := exact + "y"
	overHdr := fmt.Sprintf(cfHTMLHeaderFormat, len(fmt.Sprintf(cfHTMLHeaderFormat, 0, 0, 0, 0)),
		len(fmt.Sprintf(cfHTMLHeaderFormat, 0, 0, 0, 0))+len(overFrag),
		len(fmt.Sprintf(cfHTMLHeaderFormat, 0, 0, 0, 0)),
		len(fmt.Sprintf(cfHTMLHeaderFormat, 0, 0, 0, 0))+len(overFrag))
	if _, err := parseCFHTML([]byte(overHdr + overFrag)); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("parseCFHTML(16MiB+1 fragment) = %v, want ErrDataTooLarge", err)
	}
	// Invalid UTF-8 expands by two bytes on replacement, even within the raw limit.
	for _, n := range []int{platform.MaxDataPackageBytes - 2, platform.MaxDataPackageBytes - 1} {
		start := len(overHdr)
		hdr := fmt.Sprintf(cfHTMLHeaderFormat, start, start+n, start, start+n)
		got, err := parseCFHTML([]byte(hdr + "\xff" + exact[1:n]))
		if n+2 == platform.MaxDataPackageBytes {
			if err != nil || len(got) != n+2 {
				t.Errorf("replaced fragment at cap: %d bytes, %v", len(got), err)
			}
		} else if !errors.Is(err, platform.ErrDataTooLarge) {
			t.Errorf("replaced fragment above cap: %v", err)
		}
	}
	if _, err := parseCFHTML(bytes.Repeat([]byte{'a'}, platform.MaxDataPackageBytes+maxCFHTMLEnvelope+1)); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("parseCFHTML(oversized envelope) = %v, want ErrDataTooLarge", err)
	}
}

func TestCFHTMLHeaderBoundary(t *testing.T) {
	const fragHeader = "StartFragment:%010d\nEndFragment:%010d\n"
	body := "Version:body\nStartFragment:0\nplain: text"
	for _, prefix := range []string{"Version:1.0\n", "Version:1.0\nStartHTML:-1\nEndHTML:-1\n"} {
		start := len(prefix) + len(fmt.Sprintf(fragHeader, 0, 0))
		raw := prefix + fmt.Sprintf(fragHeader, start, start+len(body)) + body
		if got, err := parseCFHTML([]byte(raw)); err != nil || got != body {
			t.Errorf("plain text after %q = (%q, %v), want %q", prefix, got, err, body)
		}
	}

	// HTML context starts before the fragment. Its first line looks like a header.
	context := "EndHTML:1\n"
	start := len(fmt.Sprintf(cfHTMLHeaderFormat, 0, 0, 0, 0))
	end := start + len(context) + len(body)
	raw := fmt.Sprintf(cfHTMLHeaderFormat, start, end, start+len(context), end) + context + body
	if got, err := parseCFHTML([]byte(raw)); err != nil || got != body {
		t.Errorf("HTML context = (%q, %v), want %q", got, err, body)
	}
	const htmlHeader = "StartHTML:%010d\nEndHTML:%010d\n"
	start = len(fmt.Sprintf(htmlHeader, 0, 0))
	raw = fmt.Sprintf(htmlHeader, start, start+len(body)) + body
	if got, err := parseCFHTML([]byte(raw)); err != nil || got != body {
		t.Errorf("HTML only = (%q, %v), want %q", got, err, body)
	}

	// Without an HTML offset, an unknown key ends the header before the fragment.
	context = "title: hello\nEndFragment:0\n"
	start = len(fmt.Sprintf(fragHeader, 0, 0)) + len(context)
	raw = fmt.Sprintf(fragHeader, start, start+len(body)) + context + body
	if got, err := parseCFHTML([]byte(raw)); err != nil || got != body {
		t.Errorf("untagged context = (%q, %v), want %q", got, err, body)
	}

	const header = cfHTMLHeaderFormat + "StartSelection:0\r\nEndSelection:0\r\nSourceURL:https://example.org\r\n"
	body = "<b>ok</b>"
	start = len(fmt.Sprintf(header, 0, 0, 0, 0))
	raw = fmt.Sprintf(header, start, start+len(body), start, start+len(body)) + body
	if got, err := parseCFHTML([]byte(raw)); err != nil || got != body {
		t.Errorf("optional metadata = (%q, %v), want %q", got, err, body)
	}
	raw = fmt.Sprintf(header, start-1, start+len(body), start, start+len(body)) + body
	if got, err := parseCFHTML([]byte(raw)); err == nil {
		t.Errorf("accepted StartHTML inside SourceURL: %q", got)
	}
	for _, field := range []string{
		"version:1.0", "StartHTML:-1", "EndHTML:-1", "StartFragment:999",
		"EndFragment:999", "StartSelection:0", "EndSelection:0", "SourceURL:x",
	} {
		prefix := field + "\r\n"
		start := len(prefix) + len(fmt.Sprintf(header, 0, 0, 0, 0))
		end := start + len(body)
		raw := prefix + fmt.Sprintf(header, start, end, start, end) + body
		if got, err := parseCFHTML([]byte(raw)); err == nil {
			t.Errorf("accepted duplicate %q: %q", field, got)
		}
	}
}

func TestCFHTMLMalformedInputs(t *testing.T) {
	badInputs := map[string][]byte{
		"empty":                    nil,
		"nul only":                 {0, 0},
		"missing header":           []byte("<b>plain</b>"),
		"version no offsets":       []byte("Version:0.9\r\n<b>x</b>"),
		"negative start fragment":  []byte("Version:0.9\r\nStartFragment:-5\r\nEndFragment:10\r\n<b>x</b>"),
		"negative html < -1":       []byte("Version:0.9\r\nStartHTML:-2\r\nEndHTML:10\r\nStartFragment:0\r\nEndFragment:1\r\n"),
		"mismatched -1 html":       []byte("Version:0.9\r\nStartHTML:-1\r\nEndHTML:20\r\nStartFragment:0\r\nEndFragment:1\r\n"),
		"start > end fragment":     []byte("Version:0.9\r\nStartFragment:10\r\nEndFragment:5\r\n0123456789abcdef"),
		"end fragment > len":       []byte("Version:0.9\r\nStartFragment:0\r\nEndFragment:9999\r\n<b>x</b>"),
		"start > end html":         []byte("Version:0.9\r\nStartHTML:50\r\nEndHTML:20\r\nStartFragment:50\r\nEndFragment:50\r\n"),
		"end html > len":           []byte("Version:0.9\r\nStartHTML:0\r\nEndHTML:9999\r\nStartFragment:0\r\nEndFragment:1\r\n"),
		"fragment outside html":    []byte("Version:0.9\r\nStartHTML:80\r\nEndHTML:90\r\nStartFragment:10\r\nEndFragment:20\r\n" + strings.Repeat("a", 100)),
		"fragment overlaps header": []byte("Version:0.9\r\nStartHTML:-1\r\nEndHTML:-1\r\nStartFragment:0\r\nEndFragment:10\r\n<b>x</b>"),
		"overlap without HTML":     []byte("Version:0.9\nEndFragment:10\nStartFragment:1\n<b>x</b>"),
		"HTML starts at zero":      []byte("Version:0.9\nStartHTML:0\nEndHTML:5\n<b>x</b>"),
		"incomplete fragment pair": []byte("Version:0.9\r\nStartFragment:0\r\n<b>x</b>"),
		"incomplete html pair":     []byte("Version:0.9\r\nStartHTML:0\r\n<b>x</b>"),
		"non numeric offset":       []byte("Version:0.9\r\nStartFragment:abc\r\nEndFragment:10\r\n"),
		"overflow offset":          []byte("Version:0.9\r\nStartFragment:99999999999999999999999\r\nEndFragment:10\r\n"),

		// Exercise offset pairing and range checks without a header overlap.
		"end HTML only":      []byte("EndHTML:20\n0123456789"),
		"end fragment only":  []byte("EndFragment:20\n0123456789"),
		"absent HTML start":  []byte("StartHTML:-1\nEndHTML:30\n0123456789"),
		"HTML past payload":  []byte("StartHTML:30\nEndHTML:99\n0123456789"),
		"fragment past HTML": []byte("StartHTML:80\nEndHTML:90\nStartFragment:85\nEndFragment:95\n" + strings.Repeat("a", 100)),
	}
	for name, raw := range badInputs {
		if got, err := parseCFHTML(raw); err == nil {
			t.Errorf("%s: unexpectedly succeeded with %q", name, got)
		}
	}
}

func FuzzParseCFHTML(f *testing.F) {
	if enc, err := encodeCFHTML("<p>Hello 🌍 世界</p>"); err == nil {
		f.Add(enc)
	}
	f.Add([]byte("Version:0.9\r\nStartHTML:-1\r\nEndHTML:-1\r\nStartFragment:0\r\nEndFragment:5\r\nhello"))
	f.Add([]byte("Version:0.9\nStartFragment:100\nEndFragment:50\n"))
	f.Add([]byte("Version:0.9\r\nStartHTML:0\r\nEndHTML:9999999\r\n"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > platform.MaxDataPackageBytes+maxCFHTMLEnvelope {
			return
		}
		got, err := parseCFHTML(data)
		if err != nil {
			return
		}
		if len(got) > platform.MaxDataPackageBytes {
			t.Fatalf("decoded length %d exceeds MaxDataPackageBytes", len(got))
		}
		if !utf8.ValidString(got) {
			t.Fatalf("decoded CF_HTML is not valid UTF-8")
		}
	})
}

var benchmarkCFHTMLSink string

func BenchmarkCFHTML64KiB(b *testing.B) {
	frag := strings.Repeat("<p><b>Hello 世界</b> &amp; café 🚀</p>", 1600) // ~64 KiB UTF-8 HTML
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		enc, err := encodeCFHTML(frag)
		if err != nil {
			b.Fatal(err)
		}
		got, err := parseCFHTML(enc)
		if err != nil || len(got) != len(frag) {
			b.Fatalf("parseCFHTML = (%d, %v)", len(got), err)
		}
		benchmarkCFHTMLSink = got
	}
}
