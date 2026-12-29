package platform

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestValidateCustomKeyAndSizeLimits(t *testing.T) {
	validKeys := []string{
		"application/x-ambi-node",
		"com.example.myapp.item",
		"x-custom",
		"MY_APP_NODE",
		"application/json",
		"application/vnd.acme.doc+json;v=1",
		strings.Repeat("k", MaxCustomFormatKeyBytes),
	}
	for _, k := range validKeys {
		if err := ValidateCustomKey(k); err != nil {
			t.Errorf("ValidateCustomKey(%q) unexpected error: %v", k, err)
		}
	}

	invalidKeys := []string{
		"",
		" ",
		"has space",
		"has\ttab",
		"has\nnewline",
		"ctrl\x01char",
		"del\x7fchar",
		"非ASCII",
		strings.Repeat("k", MaxCustomFormatKeyBytes+1),
		"text/plain",
		"Text/Plain",
		"text/plain;charset=utf-8",
		"text/html",
		"TEXT/HTML;charset=UTF-8",
		"text/uri-list",
		"image/png",
		"Image/PNG",
		"image/jpeg",
		"image/bmp",
		"image/tiff",
		"x-special/gnome-copied-files",
		"application/vnd.portal.filetransfer",
		"x-kde-passwordManagerHint",
		"public.html",
		"public.custom-item",
		"com.apple.custom",
		"dyn.age8",
		"org.nspasteboard.custom",
		"TARGETS",
		"INCR",
		"TIMESTAMP",
		"MULTIPLE",
		"SAVE_TARGETS",
		"CLIPBOARD_MANAGER",
		"UTF8_STRING",
		"FileNameW",
		"FileGroupDescriptorW",
		"DragImageBits",
		"InShellDragLoop",
		"DropDescription",
		"msSourceUrl",
		"chromium/x-renderer-taint",
		"NSStringPboardType",
		"WebURLsWithTitlesPboardType",
	}
	for _, k := range invalidKeys {
		if err := ValidateCustomKey(k); err == nil {
			t.Errorf("ValidateCustomKey(%q) succeeded, want error", k)
		}
	}

	// 16 MiB exact cap succeeds for HTML and combined Custom; cap+1 fails.
	exactHTML := strings.Repeat("a", MaxDataPackageBytes)
	if err := ValidateClipboardDataSize(exactHTML, nil); err != nil {
		t.Fatalf("ValidateClipboardDataSize(exact 16MiB HTML) = %v", err)
	}
	if err := ValidateClipboardDataSize(exactHTML+"x", nil); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("ValidateClipboardDataSize(16MiB+1 HTML) = %v, want ErrDataTooLarge", err)
	}

	half := MaxDataPackageBytes / 2
	exactCustom := map[string][]byte{
		"application/x-a": make([]byte, half),
		"application/x-b": make([]byte, MaxDataPackageBytes-half),
	}
	if err := ValidateClipboardDataSize("", exactCustom); err != nil {
		t.Fatalf("ValidateClipboardDataSize(exact 16MiB Custom sum) = %v", err)
	}
	overCustom := map[string][]byte{
		"application/x-a": make([]byte, half),
		"application/x-b": make([]byte, MaxDataPackageBytes-half+1),
	}
	if err := ValidateClipboardDataSize("", overCustom); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("ValidateClipboardDataSize(16MiB+1 Custom sum) = %v, want ErrDataTooLarge", err)
	}
	singleOver := map[string][]byte{
		"application/x-big": make([]byte, MaxDataPackageBytes+1),
	}
	if err := ValidateClipboardData(ClipboardData{Custom: singleOver}); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("ValidateClipboardData(single >16MiB) = %v, want ErrDataTooLarge", err)
	}
	if err := ValidateClipboardData(ClipboardData{Custom: map[string][]byte{"application/x-empty": {}}}); err == nil {
		t.Fatalf("ValidateClipboardData(empty custom) unexpectedly succeeded")
	}
	if err := ValidateReadableClipboardData(ClipboardData{
		Text:   "keep-me",
		Custom: map[string][]byte{"application/x-empty": {}},
	}); err != nil {
		t.Fatalf("ValidateReadableClipboardData(empty custom) = %v, want nil", err)
	}
}

