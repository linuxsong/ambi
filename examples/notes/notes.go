package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// Note is one note.
type Note struct {
	ID      int       `json:"id"`
	Title   string    `json:"title"`
	Body    string    `json:"body"`
	Updated time.Time `json:"updated"`
}

// Actions shared by buttons, menus, keys and Agents.
var (
	NewNote      = ui.NewAction("notes.new", ui.Mutate)
	SelectNote   = ui.NewActionOf[int]("notes.select", ui.Interact)
	AskDelete    = ui.NewActionOf[int]("notes.ask_delete", ui.Interact)
	DeleteNote   = ui.NewActionOf[int]("notes.delete", ui.Mutate)
	CancelDelete = ui.NewAction("notes.cancel_delete", ui.Interact)
	FocusSearch  = ui.NewAction("notes.focus_search", ui.Interact)
)

// Notes is the root view: a resizable sidebar with a searchable list and an
// editor for the selected note.
type Notes struct {
	notes    []Note
	nextID   int
	selected int // note ID, 0 when none
	search   string
	sidebar  float32 // sidebar width
	dragFrom float32
	confirm  int // note ID awaiting delete confirmation
	theme    int // 0 light, 1 dark
	path     string
	now      func() time.Time
	sc       shortcuts

	// Refs to the search field and the open note's title and body fields.
	searchField, titleField, bodyField ui.Ref
}

// NewNotes loads notes from path ("" keeps them in memory).
func NewNotes(path string) (*Notes, error) {
	n := &Notes{nextID: 1, sidebar: 260, path: path, now: time.Now, sc: shortcuts{keys: defaultKeys(), recording: -1}}
	if path == "" {
		return n, nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return n, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &n.notes); err != nil {
		return nil, fmt.Errorf("notes: %s: %w", path, err)
	}
	for _, x := range n.notes {
		n.nextID = max(n.nextID, x.ID+1)
	}
	if len(n.notes) > 0 {
		n.selected = n.notes[0].ID
	}
	return n, nil
}

