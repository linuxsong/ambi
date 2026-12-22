package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func TestPrintTree(t *testing.T) {
	on := true
	low, high := 0.0, 2.5
	tree := &agent.Node{Role: "window", Children: []*agent.Node{
		{ID: "todo/new", Role: "textfield", Label: "What?", Value: "milk", Focused: true, Actions: []string{"focus", "set_value"}},
		{ID: "todo/search", Role: "searchbox", Label: "Find tasks", Placeholder: "Search", Expanded: &on, HasPopup: "listbox", Options: []string{}, Actions: []string{"focus", "set_value"}},
		{ID: "todo/menu", Role: "button", Label: "More", HasPopup: "menu", Options: []string{"One", "Two"}},
		{ID: "todo/month", Role: "spinbutton", Value: "11", ValueText: "November"},
		{ID: "photos", Role: "grid", RowCount: new(1), ColumnCount: new(3), Count: new(2), Children: []*agent.Node{
			{Role: "row", RowIndex: new(0), Children: []*agent.Node{
				{ID: "photos/b", Role: "gridcell", Index: new(1), RowIndex: new(0), ColumnIndex: new(1)},
			}},
		}},
		{ID: "todo/items/1/done", Role: "checkbox", Label: "milk", Checked: &on},
		{ID: "todo/zoom", Role: "slider", Value: "1.5", Min: &low, Max: &high},
		{ID: "todo/split/divider", Role: "separator", Value: "80", Min: &low},
	}}
	var b bytes.Buffer
	printTree(&b, tree, 0)
	want := `window
  textfield #todo/new "What?" value="milk" focused [focus set_value]
  searchbox #todo/search "Find tasks" placeholder="Search" expanded=true has_popup="listbox" options=[] [focus set_value]
  button #todo/menu "More" has_popup="menu" options=["One" "Two"]
  spinbutton #todo/month value="11" value_text="November"
  grid #photos count=2 row_count=1 column_count=3
    row row_index=0
      gridcell #photos/b index=1 row_index=0 column_index=1
  checkbox #todo/items/1/done "milk" checked=true
  slider #todo/zoom value="1.5" range=0..2.5
  separator #todo/split/divider value="80" range=0..
`
	if b.String() != want {
		t.Fatalf("got:\n%s", b.String())
	}
	_ = strings.TrimSpace
}

// -exec runs its command through the system shell, quotes as typed.
func TestShellCommand(t *testing.T) {
	want := "a b"
	if runtime.GOOS == "windows" {
		want = `"a b"` // cmd.exe's echo keeps the quotes
	}
	out, err := shellCommand(`echo "a b"`).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRejectBeforeExec(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{
		nil, {"unknown"}, {"windows", "extra"}, {"tree", "extra"}, {"observe", "extra"}, {"wait", "extra"},
		{"act", "id"}, {"act", "id", "unknown"}, {"act", "id", "set_value"}, {"act", "id", "set_value", "null"},
		{"act", "id", "toggle", "{"}, {"invoke"}, {"invoke", "action", "{"}, {"invoke", "action", "", "id", "extra"},
		{"screenshot"}, {"screenshot", ""}, {"screenshot", "one", "two"},
	} {
		if err := execute("", "echo started > started", agent.CapRead, options{timeout: time.Second}, args); err == nil {
			t.Errorf("accepted %q", args)
		}
		if _, err := os.Stat("started"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected child process for %q: %v", args, err)
		}
	}
	for _, args := range [][]string{{"act", "id", "set_value", `""`}, {"invoke", "action", "", "id"}} {
		if err := validateCommand(args); err != nil {
			t.Errorf("rejected %q: %v", args, err)
		}
	}
}

// fakeApp answers wait and observe like an app whose background load is
// still running, and records the wait requests.
func fakeApp(t *testing.T) (*agent.Client, chan agent.WaitParams) {
	t.Helper()
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	t.Cleanup(func() { cw.Close(); sw.Close() })
	waits := make(chan agent.WaitParams, 4)
	go func() {
		enc := json.NewEncoder(sw)
		sc := bufio.NewScanner(sr)
		for sc.Scan() {
			var req agent.Request
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				return
			}
			var res any
			switch req.Method {
			case "wait":
				var p agent.WaitParams
				json.Unmarshal(req.Params, &p)
				waits <- p
				if p.Idle {
					enc.Encode(agent.Response{ID: req.ID, Error: &agent.Error{Code: agent.ErrTimeout, Message: "1 background task(s) still running"}})
					continue
				}
				res = agent.WaitResult{Rev: 3}
			case "windows":
				res = agent.WindowsResult{Windows: []agent.WindowInfo{
					{ID: "w1", Title: "Main"},
					{ID: "w2", Title: "Tray", Kind: agent.WindowKindTrayPanel, Hidden: true},
				}}
			case "observe":
				res = agent.ObserveResult{Window: "w1", Rev: 3, Busy: true, Tasks: 1, Tree: &agent.Node{Role: "window"}}
			}
			raw, _ := json.Marshal(res)
			enc.Encode(agent.Response{ID: req.ID, Result: raw})
		}
	}()
	return agent.NewClient(cr, cw), waits
}

