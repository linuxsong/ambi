package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/testexcl"
	"github.com/linuxsong/ambi/ui"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func status(w *ui.Headless) string {
	if n := w.Find("viewer/statusbar/status"); n != nil {
		return n.Label
	}
	return ""
}

func visibleLines(w *ui.Headless) []string {
	var out []string
	if list := w.Find("viewer/lines"); list != nil {
		for _, row := range list.Children {
			if len(row.Children) == 0 {
				continue
			}
			cell := row.Children[0]
			if len(cell.Children) == 3 {
				out = append(out, cell.Children[2].Label)
			}
		}
	}
	return out
}

func TestIndexAndFilter(t *testing.T) {
	data := []byte("a INFO one\nb ERROR two\nc WARN three\nno level\nd ERROR four")
	l, err := Index("x", data, nil)
	must(t, err)
	if l.Len() != 5 || l.Line(4) != "d ERROR four" || l.Level(1) != LevelError || l.Level(3) != LevelOther {
		t.Fatalf("index: len=%d last=%q", l.Len(), l.Line(4))
	}
	var q Query
	q.Levels[LevelError] = true
	got, _ := l.Filter(q, nil)
	if fmt.Sprint(got) != "[1 4]" {
		t.Fatalf("error filter = %v", got)
	}
	q = Query{Text: "THREE"}
	got, _ = l.Filter(q, nil)
	if fmt.Sprint(got) != "[2]" {
		t.Fatalf("search = %v", got)
	}
}

func TestReadLogLimit(t *testing.T) {
	for _, data := range []string{"", "abcd", "abcde", "abcdef"} {
		r := strings.NewReader(data)
		got, err := readLog(r, 4)
		if len(data) <= 4 {
			if err != nil || string(got) != data {
				t.Fatalf("read %q: got %q, %v", data, got, err)
			}
		} else if err == nil || got != nil || r.Len() != len(data)-5 {
			t.Fatalf("read %q: got %q, %v, unread %d", data, got, err, r.Len())
		}
	}
}

type streamFile struct {
	ui.FileHandle
	read   func([]byte) (int, error)
	closed chan struct{}
}

func (f *streamFile) Path() string                     { return "" }
func (f *streamFile) Size() int64                      { return -1 }
func (f *streamFile) Read(p []byte) (int, error)       { return f.read(p) }
func (f *streamFile) OpenRead() (io.ReadCloser, error) { return io.NopCloser(f), nil }
func (f *streamFile) Close() error                     { close(f.closed); return nil }

type streamViewer struct {
	*Viewer
	files []ui.FileHandle
}

var openStream = ui.NewActionOf[int]("test.open_stream", ui.Sensitive)

func (v *streamViewer) Render(cx *ui.Cx) ui.Element {
	return v.Viewer.Render(cx).(*ui.DivElement).On(openStream.Handle(func(cx *ui.Cx, i int) error {
		v.load(cx, v.files[i])
		return nil
	}))
}

func TestOpenLatestStreamWins(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("lateError=%t", fail), func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			slow := &streamFile{ui.LocalFile("slow.log"), func(p []byte) (int, error) {
				close(started)
				<-release
				if fail {
					return 0, io.ErrUnexpectedEOF
				}
				// Return the last bytes with EOF so the canceled load still posts progress.
				return copy(p, "old log\n"), io.EOF
			}, make(chan struct{})}
			fast := &streamFile{ui.LocalFile("new.log"), strings.NewReader("INFO new log\nother\n").Read, make(chan struct{})}
			v := &streamViewer{NewViewer(), []ui.FileHandle{slow, fast}}
			w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1100, Height: 720})
			defer w.Close()
			must(t, w.Dispatch(openStream.With(0)))
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("slow stream did not start")
			}
			must(t, w.Dispatch(SetQuery.With("new")))
			must(t, w.Dispatch(openStream.With(1)))
			w.Settle()
			close(release)
			for _, f := range []*streamFile{slow, fast} {
				select {
				case <-f.closed:
				case <-time.After(5 * time.Second):
					t.Fatalf("%s was not closed", f.Name())
				}
			}
			w.Settle()
			if got := w.Find("viewer/toolbar/file").Label; got != "new.log" {
				t.Fatalf("file = %q", got)
			}
			if lines := visibleLines(w); len(lines) != 1 || lines[0] != "INFO new log" {
				t.Fatalf("filtered lines = %v, message = %+v", lines, w.Find("viewer/empty/message"))
			}
			if errs := w.Errors(); len(errs) != 0 {
				t.Fatal(errs)
			}
		})
	}
}

