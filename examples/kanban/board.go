package main

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// MoveArg places a card at Index (clamped) of the column with ID Column.
type MoveArg struct {
	Card   int    `json:"card"`
	Column string `json:"column"`
	Index  int    `json:"index"`
}

// Actions are shared by buttons, keys, menus, drag and drop and Agents.
// Those taking a card ID suit buttons and Agents; the Focused variants are
// handled by each card for itself, so keys and menu items act on the
// focused card.
var (
	AddCard      = ui.NewActionOf[string]("kanban.add", ui.Mutate) // column ID; uses that column's draft
	EditCard     = ui.NewActionOf[int]("kanban.edit", ui.Interact)
	SaveEdit     = ui.NewAction("kanban.save_edit", ui.Mutate)
	CancelEdit   = ui.NewAction("kanban.cancel_edit", ui.Interact)
	AskDelete    = ui.NewActionOf[int]("kanban.ask_delete", ui.Interact)
	DeleteCard   = ui.NewActionOf[int]("kanban.delete", ui.Mutate)
	CancelDelete = ui.NewAction("kanban.cancel_delete", ui.Interact)
	MoveCard     = ui.NewActionOf[MoveArg]("kanban.move", ui.Mutate)
	MoveLeft     = ui.NewActionOf[int]("kanban.move_left", ui.Mutate)
	MoveRight    = ui.NewActionOf[int]("kanban.move_right", ui.Mutate)
	MoveUp       = ui.NewActionOf[int]("kanban.move_up", ui.Mutate)
	MoveDown     = ui.NewActionOf[int]("kanban.move_down", ui.Mutate)
	Undo         = ui.NewAction("kanban.undo", ui.Mutate)
	Redo         = ui.NewAction("kanban.redo", ui.Mutate)
	SyncNow      = ui.NewAction("kanban.sync", ui.Mutate)
	ToggleDark   = ui.NewAction("kanban.toggle_dark", ui.Interact)

	MoveFocusedLeft  = ui.NewAction("kanban.focused.move_left", ui.Mutate)
	MoveFocusedRight = ui.NewAction("kanban.focused.move_right", ui.Mutate)
	MoveFocusedUp    = ui.NewAction("kanban.focused.move_up", ui.Mutate)
	MoveFocusedDown  = ui.NewAction("kanban.focused.move_down", ui.Mutate)
	DeleteFocused    = ui.NewAction("kanban.focused.delete", ui.Interact)
)

const (
	maxHistory  = 64
	maxCardRefs = 128
)

// Board is the kanban application view.
type Board struct {
	state   State
	history []State // undo snapshots, oldest first
	future  []State // redo snapshots, newest last
	drafts  []string
	path    string

	editing             int // card being edited (0: none)
	editTitle, editDesc string
	confirm             int // card awaiting delete confirmation (0: none)
	dark                bool
	// insert is where a dragged card would land (index in column col),
	// shown as a line while a drag is over a card.
	insert    struct{ col, at int }
	inserting bool

	// A card's full ID changes when it moves. Cache Refs for up to
	// maxCardRefs live cards and resolve the rest by their current path.
	titleField ui.Ref
	cardRefs   map[int]*ui.Ref

	// Simulated background sync.
	handle   *ui.Handle // the view's handle, captured on first render
	interval time.Duration
	started  bool
	stop     chan struct{}
	stopOnce sync.Once
	dirty    int // changes since the last sync
	syncs    int
	lastSync time.Time
	syncErr  string
	now      func() time.Time
}

// NewBoard loads the board from path ("" = memory only). A positive interval
// starts the background sync on the first render.
func NewBoard(path string, interval time.Duration) (*Board, error) {
	s, err := loadState(path)
	if err != nil {
		return nil, err
	}
	return &Board{state: s, drafts: make([]string, len(s.Columns)), path: path,
		interval: interval, stop: make(chan struct{}), now: time.Now}, nil
}

// Stop ends the background sync goroutine. Safe from any goroutine, more than once.
func (b *Board) Stop() { b.stopOnce.Do(func() { close(b.stop) }) }