func TestWindowsCommand(t *testing.T) {
	c, _ := fakeApp(t)
	defer c.Close()
	out := captureStdout(t, func() {
		if err := run(t.Context(), c, options{timeout: time.Second}, []string{"windows"}); err != nil {
			t.Fatal(err)
		}
	})
	want := "w1 \"Main\"\nw2 \"Tray\" [tray_panel hidden]\n"
	if out != want {
		t.Fatalf("windows output:\n%q\nwant:\n%q", out, want)
	}
}

// tree and observe wait for a stable UI, not for background tasks, and
// show that the app is busy; -wait-tasks and the wait command wait for the
// tasks.
func TestSettleDoesNotWaitForTasks(t *testing.T) {
	c, waits := fakeApp(t)
	out := captureStdout(t, func() {
		if err := run(t.Context(), c, options{timeout: 2 * time.Second}, []string{"tree"}); err != nil {
			t.Fatal(err)
		}
	})
	if p := <-waits; !p.Stable || p.Idle || p.TimeoutMS != 2000 {
		t.Fatalf("tree waited with %+v", p)
	}
	if !strings.Contains(out, "busy (1 background task(s) running)") {
		t.Fatalf("tree output %q", out)
	}
	err := run(t.Context(), c, options{timeout: time.Second, waitTasks: true}, []string{"observe"})
	if p := <-waits; !p.Idle || agent.ErrorCode(err) != agent.ErrTimeout || !strings.Contains(err.Error(), "background task") {
		t.Fatalf("observe -wait-tasks: wait %+v err %v", p, err)
	}
	err = run(t.Context(), c, options{timeout: time.Second}, []string{"wait"})
	if p := <-waits; !p.Idle || err == nil {
		t.Fatalf("wait: wait %+v err %v", p, err)
	}
}

func TestTimeoutMillis(t *testing.T) {
	maxWant := int(min(uint64(9223372036855), uint64(math.MaxInt)))
	for _, tc := range []struct {
		name string
		d    time.Duration
		want int
	}{
		{"zero", 0, 0},
		{"negative", -time.Second, 0},
		{"one_ns", 1, 1},
		{"half_ms", 500 * time.Microsecond, 1},
		{"one_ms", time.Millisecond, 1},
		{"one_and_half_ms", 1500 * time.Microsecond, 2},
		{"max_duration", math.MaxInt64, maxWant},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := timeoutMillis(tc.d); got != tc.want {
				t.Fatalf("timeoutMillis(%v) = %d, want %d", tc.d, got, tc.want)
			}
		})
	}
}

func TestSubMillisecondWaitTimeout(t *testing.T) {
	c, waits := fakeApp(t)
	defer c.Close()
	_ = captureStdout(t, func() {
		if err := run(t.Context(), c, options{timeout: 500 * time.Microsecond}, []string{"tree"}); err != nil {
			t.Fatal(err)
		}
	})
	if p := <-waits; !p.Stable || p.Idle || p.TimeoutMS != 1 {
		t.Fatalf("tree wait params = %+v, want Stable=true Idle=false TimeoutMS=1", p)
	}
	err := run(t.Context(), c, options{timeout: 500 * time.Microsecond}, []string{"wait"})
	if p := <-waits; !p.Idle || p.TimeoutMS != 1 || err == nil {
		t.Fatalf("wait params = %+v err=%v, want Idle=true TimeoutMS=1 and timeout error", p, err)
	}
}

func TestDefaultWindowBoundAfterObserve(t *testing.T) {
	for _, command := range []string{"act", "screenshot"} {
		t.Run(command, func(t *testing.T) {
			cr, sw := io.Pipe()
			sr, cw := io.Pipe()
			c := agent.NewClient(cr, cw)
			defer c.Close()
			defer sr.Close()
			defer sw.Close()
			// Both windows have the same revision and target. After observe,
			// A closes and the server would resolve an empty ID to B.
			go func() {
				defer sw.Close()
				dec, enc := json.NewDecoder(sr), json.NewEncoder(sw)
				for _, method := range []string{"wait", "observe", command} {
					var req agent.Request
					if err := dec.Decode(&req); err != nil || req.Method != method {
						t.Errorf("request = %+v, %v, want %s", req, err, method)
						return
					}
					resp := agent.Response{ID: req.ID}
					switch method {
					case "wait":
						resp.Result = json.RawMessage(`{"rev":7}`)
					case "observe":
						resp.Result = json.RawMessage(`{"window":"A","rev":7,"tree":{"id":"save"}}`)
					default:
						var p agent.ActParams
						if err := json.Unmarshal(req.Params, &p); err != nil {
							t.Error(err)
							return
						}
						if command == "act" && (p.Rev != 7 || p.Target != "save") {
							t.Errorf("act = %+v", p)
						}
						if p.Window == "A" {
							resp.Error = &agent.Error{Code: agent.ErrNotFound, Message: "A closed"}
						} else {
							t.Errorf("%s would target B with window %q", method, p.Window)
							resp.Result = json.RawMessage(`{"ok":true,"rev":7}`)
						}
					}
					if enc.Encode(resp) != nil {
						return
					}
				}
			}()
			args := []string{"act", "save", agent.OpActivate}
			if command == "screenshot" {
				args = []string{command, t.TempDir() + "/shot.png"}
			}
			if err := run(t.Context(), c, options{timeout: time.Second}, args); agent.ErrorCode(err) != agent.ErrNotFound {
				t.Fatalf("closed window: %v, want not_found", err)
			}
		})
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	fn()
	w.Close()
	data, _ := io.ReadAll(r)
	return string(data)
}
