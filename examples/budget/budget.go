package main

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// Actions are shared by buttons, fields, menus, keys and Agents.
var (
	AddExpense    = ui.NewAction("budget.add", ui.Mutate)
	DeleteExpense = ui.NewActionOf[int]("budget.delete", ui.Mutate)
	StartEdit     = ui.NewActionOf[int]("budget.edit", ui.Interact)
	SaveEdit      = ui.NewAction("budget.save_edit", ui.Mutate)
	CancelEdit    = ui.NewAction("budget.cancel_edit", ui.Interact)
	SetFilter     = ui.NewActionOf[string]("budget.filter", ui.Interact) // category name, "" or "All" = all
	FocusAmount   = ui.NewAction("budget.focus_amount", ui.Interact)
	FocusSearch   = ui.NewAction("budget.focus_search", ui.Interact)
)

// filterOptions are the filter Select's options; index 0 means all.
var filterOptions = append([]string{"All"}, Categories...)

// Budget is the root view.
type Budget struct {
	store    *Store
	form     Form
	filter   string // category, "" = all
	search   string
	selected int // expense ID, stable across filters and sorting
	editing  int // expense ID in the edit dialog, 0 when closed
	edit     Form
	now      func() time.Time

	// Refs to the amount fields of the add form and the edit dialog (both
	// rendered by formView) and to the search field.
	amount, editAmount, searchField ui.Ref
}

// NewBudget loads expenses from path ("" keeps them in memory).
func NewBudget(path string) (*Budget, error) {
	s, err := LoadStore(path)
	if err != nil {
		return nil, err
	}
	b := &Budget{store: s, now: time.Now}
	b.resetForm()
	return b, nil
}

// setup installs the menus; their Keys double as shortcuts.
func setup(app *ui.App) {
	app.SetMenus(ui.Menu{Title: "Expenses", Items: []ui.MenuItem{
		{Title: "New Expense", Keys: "mod-n", Action: FocusAmount},
		{Title: "Search", Keys: "mod-f", Action: FocusSearch},
		{Separator: true},
		{Title: "Show All", Keys: "mod-0", Action: SetFilter.With("")},
	}})
}

func (b *Budget) resetForm() {
	b.form = Form{Category: b.form.Category, Date: b.now().Format(DateLayout)}
}

func (b *Budget) add(cx *ui.Cx) error {
	e, err := b.form.Expense()
	if err != nil {
		b.form.Err = err.Error()
		return fmt.Errorf("%w: %v", ui.ErrInvalidInput, err)
	}
	b.resetForm()
	b.amount.Focus(cx)
	return b.store.Add(e)
}

func (b *Budget) startEdit(cx *ui.Cx, id int) error {
	e, ok := b.store.Get(id)
	if !ok {
		return fmt.Errorf("no expense %d", id)
	}
	b.selected, b.editing, b.edit = id, id, formOf(e)
	b.editAmount.Focus(cx) // the dialog opens in the next frame
	return nil
}

func (b *Budget) saveEdit(cx *ui.Cx) error {
	e, err := b.edit.Expense()
	if err != nil {
		b.edit.Err = err.Error()
		return fmt.Errorf("%w: %v", ui.ErrInvalidInput, err)
	}
	e.ID, b.editing = b.editing, 0
	return b.store.Update(e)
}

func (b *Budget) remove(cx *ui.Cx, id int) error {
	if b.selected == id {
		b.selected = 0
	}
	if b.editing == id {
		b.editing = 0
	}
	return b.store.Delete(id)
}

func (b *Budget) setFilter(cx *ui.Cx, cat string) error {
	if cat == "All" {
		cat = ""
	}
	if cat != "" && indexOf(Categories, cat) < 0 {
		return fmt.Errorf("unknown category %q", cat)
	}
	b.filter = cat
	return nil
}

// Render describes the window.
func (b *Budget) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	visible := b.store.Filter(b.filter, b.search)
	root := ui.Div().ID("budget").Row().Gap(16).Padding(20).Background(th.Background).
		On(AddExpense.Handle(b.add)).
		On(DeleteExpense.Handle(b.remove)).
		On(StartEdit.Handle(b.startEdit)).
		On(SaveEdit.Handle(b.saveEdit)).
		On(CancelEdit.Handle(func(cx *ui.Cx) error { b.editing = 0; return nil })).
		On(SetFilter.Handle(b.setFilter)).
		On(FocusAmount.Handle(func(cx *ui.Cx) error { b.amount.Focus(cx); return nil })).
		On(FocusSearch.Handle(func(cx *ui.Cx) error { b.searchField.Focus(cx); return nil })).
		Child(ui.Div().Column().Gap(12).Grow(1).
			Child(ui.Text("Budget").TextRole(ui.TextRoleDisplay)).
			Child(b.formView(cx, "form", &b.form, &b.amount, AddExpense, "Add")).
			Child(b.toolbar(cx)).
			Child(b.list(cx, visible))).
		Child(b.summary(cx, visible))
	if b.editing != 0 {
		root.Child(b.dialog(cx))
	}
	return root
}

