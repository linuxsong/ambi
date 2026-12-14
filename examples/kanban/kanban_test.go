package main

import (
	"encoding/json"
	"errors"
	"image"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

func open(t *testing.T, path string, every time.Duration) (*Board, *ui.Headless) {
	t.Helper()
	b, err := NewBoard(path, every)
	if err != nil {
		t.Fatal(err)
	}
	w := ui.NewHeadless(b, ui.HeadlessOptions{Width: 960, Height: 640})
	t.Cleanup(func() { w.Close(); b.Stop() })
	w.Run(b.setup)
	return b, w
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// titles lists the card labels of a column from the semantic tree.
func titles(w *ui.Headless, col string) string {
	prefix := "board/" + col + "/cards/"
	var out []string
	if n := w.Find("board/" + col + "/cards"); n != nil {
		n.Walk(func(n *ui.SemNode) {
			if rest, ok := strings.CutPrefix(n.ID, prefix); ok {
				if _, err := strconv.Atoi(rest); err == nil {
					out = append(out, n.Label)
				}
			}
		})
	}
	return strings.Join(out, "|")
}

func addCards(t *testing.T, w *ui.Headless, col string, names ...string) {
	t.Helper()
	must(t, w.Click("board/"+col+"/new"))
	for _, s := range names {
		w.Type(s)
		must(t, w.Press("enter"))
	}
}

func noErrors(t *testing.T, w *ui.Headless) {
	t.Helper()
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestAddEditDelete(t *testing.T) {
	b, w := open(t, "", 0)
	addCards(t, w, "todo", "Write spec", "Review")
	if w.Focused() != "board/todo/new" {
		t.Fatalf("focus after add = %q", w.Focused())
	}
	// Add with the icon button.
	must(t, w.Click("board/doing/new"))
	w.Type("Ship it")
	must(t, w.Click("board/doing/add"))
	if got := titles(w, "todo") + "/" + titles(w, "doing"); got != "Write spec|Review/Ship it" {
		t.Fatalf("cards = %q", got)
	}
	if b.drafts[1] != "" || w.Find("board/total").Label != "3 cards" {
		t.Fatalf("draft %q, total %q", b.drafts[1], w.Find("board/total").Label)
	}
	// An empty draft is invalid input: no card, no reported error.
	must(t, w.Click("board/done/add"))
	if titles(w, "done") != "" {
		t.Fatal("empty card added")
	}

	// Edit in the modal: clicking the card opens it with the title focused.
	must(t, w.Click("board/todo/cards/1"))
	if w.Find("board/editor") == nil || w.Focused() != "board/editor/body/title" {
		t.Fatalf("editor not open, focus %q", w.Focused())
	}
	must(t, w.Press("mod-a"))
	w.Type("Write the spec")
	must(t, w.Click("board/editor/body/desc"))
	w.Type("Line one")
	must(t, w.Press("enter")) // newline in a TextArea
	w.Type("Line two")
	must(t, w.Click("board/editor/confirm"))
	if w.Find("board/editor") != nil {
		t.Fatal("editor still open after save")
	}
	if c := b.state.Columns[0].Cards[0]; c.Title != "Write the spec" || c.Desc != "Line one\nLine two" {
		t.Fatalf("card = %+v", c)
	}
	if w.Focused() != "board/todo/cards/1" {
		t.Fatalf("focus after save = %q", w.Focused())
	}

	// Escape from the focused TextArea discards the edit; so does Cancel.
	must(t, w.Press("enter")) // Enter on the focused card opens the editor
	if w.Find("board/editor") == nil {
		t.Fatal("enter did not open the editor")
	}
	must(t, w.Click("board/editor/body/desc"))
	w.Type(" changed")
	must(t, w.Press("escape"))
	if w.Find("board/editor") != nil || b.state.Columns[0].Cards[0].Desc != "Line one\nLine two" {
		t.Fatalf("escape did not discard: open=%v desc=%q", w.Find("board/editor") != nil, b.state.Columns[0].Cards[0].Desc)
	}
	must(t, w.Click("board/todo/cards/2"))
	w.Type("xx")
	must(t, w.Click("board/editor/cancel"))
	if titles(w, "todo") != "Write the spec|Review" {
		t.Fatalf("cancel changed titles: %q", titles(w, "todo"))
	}

	// Delete asks first; Escape and Cancel keep the card.
	must(t, w.Click("board/todo/cards/2/delete"))
	if w.Find("board/confirm") == nil {
		t.Fatal("no confirmation")
	}
	must(t, w.Press("escape"))
	if w.Find("board/confirm") != nil || titles(w, "todo") != "Write the spec|Review" {
		t.Fatal("escape should cancel delete")
	}
	w.Focus("board/todo/cards/2")
	must(t, w.Press("delete")) // keyboard delete on a focused card
	must(t, w.Click("board/confirm/cancel"))
	must(t, w.Click("board/todo/cards/2/delete"))
	must(t, w.Click("board/confirm/confirm"))
	if titles(w, "todo") != "Write the spec" {
		t.Fatalf("after delete = %q", titles(w, "todo"))
	}
	noErrors(t, w)
}

// dragTo drags card src over dst and drops it at fraction fy of dst's height.
func dragTo(t *testing.T, w *ui.Headless, src, dst string, fy float32) {
	t.Helper()
	must(t, w.StartDrag(src))
	n := w.Find(dst)
	if n == nil {
		t.Fatalf("no %s", dst)
	}
	must(t, w.DragOverAt(dst, n.Bounds[2]/2, n.Bounds[3]*fy))
	w.Drop()
}

func TestDragAndDrop(t *testing.T) {
	b, w := open(t, "", 0)
	addCards(t, w, "todo", "A", "B", "C")
	addCards(t, w, "doing", "D")
	must(t, w.Press("escape"))
	both := func() string { return titles(w, "todo") + "/" + titles(w, "doing") + "/" + titles(w, "done") }

	// Within a column: the lower half of a card inserts after it, the upper half before it.
	dragTo(t, w, "board/todo/cards/1", "board/todo/cards/3", 0.75)
	if got := both(); got != "B|C|A/D/" {
		t.Fatalf("after drop below C = %q", got)
	}
	if w.Find("board/editor") != nil {
		t.Fatal("a drag must not activate the card")
	}
	if w.Focused() != "board/todo/cards/1" {
		t.Fatalf("focus after drop = %q", w.Focused())
	}
	dragTo(t, w, "board/todo/cards/3", "board/todo/cards/2", 0.25)
	if got := both(); got != "C|B|A/D/" {
		t.Fatalf("after drop above B = %q", got)
	}
	// Across columns, starting the drag on a button inside the card.
	dragTo(t, w, "board/todo/cards/2/delete", "board/doing/cards/4", 0.25)
	if got := both(); got != "C|A/B|D/" || w.Find("board/confirm") != nil {
		t.Fatalf("after cross drop = %q", got)
	}
	// The empty area of a column appends, also in an empty column.
	must(t, w.DragTo("board/todo/cards/3", "board/doing/cards/end"))
	must(t, w.DragTo("board/todo/cards/1", "board/done/cards/end"))
	if got := both(); got != "/B|D|C/A" {
		t.Fatalf("after drops on empty areas = %q", got)
	}
	// Dropping a card where it is changes nothing; there is no target.
	undo := len(b.history)
	must(t, w.DragTo("board/doing/cards/2", "board/doing/cards/2"))
	dragTo(t, w, "board/doing/cards/2", "board/doing/cards/4", 0.25)
	if got := both(); got != "/B|D|C/A" || len(b.history) != undo {
		t.Fatalf("no-op drops: %q, %d undo steps", got, len(b.history)-undo)
	}
	// Drops are undoable like any move.
	must(t, w.Press("mod-z"))
	if got := both(); got != "A/B|D|C/" {
		t.Fatalf("after undo = %q", got)
	}

	// Escape cancels a drag: nothing moves, nothing is clicked.
	must(t, w.StartDrag("board/doing/cards/4"))
	must(t, w.DragOver("board/todo/cards/end"))
	must(t, w.Press("escape"))
	w.Drop()
	if got := both(); got != "A/B|D|C/" || w.Find("board/editor") != nil || len(b.history) != undo-1 {
		t.Fatalf("after escape = %q", got)
	}
	noErrors(t, w)
}

// TestDragStyles checks the insertion indicator (DragOverStyle) in a
// screenshot taken mid-drag (styles are not part of the semantic tree).
func TestDragStyles(t *testing.T) {
	_, w := open(t, "", 0)
	addCards(t, w, "todo", "A", "B")
	must(t, w.Press("escape"))
	shot := func() *image.RGBA {
		t.Helper()
		img, err := w.Screenshot()
		noErrors(t, w)
		if gpu, ok := errors.AsType[*ui.GPUError](err); errors.Is(err, ui.ErrNoRenderer) &&
			(!ok || gpu.Stage == ui.GPUStageLibrary || gpu.Stage == ui.GPUStageAdapter || gpu.Stage == ui.GPUStageDevice) {
			t.Skip(err)
		}
		must(t, err)
		return img
	}
	// line counts accent-colored pixels in the row just below an element,
	// right of where the drag preview (which follows the pointer) lies.
	accent := ui.LightTheme().Accent
	line := func(img *image.RGBA, id string) int {
		r, n := w.Find(id).Bounds, 0
		for x := int(r[0] + r[2]/2 + 30); x < int(r[0]+r[2]-10); x++ {
			c := img.RGBAAt(x, int(r[1]+r[3]+4))
			if near(c.R, accent.R) && near(c.G, accent.G) && near(c.B, accent.B) {
				n++
			}
		}
		return n
	}
	before := shot()
	must(t, w.StartDrag("board/todo/cards/1"))
	h := w.Find("board/todo/cards/2").Bounds[3]
	must(t, w.DragOverAt("board/todo/cards/2", 20, h-4)) // lower half of the last card
	during := shot()
	if line(before, "board/todo/cards/2") != 0 || line(during, "board/todo/cards/2") < 30 {
		t.Fatalf("no insertion line below the last card: %d -> %d accent px",
			line(before, "board/todo/cards/2"), line(during, "board/todo/cards/2"))
	}
	if got := titles(w, "todo"); got != "A|B" {
		t.Fatalf("board changed mid-drag: %q", got)
	}
	w.Drop()
	if got := titles(w, "todo"); got != "B|A" {
		t.Fatalf("after drop = %q", got)
	}
	if n := line(shot(), "board/todo/cards/1"); n != 0 {
		t.Fatalf("insertion line stays after the drop: %d px", n)
	}
	noErrors(t, w)
}

func near(a uint8, b float32) bool { return math.Abs(float64(a)-float64(b*255)) < 8 }

func TestDragIntoScrolledColumn(t *testing.T) {
	_, w := open(t, "", 0)
	names := make([]string, 20)
	for i := range names {
		names[i] = "Card " + strconv.Itoa(i+1)
	}
	addCards(t, w, "todo", names...)
	addCards(t, w, "doing", "X")
	must(t, w.Press("escape"))
	// Adding scrolled each new card into view, so the column is at its end.
	view := w.Find("board/todo/cards").Bounds
	visible := func(id string) bool {
		r := w.Find(id).Bounds
		return r[1] >= view[1] && r[1]+r[3] <= view[1]+view[3]
	}
	if !visible("board/todo/cards/20") || visible("board/todo/cards/1") {
		t.Fatal("the last added card was not scrolled into view")
	}
	// Drop onto a card in the middle of the scrolled viewport.
	target := 0
	for id := 1; id <= 20; id++ {
		r := w.Find("board/todo/cards/" + strconv.Itoa(id)).Bounds
		if mid := r[1] + r[3]/2; mid > view[1]+view[3]*0.4 && mid < view[1]+view[3]*0.6 {
			target = id
			break
		}
	}
	if target == 0 {
		t.Fatal("no card in the middle of the viewport")
	}
	dragTo(t, w, "board/doing/cards/21", "board/todo/cards/"+strconv.Itoa(target), 0.25)
	got := strings.Split(titles(w, "todo"), "|")
	if i := slices.Index(got, "X"); i != target-1 || got[i+1] != "Card "+strconv.Itoa(target) {
		t.Fatalf("X at %d, want before card %d: %v", i, target, got)
	}
	noErrors(t, w)
}

func TestKeyboardMove(t *testing.T) {
	_, w := open(t, "", 0)
	addCards(t, w, "todo", "A", "B")
	w.Focus("board/todo/cards/1")
	must(t, w.Press("alt-down"))
	if titles(w, "todo") != "B|A" || w.Focused() != "board/todo/cards/1" {
		t.Fatalf("alt-down: %q focus %q", titles(w, "todo"), w.Focused())
	}
	must(t, w.Press("alt-right"))
	must(t, w.Press("alt-right"))
	if titles(w, "done") != "A" || w.Focused() != "board/done/cards/1" {
		t.Fatalf("alt-right x2: done %q focus %q", titles(w, "done"), w.Focused())
	}
	must(t, w.Press("alt-right")) // already at the edge: no-op
	must(t, w.Press("alt-left"))
	if titles(w, "doing") != "A" {
		t.Fatalf("alt-left: %q", titles(w, "doing"))
	}
	// Backspace asks to delete the focused card, like Delete.
	must(t, w.Press("backspace"))
	if w.Find("board/confirm") == nil {
		t.Fatal("backspace did not ask to delete")
	}
	must(t, w.Press("escape"))
	// Without a focused card the card shortcuts do nothing.
	w.Focus("board/dark")
	must(t, w.Press("alt-up"))
	must(t, w.Press("delete"))
	if titles(w, "todo")+"/"+titles(w, "doing") != "B/A" || w.Find("board/confirm") != nil {
		t.Fatalf("unfocused shortcuts acted: %q/%q", titles(w, "todo"), titles(w, "doing"))
	}
	// The chevron buttons on a card do the same.
	must(t, w.Click("board/doing/cards/1/left"))
	if titles(w, "todo") != "A|B" { // keeps its index (0)
		t.Fatalf("left button: %q", titles(w, "todo"))
	}
	if n := w.Find("board/todo/cards/1/left"); !n.Disabled {
		t.Fatal("left should be disabled in the first column")
	}
	noErrors(t, w)
}

func TestNarrowBoardScrollsAcrossColumns(t *testing.T) {
	_, w := open(t, "", 0)
	w.Resize(640, 400, 1)
	const last = "board/done/add"
	if x := w.Find(last).Bounds[0]; x < 640 {
		t.Fatalf("expected the last button offscreen initially, x = %v", x)
	}
	for _, col := range []string{"doing", "done", "todo"} {
		id := "board/" + col + "/add"
		w.Focus(id)
		if b := w.Find(id).Bounds; b[0] < 0 || b[0]+b[2] > 640 {
			t.Fatalf("focused %s outside narrow window: %v", id, b)
		}
		w.Focus("board/" + col + "/new")
		addCards(t, w, col, col)
		if got := titles(w, col); got != col {
			t.Fatalf("%s cards = %q", col, got)
		}
	}
	noErrors(t, w)
}

func TestHistoryLimit(t *testing.T) {
	b, err := NewBoard("", 0)
	must(t, err)
	add := func(s *State) error { s.add(0, "card"); return nil }
	for range maxHistory {
		must(t, b.commit(add))
	}
	if len(b.history) != maxHistory || b.history[0].NextID != 1 {
		t.Fatal("history evicted a snapshot before exceeding the limit")
	}
	if err := b.deleteCard(nil, b.state.NextID); err == nil || len(b.history) != maxHistory || b.history[0].NextID != 1 {
		t.Fatal("failed change evicted a snapshot")
	}
	must(t, b.commit(add))
	if len(b.history) != maxHistory || b.history[0].NextID != 2 {
		t.Fatal("overflow did not evict exactly the oldest snapshot")
	}
	for range maxHistory + 1 {
		must(t, b.undo(nil))
	}
	if len(b.history) != 0 || len(b.future) != maxHistory || b.state.NextID != 2 {
		t.Fatal("undo went past the oldest retained snapshot")
	}
	for range maxHistory {
		must(t, b.redo(nil))
	}
	if len(b.history) != maxHistory || len(b.future) != 0 || b.state.NextID != maxHistory+2 {
		t.Fatal("redo did not restore the bounded history")
	}
	must(t, b.undo(nil))
	must(t, b.commit(add))
	if len(b.future) != 0 || len(b.history) != maxHistory {
		t.Fatal("new branch retained redo snapshots")
	}
}

func TestCardRefLimit(t *testing.T) {
	b, err := NewBoard("", 0)
	must(t, err)
	for range maxCardRefs {
		b.state.add(0, "card")
	}
	w := ui.NewHeadless(b, ui.HeadlessOptions{Width: 960, Height: 640})
	defer w.Close()
	w.Run(b.setup)
	first := b.cardRefs[1]
	if len(b.cardRefs) != maxCardRefs || first == nil || b.cardRefs[maxCardRefs] == nil {
		t.Fatal("missing live references at the limit")
	}
	id := maxCardRefs + 1
	addCards(t, w, "todo", "overflow")
	if len(b.cardRefs) != maxCardRefs || b.cardRefs[id] != nil || b.cardRefs[1] != first {
		t.Fatal("overflow grew the cache or replaced a live reference")
	}
	path := "board/todo/cards/" + strconv.Itoa(id)
	view, card := w.Find("board/todo/cards").Bounds, w.Find(path).Bounds
	if card[1] < view[1] || card[1]+card[3] > view[1]+view[3] {
		t.Fatalf("uncached card not revealed: %v in %v", card, view)
	}
	w.Focus(path)
	must(t, w.Press("alt-right"))
	if got := w.Focused(); got != "board/doing/cards/"+strconv.Itoa(id) {
		t.Fatalf("focus after moving uncached card = %q", got)
	}
	must(t, w.Dispatch(DeleteCard.With(1)))
	if b.cardRefs[1] != nil || b.cardRefs[id] == nil || len(b.cardRefs) != maxCardRefs {
		t.Fatal("deleted card's slot was not reused")
	}
	must(t, w.Dispatch(Undo))
	if b.cardRefs[1] == nil || b.cardRefs[id] != nil {
		t.Fatal("undo did not restore references in board order")
	}
	must(t, w.Dispatch(Redo))
	if b.cardRefs[1] != nil || b.cardRefs[id] == nil {
		t.Fatal("redo retained a deleted reference")
	}
	noErrors(t, w)
}

func TestUndoRedo(t *testing.T) {
	b, w := open(t, "", 0)
	addCards(t, w, "todo", "A", "B")
	// mod-z in the focused field is text undo, not board undo.
	w.Type("draft")
	must(t, w.Press("mod-z"))
	if titles(w, "todo") != "A|B" {
		t.Fatalf("field mod-z changed the board: %q", titles(w, "todo"))
	}
	must(t, w.Press("escape")) // leave the field
	w.Focus("board/todo/cards/2")
	must(t, w.Press("alt-right"))
	must(t, w.Click("board/todo/cards/1/delete"))
	must(t, w.Click("board/confirm/confirm"))
	if titles(w, "todo")+"/"+titles(w, "doing") != "/B" {
		t.Fatalf("before undo: %q/%q", titles(w, "todo"), titles(w, "doing"))
	}
	must(t, w.Press("mod-z")) // undo delete (focus is on the root now)
	if titles(w, "todo") != "A" {
		t.Fatalf("undo delete: %q", titles(w, "todo"))
	}
	w.Focus("board/doing/cards/2")
	must(t, w.Press("mod-z")) // undo move, from a focused card
	if titles(w, "todo") != "A|B" || titles(w, "doing") != "" {
		t.Fatalf("undo move: %q/%q", titles(w, "todo"), titles(w, "doing"))
	}
	must(t, w.Press("mod-shift-z"))
	if titles(w, "doing") != "B" {
		t.Fatalf("redo: %q", titles(w, "doing"))
	}
	// An open dialog withholds board shortcuts and Agent invokes, so mod-z
	// cannot undo the board under it.
	must(t, w.Click("board/doing/cards/2"))
	w.Focus("board/editor/cancel")
	must(t, w.Press("mod-z"))
	c := w.Agent()
	_, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapMutate}})
	must(t, err)
	_, err = c.Invoke(agent.InvokeParams{Action: "kanban.undo"})
	if titles(w, "doing") != "B" || w.Find("board/editor") == nil || agent.ErrorCode(err) != agent.ErrDisabled {
		t.Fatalf("undo under the dialog: %q, agent %v", titles(w, "doing"), err)
	}
	must(t, w.Press("escape"))
	must(t, w.Click("board/undo"))
	must(t, w.Click("board/undo"))
	must(t, w.Click("board/undo"))
	if titles(w, "todo") != "" || !w.Find("board/undo").Disabled {
		t.Fatalf("undo all: %q", titles(w, "todo"))
	}
	if len(b.future) != 4 {
		t.Fatalf("redo stack = %d", len(b.future))
	}
	if len(b.cardRefs) != 0 {
		t.Fatalf("undo all left %d card references", len(b.cardRefs))
	}
	noErrors(t, w)
}

func TestPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	_, w := open(t, path, 0)
	addCards(t, w, "todo", "Persist me", "Other")
	must(t, w.Click("board/todo/cards/1"))
	must(t, w.Click("board/editor/body/desc"))
	w.Type("with notes")
	must(t, w.Press("mod-enter")) // TextArea submit = save
	w.Focus("board/todo/cards/2")
	must(t, w.Press("alt-right"))
	if got := w.Find("board/status").Label; got != "4 unsaved changes" {
		t.Fatalf("status = %q", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file written before sync")
	}
	must(t, w.Press("mod-s"))
	if got := w.Find("board/status").Label; !strings.HasPrefix(got, "Synced at ") {
		t.Fatalf("status = %q", got)
	}
	again, err := NewBoard(path, 0)
	must(t, err)
	want := State{NextID: 3, Columns: []Column{
		{ID: "todo", Title: "Todo", Cards: []Card{{ID: 1, Title: "Persist me", Desc: "with notes"}}},
		{ID: "doing", Title: "Doing", Cards: []Card{{ID: 2, Title: "Other"}}},
		{ID: "done", Title: "Done"},
	}}
	gotJSON, _ := json.Marshal(again.state)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("reloaded\n%s\nwant\n%s", gotJSON, wantJSON)
	}
	// A reloaded board renders the same cards and continues IDs.
	w2 := ui.NewHeadless(again, ui.HeadlessOptions{Width: 960, Height: 640})
	defer w2.Close()
	if titles(w2, "doing") != "Other" {
		t.Fatalf("reloaded doing = %q", titles(w2, "doing"))
	}
	addCards(t, w2, "done", "Third")
	if again.state.Columns[2].Cards[0].ID != 3 {
		t.Fatalf("next id = %d", again.state.Columns[2].Cards[0].ID)
	}
	noErrors(t, w)
}

func TestSyncFailureAndRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	b, w := open(t, path, 0)
	addCards(t, w, "todo", "Retry me")
	// Block the temporary file even when running with elevated permissions.
	must(t, os.Mkdir(path+".tmp", 0o755))
	err := w.Dispatch(SyncNow)
	if err == nil || b.dirty != 1 || b.syncs != 0 {
		t.Fatalf("sync error = %v, dirty = %d, syncs = %d", err, b.dirty, b.syncs)
	}
	if got := w.Find("board/status").Label; got != "Sync failed: "+err.Error() {
		t.Fatalf("status = %q", got)
	}
	must(t, os.Remove(path+".tmp"))
	must(t, w.Dispatch(SyncNow))
	if b.dirty != 0 || !strings.HasPrefix(w.Find("board/status").Label, "Synced at ") {
		t.Fatalf("retry: dirty = %d, status = %q", b.dirty, b.status())
	}
	noErrors(t, w)
}

func TestQuitFlushesPendingChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	b, w := open(t, path, 0)
	addCards(t, w, "todo", "First")
	must(t, w.Dispatch(SyncNow))
	addCards(t, w, "todo", "After sync")
	if !w.RequestQuit() {
		t.Fatal("quit was refused")
	}
	select {
	case <-b.stop:
	default:
		t.Fatal("sync loop not stopped on quit")
	}
	s, err := loadState(path)
	must(t, err)
	if cards := s.Columns[0].Cards; len(cards) != 2 || cards[1].Title != "After sync" {
		t.Fatalf("saved cards = %+v", cards)
	}
	noErrors(t, w)
}

