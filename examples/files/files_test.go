package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

// Full IDs of the two selectable lists (the browser itself uses Refs).
const (
	treeListID = "files/tree/nodes"
	entriesID  = "files/main/list/entries/rows"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// makeTree creates:
//
//	root/alpha.txt (2000 B, 2021)  beta.bin (10 B binary, 2022)  zeta.txt (500 B, 2020)
//	root/docs/notes.txt (300 lines)  docs/readme.md  docs/drafts/draft.txt
//	root/pics/logo.png (8x4)  pics/broken.png
//	root/empty/  root/.hidden/  root/.env
func makeTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel string, data []byte, year int) {
		p := filepath.Join(root, rel)
		must(t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(t, os.WriteFile(p, data, 0o644))
		if year > 0 {
			ts := time.Date(year, 1, 1, 12, 0, 0, 0, time.UTC)
			must(t, os.Chtimes(p, ts, ts))
		}
	}
	write("alpha.txt", bytes.Repeat([]byte("a"), 2000), 2021)
	write("beta.bin", []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}, 2022)
	write("zeta.txt", bytes.Repeat([]byte("z\n"), 250), 2020)
	var notes strings.Builder
	for i := 1; i <= 300; i++ {
		fmt.Fprintf(&notes, "line %d\n", i)
	}
	write("docs/notes.txt", []byte(notes.String()), 0)
	write("docs/readme.md", []byte("# Docs\n"), 0)
	write("docs/drafts/draft.txt", []byte("draft"), 0)
	img := image.NewRGBA(image.Rect(0, 0, 8, 4))
	for x := 0; x < 8; x++ {
		for y := 0; y < 4; y++ {
			img.Set(x, y, color.RGBA{uint8(x * 30), uint8(y * 60), 200, 255})
		}
	}
	var buf bytes.Buffer
	must(t, png.Encode(&buf, img))
	write("pics/logo.png", buf.Bytes(), 0)
	write("pics/broken.png", []byte("not a png"), 0)
	must(t, os.MkdirAll(filepath.Join(root, "empty"), 0o755))
	must(t, os.MkdirAll(filepath.Join(root, ".hidden", "inner"), 0o755))
	write(".env", []byte("SECRET=1"), 0)
	return root
}

func open(t *testing.T, root string, tweak func(b *Browser)) (*Browser, *ui.Headless) {
	t.Helper()
	b := NewBrowser(root)
	if tweak != nil {
		tweak(b)
	}
	w := ui.NewHeadless(b, ui.HeadlessOptions{Width: 1180, Height: 720}) // waits for the first listing
	t.Cleanup(w.Close)
	t.Cleanup(func() {
		if errs := w.Errors(); len(errs) > 0 {
			t.Error(errs)
		}
	})
	w.Run(setup)
	return b, w
}

// rows returns the semantic rows of a list (the List's own row nodes).
func rows(w *ui.Headless, list string) []*ui.SemNode {
	if l := w.Find(list); l != nil {
		return l.Children
	}
	return nil
}

func entries(w *ui.Headless) []string {
	var out []string
	for _, r := range rows(w, entriesID) {
		out = append(out, r.Children[0].Label)
	}
	return out
}

func selectedEntry(w *ui.Headless) string {
	for _, r := range rows(w, entriesID) {
		if r.Selected {
			return r.Children[0].Label
		}
	}
	return ""
}

// treeNodes lists tree items indented by two spaces per level (recovered
// from the x position of the name relative to the root's), the selected one
// marked with "*".
func treeNodes(w *ui.Headless) []string {
	var out []string
	var x0 float32
	for i, r := range rows(w, treeListID) {
		item := r.Children[0]
		if item.Role != string(ui.RoleTreeItem) {
			continue // "Loading…"
		}
		x := item.Children[len(item.Children)-1].Bounds[0] // the name
		if i == 0 {
			x0 = x
		}
		label := strings.Repeat("  ", int((x-x0)/14+0.5)) + item.Label
		if r.Selected {
			label += "*"
		}
		out = append(out, label)
	}
	return out
}

// treeItem returns the tree row ID and the tree item named name.
func treeItem(t *testing.T, w *ui.Headless, name string) (string, *ui.SemNode) {
	t.Helper()
	for _, r := range rows(w, treeListID) {
		if r.Children[0].Label == name {
			return r.ID, r.Children[0]
		}
	}
	t.Fatalf("no tree node %q in %v", name, treeNodes(w))
	return "", nil
}

