package ui

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDataPackageConstructorsFormatsAndClose(t *testing.T) {
	if !(DataPackage{}).IsEmpty() {
		t.Fatal("zero DataPackage should be empty")
	}
	f := LocalFile("/tmp/demo.txt")
	pkg := DataPackage{
		Text:   "hello",
		HTML:   "<b>hello</b>",
		Image:  testImage(2, 2),
		URLs:   []string{"https://example.com"},
		Files:  []FileHandle{f},
		Custom: map[string][]byte{"application/x-test": []byte("1")},
	}
	if pkg.IsEmpty() {
		t.Fatal("populated DataPackage reported IsEmpty")
	}
	wantFmt := DataFormatText | DataFormatImage | DataFormatHTML | DataFormatURLs | DataFormatFiles | DataFormatCustom
	if pkg.Formats() != wantFmt {
		t.Fatalf("Formats = %v, want %v", pkg.Formats(), wantFmt)
	}
	if DataFormatCustom != DataFormat(platform.ClipboardCustom) {
		t.Fatalf("DataFormatCustom = %v, platform.ClipboardCustom = %v", DataFormatCustom, platform.ClipboardCustom)
	}
	if (DataPackage{Custom: map[string][]byte{"x-only": []byte("a")}}).Formats() != DataFormatCustom {
		t.Fatal("custom-only DataPackage format mismatch")
	}
	if err := pkg.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if TextPackage("hi").Formats() != DataFormatText {
		t.Fatal("TextPackage format mismatch")
	}
	if h := HTMLPackage("<p>x</p>", "x"); h.Formats() != DataFormatHTML|DataFormatText {
		t.Fatalf("HTMLPackage formats = %v", h.Formats())
	}
	if ImagePackage(testImage(1, 1)).Formats() != DataFormatImage {
		t.Fatal("ImagePackage format mismatch")
	}
	if FilesPackage(f).Formats() != DataFormatFiles {
		t.Fatal("FilesPackage format mismatch")
	}
	if URLsPackage("https://ambi.invalid").Formats() != DataFormatURLs {
		t.Fatal("URLsPackage format mismatch")
	}

	filtered := pkg.only(DataFormatText)
	if filtered.Text != "hello" || filtered.HTML != "" || filtered.Image != nil || len(filtered.URLs) != 0 || len(filtered.Files) != 0 || len(filtered.Custom) != 0 {
		t.Fatalf("only(Text) leaked unselected fields: %+v", filtered)
	}
	withCustom := pkg.only(DataFormatText | DataFormatCustom)
	if got := string(withCustom.Custom["application/x-test"]); got != "1" {
		t.Fatalf("only(Text|Custom).Custom = %v, want application/x-test=1", withCustom.Custom)
	}
	withCustom.Custom["application/x-test"][0] = '9'
	if got := string(pkg.Custom["application/x-test"]); got != "1" {
		t.Fatalf("mutating filtered.Custom mutated source pkg: %q", got)
	}
}