// formView renders the expense fields; Enter in any text field dispatches
// submit. amount is attached to the amount field.
func (b *Budget) formView(cx *ui.Cx, id string, f *Form, amount *ui.Ref, submit *ui.Action, verb string) ui.Element {
	th := cx.Theme()
	cats := ui.SelectStrings("category", Categories).SelectedKey(Categories[f.Category]).Width(130).Label("Category").
		OnSelect(func(cx *ui.Cx, _ string, item string) {
			if i := slices.Index(Categories, item); i >= 0 {
				f.Category = i
			}
		})
	form := ui.Div().ID(id).Column().Gap(6).
		Child(ui.Div().Row().Gap(8).AlignItems(ui.Center).
			Child(ui.TextField("amount", f.Amount).OnChange(func(_ *ui.Cx, s string) { f.Amount = s }).Placeholder("0.00").Width(100).Label("Amount").Action(submit).
				Ref(amount)).
			Child(cats).
			Child(ui.TextField("date", f.Date).OnChange(func(_ *ui.Cx, s string) { f.Date = s }).Placeholder("YYYY-MM-DD").Width(120).Label("Date").Action(submit)).
			Child(ui.TextField("note", f.Note).OnChange(func(_ *ui.Cx, s string) { f.Note = s }).Placeholder("Note").Grow(1).Label("Note").Action(submit)).
			Child(ui.Button("submit", verb).Primary().Action(submit)))
	if f.Err != "" {
		form.Child(ui.Text(f.Err).ID("error").TextRole(ui.TextRoleCaption).TextColor(th.Danger))
	}
	return form
}

func (b *Budget) toolbar(cx *ui.Cx) ui.Element {
	sel := max(0, indexOf(filterOptions, b.filter))
	return ui.Div().Row().Gap(8).AlignItems(ui.Center).
		Child(ui.SelectStrings("filter", filterOptions).SelectedKey(filterOptions[sel]).Width(130).Label("Category filter").
			OnSelect(func(cx *ui.Cx, _ string, item string) { _ = b.setFilter(cx, item) })).
		Child(ui.TextField("search", b.search).OnChange(func(_ *ui.Cx, s string) { b.search = s }).Placeholder("Search notes").Grow(1).Label("Search").
			Ref(&b.searchField))
}

func (b *Budget) list(cx *ui.Cx, visible []Expense) ui.Element {
	th := cx.Theme()
	if len(visible) == 0 {
		msg := "No expenses yet. Add one above."
		if len(b.store.Items) > 0 {
			msg = "No matching expenses."
		}
		return ui.Div().Grow(1).AlignItems(ui.Center).JustifyContent(ui.Center).
			Child(ui.Text(msg).ID("empty").TextColor(th.TextMuted))
	}
	return ui.List("list", ui.Slice(visible, func(e Expense) string { return strconv.Itoa(e.ID) }),
		func(cx *ui.Cx, e Expense, _ int) ui.Element { return b.row(cx, e) }).
		RowHeight(44).Grow(1).Border(1, th.Border).Radius(8).Background(th.Surface).
		FocusStyle(func(s *ui.Style) { s.BorderColor(th.Focus) }).
		Selected(slices.IndexFunc(visible, func(e Expense) bool { return e.ID == b.selected })).
		OnSelect(func(_ *ui.Cx, i int) { b.selected = visible[i].ID }).
		OnActivate(func(cx *ui.Cx, i int) { cx.Dispatch(StartEdit.With(visible[i].ID)) })
}

func (b *Budget) row(cx *ui.Cx, e Expense) ui.Element {
	th := cx.Theme()
	note := e.Note
	if note == "" {
		note = "—"
	}
	return ui.Div().ID("row").Row().Gap(10).PaddingX(12).HeightFull().AlignItems(ui.Center).
		Role(ui.RoleButton).Label(fmt.Sprintf("%s %s %s %s", e.Date, e.Category, Money(e.Cents), e.Note)).
		Cursor(ui.CursorPointer).HoverStyle(func(s *ui.Style) { s.Background(th.SurfaceHover) }).
		Action(StartEdit.With(e.ID)).
		Child(ui.Text(e.Date).Width(86).Shrink(0).Mono().TextColor(th.TextMuted)).
		Child(ui.Text(e.Category).Width(80).Shrink(0)).
		Child(ui.Text(note).Truncate().Grow(1)).
		Child(ui.Text(Money(e.Cents)).Bold().Mono()).
		Child(ui.Button("delete", "Delete").Action(DeleteExpense.With(e.ID)))
}

func (b *Budget) summary(cx *ui.Cx, visible []Expense) ui.Element {
	th := cx.Theme()
	total, byCat := Totals(visible)
	var top int64 = 1
	for _, c := range byCat {
		top = max(top, c)
	}
	panel := ui.Div().ID("summary").Column().Gap(10).Width(240).Shrink(0).Padding(16).
		Background(th.Surface).Border(1, th.Border).Radius(8).
		Child(ui.Text("Total").TextColor(th.TextMuted)).
		Child(ui.Text(Money(total)).ID("total").TextRole(ui.TextRoleTitleLarge)).
		Child(ui.Divider())
	for i, cat := range Categories {
		if byCat[i] == 0 {
			continue
		}
		panel.Child(ui.Div().Column().Gap(4).
			Child(ui.Div().Row().
				Child(ui.Text(cat)).Child(ui.Spacer()).
				Child(ui.Text(Money(byCat[i])).ID("cat-" + cat).Mono())).
			Child(ui.Div().Height(8).Radius(4).Background(th.Border).
				Child(ui.Div().WidthPercent(float32(byCat[i]) * 100 / float32(top)).Radius(4).Background(th.Accent))))
	}
	return panel
}

func (b *Budget) dialog(cx *ui.Cx) ui.Element {
	return ui.Dialog("edit").Width(600).Title("Edit expense").
		Content(b.formView(cx, "fields", &b.edit, &b.editAmount, SaveEdit, "Save")).
		CancelAction("Cancel", CancelEdit)
}