func TestClipboardCustomFormatCount(t *testing.T) {
	d := ClipboardData{Custom: make(map[string][]byte)}
	for i := range MaxCustomFormatsPerPackage {
		d.Custom["x-"+strconv.Itoa(i)] = []byte{1}
	}
	for _, check := range []func(ClipboardData) error{
		ValidateReadableClipboardData, ValidateClipboardData,
		func(d ClipboardData) error { return ValidateReadableClipboardDataSize(d.HTML, d.Custom) },
	} {
		if err := check(d); err != nil {
			t.Fatalf("at format limit: %v", err)
		}
		d.Custom["x-extra"] = []byte{1}
		if err := check(d); !errors.Is(err, ErrDataTooLarge) {
			t.Errorf("above format limit: %v", err)
		}
		delete(d.Custom, "x-extra")
	}
	d.Custom["bad key"] = []byte{1}
	if err := ValidateReadableClipboardData(d); !errors.Is(err, ErrDataTooLarge) {
		t.Errorf("format overflow with invalid key: %v", err)
	}
	delete(d.Custom, "bad key")

	// Zero-byte custom entries (even with reserved/invalid keys or >64 entries)
	// are ignored on read validation, while write-side strictly rejects them.
	d.Custom["bad key"] = nil
	d.Custom["text/plain"] = []byte{}
	if err := ValidateReadableClipboardData(d); err != nil {
		t.Fatalf("ValidateReadableClipboardData with 0-byte invalid/reserved keys = %v, want nil", err)
	}
	if err := ValidateClipboardData(d); err == nil {
		t.Fatal("ValidateClipboardData accepted 0-byte custom entries")
	}

	manyEmpty := ClipboardData{
		Text:    "keep-text",
		HasText: true,
		Custom:  make(map[string][]byte, MaxCustomFormatsPerPackage+8),
	}
	for i := range MaxCustomFormatsPerPackage + 6 {
		manyEmpty.Custom["application/x-empty-"+strconv.Itoa(i)] = nil
	}
	manyEmpty.Custom["text/plain"] = []byte{}
	manyEmpty.Custom["bad key"] = nil
	if err := ValidateReadableClipboardData(manyEmpty); err != nil {
		t.Fatalf("ValidateReadableClipboardData(>64 0-byte custom) = %v, want nil", err)
	}
	if err := ValidateReadableClipboardDataForFormats(manyEmpty, ClipboardText|ClipboardCustom); err != nil {
		t.Fatalf("ValidateReadableClipboardDataForFormats(>64 0-byte custom) = %v, want nil", err)
	}
	if err := ValidateClipboardData(manyEmpty); err == nil {
		t.Fatal("ValidateClipboardData(>64 0-byte custom) unexpectedly succeeded")
	}
	if err := ValidateClipboardData(ClipboardData{
		Custom: map[string][]byte{"text/plain": {1}},
	}); err == nil {
		t.Fatal("ValidateClipboardData(reserved non-empty custom key) unexpectedly succeeded")
	}
}

type countReader struct {
	rem  int
	read int
}

func (r *countReader) Read(p []byte) (int, error) {
	if r.rem <= 0 {
		return 0, io.EOF
	}
	n := min(len(p), r.rem)
	for i := range n {
		p[i] = 'x'
	}
	r.rem -= n
	r.read += n
	return n, nil
}

func TestReadLimitedStreamingBoundaries(t *testing.T) {
	// Exact cap succeeds.
	exact, err := ReadLimited(&countReader{rem: MaxDataPackageBytes}, MaxDataPackageBytes)
	if err != nil || len(exact) != MaxDataPackageBytes {
		t.Fatalf("ReadLimited(exact 16MiB) = (%d, %v)", len(exact), err)
	}

	// Huge stream aborts immediately at limit+1 without draining the whole stream.
	huge := &countReader{rem: 64 << 20}
	got, err := ReadLimited(huge, MaxDataPackageBytes)
	if !errors.Is(err, ErrDataTooLarge) || got != nil {
		t.Fatalf("ReadLimited(huge) = (%v, %v), want (nil, ErrDataTooLarge)", len(got), err)
	}
	if huge.read != MaxDataPackageBytes+1 {
		t.Fatalf("ReadLimited read %d bytes from stream, want early stop at %d", huge.read, MaxDataPackageBytes+1)
	}

	// Zero limit edge case.
	if b, err := ReadLimited(bytes.NewReader(nil), 0); err != nil || len(b) != 0 {
		t.Fatalf("ReadLimited(empty, 0) = (%d, %v)", len(b), err)
	}
	if _, err := ReadLimited(bytes.NewReader([]byte{'a'}), 0); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("ReadLimited(1 byte, 0) = %v, want ErrDataTooLarge", err)
	}
}

