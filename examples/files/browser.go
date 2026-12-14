package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/linuxsong/ambi/ui"
)

// Actions shared by the menu bar, keys, the context menu and Agents. Paths are
// absolute or relative to the root and must lie inside it.
var (
	SelectPath   = ui.NewActionOf[string]("files.select", ui.Interact)       // select an entry in its folder
	OpenPath     = ui.NewActionOf[string]("files.open", ui.Interact)         // folder: show it; file: select it
	ExpandPath   = ui.NewActionOf[string]("files.expand", ui.Interact)       // expand a tree folder
	CollapsePath = ui.NewActionOf[string]("files.collapse", ui.Interact)     // collapse a tree folder
	ShowInTree   = ui.NewActionOf[string]("files.show_in_tree", ui.Interact) // reveal and focus in the tree
	CopyPath     = ui.NewActionOf[string]("files.copy_path", ui.Interact)    // put the path on the clipboard
	SortBy       = ui.NewActionOf[string]("files.sort", ui.Interact)         // "name", "size" or "modified"
	SetFilter    = ui.NewActionOf[string]("files.filter", ui.Interact)
	GoUp         = ui.NewAction("files.go_up", ui.Interact)
	Refresh      = ui.NewAction("files.refresh", ui.Interact)
	ToggleHidden = ui.NewAction("files.toggle_hidden", ui.Interact)
)

const (
	colName     = "name"
	colSize     = "size"
	colModified = "modified"
)

// columns are the entry table's columns in order.
var columns = []string{colName, colSize, colModified}

// Browser is the root view: folder tree, entry list and preview.
type Browser struct {
	root string

	// Replaceable for tests; called on background goroutines (Handle.Go).
	readDir     func(path string) ([]Entry, error)
	loadPreview func(e Entry) preview

	started  bool
	cur      string
	dirs     map[string][]Entry // listing cache, hidden entries included
	dirErr   map[string]string
	loading  map[string]uint64 // generation of the in-flight listing per path
	gen      uint64
	expanded map[string]bool
	keys     map[string]int // stable tree row keys (List keys cannot contain "/")
	nextKey  int

	selName    string
	sortCol    string
	sortDesc   bool
	filter     string
	showHidden bool

	prev    preview
	prevGen uint64

	status string

	// Refs to the two selectable lists (the folder tree and the entries
	// table's rows), for focus and scrolling.
	treeList, entryList ui.Ref
}

// NewBrowser returns a browser rooted at the absolute directory root.
func NewBrowser(root string) *Browser {
	return &Browser{
		root: filepath.Clean(root), readDir: readDir, loadPreview: loadPreview,
		dirs: map[string][]Entry{}, dirErr: map[string]string{}, loading: map[string]uint64{},
		expanded: map[string]bool{}, keys: map[string]int{}, sortCol: colName,
	}
}

// resolve cleans p (relative paths are taken from the root) and checks that it
// lies inside the root.
func (b *Browser) resolve(p string) (string, error) {
	if !filepath.IsAbs(p) {
		p = filepath.Join(b.root, p)
	}
	p = filepath.Clean(p)
	rel, err := filepath.Rel(b.root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s is outside %s", ui.ErrInvalidInput, p, b.root)
	}
	return p, nil
}

func (b *Browser) key(path string) string {
	k, ok := b.keys[path]
	if !ok {
		b.nextKey++
		k = b.nextKey
		b.keys[path] = k
	}
	return strconv.Itoa(k)
}

// --- loading ---

// load lists path on a goroutine. A requested selection belongs to this
// listing only, so it cannot follow a later navigation or refresh.
func (b *Browser) load(cx *ui.Cx, path, pendingSel string) {
	b.gen++
	gen, read := b.gen, b.readDir
	b.loading[path] = gen
	cx.Handle().Go(func() func(*ui.Cx) {
		ents, err := read(path)
		return func(cx *ui.Cx) { b.listed(cx, path, pendingSel, gen, ents, err) }
	})
}

