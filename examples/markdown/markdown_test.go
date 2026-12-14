package main

import (
	"errors"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

func TestParse(t *testing.T) {
	src := "# Title *it*\n\nSome **bold** and `code` with [a link](x.md).\nsecond line\n\n" +
		"- one\n- two\n  - nested\n\n3. three\n4. four\n\n> quoted\n> text\n\n```go\ncode()\n  indented\n```\n\n---\n"
	doc := Parse(src)
	kinds := []Kind{}
	for _, b := range doc {
		kinds = append(kinds, b.Kind)
	}
	if want := []Kind{Heading, Para, List, List, Quote, Code, Rule}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("kinds %v, want %v", kinds, want)
	}
	if h := doc[0]; h.Level != 1 || !reflect.DeepEqual(h.Inlines, []Inline{{Text: "Title "}, {Text: "it", Italic: true}}) {
		t.Errorf("heading %+v", h)
	}
	want := []Inline{{Text: "Some "}, {Text: "bold", Bold: true}, {Text: " and "}, {Text: "code", Code: true},
		{Text: " with "}, {Text: "a link", Link: true, URL: "x.md"}, {Text: ". second line"}}
	if !reflect.DeepEqual(doc[1].Inlines, want) {
		t.Errorf("paragraph %+v", doc[1].Inlines)
	}
	if l := doc[2]; l.Ordered || len(l.Items) != 2 || len(l.Items[1]) != 2 || l.Items[1][1].Kind != List {
		t.Errorf("bullet list %+v", l)
	}
	if l := doc[3]; !l.Ordered || l.Start != 3 || len(l.Items) != 2 {
		t.Errorf("ordered list %+v", l)
	}
	if q := doc[4]; len(q.Children) != 1 || plain(q.Children[0].Inlines) != "quoted text" {
		t.Errorf("quote %+v", q)
	}
	if c := doc[5]; c.Lang != "go" || c.Text != "code()\n  indented" {
		t.Errorf("code %+v", c)
	}
	for in, want := range map[string][]Inline{
		"***both***":    {{Text: "both", Bold: true, Italic: true}},
		"*a **b** c*":   {{Text: "a ", Italic: true}, {Text: "b", Italic: true, Bold: true}, {Text: " c", Italic: true}},
		`\*not\* 2 * 3`: {{Text: "*not* 2 * 3"}},
		"snake_case_id": {{Text: "snake_case_id"}},
	} {
		if got := parseInline(in); !reflect.DeepEqual(got, want) {
			t.Errorf("parseInline(%q) = %+v", in, got)
		}
	}
}

func newHeadless(t *testing.T, v *Viewer) *ui.Headless {
	t.Helper()
	w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 700, Height: 900})
	t.Cleanup(w.Close)
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	return w
}

func TestViewerSample(t *testing.T) {
	v := NewViewer()
	w := newHeadless(t, v)
	var headings, links []*ui.SemNode
	w.Tree().Walk(func(n *ui.SemNode) {
		switch n.Role {
		case string(ui.RoleHeading):
			headings = append(headings, n)
		case string(ui.RoleLink):
			links = append(links, n)
		}
	})
	if len(headings) != 4 || headings[0].Label != "Markdown viewer" {
		t.Fatalf("headings %+v", headings)
	}
	if len(links) != 2 || links[0].Label != "links" || links[0].Value != "https://go.dev" {
		t.Fatalf("links %+v", links)
	}
	if err := w.Click(links[0].ID); err != nil {
		t.Fatal(err)
	}
	targets := w.OpenedTargets()
	if len(targets) != 1 || targets[0].Kind != "url" || targets[0].URL != "https://go.dev" {
		t.Fatalf("opened %+v", targets)
	}
	// Agents with the mutate capability activate default Href links (ADR-083 §4.1.5).
	c := w.Agent()
	if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: links[1].ID, Op: agent.OpActivate}); err != nil {
		t.Fatal(err)
	}
	targets = w.OpenedTargets()
	if len(targets) != 2 || targets[1].Kind != "url" || targets[1].URL != "https://example.com/quote" {
		t.Fatalf("agent follow: %+v", targets)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestViewerExternalFileDrop(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "dropped.md")
	const content = "# Dropped Doc\n\nLoaded via external drop.\n"
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	w := newHeadless(t, NewViewer())

	// Move-only external file drags must be rejected during hover and on drop,
	// leaving both the open document and the source file untouched.
	if op := w.DragExternalAt(350, 450, ui.DataFormatFiles, ui.DropMove); op != ui.DropNone {
		t.Fatalf("Move-only DragExternalAt = %v, want DropNone", op)
	}
	if op := w.DropExternalAt(350, 450, ui.FilesPackage(ui.LocalFile(p))); op != ui.DropNone {
		t.Fatalf("Move-only DropExternalAt = %v, want DropNone", op)
	}
	if got := w.Find("md/toolbar/title").Label; got != "Sample document" {
		t.Fatalf("title after rejected Move-only drop = %q, want Sample document", got)
	}

	// Copy|Move source negotiates Copy, opens the document, and keeps source file.
	if op := w.DragExternalAt(350, 450, ui.DataFormatFiles, ui.DropCopy|ui.DropMove); op != ui.DropCopy {
		t.Fatalf("Copy|Move DragExternalAt = %v, want DropCopy", op)
	}
	if op := w.DropExternalAt(350, 450, ui.FilesPackage(ui.LocalFile(p))); op != ui.DropCopy {
		t.Fatalf("Copy|Move DropExternalAt = %v, want DropCopy", op)
	}
	if got := w.Find("md/toolbar/title").Label; got != "dropped.md" {
		t.Fatalf("title after drop = %q, want dropped.md", got)
	}
	if got := w.Find("md/doc/b1").Label; got != "Dropped Doc" {
		t.Fatalf("heading after drop = %q", got)
	}
	if raw, err := os.ReadFile(p); err != nil || string(raw) != content {
		t.Fatalf("source file mutated or missing after drop: (%q, %v)", string(raw), err)
	}

	// Read failure during drop returns DropNone and preserves the loaded document.
	missing := filepath.Join(dir, "missing.md")
	if err := w.DropFiles("md", ui.LocalFile(missing)); err == nil {
		t.Fatal("DropFiles(missing) unexpectedly succeeded")
	}
	if got := w.Find("md/toolbar/title").Label; got != "dropped.md" {
		t.Fatalf("title after failed drop = %q, want dropped.md", got)
	}
	if got := w.Find("md/status").Label; got == "" {
		t.Fatal("expected error message in status line after failed drop")
	}
}