func TestOpenFilePickerError(t *testing.T) {
	w := ui.NewHeadless(NewViewer(), ui.HeadlessOptions{Width: 1100, Height: 720})
	defer w.Close()
	must(t, w.Click("viewer/toolbar/open"))
	w.Settle()
	if got := w.Find("viewer/empty/message"); got == nil || got.Label != "Error: "+ui.ErrUnsupported.Error() {
		t.Fatalf("picker error = %+v", got)
	}
}

// Render only the status bar to avoid laying out a 16 MiB log line.
type copyTestView struct{ *Viewer }

func (v *copyTestView) Render(cx *ui.Cx) ui.Element {
	return ui.Div().ID("viewer").On(CopySelected.Handle(v.copySelected)).Child(v.statusBar(cx))
}

func TestCopySelectedFailure(t *testing.T) {
	// The second line exceeds the clipboard's 16 MiB text limit.
	data := bytes.Repeat([]byte("x"), len("first\n")+(16<<20)+1)
	copy(data, "first\n")
	log, err := Index("test", data, nil)
	must(t, err)
	v := &Viewer{log: log, selected: 0}
	w := ui.NewHeadless(&copyTestView{v}, ui.HeadlessOptions{})
	defer w.Close()
	must(t, w.Dispatch(CopySelected))
	if !strings.HasSuffix(status(w), "Copied line 1") || w.Clipboard() != "first" {
		t.Fatalf("first copy status = %q", status(w))
	}
	w.Run(func(*ui.App) { v.selected = 1 })
	err = w.Dispatch(CopySelected)
	if got := status(w); err == nil || !strings.HasSuffix(got, "Copy failed: "+err.Error()) || strings.Contains(got, "Copied") {
		t.Fatalf("copy error = %v, status = %q", err, got)
	}
	if w.Clipboard() != "first" {
		t.Fatal("failed copy replaced the clipboard")
	}
}