func TestBackgroundSync(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	_, w := open(t, path, 5*time.Millisecond)
	addCards(t, w, "todo", "Synced")
	deadline := time.Now().Add(5 * time.Second)
	for !strings.HasPrefix(w.Find("board/status").Label, "Synced at ") {
		if time.Now().After(deadline) {
			t.Fatalf("status = %q", w.Find("board/status").Label)
		}
		time.Sleep(5 * time.Millisecond)
		w.Settle()
	}
	s, err := loadState(path)
	must(t, err)
	if len(s.Columns[0].Cards) != 1 || s.Columns[0].Cards[0].Title != "Synced" {
		t.Fatalf("file = %+v", s)
	}
	noErrors(t, w)
}

func TestSyncUpdateDirect(t *testing.T) {
	b, w := open(t, "", 0)
	addCards(t, w, "todo", "x")
	// Drive the same goroutine -> UI path the ticker uses, with a fixed clock.
	done := make(chan struct{})
	go b.handle.Update(func(cx *ui.Cx) {
		b.now = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
		b.sync()
		close(done)
	})
	<-done
	w.Settle()
	if got := w.Find("board/status").Label; got != "Synced at 03:04:05" {
		t.Fatalf("status = %q", got)
	}
}

func TestDarkModeAndLongColumns(t *testing.T) {
	b, w := open(t, "", 0)
	must(t, w.Click("board/dark"))
	if !b.dark || !*w.Find("board/dark").Checked {
		t.Fatal("dark mode not on")
	}
	must(t, w.Press("mod-shift-d"))
	if b.dark {
		t.Fatal("shortcut did not toggle dark mode")
	}
	// Many cards: the column scrolls on its own instead of growing the window.
	names := make([]string, 20)
	for i := range names {
		names[i] = "Card " + strconv.Itoa(i+1)
	}
	addCards(t, w, "todo", names...)
	col, cards := w.Find("board/todo"), w.Find("board/todo/cards")
	if bottom := col.Bounds[1] + col.Bounds[3]; bottom > 640 {
		t.Fatalf("column overflows the window: bottom %v", bottom)
	}
	if cards.Role != "scrollarea" {
		t.Fatalf("cards role = %q", cards.Role)
	}
	must(t, w.Press("escape"))
	top := w.Find("board/todo/cards/1").Bounds[1]
	doingTop := w.Find("board/doing/new").Bounds[1]
	must(t, w.Scroll("board/todo/cards", 400))
	if got := w.Find("board/todo/cards/1").Bounds[1]; got >= top {
		t.Fatalf("todo did not scroll: %v -> %v", top, got)
	}
	if got := w.Find("board/doing/new").Bounds[1]; got != doingTop {
		t.Fatalf("doing moved: %v -> %v", doingTop, got)
	}
	noErrors(t, w)
}

