package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// Item is one task.
type Item struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
}

// Filter names which items are shown.
const (
	FilterAll       = "all"
	FilterActive    = "active"
	FilterCompleted = "completed"
)

// Actions are shared by buttons, keys, menus and Agents.
var (
	AddTodo       = ui.NewAction("todo.add", ui.Mutate)
	ToggleTodo    = ui.NewActionOf[int]("todo.toggle", ui.Mutate)
	RemoveTodo    = ui.NewActionOf[int]("todo.remove", ui.Mutate)
	StartEdit     = ui.NewActionOf[int]("todo.edit", ui.Interact)
	SaveEdit      = ui.NewAction("todo.save_edit", ui.Mutate)
	CancelEdit    = ui.NewAction("todo.cancel_edit", ui.Interact)
	SetFilter     = ui.NewActionOf[string]("todo.filter", ui.Interact)
	ClearComplete = ui.NewAction("todo.clear_completed", ui.Mutate)
	ToggleAll     = ui.NewAction("todo.toggle_all", ui.Mutate)
	FocusNew      = ui.NewAction("todo.focus_new", ui.Interact)
	ConfirmClear  = ui.NewAction("todo.confirm_clear", ui.Interact)
	CloseDialog   = ui.NewAction("todo.close_dialog", ui.Interact)
)

// Todos is the to-do application view.
type Todos struct {
	items    []Item
	nextID   int
	draft    string
	filter   string
	editing  int // ID of the item being edited, 0 when none
	editText string
	confirm  bool   // the clear-completed dialog is open
	path     string // JSON file for persistence ("" = memory only)

	newField, editField, list ui.Ref
}

// NewTodos loads items from path (if it exists).
func NewTodos(path string) (*Todos, error) {
	t := &Todos{filter: FilterAll, nextID: 1, path: path}
	if path == "" {
		return t, nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &t.items); err != nil {
		return nil, fmt.Errorf("todo: %s: %w", path, err)
	}
	for _, it := range t.items {
		t.nextID = max(t.nextID, it.ID+1)
	}
	return t, nil
}