func TestDataPackageHeadlessClipboardAndCxHelpers(t *testing.T) {
	var cxErr error
	var cxFormats DataFormat
	h := headless(t, newView(func(cx *Cx) Element {
		return Button("copy", "Copy").OnClick(func(cx *Cx) {
			pkg := HTMLPackage("<em>ok</em>", "ok")
			pkg.URLs = []string{"https://example.org"}
			pkg.Files = []FileHandle{LocalFile("/tmp/a.txt")}
			pkg.Custom = map[string][]byte{"x-custom": []byte("abc")}
			cxErr = cx.WriteClipboard(pkg)
			cxFormats = cx.ClipboardFormats()
		})
	}))
	must(t, h.Click("copy"))
	if cxErr != nil {
		t.Fatalf("WriteClipboard: %v", cxErr)
	}
	wantFmt := DataFormatText | DataFormatHTML | DataFormatURLs | DataFormatFiles | DataFormatCustom
	if cxFormats != wantFmt {
		t.Fatalf("ClipboardFormats = %v, want %v", cxFormats, wantFmt)
	}

	got, err := readData(t, h, wantFmt)
	if err != nil {
		t.Fatalf("readData: %v", err)
	}
	if got.HTML != "<em>ok</em>" || got.Text != "ok" || !reflect.DeepEqual(got.URLs, []string{"https://example.org"}) ||
		len(got.Files) != 1 || got.Files[0].Path() != filepath.FromSlash("/tmp/a.txt") || string(got.Custom["x-custom"]) != "abc" {
		t.Fatalf("round-trip DataPackage = %+v", got)
	}

	// Custom format is omitted unless requested.
	withoutCustom, err := readData(t, h, DataFormatHTML|DataFormatText)
	if err != nil || len(withoutCustom.Custom) != 0 || withoutCustom.HTML != "<em>ok</em>" {
		t.Fatalf("readData without Custom = %+v, %v", withoutCustom, err)
	}

	// Foreign ReadClipboard with HTML/URLs/Custom via memClipboard and pre-canceled ctx.
	must(t, h.SetClipboardData(DataPackage{
		HTML:   "<i>foreign</i>",
		URLs:   []string{"https://example.net"},
		Custom: map[string][]byte{"x-k": []byte("v")},
	}))
	foreign, err := readData(t, h, DataFormatHTML|DataFormatURLs|DataFormatCustom)
	if err != nil || foreign.HTML != "<i>foreign</i>" || !reflect.DeepEqual(foreign.URLs, []string{"https://example.net"}) || string(foreign.Custom["x-k"]) != "v" {
		t.Fatalf("foreign multi-format read = %+v, %v", foreign, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var cancelErr error
	var calledSync bool
	h.Run(func(a *App) {
		inCall := true
		a.ReadClipboard(ctx, DataFormatText, func(_ DataPackage, err error) {
			if inCall {
				calledSync = true
			}
			cancelErr = err
		})
		inCall = false
	})
	h.Settle()
	if calledSync {
		t.Fatal("canceled ReadClipboard invoked done synchronously")
	}
	if !errors.Is(cancelErr, ErrCanceled) {
		t.Fatalf("canceled ReadClipboard err = %v, want ErrCanceled", cancelErr)
	}
}

func TestDataPackageCustomKeyAnd16MiBLimits(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element { return Div() }))
	must(t, h.SetClipboardData(TextPackage("preserved")))

	invalidKeys := []string{"", "bad space", "bad\ttab", "非ASCII", "text/plain", "text/html", "text/uri-list", "image/png", "Text/HTML;charset=utf-8"}
	for _, k := range invalidKeys {
		var err error
		h.Run(func(a *App) {
			err = a.WriteClipboard(DataPackage{Custom: map[string][]byte{k: []byte("v")}})
		})
		if err == nil {
			t.Errorf("WriteClipboard accepted invalid custom key %q", k)
		}
		if err := h.SetClipboardData(DataPackage{Custom: map[string][]byte{k: []byte("v")}}); err == nil {
			t.Errorf("SetClipboardData accepted invalid custom key %q", k)
		}
	}
	if err := h.SetClipboardData(DataPackage{Custom: map[string][]byte{"application/x-empty": {}}}); err == nil {
		t.Errorf("SetClipboardData accepted empty custom payload")
	}
	if got := h.Clipboard(); got != "preserved" {
		t.Fatalf("invalid custom writes corrupted clipboard: %q", got)
	}

	// Exact 16 MiB cap succeeds for HTML and multi-key Custom sum.
	exactHTML := strings.Repeat("h", platform.MaxDataPackageBytes)
	var writeErr error
	h.Run(func(a *App) {
		writeErr = a.WriteClipboard(HTMLPackage(exactHTML, ""))
	})
	if writeErr != nil {
		t.Fatalf("WriteClipboard(exact 16MiB HTML) failed: %v", writeErr)
	}
	if got, err := readData(t, h, DataFormatHTML); err != nil || len(got.HTML) != platform.MaxDataPackageBytes {
		t.Fatalf("readData(exact 16MiB HTML) = (%d, %v)", len(got.HTML), err)
	}
	h.Run(func(a *App) {
		writeErr = a.WriteClipboard(HTMLPackage(exactHTML+"x", ""))
	})
	if !errors.Is(writeErr, platform.ErrDataTooLarge) {
		t.Fatalf("WriteClipboard(16MiB+1 HTML) = %v, want ErrDataTooLarge", writeErr)
	}

	half := platform.MaxDataPackageBytes / 2
	exactCustom := DataPackage{
		Custom: map[string][]byte{
			"application/x-part-a": bytes.Repeat([]byte{'a'}, half),
			"application/x-part-b": bytes.Repeat([]byte{'b'}, platform.MaxDataPackageBytes-half),
		},
	}
	h.Run(func(a *App) { writeErr = a.WriteClipboard(exactCustom) })
	if writeErr != nil {
		t.Fatalf("WriteClipboard(exact 16MiB Custom sum) failed: %v", writeErr)
	}
	overCustom := DataPackage{
		Custom: map[string][]byte{
			"application/x-part-a": bytes.Repeat([]byte{'a'}, half),
			"application/x-part-b": bytes.Repeat([]byte{'b'}, platform.MaxDataPackageBytes-half+1),
		},
	}
	h.Run(func(a *App) { writeErr = a.WriteClipboard(overCustom) })
	if !errors.Is(writeErr, platform.ErrDataTooLarge) {
		t.Fatalf("WriteClipboard(16MiB+1 Custom sum) = %v, want ErrDataTooLarge", writeErr)
	}

	// Foreign clipboard returning oversized HTML/Custom reports ErrDataTooLarge.
	h.do(func() {
		m := h.app.memClipboard()
		m.replace()
		m.html = exactHTML + "x"
	})
	if _, err := readData(t, h, DataFormatHTML); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("memClipboard oversized HTML read = %v, want ErrDataTooLarge", err)
	}
	h.do(func() {
		m := h.app.memClipboard()
		m.replace()
		m.custom = map[string][]byte{"application/x-big": make([]byte, platform.MaxDataPackageBytes+1)}
	})
	if _, err := readData(t, h, DataFormatCustom); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("memClipboard oversized Custom read = %v, want ErrDataTooLarge", err)
	}

	// Readable path must not clear Text when an external peer leaves a 0-byte custom key.
	h.do(func() {
		m := h.app.memClipboard()
		m.replace()
		m.text, m.hasText = "preserved text", true
		m.custom = map[string][]byte{"application/x-empty-peer": {}}
	})
	if gotZero, err := readData(t, h, DataFormatText|DataFormatCustom); err != nil || gotZero.Text != "preserved text" || len(gotZero.Custom) != 0 {
		t.Fatalf("memClipboard 0-byte custom read = (%+v, %v), want preserved text without custom", gotZero, err)
	}
}