func treeNode(t *testing.T, w *ui.Headless, name string) string {
	t.Helper()
	id, _ := treeItem(t, w, name)
	return id
}

// expanded reports the tree item's expanded state: "expanded", "collapsed"
// or "" for a folder without subfolders.
func expanded(t *testing.T, w *ui.Headless, name string) string {
	t.Helper()
	_, n := treeItem(t, w, name)
	switch {
	case n.Expanded == nil:
		return ""
	case *n.Expanded:
		return "expanded"
	}
	return "collapsed"
}

func label(w *ui.Headless, id string) string {
	if n := w.Find(id); n != nil {
		return n.Label
	}
	return ""
}

func crumbs(w *ui.Headless) []string {
	var out []string
	if c := w.Find("files/main/crumbs"); c != nil {
		for _, n := range c.Children {
			if n.Role == "button" {
				out = append(out, n.Label)
			}
		}
	}
	return out
}

func eq(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

// row is an entry's name cell; cell is another of its cells.
func row(name string) string       { return cell(name, "name") }
func cell(name, col string) string { return entriesID + "/" + name + "/" + col }

func TestListingAndSort(t *testing.T) {
	root := makeTree(t)
	_, w := open(t, root, nil)
	eq(t, "entries", entries(w), []string{"docs", "empty", "pics", "alpha.txt", "beta.bin", "zeta.txt"})
	if got := label(w, "files/statusbar/status"); got != "6 of 8 items (2 hidden)" {
		t.Fatalf("status = %q", got)
	}
	files := func() []string { e := entries(w); return e[len(e)-3:] }
	must(t, w.Click("files/main/list/entries/header/size"))
	eq(t, "by size", files(), []string{"beta.bin", "zeta.txt", "alpha.txt"})
	if e := entries(w); e[0] == "alpha.txt" {
		t.Fatal("folders must stay first")
	}
	must(t, w.Click("files/main/list/entries/header/size"))
	eq(t, "by size desc", files(), []string{"alpha.txt", "zeta.txt", "beta.bin"})
	must(t, w.Click("files/main/list/entries/header/modified"))
	eq(t, "by modified", files(), []string{"zeta.txt", "alpha.txt", "beta.bin"})
	if n := w.Find("files/main/list/entries/header/modified"); n == nil || n.SortDirection != "ascending" || n.Value != "" {
		t.Fatalf("sorted column node = %+v", n)
	}
	must(t, w.Click("files/main/list/entries/header/name"))
	must(t, w.Click("files/main/list/entries/header/name"))
	eq(t, "by name desc", entries(w), []string{"pics", "empty", "docs", "zeta.txt", "beta.bin", "alpha.txt"})
	if got := label(w, cell("beta.bin", "size")); got != "10 B" {
		t.Fatalf("size cell = %q", got)
	}
	if got := label(w, cell("docs", "size")); got != "Folder" {
		t.Fatalf("folder size cell = %q", got)
	}
	if got := label(w, cell("zeta.txt", "modified")); !strings.HasPrefix(got, "2020-01-01") {
		t.Fatalf("modified cell = %q", got)
	}
}

func TestTreeMouse(t *testing.T) {
	root := makeTree(t)
	_, w := open(t, root, nil)
	base := filepath.Base(root)
	if n := w.Find("files/tree"); n.Role != string(ui.RoleTree) || n.Label != "Folders" {
		t.Fatalf("tree node = %+v", n)
	}
	eq(t, "tree", treeNodes(w), []string{base + "*", "  docs", "  empty", "  pics"})
	// Expand docs with its chevron: lazily listed, selection unchanged.
	docs := treeNode(t, w, "docs")
	if expanded(t, w, "docs") != "collapsed" {
		t.Fatalf("docs is %q", expanded(t, w, "docs"))
	}
	must(t, w.Click(docs+"/chev"))
	w.Settle()
	eq(t, "expanded", treeNodes(w), []string{base + "*", "  docs", "    drafts", "  empty", "  pics"})
	if expanded(t, w, "docs") != "expanded" {
		t.Fatal("docs not reported expanded")
	}
	// A listed folder without subfolders has no chevron and no expanded state.
	must(t, w.Click(treeNode(t, w, "drafts")))
	w.Settle()
	if w.Find(treeNode(t, w, "drafts")+"/chev") != nil || expanded(t, w, "drafts") != "" {
		t.Fatal("leaf folder is expandable")
	}
	eq(t, "drafts entries", entries(w), []string{"draft.txt"})
	eq(t, "crumbs", crumbs(w), []string{base, "docs", "drafts"})
	// Collapsing docs moves the selection out of it.
	must(t, w.Click(docs+"/chev"))
	w.Settle()
	eq(t, "collapsed", treeNodes(w), []string{base, "  docs*", "  empty", "  pics"})
	eq(t, "docs entries", entries(w), []string{"drafts", "notes.txt", "readme.md"})
	must(t, w.Click(treeNode(t, w, "pics")))
	w.Settle()
	eq(t, "pics entries", entries(w), []string{"broken.png", "logo.png"})
	if w.Focused() != treeListID {
		t.Fatalf("focus = %q", w.Focused())
	}
}

func TestTreeKeyboard(t *testing.T) {
	root := makeTree(t)
	_, w := open(t, root, nil)
	base := filepath.Base(root)
	if w.Focused() != treeListID {
		t.Fatalf("initial focus = %q", w.Focused())
	}
	press := func(k string) { t.Helper(); must(t, w.Press(k)); w.Settle() }
	press("down")
	eq(t, "down", treeNodes(w), []string{base, "  docs*", "  empty", "  pics"})
	press("right") // expand
	eq(t, "right", treeNodes(w), []string{base, "  docs*", "    drafts", "  empty", "  pics"})
	press("right") // into the first child
	eq(t, "right again", treeNodes(w), []string{base, "  docs", "    drafts*", "  empty", "  pics"})
	press("left") // drafts has no children: to the parent
	eq(t, "left", treeNodes(w), []string{base, "  docs*", "    drafts", "  empty", "  pics"})
	press("left") // collapse
	eq(t, "left again", treeNodes(w), []string{base, "  docs*", "  empty", "  pics"})
	press("end")
	eq(t, "end", treeNodes(w), []string{base, "  docs", "  empty", "  pics*"})
	press("up")
	press("right") // empty: listed now, nothing to expand
	eq(t, "empty", treeNodes(w), []string{base, "  docs", "  empty*", "  pics"})
	if label(w, "files/main/list/message") != "This folder is empty." {
		t.Fatalf("message = %q", label(w, "files/main/list/message"))
	}
	press("home")
	press("left") // root: collapse
	eq(t, "root collapsed", treeNodes(w), []string{base + "*"})
	press("right")
	press("enter") // to the list
	if w.Focused() != entriesID {
		t.Fatalf("focus after enter = %q", w.Focused())
	}
}

func TestListKeyboardAndOpen(t *testing.T) {
	root := makeTree(t)
	_, w := open(t, root, nil)
	w.Focus(entriesID)
	press := func(k, want string) {
		t.Helper()
		must(t, w.Press(k))
		w.Settle()
		if got := selectedEntry(w); got != want {
			t.Fatalf("after %s selected %q, want %q", k, got, want)
		}
	}
	press("down", "docs") // built-in list keys
	press("end", "zeta.txt")
	press("home", "docs")
	press("pagedown", "zeta.txt")
	press("pageup", "docs")
	press("z", "zeta.txt") // type to select
	press("a", "alpha.txt")
	press("up", "pics")
	press("p", "pics")
	press("enter", "") // activate: open the folder
	eq(t, "pics", entries(w), []string{"broken.png", "logo.png"})
	eq(t, "crumbs", crumbs(w), []string{filepath.Base(root), "pics"})
	press("backspace", "pics") // up again, with the folder we came from selected
	// A single click only selects; a double click opens.
	must(t, w.Click(row("docs")))
	if selectedEntry(w) != "docs" || len(crumbs(w)) != 1 {
		t.Fatal("single click should only select")
	}
	must(t, w.DoubleClick(row("docs")))
	w.Settle()
	eq(t, "docs", entries(w), []string{"drafts", "notes.txt", "readme.md"})
	if w.Focused() != entriesID {
		t.Fatalf("focus = %q", w.Focused())
	}
	// Breadcrumb back to the root.
	must(t, w.Click("files/main/crumbs/c0"))
	w.Settle()
	eq(t, "root", entries(w), []string{"docs", "empty", "pics", "alpha.txt", "beta.bin", "zeta.txt"})
}

func TestFilter(t *testing.T) {
	root := makeTree(t)
	_, w := open(t, root, nil)
	must(t, w.Click(row("zeta.txt")))
	w.Settle()
	must(t, w.Click("files/main/filter"))
	w.Type("TA")
	eq(t, "filtered", entries(w), []string{"beta.bin", "zeta.txt"})
	if selectedEntry(w) != "zeta.txt" {
		t.Fatal("selection lost although still visible")
	}
	w.Type("x")
	if label(w, "files/main/list/message") != "No matches." {
		t.Fatalf("message = %q", label(w, "files/main/list/message"))
	}
	if label(w, "files/preview/message") != "Select a file to preview." {
		t.Fatal("hidden selection should clear the preview")
	}
	must(t, w.Press("mod-a"))
	must(t, w.Press("backspace"))
	if len(entries(w)) != 6 {
		t.Fatalf("entries = %v", entries(w))
	}
	// Navigating clears the filter.
	w.Type("doc")
	must(t, w.DoubleClick(row("docs")))
	w.Settle()
	if v := w.Find("files/main/filter").Value; v != "" {
		t.Fatalf("filter after navigation = %q", v)
	}
}

func TestPreview(t *testing.T) {
	root := makeTree(t)
	_, w := open(t, root, nil)
	// Image: decoded off the UI thread, shown with FitContain.
	must(t, w.Click(treeNode(t, w, "pics")))
	w.Settle()
	must(t, w.Click(row("logo.png")))
	w.Settle()
	img := w.Find("files/preview/image")
	if img == nil || img.Role != string(ui.RoleImage) || img.Label != "logo.png" {
		t.Fatalf("image node = %+v", img)
	}
	if got := label(w, "files/preview/dimensions"); got != "8 × 4 pixels" {
		t.Fatalf("dimensions = %q", got)
	}
	if bnd := img.Bounds; bnd[2] < 200 || bnd[3] != 260 {
		t.Fatalf("image box = %v", bnd)
	}
	must(t, w.Press("up")) // broken.png
	w.Settle()
	if !strings.Contains(label(w, "files/preview/error"), "cannot decode image") {
		t.Fatalf("error = %q", label(w, "files/preview/error"))
	}
	// Text: first 200 lines, selectable monospace.
	must(t, w.Click("files/main/crumbs/c0"))
	w.Settle()
	must(t, w.DoubleClick(row("docs")))
	w.Settle()
	must(t, w.Click(row("notes.txt")))
	w.Settle()
	text := label(w, "files/preview/scroll/text")
	lines := strings.Split(text, "\n")
	if len(lines) != 200 || lines[0] != "line 1" || lines[199] != "line 200" {
		t.Fatalf("text preview has %d lines: %q…", len(lines), lines[0])
	}
	if label(w, "files/preview/truncated") == "" {
		t.Fatal("truncation note missing")
	}
	// Select all + copy inside the selectable text.
	must(t, w.Click("files/preview/scroll/text"))
	must(t, w.Press("mod-a"))
	must(t, w.Press("mod-c"))
	if clip := w.Clipboard(); clip != text {
		t.Fatalf("copied %d bytes, want %d", len(clip), len(text))
	}
	// Binary file: info only.
	must(t, w.Click("files/main/crumbs/c0"))
	w.Settle()
	must(t, w.Click(row("beta.bin")))
	w.Settle()
	if w.Find("files/preview/scroll") != nil || label(w, "files/preview/info/size") != "10 B" {
		t.Fatalf("binary preview: size=%q", label(w, "files/preview/info/size"))
	}
	if label(w, "files/preview/info/path") != filepath.Join(root, "beta.bin") {
		t.Fatal("path missing from info")
	}
}

func TestRefreshReloadsPreview(t *testing.T) {
	root := makeTree(t)
	_, w := open(t, root, nil)
	must(t, w.Click(row("alpha.txt")))
	w.Settle()
	if got := label(w, "files/preview/scroll/text"); len(got) != 2000 {
		t.Fatalf("initial preview length = %d", len(got))
	}
	must(t, os.WriteFile(filepath.Join(root, "alpha.txt"), []byte("updated"), 0o644))
	must(t, w.Press("mod-r"))
	w.Settle()
	if got := label(w, "files/preview/scroll/text"); selectedEntry(w) != "alpha.txt" || got != "updated" {
		t.Fatalf("after refresh: selected %q, preview %q", selectedEntry(w), got)
	}
	if got := label(w, "files/preview/info/size"); got != "7 B" {
		t.Fatalf("refreshed preview size = %q", got)
	}
}

func TestPendingSelectionBelongsToListing(t *testing.T) {
	for _, next := range []string{"pics", "docs"} {
		t.Run(next, func(t *testing.T) {
			root := makeTree(t)
			must(t, os.WriteFile(filepath.Join(root, "pics", "notes.txt"), []byte("other"), 0o644))
			gate := make(chan struct{})
			_, w := open(t, root, func(br *Browser) {
				br.readDir = func(path string) ([]Entry, error) {
					if path == filepath.Join(root, "docs") {
						<-gate
					}
					return readDir(path)
				}
			})
			must(t, w.Dispatch(SelectPath.With(filepath.Join("docs", "notes.txt"))))
			// A new navigation, even to the same directory, supersedes the selection.
			err := w.Dispatch(OpenPath.With(next))
			close(gate)
			must(t, err)
			w.Settle()
			if !slices.Contains(entries(w), "notes.txt") || selectedEntry(w) != "" || w.Find("files/preview/title") != nil {
				t.Fatalf("after navigating to %s: entries %v, selected %q", next, entries(w), selectedEntry(w))
			}
		})
	}
}

// TestStaleResults holds chosen loads back until the user has moved on.
// Settle waits for every Handle.Go task, so it is only called once the
// gates are open.
func TestStaleResults(t *testing.T) {
	root := makeTree(t)
	docs, pics, logo := filepath.Join(root, "docs"), filepath.Join(root, "pics"), filepath.Join(root, "pics", "logo.png")
	gates := map[string]chan struct{}{docs: make(chan struct{}), logo: make(chan struct{})}
	wait := func(p string) {
		if g, ok := gates[p]; ok {
			<-g
		}
	}
	br, w := open(t, root, func(b *Browser) {
		b.readDir = func(p string) ([]Entry, error) { wait(p); return readDir(p) }
		b.loadPreview = func(e Entry) preview { wait(e.Path); return loadPreview(e) }
	})
	base := filepath.Base(root)
	// docs hangs; the user moves on to pics before it returns.
	must(t, w.Click(treeNode(t, w, "docs")))
	if label(w, "files/main/list/message") != "Loading…" || !strings.HasPrefix(label(w, "files/statusbar/status"), "Loading") {
		t.Fatal("loading state not shown")
	}
	must(t, w.Click(treeNode(t, w, "pics")))
	close(gates[docs])
	w.Settle()
	eq(t, "pics", entries(w), []string{"broken.png", "logo.png"})
	eq(t, "crumbs", crumbs(w), []string{base, "pics"})
	// The late listing was cached for the tree: expanding docs needs no load.
	must(t, w.Click(treeNode(t, w, "docs")+"/chev"))
	eq(t, "tree", treeNodes(w), []string{base, "  docs", "    drafts", "  empty", "  pics*"})

	// Preview: logo hangs, the user selects broken.png meanwhile.
	must(t, w.Click(row("logo.png")))
	must(t, w.Press("up"))
	close(gates[logo])
	w.Settle()
	if w.Find("files/preview/image") != nil || label(w, "files/preview/title") != "broken.png" {
		t.Fatalf("stale preview shown: title %q", label(w, "files/preview/title"))
	}

	// Two listings of the same folder: only the newer one counts. The reader
	// is captured when a load starts, so swapping it between the two
	// refreshes makes only the first one slow.
	slow := make(chan struct{})
	setReader := func(read func(string) ([]Entry, error)) { w.Run(func(*ui.App) { br.readDir = read }) }
	setReader(func(p string) ([]Entry, error) {
		if p == pics {
			<-slow
			return nil, errors.New("old listing")
		}
		return readDir(p)
	})
	must(t, w.Press("mod-r"))
	setReader(readDir)
	must(t, w.Press("mod-r"))
	close(slow)
	w.Settle()
	eq(t, "after refresh", entries(w), []string{"broken.png", "logo.png"})
	if selectedEntry(w) != "broken.png" {
		t.Fatal("refresh lost the selection")
	}
}

func TestCopyPathFailure(t *testing.T) {
	_, w := open(t, t.TempDir(), nil)
	must(t, w.Dispatch(CopyPath.With("first")))
	previous := w.Clipboard()
	// Exceed the clipboard's 16 MiB text limit without accessing the filesystem.
	err := w.Dispatch(CopyPath.With(strings.Repeat("x", 16<<20)))
	got := label(w, "files/statusbar/status")
	if err == nil || !strings.HasSuffix(got, "Copy failed: "+err.Error()) || strings.Contains(got, "Copied") {
		t.Fatalf("copy error = %v, status = %q", err, got)
	}
	if w.Clipboard() != previous {
		t.Fatal("failed copy replaced the clipboard")
	}
}

func TestContextMenu(t *testing.T) {
	root := makeTree(t)
	_, w := open(t, root, nil)
	item := row("alpha.txt") + "/menu/copy-path"
	// Right click selects the row and opens its menu.
	must(t, w.RightClick(row("alpha.txt")))
	w.Settle()
	if w.Find(item) == nil || selectedEntry(w) != "alpha.txt" {
		t.Fatalf("context menu not shown, selected %q", selectedEntry(w))
	}
	must(t, w.Click(item))
	if want := filepath.Join(root, "alpha.txt"); w.Clipboard() != want {
		t.Fatalf("clipboard %q, want %q", w.Clipboard(), want)
	}
	if w.Find(item) != nil || w.Focused() != entriesID {
		t.Fatalf("menu still open or focus %q", w.Focused())
	}
	if !strings.Contains(label(w, "files/statusbar/status"), "Copied") {
		t.Fatal("no status")
	}
	// Shift-F10 and the Menu key open the selected entry's menu; Escape
	// dismisses it.
	for _, key := range []string{"shift-f10", "menu"} {
		must(t, w.Press(key))
		if w.Find(item) == nil {
			t.Fatalf("%s did not open the menu", key)
		}
		must(t, w.Press("escape"))
		if w.Find(item) != nil {
			t.Fatal("escape did not dismiss the menu")
		}
	}
	// Show in Tree reveals a nested folder.
	must(t, w.DoubleClick(row("docs")))
	w.Settle()
	must(t, w.RightClick(row("drafts")))
	must(t, w.Click(row("drafts")+"/menu/show-in-tree"))
	w.Settle()
	eq(t, "tree", treeNodes(w), []string{filepath.Base(root), "  docs", "    drafts*", "  empty", "  pics"})
	if w.Focused() != treeListID {
		t.Fatalf("focus = %q", w.Focused())
	}
}

func TestMenuShortcutsAndHidden(t *testing.T) {
	root := makeTree(t)
	_, w := open(t, root, nil)
	base := filepath.Base(root)
	must(t, w.Press("mod-shift-."))
	eq(t, "with hidden", entries(w), []string{".hidden", "docs", "empty", "pics", ".env", "alpha.txt", "beta.bin", "zeta.txt"})
	eq(t, "tree with hidden", treeNodes(w), []string{base + "*", "  .hidden", "  docs", "  empty", "  pics"})
	must(t, w.Click(row(".env")))
	w.Settle()
	must(t, w.Press("mod-shift-."))
	eq(t, "without hidden", entries(w), []string{"docs", "empty", "pics", "alpha.txt", "beta.bin", "zeta.txt"})
	if selectedEntry(w) != "" || label(w, "files/preview/message") == "" {
		t.Fatal("hidden selection not cleared")
	}
	// Go Up returns to the parent with the previous folder selected.
	must(t, w.Click(treeNode(t, w, "docs")))
	w.Settle()
	must(t, w.Press("mod-up"))
	w.Settle()
	if len(crumbs(w)) != 1 || selectedEntry(w) != "docs" {
		t.Fatalf("after go up: crumbs %v selected %q", crumbs(w), selectedEntry(w))
	}
	must(t, w.Press("mod-up")) // at the root: nothing happens
	// Refresh picks up new files and keeps the selection.
	must(t, os.WriteFile(filepath.Join(root, "new.txt"), []byte("x"), 0o644))
	must(t, w.Press("mod-r"))
	w.Settle()
	if !slices.Contains(entries(w), "new.txt") || selectedEntry(w) != "docs" {
		t.Fatalf("after refresh: %v selected %q", entries(w), selectedEntry(w))
	}
}

func TestAgent(t *testing.T) {
	root := makeTree(t)
	_, w := open(t, root, nil)
	c := w.Agent()
	hello, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapInteract}})
	must(t, err)
	var names []string
	for _, a := range hello.Actions {
		names = append(names, a.Name)
	}
	for _, want := range []string{"files.open", "files.select", "files.sort", "files.copy_path", "files.toggle_hidden"} {
		if !slices.Contains(names, want) {
			t.Fatalf("action %s missing from %v", want, names)
		}
	}
	arg := func(s string) json.RawMessage { data, _ := json.Marshal(s); return data }
	// An external Agent waits for listings and previews with wait idle.
	idle := func() { t.Helper(); _, err := c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 5000}); must(t, err) }
	act := func(c *agent.Client, target, op string) {
		t.Helper()
		obs, err := c.Observe(agent.ObserveParams{MaxDepth: 1})
		must(t, err)
		_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: target, Op: op})
		must(t, err)
		idle()
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "files.open", Arg: arg("docs")})
	must(t, err)
	idle()
	// MaxDepth 2: the rows list, its rows and their cells.
	obs, err := c.Observe(agent.ObserveParams{Root: entriesID, MaxDepth: 2})
	must(t, err)
	var got []string
	for _, r := range obs.Tree.Children {
		if len(r.Children) != 3 || r.Children[0].Role != string(ui.RoleCell) {
			t.Fatalf("row %s: %d cells", r.ID, len(r.Children))
		}
		got = append(got, r.Children[0].Label)
	}
	eq(t, "agent rows", got, []string{"drafts", "notes.txt", "readme.md"})
	// Explicit selection and the context menu only need interact.
	act(c, entriesID+"/readme.md", agent.OpSelect)
	if selectedEntry(w) != "readme.md" || label(w, "files/preview/scroll/text") != "# Docs" {
		t.Fatalf("selected %q, preview %q", selectedEntry(w), label(w, "files/preview/scroll/text"))
	}
	act(c, row("notes.txt"), agent.OpContextMenu)
	act(c, row("notes.txt")+"/menu/copy-path", agent.OpActivate)
	if w.Clipboard() != filepath.Join(root, "docs", "notes.txt") {
		t.Fatalf("clipboard = %q", w.Clipboard())
	}
	// Select a file in another folder by path.
	_, err = c.Invoke(agent.InvokeParams{Action: "files.select", Arg: arg(filepath.Join(root, "zeta.txt"))})
	must(t, err)
	idle()
	if got := label(w, "files/preview/scroll/text"); !strings.HasPrefix(got, "z\nz\n") {
		t.Fatalf("preview = %q", got)
	}
	// set_value on a field without a bound action needs mutate, which this
	// read-only session lacks; the named filter action only needs interact.
	obs, err = c.Observe(agent.ObserveParams{})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "files/main/filter", Op: agent.OpSetValue, Value: arg(".txt")})
	if agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("set_value: %v", err)
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "files.filter", Arg: arg(".txt")})
	must(t, err)
	if v := w.Find("files/main/filter").Value; v != ".txt" {
		t.Fatalf("filter field = %q", v)
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "files.sort", Arg: arg("size")})
	must(t, err)
	eq(t, "filtered by size", entries(w), []string{"zeta.txt", "alpha.txt"})
	_, err = c.Invoke(agent.InvokeParams{Action: "files.copy_path", Arg: arg("alpha.txt")})
	must(t, err)
	if w.Clipboard() != filepath.Join(root, "alpha.txt") {
		t.Fatalf("clipboard = %q", w.Clipboard())
	}
	// Paths outside the root and bad columns fail without reaching OnError.
	_, err = c.Invoke(agent.InvokeParams{Action: "files.open", Arg: arg(filepath.Dir(root))})
	if agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("outside root: %v", err)
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "files.sort", Arg: arg("color")})
	if agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("bad column: %v", err)
	}
}