func (t *Todos) save() error {
	if t.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(t.items, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t.path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(t.path, data, 0o644)
}

func (t *Todos) index(id int) int {
	for i, it := range t.items {
		if it.ID == id {
			return i
		}
	}
	return -1
}

func (t *Todos) add(cx *ui.Cx) error {
	title := strings.TrimSpace(t.draft)
	if title == "" {
		return nil
	}
	t.items = append(t.items, Item{ID: t.nextID, Title: title})
	t.nextID++
	t.draft = ""
	t.newField.Focus(cx)
	return t.save()
}

func (t *Todos) toggle(cx *ui.Cx, id int) error {
	i := t.index(id)
	if i < 0 {
		return fmt.Errorf("no item %d", id)
	}
	t.items[i].Done = !t.items[i].Done
	return errors.Join(t.setMenus(cx.App()), t.save())
}

func (t *Todos) remove(cx *ui.Cx, id int) error {
	i := t.index(id)
	if i < 0 {
		return fmt.Errorf("no item %d", id)
	}
	wasDone := t.items[i].Done
	t.items = append(t.items[:i], t.items[i+1:]...)
	if t.editing == id {
		t.editing = 0
	}
	if wasDone {
		return errors.Join(t.setMenus(cx.App()), t.save())
	}
	return t.save()
}

func (t *Todos) startEdit(cx *ui.Cx, id int) error {
	i := t.index(id)
	if i < 0 {
		return fmt.Errorf("no item %d", id)
	}
	if !t.matches(t.items[i]) {
		return fmt.Errorf("item %d is hidden by the %q filter", id, t.filter)
	}
	// A named action can target a row outside the virtualized viewport.
	row := 0
	for _, it := range t.items[:i] {
		if t.matches(it) {
			row++
		}
	}
	t.editing, t.editText = id, t.items[i].Title
	t.list.ScrollToIndex(cx, row, ui.ScrollOptions{})
	t.editField.Focus(cx) // the row's field appears in the next frame
	return nil
}

func (t *Todos) saveEdit(cx *ui.Cx) error {
	i := t.index(t.editing)
	if i < 0 {
		t.editing = 0
		return nil
	}
	title := strings.TrimSpace(t.editText)
	if title == "" {
		return t.remove(cx, t.editing)
	}
	t.items[i].Title = title
	t.editing = 0
	return t.save()
}

func (t *Todos) cancelEdit(cx *ui.Cx) error {
	t.editing = 0
	return nil
}

func (t *Todos) setFilter(cx *ui.Cx, f string) error {
	switch f {
	case FilterAll, FilterActive, FilterCompleted:
		if t.filter == f {
			return nil
		}
		t.filter = f
		return t.setMenus(cx.App())
	}
	return fmt.Errorf("unknown filter %q", f)
}

func (t *Todos) clearCompleted(cx *ui.Cx) error {
	t.confirm = false
	kept := t.items[:0]
	for _, it := range t.items {
		if !it.Done {
			kept = append(kept, it)
		}
	}
	changed := len(kept) != len(t.items)
	t.items = kept
	if changed {
		return errors.Join(t.setMenus(cx.App()), t.save())
	}
	return t.save()
}

func (t *Todos) toggleAll(cx *ui.Cx) error {
	if len(t.items) == 0 {
		return t.save()
	}
	all := t.remaining() == 0
	for i := range t.items {
		t.items[i].Done = !all
	}
	return errors.Join(t.setMenus(cx.App()), t.save())
}

func (t *Todos) remaining() int {
	n := 0
	for _, it := range t.items {
		if !it.Done {
			n++
		}
	}
	return n
}

func (t *Todos) matches(it Item) bool {
	return t.filter == FilterAll || (t.filter == FilterActive) == !it.Done
}

func (t *Todos) visible() []Item {
	var out []Item
	for _, it := range t.items {
		if t.matches(it) {
			out = append(out, it)
		}
	}
	return out
}

// Render describes the whole window.
func (t *Todos) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	visible := t.visible()
	var list ui.Element
	if len(visible) == 0 {
		msg := "Nothing to do. Add a task above."
		if len(t.items) > 0 {
			msg = "No " + t.filter + " tasks."
		}
		list = ui.Div().Grow(1).AlignItems(ui.Center).JustifyContent(ui.Center).
			Child(ui.Text(msg).TextColor(th.TextMuted))
	} else {
		list = ui.List("items", ui.Slice(visible, func(it Item) string { return strconv.Itoa(it.ID) }),
			func(cx *ui.Cx, it Item, _ int) ui.Element { return t.row(cx, it) }).
			Ref(&t.list).RowHeight(44).Grow(1).Border(1, th.Border).Radius(8).Background(th.Surface)
	}
	return ui.Div().ID("todo").Column().Padding(24).Gap(12).
		On(AddTodo.Handle(t.add)).
		On(ToggleTodo.Handle(t.toggle)).
		On(RemoveTodo.Handle(t.remove)).
		On(StartEdit.Handle(t.startEdit)).
		On(SaveEdit.Handle(t.saveEdit)).
		On(CancelEdit.Handle(t.cancelEdit)).
		On(SetFilter.Handle(t.setFilter)).
		On(ClearComplete.Handle(t.clearCompleted)).
		On(ToggleAll.Handle(t.toggleAll)).
		On(FocusNew.Handle(func(cx *ui.Cx) error { t.newField.Focus(cx); return nil })).
		On(ConfirmClear.Handle(func(cx *ui.Cx) error { t.confirm = t.remaining() < len(t.items); return nil })).
		On(CloseDialog.Handle(func(cx *ui.Cx) error { t.confirm = false; return nil })).
		Child(ui.MenuBar()).
		Child(ui.Text("Todos").TextRole(ui.TextRoleDisplay)).
		Child(ui.Div().Row().Gap(8).AlignItems(ui.Center).
			Child(ui.Checkbox("all", len(t.items) > 0 && t.remaining() == 0).
				Action(ToggleAll).Disabled(len(t.items) == 0).Label("Mark all as complete")).
			Child(ui.TextField("new", t.draft).OnChange(func(_ *ui.Cx, s string) { t.draft = s }).Placeholder("What needs to be done?").Grow(1).Action(AddTodo).
				Ref(&t.newField)).
			Child(ui.Button("add", "Add").Primary().Action(AddTodo).Disabled(strings.TrimSpace(t.draft) == ""))).
		Child(list).
		Child(t.footer(cx)).
		Child(t.dialog(cx))
}