func TestDecodeClipboardTextExpansion(t *testing.T) {
	raw := bytes.Repeat([]byte{'a'}, MaxDataPackageBytes)
	for _, tc := range []struct {
		latin1 bool
		first  byte
		want   string
	}{
		{true, 0xe9, "é"},
		{false, 0xff, "\uFFFD"},
	} {
		raw[0] = tc.first
		n := MaxDataPackageBytes - len(tc.want) + 1
		got, err := DecodeClipboardTextBytes(raw[:n], tc.latin1)
		if err != nil || len(got) != MaxDataPackageBytes || !strings.HasPrefix(got, tc.want) {
			t.Errorf("Latin-1=%v at cap: %d bytes, %v", tc.latin1, len(got), err)
		}
		if got, err := DecodeClipboardTextBytes(raw[:n+1], tc.latin1); got != "" || !errors.Is(err, ErrDataTooLarge) {
			t.Errorf("Latin-1=%v above cap: %d bytes, %v", tc.latin1, len(got), err)
		}
	}
}

func TestClipboardHTMLUTF16Limits(t *testing.T) {
	raw := make([]byte, 2*MaxDataPackageBytes+2+1)
	raw[0], raw[1] = 0xff, 0xfe
	for i := 2; i < len(raw)-1; i += 2 {
		raw[i] = 'a'
	}
	exact := raw[:len(raw)-1]
	if got, err := DecodeClipboardHTMLBytes(exact); err != nil || len(got) != MaxDataPackageBytes {
		t.Fatalf("UTF-16 at cap: %d bytes, %v", len(got), err)
	}
	if _, err := DecodeClipboardHTMLBytes(raw); !errors.Is(err, ErrDataTooLarge) {
		t.Errorf("UTF-16 raw cap+1: %v", err)
	}
	exact[2] = 0xe9 // One extra byte after conversion to UTF-8.
	if _, err := DecodeClipboardHTMLBytes(exact); !errors.Is(err, ErrDataTooLarge) {
		t.Errorf("UTF-16 decoded cap+1: %v", err)
	}
}

func TestDecodeClipboardHTMLBytes(t *testing.T) {
	// UTF-8 with NUL tail.
	s, err := DecodeClipboardHTMLBytes([]byte("<b>你好</b>\x00ignored"))
	if err != nil || s != "<b>你好</b>" {
		t.Fatalf("DecodeClipboardHTMLBytes(UTF-8) = (%q, %v)", s, err)
	}

	// UTF-16LE BOM.
	units := utf16.Encode([]rune("<i>hi 😀</i>\x00tail"))
	le := []byte{0xff, 0xfe}
	for _, u := range units {
		le = binary.LittleEndian.AppendUint16(le, u)
	}
	s, err = DecodeClipboardHTMLBytes(le)
	if err != nil || s != "<i>hi 😀</i>" {
		t.Fatalf("DecodeClipboardHTMLBytes(UTF-16LE) = (%q, %v)", s, err)
	}

	// UTF-16BE BOM.
	be := []byte{0xfe, 0xff}
	for _, u := range units {
		be = binary.BigEndian.AppendUint16(be, u)
	}
	s, err = DecodeClipboardHTMLBytes(be)
	if err != nil || s != "<i>hi 😀</i>" {
		t.Fatalf("DecodeClipboardHTMLBytes(UTF-16BE) = (%q, %v)", s, err)
	}

	raw := bytes.Repeat([]byte{'a'}, MaxDataPackageBytes+1)
	if _, err := DecodeClipboardHTMLBytes(raw); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("DecodeClipboardHTMLBytes(>16MiB) = %v, want ErrDataTooLarge", err)
	}
	raw[0] = 0xff // Replacement expands this byte to three UTF-8 bytes.
	if got, err := DecodeClipboardHTMLBytes(raw[:MaxDataPackageBytes-2]); err != nil || len(got) != MaxDataPackageBytes {
		t.Errorf("HTML after replacement at cap: %d bytes, %v", len(got), err)
	}
	if _, err := DecodeClipboardHTMLBytes(raw[:MaxDataPackageBytes-1]); !errors.Is(err, ErrDataTooLarge) {
		t.Errorf("HTML after replacement above cap: %v", err)
	}
}