// startSync runs the sync loop off the UI thread; each tick hops back with
// Handle.Update.
func (b *Board) startSync(h *ui.Handle) {
	if b.handle == nil {
		b.handle = h
	}
	if b.started || b.interval <= 0 {
		return
	}
	b.started = true
	stop, every := b.stop, b.interval
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				h.Update(func(cx *ui.Cx) { b.sync() })
			}
		}
	}()
}

// sync writes pending changes (UI thread).
func (b *Board) sync() error {
	if b.dirty == 0 {
		return nil
	}
	if err := saveState(b.path, b.state); err != nil {
		b.syncErr = err.Error()
		return err
	}
	b.dirty, b.syncErr = 0, ""
	b.syncs++
	b.lastSync = b.now()
	return nil
}

func (b *Board) status() string {
	switch {
	case b.syncErr != "":
		return "Sync failed: " + b.syncErr
	case b.dirty == 1:
		return "1 unsaved change"
	case b.dirty > 0:
		return fmt.Sprintf("%d unsaved changes", b.dirty)
	case b.syncs == 0:
		return "All changes saved"
	}
	return "Synced at " + b.lastSync.Format("15:04:05")
}

// commit applies an undoable change.
func (b *Board) commit(fn func(s *State) error) error {
	snap := b.state.clone()
	if err := fn(&b.state); err != nil {
		b.state = snap
		return err
	}
	if len(b.history) == maxHistory {
		b.history = slices.Delete(b.history, 0, 1)
	}
	b.history = append(b.history, snap)
	b.future = nil
	b.dirty++
	return nil
}

func (b *Board) undo(cx *ui.Cx) error {
	if len(b.history) == 0 {
		return nil
	}
	b.future = append(b.future, b.state)
	b.state = b.history[len(b.history)-1]
	b.history = slices.Delete(b.history, len(b.history)-1, len(b.history))
	clear(b.cardRefs) // Restoring a snapshot may remove cards or reuse IDs.
	b.dirty++
	return nil
}

func (b *Board) redo(cx *ui.Cx) error {
	if len(b.future) == 0 {
		return nil
	}
	// Undo and redo only transfer snapshots, so their total stays bounded.
	b.history = append(b.history, b.state)
	b.state = b.future[len(b.future)-1]
	b.future = slices.Delete(b.future, len(b.future)-1, len(b.future))
	clear(b.cardRefs)
	b.dirty++
	return nil
}

func (b *Board) add(cx *ui.Cx, colID string) error {
	col := b.state.column(colID)
	if col < 0 {
		return fmt.Errorf("no column %q", colID)
	}
	title := cleanTitle(b.drafts[col])
	if title == "" {
		return fmt.Errorf("%w: card title is empty", ui.ErrInvalidInput)
	}
	var card Card
	if err := b.commit(func(s *State) error { card = s.add(col, title); return nil }); err != nil {
		return err
	}
	b.drafts[col] = ""
	if r := b.cardRef(card.ID); r != nil {
		r.ScrollIntoView(cx, ui.ScrollOptions{})
	} else {
		cx.ScrollIntoView(b.cardPath(cx, col, card.ID), ui.ScrollOptions{})
	}
	return nil
}

func (b *Board) startEdit(cx *ui.Cx, id int) error {
	c, i := b.state.locate(id)
	if c < 0 {
		return fmt.Errorf("no card %d", id)
	}
	card := b.state.Columns[c].Cards[i]
	b.editing, b.editTitle, b.editDesc, b.confirm = id, card.Title, card.Desc, 0
	b.titleField.Focus(cx) // the editor opens in the next frame
	return nil
}