func (n *Notes) save() error {
	if n.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(n.notes, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(n.path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(n.path, data, 0o644)
}

func (n *Notes) find(id int) *Note {
	for i := range n.notes {
		if n.notes[i].ID == id {
			return &n.notes[i]
		}
	}
	return nil
}

// visible returns notes matching the search, most recently updated first.
func (n *Notes) visible() []Note {
	q := strings.ToLower(strings.TrimSpace(n.search))
	var out []Note
	for _, x := range n.notes {
		if q == "" || strings.Contains(strings.ToLower(x.Title+"\n"+x.Body), q) {
			out = append(out, x)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out
}

// selectNote starts a different note at the top without disturbing the
// current selection and scroll offset when reopening the same note.
func (n *Notes) selectNote(cx *ui.Cx, id int) {
	if n.selected == id {
		return
	}
	n.selected = id
	if id != 0 {
		n.bodyField.ScrollTo(cx, 0, ui.ScrollOptions{})
	}
}

func (n *Notes) newNote(cx *ui.Cx) error {
	note := Note{ID: n.nextID, Title: "Untitled", Updated: n.now()}
	n.nextID++
	n.notes = append(n.notes, note)
	n.selectNote(cx, note.ID)
	n.search = ""
	n.titleField.Focus(cx)
	return n.save()
}

func (n *Notes) deleteNote(cx *ui.Cx, id int) error {
	for i, x := range n.notes {
		if x.ID == id {
			n.notes = append(n.notes[:i], n.notes[i+1:]...)
			break
		}
	}
	n.confirm = 0
	if n.selected == id {
		next := 0
		if v := n.visible(); len(v) > 0 {
			next = v[0].ID
		}
		n.selectNote(cx, next)
	}
	return n.save()
}

// edited marks the selected note as changed and persists it.
func (n *Notes) edited(cx *ui.Cx, _ string) {
	if note := n.find(n.selected); note != nil {
		note.Updated = n.now()
		if err := n.save(); err != nil {
			fmt.Fprintln(os.Stderr, "notes:", err)
		}
	}
}

// Render describes the window.
func (n *Notes) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	root := ui.Div().ID("notes").Row().
		On(NewNote.Handle(n.newNote)).
		On(SelectNote.Handle(func(cx *ui.Cx, id int) error {
			if n.find(id) == nil {
				return fmt.Errorf("no note %d", id)
			}
			n.selectNote(cx, id)
			return nil
		})).
		On(AskDelete.Handle(func(cx *ui.Cx, id int) error { n.confirm = id; return nil })).
		On(DeleteNote.Handle(n.deleteNote)).
		On(CancelDelete.Handle(func(cx *ui.Cx) error { n.confirm = 0; return nil })).
		On(FocusSearch.Handle(func(cx *ui.Cx) error { n.searchField.Focus(cx); return nil })).
		On(OpenShortcuts.Handle(func(cx *ui.Cx) error { n.sc.open, n.sc.message = true, ""; return nil })).
		Child(n.sidebarView(cx)).
		Child(ui.Div().ID("splitter").Width(5).Shrink(0).Background(th.Border).Cursor(ui.CursorResizeEW).
			OnDrag(func(cx *ui.Cx, e ui.DragEvent) {
				if e.Phase == ui.DragStart {
					n.dragFrom = n.sidebar
				}
				n.sidebar = min(max(n.dragFrom+e.DX, 180), 480)
			})).
		Child(n.editor(cx))
	if n.confirm != 0 {
		root.Child(n.dialog(cx))
	}
	if n.sc.open {
		root.Child(n.shortcutsPanel(cx))
	}
	return root
}

func (n *Notes) sidebarView(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	vis := n.visible()
	tip := "New note"
	if k := n.sc.keys[0]; k != (ui.Keystroke{}) {
		tip += " (" + cx.App().KeystrokeLabel(k) + ")"
	}
	side := ui.Div().ID("sidebar").Column().Width(n.sidebar).Shrink(0).Background(th.Surface).
		Child(ui.Div().Row().Gap(8).Padding(10).AlignItems(ui.Center).
			Child(ui.TextField("search", n.search).OnChange(func(_ *ui.Cx, s string) { n.search = s }).Placeholder("Search").Grow(1).Ref(&n.searchField)).
			Child(ui.Button("new", "+").Primary().Action(NewNote).Tooltip(tip)))
	footer := ui.Div().Row().Padding(10).
		Child(ui.Button("shortcuts", "Keyboard Shortcuts…").Action(OpenShortcuts))
	if len(vis) == 0 {
		msg := "No notes yet."
		if n.search != "" {
			msg = "No matches."
		}
		return side.Child(ui.Div().Grow(1).AlignItems(ui.Center).JustifyContent(ui.Center).
			Child(ui.Text(msg).ID("empty").TextColor(th.TextMuted))).Child(footer)
	}
	return side.Child(ui.List("list", ui.Slice(vis, func(x Note) string { return strconv.Itoa(x.ID) }),
		func(cx *ui.Cx, x Note, _ int) ui.Element { return n.row(cx, x) }).RowHeight(58).Grow(1)).Child(footer)
}

func (n *Notes) row(cx *ui.Cx, x Note) ui.Element {
	th := cx.Theme()
	preview := strings.ReplaceAll(strings.TrimSpace(x.Body), "\n", " ")
	if preview == "" {
		preview = "No text"
	}
	row := ui.Div().ID("item").Column().Gap(2).PaddingX(12).PaddingY(8).HeightFull().
		Role(ui.RoleButton).Label(x.Title).Selected(x.ID == n.selected).
		HoverStyle(func(s *ui.Style) { s.Background(th.SurfaceHover) }).
		Action(SelectNote.With(x.ID)).
		ContextMenu(func(cx *ui.Cx) []ui.MenuItem {
			return []ui.MenuItem{
				{ID: "open", Title: "Open", Action: SelectNote.With(x.ID)},
				{ID: "delete", Title: "Delete…", Action: AskDelete.With(x.ID)},
			}
		}).
		Child(ui.Text(x.Title).TextRole(ui.TextRoleBodyStrong).Truncate()).
		Child(ui.Text(preview).TextRole(ui.TextRoleCaption).TextColor(th.TextMuted).Truncate())
	if x.ID == n.selected {
		row.Background(th.Selection).HoverStyle(func(s *ui.Style) { s.Background(th.Selection) })
	}
	return row
}

func (n *Notes) editor(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	note := n.find(n.selected)
	pane := ui.Div().ID("editor").Column().Grow(1).Gap(10).Padding(16)
	themes := []string{"Light", "Dark"}
	themeSel := ui.SelectStrings("theme", themes).SelectedKey(themes[n.theme]).Width(110).
		OnSelect(func(cx *ui.Cx, _ string, item string) {
			if item == "Dark" {
				n.theme = 1
				cx.App().SetTheme(ui.DarkTheme())
			} else {
				n.theme = 0
				cx.App().SetTheme(ui.LightTheme())
			}
		})
	if note == nil {
		return pane.AlignItems(ui.Center).JustifyContent(ui.Center).
			Child(ui.Text("Select or create a note.").TextColor(th.TextMuted)).Child(themeSel)
	}
	// Equal text preserves editor state, so each note needs its own undo history.
	id := strconv.Itoa(note.ID)
	return pane.
		Child(ui.Div().Row().Gap(8).AlignItems(ui.Center).
			Child(ui.TextField("title-"+id, note.Title).Grow(1).TextRole(ui.TextRoleTitle).Height(36).
				OnChange(func(cx *ui.Cx, s string) { note.Title = s; n.edited(cx, s) }).Label("Title").
				Ref(&n.titleField)).
			Child(themeSel).
			Child(ui.Button("delete", "Delete").Action(AskDelete.With(note.ID)))).
		Child(ui.TextArea("body-"+id, note.Body).Grow(1).Placeholder("Write something…").
			OnChange(func(cx *ui.Cx, s string) { note.Body = s; n.edited(cx, s) }).Label("Body").
			Ref(&n.bodyField)).
		Child(ui.Text(fmt.Sprintf("Edited %s · %d characters", note.Updated.Format("Jan 2 15:04"), len([]rune(note.Body)))).
			ID("meta").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted))
}

func (n *Notes) dialog(cx *ui.Cx) ui.Element {
	title := ""
	if note := n.find(n.confirm); note != nil {
		title = note.Title
	}
	return ui.AlertDialog("confirm").Width(340).Title("Delete note?").
		Message(fmt.Sprintf("“%s” will be deleted permanently.", title)).
		ConfirmAction("Delete", DeleteNote.With(n.confirm)).Destructive().
		CancelAction("Cancel", CancelDelete)
}