func TestFormatURIListAndGnomeCopiedFilesRoundTrip(t *testing.T) {
	urls := []string{"https://example.com/a?q=1", "mailto:user@example.com"}
	files := []string{"/tmp/hello world.txt", "/tmp/中文文档.md"}
	uriList := FormatURIList(urls, files)
	gotFiles, gotURLs, err := ParseURIList(uriList)
	if err != nil {
		t.Fatalf("ParseURIList error: %v", err)
	}
	if !reflect.DeepEqual(gotFiles, files) || !reflect.DeepEqual(gotURLs, urls) {
		t.Fatalf("URIList roundtrip got files=%v urls=%v", gotFiles, gotURLs)
	}

	gnome := FormatGnomeCopiedFiles(files)
	gotGnome, isMove, err := ParseGnomeCopiedFiles(gnome)
	if err != nil || isMove || !reflect.DeepEqual(gotGnome, files) {
		t.Fatalf("GnomeCopiedFiles roundtrip = (%v, move=%v, %v)", gotGnome, isMove, err)
	}
	if got := FormatFileURI(`C:\Users\demo\dir a\b.txt`); got != "file:///C:/Users/demo/dir%20a/b.txt" {
		t.Fatalf("FormatFileURI Windows drive = %q", got)
	}
	if got := FormatFileURI(`\\fileserver\share\dir a\b.txt`); got != "file://fileserver/share/dir%20a/b.txt" {
		t.Fatalf("FormatFileURI Windows UNC = %q", got)
	}
	if got := FormatFileURI("relative/path.txt"); got != "" {
		t.Fatalf("FormatFileURI relative = %q, want empty", got)
	}
}