func TestViewerWorkflow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	must(t, os.WriteFile(path, Generate(2000), 0o644))
	v := NewViewer()
	w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1100, Height: 720})
	defer w.Close()
	c := w.Agent()
	_, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapSensitive}})
	must(t, err)
	// Sensitive is above the default limit: opening a path is denied.
	_, err = c.Invoke(agent.InvokeParams{Action: "logview.open_path", Arg: json.RawMessage(fmt.Sprintf("%q", path))})
	if agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("expected denied, got %v", err)
	}
	w.Run(func(app *ui.App) { app.SetAgentCapability(ui.Sensitive) })
	c = w.Agent()
	_, err = c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapSensitive}})
	must(t, err)
	_, err = c.Invoke(agent.InvokeParams{Action: "logview.open_path", Arg: json.RawMessage(fmt.Sprintf("%q", path))})
	must(t, err)
	w.Settle()
	if got := status(w); got != "2000 of 2000 lines" {
		t.Fatalf("status = %q", got)
	}
	if lines := visibleLines(w); len(lines) < 20 || !strings.HasPrefix(lines[0], "2026-11-10T08:00:") {
		t.Fatalf("visible lines = %d %q", len(lines), lines)
	}

	// Level filter through the checkbox.
	must(t, w.Click("viewer/toolbar/level-ERROR"))
	w.Settle()
	for _, l := range visibleLines(w) {
		if !strings.Contains(l, "ERROR") {
			t.Fatalf("non-error line visible: %q", l)
		}
	}
	// Search through the field.
	must(t, w.Click("viewer/toolbar/search"))
	w.Type("billing")
	w.Settle()
	lines := visibleLines(w)
	if len(lines) == 0 {
		t.Fatal("no billing errors")
	}
	for _, l := range lines {
		if !strings.Contains(l, "ERROR") || !strings.Contains(l, "[billing]") {
			t.Fatalf("unexpected line %q", l)
		}
	}
	// Select the first row by clicking it, then move with the keyboard.
	first := w.Find("viewer/lines").Children[0].ID
	must(t, w.Click(first+"/line"))
	if w.Find("viewer/detail/text") == nil {
		t.Fatal("detail panel missing")
	}
	selected := w.Find("viewer/detail/text").Label
	if selected != lines[0] {
		t.Fatalf("detail = %q want %q", selected, lines[0])
	}
	must(t, w.Press("down"))
	if got := w.Find("viewer/detail/text").Label; len(lines) > 1 && got != lines[1] {
		t.Fatalf("after down: %q want %q", got, lines[1])
	}
	must(t, w.Click("viewer/detail/copy"))
	if got := w.Clipboard(); len(lines) > 1 && got != lines[1] {
		t.Fatalf("clipboard = %q", got)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestPositionInLargeFilter(t *testing.T) {
	v := NewViewer()
	if got := v.position(); got != -1 {
		t.Fatalf("empty filter position = %d", got)
	}
	const n = 1_000_000
	v.visible = make([]int32, n)
	for i := range v.visible {
		v.visible[i] = int32(2*i + 1)
	}
	for _, tc := range []struct{ line, want int }{
		{-1, -1}, {0, -1}, {1, 0}, {n, -1}, {n + 1, n / 2}, {2*n - 1, n - 1}, {2 * n, -1},
	} {
		v.selected = tc.line
		if got := v.position(); got != tc.want {
			t.Errorf("line %d: position = %d, want %d", tc.line, got, tc.want)
		}
	}
}

func TestMillionLines(t *testing.T) {
	testexcl.Exclusive(t)
	if testing.Short() {
		t.Skip("large data")
	}
	n := 1_000_000
	if s := os.Getenv("LOGVIEWER_LINES"); s != "" {
		fmt.Sscan(s, &n)
	}
	l, err := Index("big.log", Generate(n), nil)
	must(t, err)
	v := NewViewer()
	v.SetLog(l)
	v.visible, _ = l.Filter(Query{}, nil)
	w := ui.NewHeadless(v, ui.HeadlessOptions{Width: 1100, Height: 720})
	defer w.Close()
	if got := status(w); got != fmt.Sprintf("%d of %d lines", n, n) {
		t.Fatalf("status = %q", got)
	}
	// Jump to the end with the keyboard and check frames stay fast.
	start := time.Now()
	must(t, w.Press("end"))
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Errorf("end key took %v", d)
	}
	if got := w.Find("viewer/detail/text").Label; got != l.Line(l.Len()-1) {
		t.Fatalf("end selected %q", got)
	}
	if w.Find(fmt.Sprintf("viewer/lines/%d/line", l.Len()-1)) == nil {
		t.Fatal("last row not scrolled into view")
	}
	frame := time.Now()
	for i := 0; i < 20; i++ {
		must(t, w.Scroll("viewer/lines", -500))
	}
	if per := time.Since(frame) / 20; per > 50*time.Millisecond {
		t.Errorf("scroll frame took %v", per)
	}
	// Background filtering of a million lines.
	must(t, w.Click("viewer/toolbar/level-WARN"))
	w.Settle()
	if got := status(w); !strings.HasSuffix(got, fmt.Sprintf("of %d lines", n)) || strings.HasPrefix(got, fmt.Sprintf("%d ", n)) {
		t.Fatalf("status after filter = %q", got)
	}
}