type virtualDocument struct {
	ui.FileHandle
	data   *strings.Reader
	closed bool
}

func (f *virtualDocument) Path() string                     { return "" }
func (f *virtualDocument) OpenRead() (io.ReadCloser, error) { return io.NopCloser(f.data), nil }
func (f *virtualDocument) Close() error                     { f.closed = true; return nil }

func TestVirtualDocumentDropAndSizeLimit(t *testing.T) {
	w := newHeadless(t, NewViewer())
	file := func(data string) *virtualDocument {
		return &virtualDocument{FileHandle: ui.LocalFile("remote.md"), data: strings.NewReader(data)}
	}
	f := file("# Remote\n\n[Next](next.md)")
	if err := w.DropFiles("md", f); err != nil {
		t.Fatal(err)
	}
	if !f.closed || w.Find("md/toolbar/title").Label != "remote.md" {
		t.Fatalf("virtual file: closed=%v title=%q", f.closed, w.Find("md/toolbar/title").Label)
	}
	if err := w.Click("md/doc/b2/link0"); err != nil {
		t.Fatal(err)
	}
	if got := w.Find("md/status").Label; got != "Cannot open next.md" {
		t.Fatalf("link without a local base: %q", got)
	}

	data := strings.Repeat(" ", maxDocumentBytes+2)
	exact := file(data[:maxDocumentBytes])
	defer exact.Close()
	if b, err := readDocument(exact); err != nil || len(b) != maxDocumentBytes {
		t.Fatalf("at limit: bytes=%d err=%v", len(b), err)
	}
	big := file(data)
	if err := w.DropFiles("md", big); err == nil || !big.closed || big.data.Len() != 1 {
		t.Fatalf("oversized drop: err=%v closed=%v unread=%d", err, big.closed, big.data.Len())
	}
	if got := w.Find("md/status").Label; !strings.Contains(got, "4 MiB") || w.Find("md/doc/b1").Label != "Remote" {
		t.Fatalf("oversized drop did not report the limit and preserve the document: %q", got)
	}
}

func TestOpenFilePickerError(t *testing.T) {
	w := newHeadless(t, NewViewer())
	if err := w.Click("md/toolbar/open"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	if got := w.Find("md/status").Label; got != ui.ErrUnsupported.Error() {
		t.Fatalf("picker error = %q", got)
	}
}

func TestViewerFollowsLocalLinks(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := write("a.md", "# A\n\nGo to [page b](b.md) or [missing](c.md).\n")
	write("b.md", "# Page B\n\nDone.\n")
	v := NewViewer()
	if err := v.Load(a); err != nil {
		t.Fatal(err)
	}
	w := newHeadless(t, v)
	if got := w.Find("md/toolbar/title").Label; got != "a.md" {
		t.Fatalf("title %q", got)
	}
	// Keyboard: Tab to the link and press Enter.
	w.Focus("md/doc/b2/link0")
	if err := w.Press("enter"); err != nil {
		t.Fatal(err)
	}
	if got := w.Find("md/toolbar/title").Label; got != "b.md" {
		t.Fatalf("after link: title %q", got)
	}
	if w.Find("md/doc/b1").Label != "Page B" {
		t.Fatalf("heading %+v", w.Find("md/doc/b1"))
	}
	if err := w.Click("md/toolbar/sample"); err != nil {
		t.Fatal(err)
	}
	if got := w.Find("md/toolbar/title").Label; got != "Sample document" {
		t.Fatalf("sample title %q", got)
	}
}

// TestViewerScreenshot writes the rendered sample to AMBI_SCREENSHOT_DIR
// (when set) for visual review.
func TestViewerScreenshot(t *testing.T) {
	dir := os.Getenv("AMBI_SCREENSHOT_DIR")
	if dir == "" {
		t.Skip("AMBI_SCREENSHOT_DIR not set")
	}
	w := ui.NewHeadless(NewViewer(), ui.HeadlessOptions{Width: 700, Height: 900, Scale: 2, SystemFonts: true})
	defer w.Close()
	img, err := w.Screenshot()
	if errors.Is(err, ui.ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "markdown.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
