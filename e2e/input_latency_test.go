package e2e

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

// latencyDriver sends system input to the window, so every event carries a
// native timestamp. Its implementation uses the shared injection driver
// (internal/inputinject).
type latencyDriver interface {
	move(n *agent.Node)
	click(n *agent.Node)
	wheelDown(n *agent.Node)
	text(s string)
	enter()
}

// TestInputLatencyInWindow drives a metrics build of examples/todo with
// system input and checks the input latency columns of its frames.csv
// (D1166-D1169): pointer moves, wheel turns and typing are continuous, a
// click and Return discrete, and every input starts at its native event
// time. With AMBI_E2E_PROFILE set, the profile is kept there for
// profile-summary.
func TestInputLatencyInWindow(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	bin := buildMetrics(t, "examples/todo")
	items := make([]map[string]any, 30)
	for i := range items {
		items[i] = map[string]any{"id": i + 1, "title": fmt.Sprintf("Task %d", i+1), "done": false}
	}
	data, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "todos.json")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	profile := os.Getenv("AMBI_E2E_PROFILE")
	if profile == "" {
		profile = t.TempDir()
	}
	cmd := exec.Command(bin, "-file", file)
	cmd.Env = append(os.Environ(), "AMBI_AGENT=stdio", "AMBI_PROFILE="+profile)
	a := launch(t, cmd)
	a.hello(t)
	d := openLatencyDriver(t, a)
	obs := a.observe(t)
	find := func(id string) *agent.Node {
		t.Helper()
		n := obs.Tree.Find(id)
		if n == nil {
			t.Fatalf("%s is missing", id)
		}
		return n
	}

	// Continuous: hover over successive buttons, then scroll the list. On
	// macOS hovering warps the real cursor, so it needs AMBI_INJECT_CURSOR=1;
	// the wheel and typing still give continuous samples without it.
	if cursorAllowed() {
		for i := 1; i <= 6; i++ {
			d.move(find(fmt.Sprintf("todo/items/%d/edit", i)))
			time.Sleep(40 * time.Millisecond)
		}
	} else {
		t.Log("hovers skipped: set AMBI_INJECT_CURSOR=1 to move the real cursor")
	}
	list := find("todo/items")
	for range 4 {
		d.wheelDown(list)
		time.Sleep(60 * time.Millisecond)
	}
	// Discrete: click the new task field; continuous: type; discrete: Return.
	d.click(find("todo/new"))
	time.Sleep(100 * time.Millisecond)
	d.text("abc")
	d.enter()
	// The list is virtual and scrolled, so the new row need not be in the
	// tree; the count shows that Return added it.
	deadline := time.Now().Add(10 * time.Second)
	for obs = a.observe(t); find("todo/count").Label != "31 items left"; obs = a.observe(t) {
		if time.Now().After(deadline) {
			t.Fatalf("Return did not add the typed task; count %q, field value %q", find("todo/count").Label, find("todo/new").Value)
		}
		time.Sleep(50 * time.Millisecond)
	}

	var r latencyRun
	deadline = time.Now().Add(10 * time.Second)
	for {
		r = readLatencyRun(t, profile, a.cmd.Process.Pid)
		if len(r.continuous) > 0 && len(r.discrete) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("frames.csv has %d continuous and %d discrete samples, want at least 1 and 2", len(r.continuous), len(r.discrete))
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Logf("%s: %d inputs in %d frames; continuous %s; discrete %s; continuous to screen %s; discrete to screen %s",
		r.dir, r.events, r.frames, describe(r.continuous), describe(r.discrete), describe(r.continuousGlass), describe(r.discreteGlass))
	for name, values := range map[string][]float64{
		"input_continuous_ms": r.continuous, "input_discrete_ms": r.discrete,
		"input_continuous_glass_ms": r.continuousGlass, "input_discrete_glass_ms": r.discreteGlass,
	} {
		for _, v := range values {
			if !(v > 0 && v < 1000) {
				t.Errorf("%s = %v, want within (0, 1000)", name, v)
			}
		}
	}
	if r.fallbacks != 0 {
		t.Errorf("%d inputs started at dispatch on %s, want every one at its native event time", r.fallbacks, runtime.GOOS)
	}
}

// latencyRun holds the input latency columns of one frames.csv.
type latencyRun struct {
	dir                                                  string
	frames, events, fallbacks                            int
	continuous, discrete, continuousGlass, discreteGlass []float64
}

// readLatencyRun reads the frames.csv that process pid has flushed so far;
// before the first flush the result is empty.
func readLatencyRun(t *testing.T, parent string, pid int) latencyRun {
	t.Helper()
	dirs, _ := filepath.Glob(filepath.Join(parent, fmt.Sprintf("*-%d", pid)))
	if len(dirs) == 0 {
		return latencyRun{}
	}
	if len(dirs) != 1 {
		t.Fatalf("profile directories of process %d in %s: %v", pid, parent, dirs)
	}
	r := latencyRun{dir: dirs[0]}
	f, err := os.Open(filepath.Join(r.dir, "frames.csv"))
	if os.IsNotExist(err) {
		return r
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cr := csv.NewReader(f)
	cr.FieldsPerRecord = -1
	rows, err := cr.ReadAll()
	if err != nil {
		t.Fatalf("frames.csv: %v", err)
	}
	if len(rows) == 0 {
		return r // not flushed yet
	}
	col := func(name string) int {
		i := slices.Index(rows[0], name)
		if i < 0 {
			t.Fatalf("frames.csv has no %s column: %v", name, rows[0])
		}
		return i
	}
	events, fallbacks := col("input_events"), col("input_fallbacks")
	series := []struct {
		at  int
		dst *[]float64
	}{
		{col("input_continuous_ms"), &r.continuous},
		{col("input_discrete_ms"), &r.discrete},
		{col("input_continuous_glass_ms"), &r.continuousGlass},
		{col("input_discrete_glass_ms"), &r.discreteGlass},
	}
	for _, row := range rows[1:] {
		if len(row) != len(rows[0]) {
			continue // the row being written
		}
		n, _ := strconv.Atoi(row[events])
		if n == 0 {
			continue
		}
		fb, _ := strconv.Atoi(row[fallbacks])
		r.frames++
		r.events += n
		r.fallbacks += fb
		for _, s := range series {
			if row[s.at] == "" {
				continue
			}
			v, err := strconv.ParseFloat(row[s.at], 64)
			if err != nil {
				t.Fatalf("frames.csv %s: %v", rows[0][s.at], err)
			}
			*s.dst = append(*s.dst, v)
		}
	}
	return r
}

// describe gives the count, median and maximum of values in milliseconds.
func describe(values []float64) string {
	if len(values) == 0 {
		return "none"
	}
	s := slices.Sorted(slices.Values(values))
	return fmt.Sprintf("n=%d P50 %.2f ms max %.2f ms", len(s), s[int(math.Ceil(0.5*float64(len(s))))-1], s[len(s)-1])
}
