//go:build !wasm && !android && !ios

package accesskit

import (
	"strings"
	"testing"
)

// BenchmarkBindingTextEdit5000 isolates the C bridge for a key edit in the
// last line: one editor descriptor with 5000 child IDs and one changed
// run. The Go allocation counters omit Rust allocations; the timed work
// includes native object construction and destruction, without an adapter.
func BenchmarkBindingTextEdit5000(b *testing.B) {
	lib := requireTestLibrary(b)
	var updateFree func(uintptr)
	if err := bindSymbol(lib.handle, symbolBinding{"accesskit_tree_update_free", &updateFree}); err != nil {
		b.Fatal(err)
	}

	const editorID = 2
	const lineCount = 5000
	const firstRunID = editorID + 1
	const lastRunID = firstRunID + lineCount - 1
	children := make([]uint64, lineCount)
	for i := range children {
		children[i] = firstRunID + uint64(i)
	}
	prefix := strings.Repeat("Line of editable text.\n", lineCount-1)
	updates := [2]treeUpdate{}
	for i, value := range []string{"word", "words"} {
		lengths := make([]uint8, len(value))
		for j := range lengths {
			lengths[j] = 1
		}
		positions, widths := make([]float32, len(value)), make([]float32, len(value))
		for j := range positions {
			positions[j], widths[j] = float32(j)*8, 8
		}
		pos := textPosition{lastRunID, uintptr(len(value))}
		updates[i] = treeUpdate{focus: editorID, nodes: []node{
			{
				id: editorID, role: roleMultilineTextInput, children: children,
				value: prefix + value, selection: &textSelection{pos, pos},
				actions: []action{actionFocus, actionSetTextSelection, actionSetValue, actionReplaceSelectedText},
			},
			{
				id: lastRunID, role: roleTextRun, value: value,
				text: &textRun{lengths: lengths, words: []uint8{0}, positions: positions, widths: widths},
			},
		}}
	}

	b.ReportAllocs()
	i := 0
	for b.Loop() {
		updateFree(lib.common.makeUpdate(updates[i%2], 2))
		i++
	}
}