// dialog asks before deleting completed tasks.
func (t *Todos) dialog(cx *ui.Cx) ui.Element {
	if !t.confirm {
		return nil
	}
	th := cx.Theme()
	done := len(t.items) - t.remaining()
	return ui.Overlay("confirm").Enter(ui.Fade).Exit(ui.Fade).Transition(150 * time.Millisecond).
		OnKeyDown(func(cx *ui.Cx, e ui.KeyEvent) bool {
			if e.Key == "escape" {
				t.confirm = false
				return true
			}
			return false
		}).
		Child(ui.Div().Column().Gap(16).Padding(20).Width(340).Background(th.Surface).Radius(10).Border(1, th.Border).
			Child(ui.Text("Clear completed tasks?").TextRole(ui.TextRoleTitle)).
			Child(ui.Text(fmt.Sprintf("%d completed task(s) will be deleted. This cannot be undone.", done)).TextColor(th.TextMuted)).
			Child(ui.Div().Row().Gap(8).JustifyContent(ui.End).
				Child(ui.Button("cancel", "Cancel").Action(CloseDialog)).
				Child(ui.Button("delete", "Delete").Primary().Action(ClearComplete))))
}

func (t *Todos) row(cx *ui.Cx, it Item) ui.Element {
	th := cx.Theme()
	// Rows fade in when added, fade out when deleted or filtered away, and
	// the others glide into place (the List animates rows by key).
	row := ui.Div().Row().AlignItems(ui.Center).Gap(8).PaddingX(12).HeightFull().
		Enter(ui.Motion{Y: -6}).Exit(ui.Fade).AnimateLayout()
	if t.editing == it.ID {
		return row.
			Child(ui.TextField("title-field", t.editText).OnChange(func(_ *ui.Cx, s string) { t.editText = s }).Grow(1).Action(SaveEdit).Label("Edit title").
				Ref(&t.editField)).
			Child(ui.Button("save", "Save").Primary().Action(SaveEdit)).
			Child(ui.Button("cancel", "Cancel").Action(CancelEdit))
	}
	title := ui.Text(it.Title).Truncate().Grow(1)
	if it.Done {
		title.TextColor(th.TextMuted)
	}
	return row.
		Child(ui.Checkbox("done", it.Done).Action(ToggleTodo.With(it.ID)).Label(it.Title)).
		Child(title).
		Child(ui.Button("edit", "Edit").Action(StartEdit.With(it.ID))).
		Child(ui.Button("remove", "Delete").Action(RemoveTodo.With(it.ID)))
}

func (t *Todos) footer(cx *ui.Cx) ui.Element {
	left := t.remaining()
	noun := "items"
	if left == 1 {
		noun = "item"
	}
	done := len(t.items) - left
	return ui.Div().Row().AlignItems(ui.Center).Gap(8).
		Child(ui.Text(fmt.Sprintf("%d %s left", left, noun)).ID("count")).
		Child(ui.Spacer()).
		Child(ui.RadioGroup("filter", t.filter).Label("Show").Row().Gap(12).
			Action(SetFilter).
			Child(
				ui.Radio("all", FilterAll).Text("All"),
				ui.Radio("active", FilterActive).Text("Active"),
				ui.Radio("completed", FilterCompleted).Text("Completed"),
			)).
		Child(ui.Button("clear", "Clear completed").Action(ConfirmClear).Disabled(done == 0))
}