func TestAgent(t *testing.T) {
	b, w := open(t, "", 0)
	c := w.Agent()
	hello, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapMutate}})
	must(t, err)
	var names []string
	for _, a := range hello.Actions {
		names = append(names, a.Name)
	}
	for _, want := range []string{"kanban.add", "kanban.move", "kanban.move_left", "kanban.undo", "kanban.edit"} {
		if !slices.Contains(names, want) {
			t.Fatalf("action %s missing from %v", want, names)
		}
	}
	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "board/todo/new", Op: agent.OpSetValue, Value: json.RawMessage(`"From agent"`)})
	must(t, err)
	_, err = c.Invoke(agent.InvokeParams{Action: "kanban.add", Arg: json.RawMessage(`"todo"`), RequestID: "a1"})
	must(t, err)
	_, err = c.Invoke(agent.InvokeParams{Action: "kanban.add", Arg: json.RawMessage(`"todo"`), RequestID: "a1"}) // replay
	must(t, err)
	if titles(w, "todo") != "From agent" {
		t.Fatalf("todo = %q", titles(w, "todo"))
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "kanban.move", Arg: json.RawMessage(`{"card":1,"column":"done","index":0}`)})
	must(t, err)
	_, err = c.Invoke(agent.InvokeParams{Action: "kanban.move_left", Arg: json.RawMessage(`1`)})
	must(t, err)
	if titles(w, "doing") != "From agent" {
		t.Fatalf("doing = %q", titles(w, "doing"))
	}
	// Edit through the modal.
	_, err = c.Invoke(agent.InvokeParams{Action: "kanban.edit", Arg: json.RawMessage(`1`)})
	must(t, err)
	obs, err = c.Observe(agent.ObserveParams{Root: "board/editor"})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "board/editor/body/desc", Op: agent.OpSetValue, Value: json.RawMessage(`"Agent notes"`)})
	must(t, err)
	_, err = c.Invoke(agent.InvokeParams{Action: "kanban.save_edit"})
	must(t, err)
	if b.state.Columns[1].Cards[0].Desc != "Agent notes" {
		t.Fatalf("desc = %q", b.state.Columns[1].Cards[0].Desc)
	}
	// Errors surface as failed.
	_, err = c.Invoke(agent.InvokeParams{Action: "kanban.move_up", Arg: json.RawMessage(`99`)})
	if agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("expected failed, got %v", err)
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "kanban.undo"})
	must(t, err)
	if b.state.Columns[1].Cards[0].Desc != "" {
		t.Fatal("undo via agent failed")
	}
	_, err = c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 1000})
	must(t, err)
}