var benchmarkDataPkgSink DataPackage

func BenchmarkRichClipboardRoundTrip(b *testing.B) {
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{Width: 200, Height: 120})
	defer h.Close()

	pkg := DataPackage{
		Text:   "benchmark text payload",
		HTML:   strings.Repeat("<p><b>benchmark</b> html</p>", 2340), // ~64 KiB HTML
		URLs:   []string{"https://example.com/bench"},
		Custom: map[string][]byte{"application/x-ambi-bench": []byte(`{"k":"v","n":42}`)},
	}
	want := DataFormatText | DataFormatHTML | DataFormatURLs | DataFormatCustom
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var writeErr, readErr error
		h.Run(func(a *App) {
			writeErr = a.WriteClipboard(pkg)
			if m := a.memClipboardIfHeadless(); m != nil {
				// Bypass OwnsClipboard clipLast shortcut so readDataPackage runs each iteration.
				m.owned = false
			}
			a.ReadClipboard(ctx, want, func(got DataPackage, err error) {
				benchmarkDataPkgSink = got
				readErr = err
			})
		})
		if writeErr != nil || readErr != nil || len(benchmarkDataPkgSink.HTML) != len(pkg.HTML) {
			b.Fatalf("roundtrip failed: write=%v read=%v htmlLen=%d", writeErr, readErr, len(benchmarkDataPkgSink.HTML))
		}
	}
}
