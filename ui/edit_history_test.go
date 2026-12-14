package ui

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

func TestTextEditHistoryAcrossFocus(t *testing.T) {
	var value, other string
	v := newView(func(*Cx) Element {
		return Div().Column().Child(
			TextField("first", value).OnChange(func(_ *Cx, s string) { value = s }),
			TextField("second", other).OnChange(func(_ *Cx, s string) { other = s }),
		)
	})
	h := headless(t, v)
	h.Focus("first")
	h.Type("ab")
	h.Focus("second")
	h.Focus("first")
	h.Type("c")
	h.do(func() {
		n := h.w.focusedNode()
		ed := h.w.fieldEdit(n)
		if value != "abc" || !ed.restore(&ed.undo, &ed.redo) || ed.text != "ab" || ed.caret != 2 {
			t.Errorf("undo after focus change: value %q, edit %q, caret %d", value, ed.text, ed.caret)
		}
		if !ed.restore(&ed.undo, &ed.redo) || ed.text != "" || ed.caret != 0 {
			t.Errorf("undo before focus change: edit %q, caret %d", ed.text, ed.caret)
		}
		if !ed.restore(&ed.redo, &ed.undo) || !ed.restore(&ed.redo, &ed.undo) || ed.text != "abc" || ed.caret != 3 {
			t.Errorf("redo: edit %q, caret %d", ed.text, ed.caret)
		}
		h.w.fieldChanged(n, ed)
	})
	update(h, v, func() { value = "replacement" })
	h.do(func() {
		n := h.w.focusedNode()
		if ed := h.w.fieldEdit(n); len(ed.undo) != 0 || len(ed.redo) != 0 || ed.caret != len(value) {
			t.Errorf("external assignment: undo %d, redo %d, caret %d", len(ed.undo), len(ed.redo), ed.caret)
		}
	})
}

const editHistoryHeapChildEnv = "AMBI_EDIT_HISTORY_HEAP_SUBPROCESS"

func cleanEnvForEditHistorySubprocess() []string {
	src := os.Environ()
	env := make([]string, 0, len(src)+2)
	for _, kv := range src {
		if strings.HasPrefix(kv, "GOMAXPROCS=") || strings.HasPrefix(kv, editHistoryHeapChildEnv+"=") {
			continue
		}
		env = append(env, kv)
	}
	// Pin GOMAXPROCS=1 in the isolated child process so Go's runtime does not
	// lazily allocate new M/g0/mcache/race OS-thread metadata (~5.5-11 KiB each)
	// in HeapAlloc between the 10-edit baseline and the 200-edit measurement.
	return append(env, editHistoryHeapChildEnv+"=1", "GOMAXPROCS=1")
}

func runTextAreaLongEditHistoryHeap(t *testing.T, checkHeap bool) {
	t.Helper()
	line := strings.Repeat("a", 127) + "\n"
	// Both batches end on the initial text, so the layout cache retains
	// its backing string in both measurements.
	value := strings.Repeat(line, 4096) + "y" + line[1:] + strings.Repeat(line, 4095)
	h := headless(t, newView(func(*Cx) Element {
		return TextArea("document", value).OnChange(func(_ *Cx, s string) { value = s }).Rows(3).Width(450)
	}))
	h.Focus("document")
	// Exercise the mounted field's history, coalescing presentation so the
	// measurements reflect retained edits rather than distinct render data.
	edit := func(count int) {
		h.do(func() {
			n := h.w.focusedNode()
			ed := h.w.fieldEdit(n)
			start := len(ed.text) / 2
			for i := range count {
				ed.record(editOther)
				ed.replace(start, start+1, []string{"x", "y"}[i%2])
				ed.caret, ed.anchor = start+1, start+1
				h.w.fieldChanged(n, ed)
			}
		})
		h.Settle()
	}
	heap := func() int64 {
		runtime.GC()
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return int64(stats.HeapAlloc)
	}
	edit(10)
	var before int64
	if checkHeap {
		before = heap()
	}
	edit(190)
	if checkHeap {
		after := heap()
		t.Logf("live heap after 10 and 200 edits: %d and %d bytes (delta %d bytes)", before, after, after-before)
		if after-before > 64<<10 {
			t.Fatalf("190 one-byte edits retained %d bytes, want at most 65536", after-before)
		}
	}
	h.do(func() {
		n := h.w.focusedNode()
		ed := h.w.fieldEdit(n)
		if len(ed.undo) != 200 {
			t.Fatalf("history has %d steps, want 200", len(ed.undo))
		}
		for i, step := range ed.undo {
			if step.first.before.large != "" || step.first.after.large != "" || len(step.more) != 0 {
				t.Fatalf("step %d retained heap text or spilled edits: before=%q after=%q more=%d",
					i, step.first.before.large, step.first.after.large, len(step.more))
			}
		}
		if ed.pending.active || len(ed.pending.more) != 0 || cap(ed.pending.more) != 0 {
			t.Fatalf("pending snapshot leaked after settle: active=%v moreLen=%d moreCap=%d",
				ed.pending.active, len(ed.pending.more), cap(ed.pending.more))
		}
		if len(h.w.scrollCommands) != 0 {
			t.Fatalf("scrollCommands leaked after settle: len=%d", len(h.w.scrollCommands))
		}
		if backing := unsafe.Sizeof(editStep{}) * uintptr(cap(ed.undo)); backing > 64<<10 {
			t.Fatalf("undo backing array size %d bytes exceeds 64 KiB (cap=%d step=%d)",
				backing, cap(ed.undo), unsafe.Sizeof(editStep{}))
		}
	})
	runtime.KeepAlive(h)
}