// Cards glide when moved, also to another column, and fade in and out,
// without changing what tests and Agents see.
func TestCardsAnimate(t *testing.T) {
	b, err := NewBoard("", 0)
	if err != nil {
		t.Fatal(err)
	}
	w := ui.NewHeadless(b, ui.HeadlessOptions{Width: 960, Height: 640, ManualClock: true})
	t.Cleanup(func() { w.Close(); b.Stop() })
	w.Run(b.setup)
	addCards(t, w, "todo", "A", "B", "C")
	if !w.Animating() {
		t.Fatal("added card does not animate in")
	}
	w.Advance(time.Second)
	for _, step := range []func(){
		func() { must(t, w.Click("board/todo/cards/1/right")) },
		func() { w.Focus("board/todo/cards/3"); must(t, w.Press("alt-up")) },
		func() { must(t, w.Click("board/todo/cards/2/delete")); must(t, w.Click("board/confirm/confirm")) },
	} {
		step()
		w.HoverAt(1, 1) // Keep the manual clock on card motion, away from tooltip anchors.
		rev := w.Rev()
		if !w.Animating() {
			t.Fatalf("not animating after a change (todo %q, doing %q)", titles(w, "todo"), titles(w, "doing"))
		}
		w.Advance(2 * time.Second)
		if w.Animating() || w.Rev() != rev {
			t.Fatalf("animating %v, rev %d -> %d", w.Animating(), rev, w.Rev())
		}
	}
	if titles(w, "todo") != "C" || titles(w, "doing") != "A" {
		t.Fatalf("todo %q doing %q", titles(w, "todo"), titles(w, "doing"))
	}
	noErrors(t, w)
}