func (b *Browser) listed(cx *ui.Cx, path, pendingSel string, gen uint64, ents []Entry, err error) {
	if b.loading[path] != gen { // superseded by a newer listing of the same folder
		return
	}
	delete(b.loading, path)
	if err != nil {
		delete(b.dirs, path)
		b.dirErr[path] = err.Error()
	} else {
		b.dirs[path] = ents
		delete(b.dirErr, path)
	}
	if path != b.cur { // cached for the tree, but the user has moved on
		return
	}
	if pendingSel == "" {
		pendingSel = b.selName // refresh the selection if it is still visible
	}
	if pendingSel != "" {
		b.clearSelection() // even the same path may have new contents
		b.selectName(cx, pendingSel)
	}
}

func (b *Browser) ensureLoaded(cx *ui.Cx, path string) {
	if _, ok := b.dirs[path]; !ok && b.loading[path] == 0 && b.dirErr[path] == "" {
		b.load(cx, path, "")
	}
}

func (b *Browser) startPreview(cx *ui.Cx, e Entry) {
	b.prevGen++
	gen := b.prevGen
	if e.IsDir {
		b.prev = preview{kind: previewInfo, entry: e}
		return
	}
	b.prev = preview{kind: previewLoading, entry: e}
	load := b.loadPreview
	cx.Handle().Go(func() func(*ui.Cx) {
		p := load(e)
		return func(*ui.Cx) {
			if b.prevGen == gen { // not superseded by another selection
				b.prev = p
			}
		}
	})
}

// --- navigation and selection ---

// navigate shows folder path in the list, reveals it in the tree and lists it
// afresh.
func (b *Browser) navigate(cx *ui.Cx, path string) {
	b.navigateAndSelect(cx, path, "")
}

func (b *Browser) navigateAndSelect(cx *ui.Cx, path, name string) {
	if path != b.cur {
		b.filter = ""
	}
	b.cur = path
	b.clearSelection()
	for p := path; p != b.root; {
		p = filepath.Dir(p)
		b.expanded[p] = true
		b.ensureLoaded(cx, p)
	}
	b.load(cx, path, name)
	if i := b.treeIndex(path); i >= 0 {
		b.treeList.ScrollToIndex(cx, i, ui.ScrollOptions{})
	}
}

func (b *Browser) clearSelection() {
	b.selName, b.prev = "", preview{}
	b.prevGen++ // drop previews still loading
}