func TestTextAreaLongEditHistoryHeap(t *testing.T) {
	if runtime.GOOS == "js" || os.Getenv(editHistoryHeapChildEnv) == "1" {
		if runtime.GOOS != "js" {
			defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
		}
		runTextAreaLongEditHistoryHeap(t, true)
		return
	}

	// Still exercise structural invariants in the multi-P parent process (e.g.
	// under -race), then measure end-to-end GC HeapAlloc delta in a clean
	// subprocess free of prior-test live heap residue and multi-M churn.
	runTextAreaLongEditHistoryHeap(t, false)

	args := []string{"-test.run=^TestTextAreaLongEditHistoryHeap$"}
	if testing.Verbose() {
		args = append(args, "-test.v")
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = cleanEnvForEditHistorySubprocess()
	out, err := cmd.CombinedOutput()
	if testing.Verbose() && len(out) > 0 {
		t.Logf("subprocess output:\n%s", out)
	}
	if err != nil {
		t.Fatalf("clean subprocess failed: %v\n%s", err, out)
	}
}

func TestEditBytesInlineAndHeapBoundaries(t *testing.T) {
	capLen := len(editBytes{}.small)
	if capLen != 16 {
		t.Fatalf("editBytes inline capacity = %d, want 16", capLen)
	}

	for _, s := range []string{
		"",
		strings.Repeat("a", 15),
		strings.Repeat("b", 16),
		strings.Repeat("c", 17),
		strings.Repeat("中", 12), // 36 bytes UTF-8
		strings.Repeat("z", 64),
	} {
		eb := saveEditBytes(s)
		if eb.length() != len(s) {
			t.Fatalf("len=%d: saveEditBytes.length() = %d", len(s), eb.length())
		}
		if len(s) <= capLen {
			if eb.large != "" || int(eb.size) != len(s) {
				t.Fatalf("len=%d expected inline storage, got size=%d large=%q", len(s), eb.size, eb.large)
			}
		} else {
			if eb.large != s || eb.size != 0 {
				t.Fatalf("len=%d expected heap storage, got size=%d large=%q", len(s), eb.size, eb.large)
			}
		}
		if got := eb.splice("HEAD--TAIL", 5, 5); got != "HEAD-"+s+"-TAIL" {
			t.Fatalf("len=%d: splice = %q", len(s), got)
		}
	}

	// Verify cloning detaches from large original buffer substrings.
	big := "PREFIX" + strings.Repeat("x", 20) + "SUFFIX"
	cloned := saveEditBytes(big[6 : 6+20])
	if cloned.large != strings.Repeat("x", 20) {
		t.Fatalf("cloned.large = %q", cloned.large)
	}

	// End-to-end TextField undo/redo across 16 -> 17 -> 40 bytes.
	var value string
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().Child(TextField("field", value).OnChange(func(_ *Cx, s string) { value = s }).Width(320))
	}))
	h.Focus("field")
	h16 := strings.Repeat("a", 16)
	h17 := strings.Repeat("b", 17)
	hUtf := strings.Repeat("汉", 10) + "0123456789" // 40 bytes
	h.do(func() {
		n := h.w.focusedNode()
		ed := h.w.fieldEdit(n)
		ed.record(editOther)
		ed.insert(h16)
		ed.finishEdit()
		ed.record(editOther)
		ed.insert(h17)
		ed.finishEdit()
		ed.record(editOther)
		ed.insert(hUtf)
		ed.finishEdit()
		h.w.fieldChanged(n, ed)
		if ed.text != h16+h17+hUtf {
			t.Fatalf("combined text = %q", ed.text)
		}
		if !ed.restore(&ed.undo, &ed.redo) || ed.text != h16+h17 {
			t.Fatalf("undo 40-byte insert got %q", ed.text)
		}
		if !ed.restore(&ed.undo, &ed.redo) || ed.text != h16 {
			t.Fatalf("undo 17-byte insert got %q", ed.text)
		}
		if !ed.restore(&ed.undo, &ed.redo) || ed.text != "" {
			t.Fatalf("undo 16-byte insert got %q", ed.text)
		}
		if !ed.restore(&ed.redo, &ed.undo) || ed.text != h16 ||
			!ed.restore(&ed.redo, &ed.undo) || ed.text != h16+h17 ||
			!ed.restore(&ed.redo, &ed.undo) || ed.text != h16+h17+hUtf {
			t.Fatalf("redo chain got %q", ed.text)
		}
	})
}
