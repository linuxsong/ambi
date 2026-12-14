package main

import (
	"cmp"
	"fmt"
	"strconv"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// Render describes the window.
func (b *Board) Render(cx *ui.Cx) ui.Element {
	b.startSync(cx.Handle())
	th := cx.Theme()
	// Scroll at the board scope so column and card IDs stay stable.
	root := ui.Div().ID("board").Column().OverflowXScroll().Gap(12).Padding(16).Background(th.Background).TextColor(th.Text).
		On(AddCard.Handle(b.add)).
		On(EditCard.Handle(b.startEdit)).
		On(SaveEdit.Handle(b.saveEdit)).
		On(CancelEdit.Handle(b.cancelEdit)).
		On(AskDelete.Handle(b.askDelete)).
		On(DeleteCard.Handle(b.deleteCard)).
		On(CancelDelete.Handle(func(cx *ui.Cx) error { b.confirm = 0; return nil })).
		On(MoveCard.Handle(b.move)).
		On(MoveLeft.Handle(func(cx *ui.Cx, id int) error { return b.step(cx, id, -1, 0) })).
		On(MoveRight.Handle(func(cx *ui.Cx, id int) error { return b.step(cx, id, 1, 0) })).
		On(MoveUp.Handle(func(cx *ui.Cx, id int) error { return b.step(cx, id, 0, -1) })).
		On(MoveDown.Handle(func(cx *ui.Cx, id int) error { return b.step(cx, id, 0, 1) })).
		On(Undo.Handle(b.undo)).
		On(Redo.Handle(b.redo)).
		On(SyncNow.Handle(func(cx *ui.Cx) error { return b.sync() })).
		On(ToggleDark.Handle(b.toggleDark)).
		Child(b.header(cx))
	cols := ui.Div().Row().Gap(16).Grow(1)
	for ci := range b.state.Columns {
		cols.Child(b.column(cx, ci))
	}
	root.Child(cols).Child(ui.Div().Row().Gap(12).AlignItems(ui.Center).
		Child(ui.Text(b.status()).ID("status").TextRole(ui.TextRoleCaption)).
		Child(ui.Spacer()).
		Child(ui.Text("Drag cards or press Alt+arrows to move · Enter edits · Delete removes").
			FontSize(12).TextColor(th.TextMuted).Truncate()))
	if b.editing != 0 {
		root.Child(b.editor(cx))
	}
	if b.confirm != 0 {
		root.Child(b.confirmDialog(cx))
	}
	return root
}

func (b *Board) header(cx *ui.Cx) ui.Element {
	total := 0
	for _, c := range b.state.Columns {
		total += len(c.Cards)
	}
	return ui.Div().Row().Gap(8).AlignItems(ui.Center).
		Child(ui.Text("Kanban").TextRole(ui.TextRoleTitleLarge)).
		Child(ui.Text(fmt.Sprintf("%d cards", total)).ID("total").TextColor(cx.Theme().TextMuted)).
		Child(ui.Spacer()).
		Child(ui.Button("undo", "Undo").Action(Undo).Disabled(len(b.history) == 0).Tooltip("Undo (mod-z)")).
		Child(ui.Button("redo", "Redo").Action(Redo).Disabled(len(b.future) == 0).Tooltip("Redo (mod-shift-z)")).
		Child(ui.Checkbox("dark", b.dark).Text("Dark mode").Action(ToggleDark))
}

func (b *Board) column(cx *ui.Cx, ci int) ui.Element {
	th := cx.Theme()
	col := b.state.Columns[ci]
	cards := ui.Div().ID("cards").Column().Gap(8).Padding(8).Grow(1).OverflowYScroll()
	for i, card := range col.Cards {
		cards.Child(b.card(cx, ci, i, card))
	}
	// The free space below the cards is a drop target that appends.
	end := ui.Div().ID("end").Grow(1).MinHeight(32).Radius(8).AlignItems(ui.Center).JustifyContent(ui.Center).
		DragOverStyle(func(s *ui.Style) { s.Background(th.SurfaceHover).Border(2, th.Accent) }).
		OnDrop(func(cx *ui.Cx, e ui.DropEvent) { b.drop(cx, e, ci, len(col.Cards)) })
	if len(col.Cards) == 0 {
		end.Child(ui.Text("No cards").TextColor(th.TextMuted))
	}
	return ui.Div().ID(col.ID).Column().Width(280).Shrink(0).Background(th.Surface).
		Border(1, th.Border).Radius(10).Label(col.Title).
		Child(ui.Div().Row().Gap(8).AlignItems(ui.Center).PaddingX(12).PaddingTop(10).
			Child(ui.Text(col.Title).TextRole(ui.TextRoleBodyStrong)).
			Child(ui.Text(strconv.Itoa(len(col.Cards))).ID("count").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted))).
		Child(cards.Child(end)).
		Child(ui.Div().Row().Gap(6).AlignItems(ui.Center).Padding(8).
			Child(ui.TextField("new", b.drafts[ci]).OnChange(func(_ *ui.Cx, s string) { b.drafts[ci] = s }).Placeholder("Add a card…").Label("New card in " + col.Title).
				Grow(1).Action(AddCard.With(col.ID))).
			Child(iconButton("add", ui.IconPlus, "Add card to "+col.Title).Action(AddCard.With(col.ID))))
}