// visible returns the current folder's entries after the hidden-file and text
// filters, sorted with folders first.
func (b *Browser) visible() []Entry {
	q := strings.ToLower(strings.TrimSpace(b.filter))
	var out []Entry
	for _, e := range b.dirs[b.cur] {
		if (b.showHidden || !e.Hidden()) && (q == "" || strings.Contains(strings.ToLower(e.Name), q)) {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(x, y Entry) int {
		if x.IsDir != y.IsDir {
			if x.IsDir {
				return -1
			}
			return 1
		}
		c := 0
		switch b.sortCol {
		case colSize:
			c = cmpInt(x.Size, y.Size)
		case colModified:
			c = x.Mod.Compare(y.Mod)
		}
		if c == 0 {
			c = strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
		}
		if b.sortDesc {
			c = -c
		}
		return c
	})
	return out
}

func cmpInt(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (b *Browser) indexOf(name string) int {
	return slices.IndexFunc(b.visible(), func(e Entry) bool { return e.Name == name })
}

func (b *Browser) selectName(cx *ui.Cx, name string) {
	vis := b.visible()
	i := slices.IndexFunc(vis, func(e Entry) bool { return e.Name == name })
	if i < 0 {
		return
	}
	b.entryList.ScrollToIndex(cx, i, ui.ScrollOptions{})
	if b.selName == name && b.prev.entry.Path == vis[i].Path {
		return
	}
	b.selName = name
	b.startPreview(cx, vis[i])
}

// typeSelect selects the next entry starting with r, cycling.
func (b *Browser) typeSelect(cx *ui.Cx, r rune) bool {
	vis := b.visible()
	start := slices.IndexFunc(vis, func(e Entry) bool { return e.Name == b.selName })
	for k := 1; k <= len(vis); k++ {
		e := vis[(start+k+len(vis))%len(vis)]
		if first, _ := firstRune(e.Name); unicode.ToLower(first) == unicode.ToLower(r) {
			b.selectName(cx, e.Name)
			return true
		}
	}
	return false
}

func firstRune(s string) (rune, bool) {
	for _, r := range s {
		return r, true
	}
	return 0, false
}

func (b *Browser) open(cx *ui.Cx, e Entry) {
	if e.IsDir {
		b.navigate(cx, e.Path)
		return
	}
	b.selectName(cx, e.Name)
}

// entry finds path in its parent's listing, falling back to the file system.
func (b *Browser) entry(path string) (Entry, error) {
	if path == b.root {
		return Entry{Name: filepath.Base(path), Path: path, IsDir: true}, nil
	}
	for _, e := range b.dirs[filepath.Dir(path)] {
		if e.Path == path {
			return e, nil
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return Entry{}, err
	}
	return Entry{Name: info.Name(), Path: path, IsDir: info.IsDir(), Size: info.Size(), Mod: info.ModTime(), Mode: info.Mode()}, nil
}

// --- action handlers ---

func (b *Browser) selectPath(cx *ui.Cx, p string) error {
	p, err := b.resolve(p)
	if err != nil {
		return err
	}
	if p == b.root {
		b.navigate(cx, p)
		return nil
	}
	dir, name := filepath.Dir(p), filepath.Base(p)
	if dir == b.cur && b.loading[dir] == 0 {
		if b.indexOf(name) < 0 {
			return fmt.Errorf("%w: %s is not shown", ui.ErrInvalidInput, p)
		}
		b.selectName(cx, name)
		return nil
	}
	if _, err := os.Stat(p); err != nil {
		return err
	}
	b.navigateAndSelect(cx, dir, name)
	return nil
}

func (b *Browser) openPath(cx *ui.Cx, p string) error {
	p, err := b.resolve(p)
	if err != nil {
		return err
	}
	e, err := b.entry(p)
	if err != nil {
		return err
	}
	if e.IsDir {
		b.navigate(cx, p)
		return nil
	}
	return b.selectPath(cx, p)
}

func (b *Browser) expand(cx *ui.Cx, p string) error {
	p, err := b.resolve(p)
	if err != nil {
		return err
	}
	b.expanded[p] = true
	b.ensureLoaded(cx, p)
	return nil
}

func (b *Browser) collapse(cx *ui.Cx, p string) error {
	p, err := b.resolve(p)
	if err != nil {
		return err
	}
	b.expanded[p] = false
	if rel, err := filepath.Rel(p, b.cur); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		b.navigate(cx, p) // the selection was inside the collapsed folder
	}
	return nil
}

func (b *Browser) goUp(cx *ui.Cx) error {
	if b.cur == b.root {
		return nil
	}
	b.navigateAndSelect(cx, filepath.Dir(b.cur), filepath.Base(b.cur))
	return nil
}

func (b *Browser) refresh(cx *ui.Cx) error {
	for p := range b.dirs {
		if p != b.cur {
			delete(b.dirs, p)
		}
	}
	clear(b.dirErr)
	b.load(cx, b.cur, "")
	for p, open := range b.expanded {
		if open {
			b.ensureLoaded(cx, p)
		}
	}
	return nil
}

func (b *Browser) toggleHidden(cx *ui.Cx) error {
	b.showHidden = !b.showHidden
	if b.selName != "" && b.indexOf(b.selName) < 0 {
		b.clearSelection()
	}
	return nil
}

func (b *Browser) sortBy(cx *ui.Cx, col string) error {
	switch col {
	case colName, colSize, colModified:
	default:
		return fmt.Errorf("%w: unknown column %q", ui.ErrInvalidInput, col)
	}
	b.setSort(cx, col, col == b.sortCol && !b.sortDesc)
	return nil
}

func (b *Browser) setSort(cx *ui.Cx, col string, desc bool) {
	b.sortCol, b.sortDesc = col, desc
	if i := b.indexOf(b.selName); i >= 0 {
		b.entryList.ScrollToIndex(cx, i, ui.ScrollOptions{})
	}
}

func (b *Browser) setFilter(cx *ui.Cx, s string) error {
	b.filter = s
	b.filterChanged(cx)
	return nil
}

func (b *Browser) filterChanged(cx *ui.Cx) {
	if b.selName != "" && b.indexOf(b.selName) < 0 {
		b.clearSelection()
	}
}

func (b *Browser) copyPath(cx *ui.Cx, p string) error {
	p, err := b.resolve(p)
	if err != nil {
		return err
	}
	if err := cx.App().WriteClipboard(ui.TextPackage(p)); err != nil {
		b.status = "Copy failed: " + err.Error()
		return err
	}
	b.status = "Copied " + p
	return nil
}

func (b *Browser) showInTree(cx *ui.Cx, p string) error {
	p, err := b.resolve(p)
	if err != nil {
		return err
	}
	e, err := b.entry(p)
	if err != nil {
		return err
	}
	dir := p
	if !e.IsDir {
		dir = filepath.Dir(p)
	}
	if dir != b.cur {
		b.navigate(cx, dir)
	} else if i := b.treeIndex(dir); i >= 0 {
		b.treeList.ScrollToIndex(cx, i, ui.ScrollOptions{})
	}
	b.treeList.Focus(cx)
	return nil
}

// --- keyboard ---

// listKeys adds Backspace and type-to-select to the entry list's built-in
// keys (arrows, Page Up/Down, Home/End, Enter).
func (b *Browser) listKeys(cx *ui.Cx, e ui.KeyEvent) bool {
	if e.Mods != 0 {
		return false
	}
	if e.Key == "backspace" {
		_ = b.goUp(cx)
		return true
	}
	r, ok := firstRune(e.Text)
	if !ok || !unicode.IsPrint(r) || unicode.IsSpace(r) {
		return false
	}
	b.typeSelect(cx, r)
	return true
}

// treeKeys adds Left/Right (collapse/expand) and Enter (to the entry list)
// to the tree list's built-in Up/Down/Home/End.
func (b *Browser) treeKeys(cx *ui.Cx, e ui.KeyEvent) bool {
	if e.Mods != 0 {
		return false
	}
	var rows []treeRow
	for _, r := range b.treeRows() {
		if !r.placeholder {
			rows = append(rows, r)
		}
	}
	i := slices.IndexFunc(rows, func(r treeRow) bool { return r.path == b.cur })
	if i < 0 || len(rows) == 0 {
		return false
	}
	r := rows[i]
	switch e.Key {
	case "right":
		switch {
		case r.hasKids && !r.expanded:
			_ = b.expand(cx, r.path)
		case r.expanded && i+1 < len(rows) && rows[i+1].depth > r.depth:
			b.navigate(cx, rows[i+1].path)
		}
	case "left":
		switch {
		case r.expanded:
			_ = b.collapse(cx, r.path)
		case r.path != b.root:
			b.navigate(cx, filepath.Dir(r.path))
		}
	case "enter":
		b.entryList.Focus(cx)
	default:
		return false
	}
	return true
}

// --- tree model ---

type treeRow struct {
	path, name  string
	depth       int
	hasKids     bool
	expanded    bool
	placeholder bool // "Loading…" under a folder being listed
}

func (b *Browser) subdirs(path string) (kids []Entry, loaded bool) {
	ents, loaded := b.dirs[path]
	for _, e := range ents {
		if e.IsDir && (b.showHidden || !e.Hidden()) {
			kids = append(kids, e)
		}
	}
	slices.SortFunc(kids, func(x, y Entry) int { return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)) })
	return kids, loaded
}

func (b *Browser) treeRows() []treeRow {
	var rows []treeRow
	var walk func(path, name string, depth int)
	walk = func(path, name string, depth int) {
		kids, loaded := b.subdirs(path)
		has := b.dirErr[path] == "" && (!loaded || len(kids) > 0)
		exp := has && b.expanded[path]
		rows = append(rows, treeRow{path: path, name: name, depth: depth, hasKids: has, expanded: exp})
		if !exp {
			return
		}
		if !loaded {
			rows = append(rows, treeRow{path: path, name: "Loading…", depth: depth + 1, placeholder: true})
			return
		}
		for _, k := range kids {
			walk(k.Path, k.Name, depth+1)
		}
	}
	name := filepath.Base(b.root)
	walk(b.root, name, 0)
	return rows
}

func (b *Browser) treeIndex(path string) int {
	return slices.IndexFunc(b.treeRows(), func(r treeRow) bool { return r.path == path && !r.placeholder })
}
