//go:build linux && !android && (amd64 || arm64)

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/inputinject"
)

// TestTodoTypingInWindow types into the real window through the X server
// (XIM key events -> ui text field), then submits with Return.
func TestTodoTypingInWindow(t *testing.T) {
	a := start(t, "examples/todo", "-file", "")
	a.hello(t)
	x := a.injector(t)
	x.SetKeyGap(15 * time.Millisecond)
	// The private X server has no window manager: give the window the
	// focus directly (other tests may have changed it).
	mustInject(t, x.Activate())
	obs := a.observe(t)
	if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "todo/new", Op: agent.OpFocus}); err != nil {
		t.Fatal(err)
	}
	a.observe(t)
	want := os.Getenv("AMBI_XTEST_TEXT")
	if want == "" {
		want = "Typed via XTest aaa bbb"
	}
	mustInject(t, x.Text(want))
	mustInject(t, x.Key(inputinject.KeyReturn, 0))
	deadline := time.Now().Add(15 * time.Second)
	for {
		obs = a.observe(t)
		if n := obs.Tree.Find("todo/items/1/done"); n != nil {
			if n.Label != want {
				t.Fatalf("item label %q", n.Label)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("typed item never appeared; input value %q", obs.Tree.Find("todo/new").Value)
		}
		time.Sleep(100 * time.Millisecond)
	}
	a.shot(t, "todo-typed")
}

// TestTodoMenuInWindow uses XTest to choose Tasks menu and submenu items
// with the pointer and keyboard and checks the resulting filter state.
func TestTodoMenuInWindow(t *testing.T) {
	file := filepath.Join(t.TempDir(), "todos.json")
	if err := os.WriteFile(file, []byte(`[{"id":1,"title":"First task","done":false}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := start(t, "examples/todo", "-file", file)
	a.hello(t)
	x := a.injector(t)
	x.SetKeyGap(15 * time.Millisecond)
	obs := a.observe(t)
	const tasksID = "menubar/menu0"
	const completeID = tasksID + "/menu/item1"
	const showID = tasksID + "/menu/show"
	const submenu = showID + "/menu/filter/"
	waitForItem := func(id string, present bool, after string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for (obs.Tree.Find(id) != nil) != present {
			ms := int(time.Until(deadline).Milliseconds())
			if ms <= 0 {
				t.Fatalf("%q presence did not become %t after %s", id, present, after)
			}
			if _, err := a.c.Wait(agent.WaitParams{AfterRev: obs.Rev, Idle: true, TimeoutMS: ms}); err != nil {
				t.Fatalf("waiting for %q presence=%t after %s: %v", id, present, after, err)
			}
			obs = a.observe(t)
		}
	}
	tasks := obs.Tree.Find(tasksID)
	if tasks == nil || tasks.Label != "Tasks" {
		t.Fatal("Tasks menu title missing")
	}
	// The private X server has no window manager or decorations.
	mustInject(t, x.Activate())
	clickNode(t, x, tasks)
	waitForItem(completeID, true, "clicking Tasks")
	complete := obs.Tree.Find(completeID)
	if complete.Label != "Mark All Complete" {
		t.Fatalf("menu item label = %q", complete.Label)
	}
	clickNode(t, x, complete)
	waitForItem(completeID, false, "selecting Mark All Complete")
	if task := obs.Tree.Find("todo/items/1/done"); task == nil || task.Checked == nil || !*task.Checked {
		t.Fatal("selecting Mark All Complete did not complete the task")
	}
	mustInject(t, x.Key(inputinject.KeyF10, 0)) // F10
	waitForItem(completeID, true, "pressing F10")
	clickNode(t, x, obs.Tree.Find(showID))
	waitForItem(submenu+"all", true, "clicking Show")
	if all := obs.Tree.Find(submenu + "all"); all == nil || all.Role != "menuitemradio" || all.Checked == nil || !*all.Checked {
		t.Fatalf("initial All filter = %+v", all)
	}
	clickNode(t, x, obs.Tree.Find(submenu+"active"))
	waitForItem(completeID, false, "selecting Active")
	if task := obs.Tree.Find("todo/items/1/done"); task != nil {
		t.Fatal("selecting Active did not hide the completed task")
	}

	mustInject(t, x.Key(inputinject.KeyF10, 0)) // F10
	waitForItem(completeID, true, "reopening Tasks")
	mustInject(t, x.Key(inputinject.KeyDown, 0))  // Down to Mark All Complete
	mustInject(t, x.Key(inputinject.KeyDown, 0))  // Down to Show
	mustInject(t, x.Key(inputinject.KeyRight, 0)) // Right
	waitForItem(submenu+"active", true, "opening Show with Right")
	if active := obs.Tree.Find(submenu + "active"); active == nil || active.Role != "menuitemradio" || active.Checked == nil || !*active.Checked {
		t.Fatalf("updated Active filter = %+v", active)
	}
	mustInject(t, x.Key(inputinject.KeyLeft, 0)) // Left
	waitForItem(submenu+"active", false, "closing Show with Left")
	mustInject(t, x.Key(inputinject.KeyRight, 0)) // Right
	waitForItem(submenu+"all", true, "reopening Show")
	mustInject(t, x.Key(inputinject.KeyEnd, 0))    // End to Completed
	mustInject(t, x.Key(inputinject.KeyReturn, 0)) // Return
	waitForItem(completeID, false, "selecting Completed")
	if task := obs.Tree.Find("todo/items/1/done"); task == nil {
		t.Fatal("selecting Completed did not show the completed task")
	}
}

// TestKanbanDragInWindow drags a card to another column with real X pointer
// events (the window sits at the root origin without a window manager).
func TestKanbanDragInWindow(t *testing.T) {
	a := start(t, "examples/kanban", "-file", "", "-sync", "0")
	a.hello(t)
	x := a.injector(t)
	obs := a.observe(t)
	for _, title := range []string{"First", "Second"} {
		v, _ := json.Marshal(title)
		if _, err := a.c.Act(agent.ActParams{Rev: obs.Rev, Target: "board/todo/new", Op: agent.OpSetValue, Value: v}); err != nil {
			t.Fatal(err)
		}
		arg, _ := json.Marshal("todo")
		if _, err := a.c.Invoke(agent.InvokeParams{Action: "kanban.add", Arg: arg}); err != nil {
			t.Fatal(err)
		}
		obs = a.observe(t)
	}
	card, end := obs.Tree.Find("board/todo/cards/1"), obs.Tree.Find("board/doing/cards/end")
	if card == nil || end == nil {
		t.Fatal("card or drop zone missing")
	}
	x0, y0 := center(card)
	x1, y1 := center(end)
	mustInject(t, x.Drag(x0, y0, x1, y1, 10, 30*time.Millisecond))
	deadline := time.Now().Add(10 * time.Second)
	for {
		obs = a.observe(t)
		if obs.Tree.Find("board/doing/cards/1") != nil && obs.Tree.Find("board/todo/cards/1") == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("card was not moved by the drag")
		}
		time.Sleep(100 * time.Millisecond)
	}
	a.shot(t, "kanban-dragged")
}