func (b *Board) saveEdit(cx *ui.Cx) error {
	if b.editing == 0 {
		return nil
	}
	title := cleanTitle(b.editTitle)
	if title == "" {
		return fmt.Errorf("%w: card title is empty", ui.ErrInvalidInput)
	}
	id := b.editing
	err := b.commit(func(s *State) error {
		c, i := s.locate(id)
		if c < 0 {
			return fmt.Errorf("no card %d", id)
		}
		s.Columns[c].Cards[i].Title, s.Columns[c].Cards[i].Desc = title, b.editDesc
		return nil
	})
	b.editing = 0
	b.refocus(cx, id)
	return err
}

func (b *Board) cancelEdit(cx *ui.Cx) error {
	id := b.editing
	b.editing = 0
	b.refocus(cx, id)
	return nil
}

func (b *Board) askDelete(cx *ui.Cx, id int) error {
	if c, _ := b.state.locate(id); c < 0 {
		return fmt.Errorf("no card %d", id)
	}
	b.confirm, b.editing = id, 0
	return nil
}

func (b *Board) deleteCard(cx *ui.Cx, id int) error {
	b.confirm = 0
	if err := b.commit(func(s *State) error { return s.remove(id) }); err != nil {
		return err
	}
	delete(b.cardRefs, id)
	return nil
}

func (b *Board) move(cx *ui.Cx, m MoveArg) error {
	col := b.state.column(m.Column)
	if col < 0 {
		return fmt.Errorf("no column %q", m.Column)
	}
	return b.commit(func(s *State) error { return s.move(m.Card, col, m.Index) })
}

// drop moves the dragged card to position at of column ci, counting the
// cards as shown (the dragged card included).
func (b *Board) drop(cx *ui.Cx, e ui.DropEvent, ci, at int) {
	id, ok := e.Data.(int)
	if !ok {
		return
	}
	if c, i := b.state.locate(id); c == ci {
		if i < at {
			at-- // the card leaves its old place first
		}
		if i == at {
			return // dropped where it already is
		}
	}
	if cx.Dispatch(MoveCard.With(MoveArg{Card: id, Column: b.state.Columns[ci].ID, Index: at})) == nil {
		b.refocus(cx, id)
	}
}

// step moves a card by dc columns or di positions, keeping keyboard focus on it.
func (b *Board) step(cx *ui.Cx, id, dc, di int) error {
	c, i := b.state.locate(id)
	if c < 0 {
		return fmt.Errorf("no card %d", id)
	}
	nc, ni := c+dc, i+di
	if dc != 0 {
		if nc < 0 || nc >= len(b.state.Columns) {
			return nil // already at the edge
		}
		ni = min(i, len(b.state.Columns[nc].Cards))
	} else if ni < 0 || ni >= len(b.state.Columns[c].Cards) {
		return nil
	}
	refocus := cx.FocusedID() == b.cardPath(cx, c, id)
	if err := b.commit(func(s *State) error { return s.move(id, nc, ni) }); err != nil {
		return err
	}
	if refocus {
		b.refocus(cx, id)
	}
	return nil
}

func (b *Board) cardPath(cx *ui.Cx, col, id int) string {
	return cx.ID(fmt.Sprintf("board/%s/cards/%d", b.state.Columns[col].ID, id))
}

// cardRef never evicts a live Ref that a pending focus or scroll needs.
func (b *Board) cardRef(id int) *ui.Ref {
	if b.cardRefs == nil {
		b.cardRefs = map[int]*ui.Ref{}
	}
	r := b.cardRefs[id]
	if r == nil {
		if len(b.cardRefs) >= maxCardRefs {
			return nil
		}
		r = new(ui.Ref)
		b.cardRefs[id] = r
	}
	return r
}

func (b *Board) refocus(cx *ui.Cx, id int) {
	if c, _ := b.state.locate(id); c >= 0 {
		if r := b.cardRef(id); r != nil {
			r.Focus(cx)
		} else {
			cx.Focus(b.cardPath(cx, c, id))
		}
	}
}

func (b *Board) toggleDark(cx *ui.Cx) error {
	b.dark = !b.dark
	if b.dark {
		cx.App().SetTheme(ui.DarkTheme())
	} else {
		cx.App().SetTheme(ui.LightTheme())
	}
	return nil
}