func TestFormatFileURI(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"nul only", "\x00", ""},
		{"relative", "relative/path.txt", ""},
		{"posix backslash", `/tmp/a\b.txt`, "file:///tmp/a%5Cb.txt"},
		{"posix leading backslash", `/\server/share`, "file:///%5Cserver/share"},
		{"posix triple slash backslash", `///tmp/a\b.txt`, "file:///tmp/a%5Cb.txt"},
		{"posix triple slash leading backslash", `///\server/share`, "file:///%5Cserver/share"},
		{"windows drive backslash", `C:\Users\demo\dir a\b.txt`, "file:///C:/Users/demo/dir%20a/b.txt"},
		{"windows drive slash", `C:/a/b`, "file:///C:/a/b"},
		{"windows drive root", `C:`, "file:///C:/"},
		{"windows drive relative", `C:foo`, ""},
		{"unc backslash path", `\\fileserver\share\dir a\b.txt`, "file://fileserver/share/dir%20a/b.txt"},
		{"unc backslash host only", `\\fileserver`, "file://fileserver/"},
		{"unc fqdn trailing dot", `\\fileserver.local.\share\a.txt`, "file://fileserver.local./share/a.txt"},
		{"unc ipv4", `\\192.168.1.10\share\a.txt`, "file://192.168.1.10/share/a.txt"},
		{"unc ipv6", `\\[2001:db8::1]\share\a.txt`, "file://[2001:db8::1]/share/a.txt"},
		{"unc slash path", `//fileserver/share/a.txt`, "file://fileserver/share/a.txt"},
		{"unc slash host only", `//fileserver`, "file://fileserver/"},
		{"reject two backslashes", `\\`, ""},
		{"reject three backslashes", `\\\`, ""},
		{"reject two backslashes and slash", `\\/`, ""},
		{"reject two slashes", `//`, ""},
		{"reject slash unc backslash host", `//\server/share`, ""},
		{"reject slash unc single backslash", `//\`, ""},
		{"reject slash unc embedded backslash", `//a\b/share`, ""},
		{"reject device dot", `\\.\pipe\foo`, ""},
		{"reject dotdot", `\\..\share`, ""},
		{"reject triple dot", `\\...\share`, ""},
		{"reject leading dot host", `\\.foo\share`, ""},
		{"reject double dot host", `\\foo..bar\share`, ""},
		{"reject extended prefix", `\\?\C:\foo`, ""},
		{"reject userinfo", `\\evil@host\share`, ""},
		{"reject space in host", `\\host name\share`, ""},
		{"reject query in host", `\\host?q=1\share`, ""},
		{"reject fragment in host", `\\host#frag\share`, ""},
		{"reject port in host", `\\host:445\share`, ""},
		{"reject percent in host", `\\host%2fbad\share`, ""},
		{"reject bad ipv6", `//[bad-ipv6]/share`, ""},
		{"reject zoned ipv6", `//[fe80::1%eth0]/share`, ""},
		{"reject overlong host", "//" + strings.Repeat("a", 256) + "/share", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatFileURI(tc.in); got != tc.want {
				t.Fatalf("FormatFileURI(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
	if runtime.GOOS != "windows" {
		const orig = `/tmp/a\b.txt`
		uri := FormatFileURI(orig)
		got, ok := DecodeFileURI(uri)
		if !ok || got != orig {
			t.Fatalf("DecodeFileURI(%q) = (%q, %v), want (%q, true)", uri, got, ok, orig)
		}
	}
}

func TestClipboardDataHasTextEmptyRoundTrip(t *testing.T) {
	emptyWithText := ClipboardData{Text: "", HasText: true}
	if got := ClipboardDataFormats(emptyWithText); got != ClipboardText {
		t.Fatalf("ClipboardDataFormats(empty HasText=true) = %v, want ClipboardText", got)
	}
	filteredText := FilterClipboardData(emptyWithText, ClipboardText)
	if !filteredText.HasText || filteredText.Text != "" {
		t.Fatalf("FilterClipboardData(empty HasText=true, ClipboardText) = %+v, want HasText=true", filteredText)
	}
	filteredHTML := FilterClipboardData(emptyWithText, ClipboardHTML)
	if filteredHTML.HasText || filteredHTML.Text != "" {
		t.Fatalf("FilterClipboardData(empty HasText=true, ClipboardHTML) = %+v, want HasText=false", filteredHTML)
	}

	emptyWithoutText := ClipboardData{}
	if got := ClipboardDataFormats(emptyWithoutText); got != 0 {
		t.Fatalf("ClipboardDataFormats(empty HasText=false) = %v, want 0", got)
	}
	filteredNone := FilterClipboardData(emptyWithoutText, ClipboardText)
	if filteredNone.HasText || filteredNone.Text != "" {
		t.Fatalf("FilterClipboardData(empty HasText=false, ClipboardText) = %+v, want HasText=false", filteredNone)
	}

	nonEmptyImplicit := ClipboardData{Text: "hello"}
	if got := ClipboardDataFormats(nonEmptyImplicit); got != ClipboardText {
		t.Fatalf("ClipboardDataFormats(non-empty) = %v, want ClipboardText", got)
	}
	filteredImplicit := FilterClipboardData(nonEmptyImplicit, ClipboardText)
	if !filteredImplicit.HasText || filteredImplicit.Text != "hello" {
		t.Fatalf("FilterClipboardData(non-empty, ClipboardText) = %+v, want HasText=true Text=hello", filteredImplicit)
	}
}

func TestValidateReadableClipboardDataForFormatsNoCloneAndImageLimit(t *testing.T) {
	oversizedImage := make([]byte, MaxClipboardImageBytes+1)
	oversizedText := strings.Repeat("t", MaxDataPackageBytes+1)
	data := ClipboardData{
		Text:       oversizedText,
		HTML:       "<b>ok</b>",
		ImageBytes: oversizedImage,
		ImageType:  "image/png",
		URLs:       []string{strings.Repeat("u", MaxDataPackageBytes+1)},
		Files:      []string{strings.Repeat("f", MaxDataPackageBytes+1)},
		Custom: map[string][]byte{
			"bad key":           {1},
			"application/x-nil": {},
		},
	}

	if err := ValidateReadableClipboardDataForFormats(data, ClipboardHTML); err != nil {
		t.Fatalf("ValidateReadableClipboardDataForFormats(HTML) = %v, want nil", err)
	}
	if err := ValidateReadableClipboardDataForFormats(data, ClipboardImage); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("ValidateReadableClipboardDataForFormats(Image oversized) = %v, want ErrDataTooLarge", err)
	}
	if err := ValidateReadableClipboardData(ClipboardData{ImageBytes: oversizedImage}); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("ValidateReadableClipboardData(Image oversized) = %v, want ErrDataTooLarge", err)
	}
	if err := ValidateReadableClipboardDataForFormats(ClipboardData{ImageBytes: make([]byte, MaxClipboardImageBytes)}, ClipboardImage); err != nil {
		t.Fatalf("ValidateReadableClipboardDataForFormats(Image exact cap) = %v, want nil", err)
	}
	if err := ValidateReadableClipboardDataForFormats(data, ClipboardText); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("ValidateReadableClipboardDataForFormats(Text oversized) = %v, want ErrDataTooLarge", err)
	}
	if err := ValidateReadableClipboardDataForFormats(data, ClipboardURLs); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("ValidateReadableClipboardDataForFormats(URLs oversized) = %v, want ErrDataTooLarge", err)
	}
	if err := ValidateReadableClipboardDataForFormats(data, ClipboardFiles); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("ValidateReadableClipboardDataForFormats(Files oversized) = %v, want ErrDataTooLarge", err)
	}
	if err := ValidateReadableClipboardDataForFormats(data, ClipboardCustom); err == nil {
		t.Fatal("ValidateReadableClipboardDataForFormats(Custom bad key) = nil, want error")
	}
	if err := ValidateReadableClipboardDataForFormats(ClipboardData{
		Custom: map[string][]byte{"application/x-empty": {}},
	}, ClipboardCustom); err != nil {
		t.Fatalf("ValidateReadableClipboardDataForFormats(empty custom) = %v, want nil", err)
	}
	sample := ClipboardData{
		Text:       "hello",
		HTML:       "<p>x</p>",
		ImageBytes: []byte{1, 2, 3},
		URLs:       []string{"https://example.com"},
		Files:      []string{"/tmp/a"},
		Custom:     map[string][]byte{"application/x-ok": {1, 2}},
	}
	allocs := testing.AllocsPerRun(50, func() {
		if err := ValidateReadableClipboardDataForFormats(sample, allClipboardFormats); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	if allocs != 0 {
		t.Fatalf("ValidateReadableClipboardDataForFormats allocated %v allocs/op, want 0", allocs)
	}
}

func TestFilterClipboardDataDropsEmptyCustomAndPreservesHasText(t *testing.T) {
	src := ClipboardData{
		Text:    "",
		HasText: true,
		Custom: map[string][]byte{
			"application/x-empty": {},
			"application/x-nil":   nil,
			"application/x-keep":  {0x41, 0x42},
		},
	}
	out := FilterClipboardData(src, ClipboardText|ClipboardCustom)
	if !out.HasText || out.Text != "" {
		t.Fatalf("FilterClipboardData lost HasText: %+v", out)
	}
	if len(out.Custom) != 1 || !bytes.Equal(out.Custom["application/x-keep"], []byte{0x41, 0x42}) {
		t.Fatalf("FilterClipboardData custom = %v, want only application/x-keep", out.Custom)
	}
	onlyEmpty := FilterClipboardData(ClipboardData{
		Custom: map[string][]byte{"application/x-empty": {}},
	}, ClipboardCustom)
	if onlyEmpty.Custom != nil {
		t.Fatalf("FilterClipboardData(only empty custom) = %v, want nil", onlyEmpty.Custom)
	}
	if got := ClipboardDataFormats(ClipboardData{
		Text:   "hello",
		Custom: map[string][]byte{"application/x-empty": {}, "application/x-nil": nil},
	}); got != ClipboardText {
		t.Fatalf("ClipboardDataFormats(0-byte custom + text) = %v, want ClipboardText", got)
	}
	if got := ClipboardDataFormats(ClipboardData{
		Custom: map[string][]byte{"application/x-empty": {}, "application/x-keep": {1}},
	}); got != ClipboardCustom {
		t.Fatalf("ClipboardDataFormats(mixed custom) = %v, want ClipboardCustom", got)
	}
}