func (b *Board) card(cx *ui.Cx, ci, i int, card Card) ui.Element {
	th := cx.Theme()
	id := card.ID
	return ui.Div().ID(strconv.Itoa(id)).Ref(b.cardRef(id)).Row().Gap(6).AlignItems(ui.Center).Shrink(0).
		Padding(8).PaddingLeft(4).Background(th.Background).Border(1, th.Border).Radius(8).Shadow(ui.BoxShadow{Offset: ui.Point{Y: 1}, Blur: 2, Color: ui.RGBA(0x000000, 0.12)}).
		// Reordered and moved cards glide (keyed by card, since the ID is
		// scoped by the column), new cards slide in, deleted ones fade out.
		AnimateLayoutAs("card-" + strconv.Itoa(id)).Enter(ui.Motion{Y: -8}).Exit(ui.Fade).
		Ease(ui.Spring).Transition(300 * time.Millisecond).
		Cursor(ui.CursorPointer).Focusable().Role(ui.RoleButton).Label(card.Title).
		HoverStyle(func(s *ui.Style) { s.BorderColor(th.BorderStrong) }).
		FocusStyle(func(s *ui.Style) { s.BorderColor(th.Focus) }).
		Draggable(id).
		DraggingStyle(func(s *ui.Style) { s.Opacity(0.4) }).
		OnDragOver(func(cx *ui.Cx, e ui.DropEvent) {
			b.inserting = !e.Leave
			b.insert.col, b.insert.at = ci, insertAt(i, e)
		}).
		OnDrop(func(cx *ui.Cx, e ui.DropEvent) { b.drop(cx, e, ci, insertAt(i, e)) }).
		Action(EditCard.With(id)).
		// Context actions: key bindings and menu items reach these while
		// this card has focus.
		On(MoveFocusedLeft.Handle(func(cx *ui.Cx) error { return b.step(cx, id, -1, 0) })).
		On(MoveFocusedRight.Handle(func(cx *ui.Cx) error { return b.step(cx, id, 1, 0) })).
		On(MoveFocusedUp.Handle(func(cx *ui.Cx) error { return b.step(cx, id, 0, -1) })).
		On(MoveFocusedDown.Handle(func(cx *ui.Cx) error { return b.step(cx, id, 0, 1) })).
		On(DeleteFocused.Handle(func(cx *ui.Cx) error { return b.askDelete(cx, id) })).
		Child(b.insertLine(cx, ci, i)).
		Child(ui.Icon(ui.IconGrip).FontSize(14).TextColor(th.TextMuted)).
		Child(ui.Div().Column().Gap(2).Grow(1).MinWidth(0).
			Child(ui.Text(card.Title).ID("title").TextRole(ui.TextRoleBodyStrong).Truncate()).
			Child(ui.Text(cmp.Or(card.Desc, "No description")).TextRole(ui.TextRoleCaption).TextColor(th.TextMuted).Truncate())).
		Child(iconButton("left", ui.IconChevronLeft, "Move left").Action(MoveLeft.With(id)).Disabled(ci == 0)).
		Child(iconButton("right", ui.IconChevronRight, "Move right").Action(MoveRight.With(id)).
			Disabled(ci == len(b.state.Columns)-1)).
		Child(iconButton("delete", ui.IconTrash, "Delete card").Action(AskDelete.With(id)))
}

// insertAt is the drop index for a pointer over card i: before it in the
// upper half, after it in the lower half.
func insertAt(i int, e ui.DropEvent) int {
	if e.Y >= e.Height/2 {
		return i + 1
	}
	return i
}

// insertLine marks the drop position above card i (or below the column's
// last card) without moving any card.
func (b *Board) insertLine(cx *ui.Cx, ci, i int) ui.Element {
	n := len(b.state.Columns[ci].Cards)
	if !b.inserting || b.insert.col != ci || (b.insert.at != i && !(b.insert.at == n && i == n-1)) {
		return nil
	}
	line := ui.Div().Absolute().Left(0).Right(0).Height(2).Radius(1).Background(cx.Theme().Accent)
	if b.insert.at == i {
		return line.Top(-6)
	}
	return line.Bottom(-6)
}

func iconButton(id string, icon ui.IconName, label string) *ui.ButtonElement {
	return ui.Button(id, "").Icon(icon).Label(label).Tooltip(label)
}

func (b *Board) editor(cx *ui.Cx) ui.Element {
	return ui.Dialog("editor").Width(440).Title("Edit card").
		Content(ui.Column(
			ui.TextField("title", b.editTitle).OnChange(func(_ *ui.Cx, s string) { b.editTitle = s }).Label("Title").Action(SaveEdit).Ref(&b.titleField),
			ui.TextArea("desc", b.editDesc).OnChange(func(_ *ui.Cx, s string) { b.editDesc = s }).Rows(5).Placeholder("Description (mod-Enter saves)").
				Label("Description").Action(SaveEdit),
		).Gap(12)).
		ConfirmAction("Save", SaveEdit).ConfirmDisabled(cleanTitle(b.editTitle) == "").
		CancelAction("Cancel", CancelEdit)
}

func (b *Board) confirmDialog(cx *ui.Cx) ui.Element {
	title := ""
	if c, i := b.state.locate(b.confirm); c >= 0 {
		title = b.state.Columns[c].Cards[i].Title
	}
	return ui.AlertDialog("confirm").Width(360).Title("Delete card?").
		Message(fmt.Sprintf("“%s” will be deleted. You can undo this.", title)).
		ConfirmAction("Delete", DeleteCard.With(b.confirm)).Destructive().
		CancelAction("Cancel", CancelDelete)
}
