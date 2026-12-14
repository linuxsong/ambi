package ui

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestEditHistoryMergedReplay(t *testing.T) {
	for _, op := range []string{"insert", "backspace", "delete"} {
		for _, count := range []int{editDiffRingCap, editDiffRingCap + 1, 1000} {
			t.Run(fmt.Sprintf("%s/%d", op, count), func(t *testing.T) {
				side := strings.Repeat("x", 16<<10)
				middle := strings.Repeat("0123456789", (count+9)/10)[:count]
				before, after, start := side+middle+side, side+side, len(side)
				if op == "insert" {
					before, after = after, before
				} else if op == "backspace" {
					start += count
				}
				ed := editState{text: before, caret: start, anchor: start}
				for i := range count {
					switch op {
					case "insert":
						ed.record(editTyping)
						ed.insert(middle[i : i+1])
					case "backspace":
						ed.record(editDeleting)
						ed.deleteBackward()
					case "delete":
						ed.record(editDeleting)
						ed.deleteForward()
					}
					ed.finishEdit()
					ed.clearPending()
				}
				end := ed.caret
				if ed.text != after || len(ed.undo) != 1 || len(ed.undo[0].more) != count-1 {
					t.Fatal("edits did not form a single step")
				}
				roundTrip := func() {
					rev := ed.diff.rev
					if !ed.restore(&ed.undo, &ed.redo) || ed.text != before || ed.caret != start || ed.anchor != start {
						t.Fatal("undo did not restore the original text and selection")
					}
					ed.clearPending()
					if !ed.restore(&ed.redo, &ed.undo) || ed.text != after || ed.caret != end || ed.anchor != end {
						t.Fatal("redo did not restore the edited text and selection")
					}
					ed.clearPending()
					if ed.diff.rev != rev+2 {
						t.Fatalf("undo+redo recorded %d splices, want 2", ed.diff.rev-rev)
					}
				}
				allocs := testing.AllocsPerRun(5, roundTrip)
				var a, b runtime.MemStats
				runtime.ReadMemStats(&a)
				for range 10 {
					roundTrip()
				}
				runtime.ReadMemStats(&b)
				bytes := (b.TotalAlloc - a.TotalAlloc) / 10
				t.Logf("undo+redo: %.1f allocations, %d bytes", allocs, bytes)
				// Allow for size classes and process-wide accounting noise.
				if allocs > 4 || bytes > 4*uint64(max(len(before), len(after))) {
					t.Fatal("replay allocated more than a constant number of document copies")
				}
			})
		}
	}
}

func TestEditHistoryMixedReplayAndRejection(t *testing.T) {
	ed := editState{text: "top\nabc\nbottom", anchor: 6, caret: 4, lines: &editLines{}}
	ed.lines.reset(ed.text)
	before := ed.text
	original := ed.lines.ids
	for _, part := range []string{"A", "\n", strings.Repeat("中", 6), "b"} {
		ed.record(editTyping)
		ed.insert(part)
		ed.finishEdit()
		ed.clearPending()
	}
	after := ed.text
	inserted := ed.lines.ids
	ed.restore(&ed.undo, &ed.redo)
	if ed.text != before || ed.caret != 4 || ed.anchor != 6 || !slices.Equal(ed.lines.ids, original) {
		t.Fatalf("undo: %q (%d, %d), lines %v", ed.text, ed.caret, ed.anchor, ed.lines.ids)
	}
	ed.clearPending()
	ed.restore(&ed.redo, &ed.undo)
	provisional := ed.lines.ids
	if ed.text != after || provisional[2] == inserted[2] {
		t.Fatalf("redo: %q lines %v", ed.text, provisional)
	}
	if !ed.rollbackPending(before) || !slices.Equal(ed.lines.ids, original) || len(ed.redo) != 1 {
		t.Fatalf("rejected redo: %q lines %v", ed.text, ed.lines.ids)
	}
	if !ed.restore(&ed.redo, &ed.undo) || ed.text != after || ed.lines.ids[2] <= provisional[2] {
		t.Fatalf("accepted redo reused a provisional line: %v -> %v", provisional, ed.lines.ids)
	}
}
