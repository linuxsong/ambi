//go:build ambi_accesskit_bench

package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

// MeasureTextAreaUpdate supplies the presented AX tree and focused field's
// handler to the external benchmark, without coupling ui to a backend.
func MeasureTextAreaUpdate(b *testing.B, size int, scenario string, systemFonts bool, mapFrame func(*platform.AXNode, func(string) (platform.AccessibleText, bool)) int) {
	line, editColumn := "Log record %05d completed in 40 ms.", len("Log record ")
	options := HeadlessOptions{Width: 600, Height: 400}
	if systemFonts {
		line, editColumn = "row %04d log entry", 3
		options = HeadlessOptions{Width: 640, Height: 520, Scale: 2, SystemFonts: true}
	}
	var doc strings.Builder
	for i := range size {
		if i > 0 {
			doc.WriteByte('\n')
		}
		fmt.Fprintf(&doc, line, i)
	}
	value, label := doc.String(), "Saved"
	status := newView(func(*Cx) Element { return Text(label) })
	root := newView(func(*Cx) Element {
		if systemFonts {
			return Div().Column().Padding(20).Gap(8).Child(Field("Log editor", TextArea("log", value).OnChange(func(_ *Cx, s string) { value = s }).Rows(14).Width(520)), Embed(status))
		}
		return Div().Column().Child(TextArea("log", value).OnChange(func(_ *Cx, s string) { value = s }).Rows(12).Width(500), Embed(status))
	})
	h := NewHeadless(root, options)
	defer h.Close()
	w := h.w
	host := &fakeWindow{}
	h.do(func() {
		w.plat, w.surface = host, &countingSurface{}
		w.invalidate(root)
		w.invalidate(status)
		w.produceFrame(true)
	})
	defer h.do(func() { w.plat, w.surface, w.needsFrame = nil, nil, false })
	h.Focus("log")
	row := size / 2
	switch scenario {
	case "First":
		row = 0
	case "Last":
		row = size - 1
	}
	offset := row*(strings.IndexByte(value, '\n')+1) + editColumn
	if systemFonts && scenario == "Last" {
		offset = len(value) - 3
	}
	h.do(func() { w.selectText(offset, offset) })
	textLines := (*platformHandler)(w).TextLines
	update := func() int { return mapFrame(w.presented.ax, textLines) }
	var initial int
	h.do(func() { initial = update() })
	if initial < size {
		b.Fatalf("initial update emitted %d nodes for %d lines", initial, size)
	}
	b.ReportAllocs()
	if scenario == "SnapshotHit" || scenario == "Unchanged" {
		// Keeping the timer running across cache hits avoids measuring the
		// UI-thread handoff or reading the runtime's allocation counters
		// between sub-microsecond samples.
		var last platform.AccessibleText
		var nodes int
		h.do(func() {
			b.ResetTimer()
			if scenario == "SnapshotHit" {
				for range b.N {
					last, _ = textLines("log")
				}
			} else {
				for range b.N {
					nodes += update()
				}
			}
			b.StopTimer()
		})
		if scenario == "SnapshotHit" && last.LineCount() != size || nodes != 0 {
			b.Fatalf("cache hit returned %d lines and emitted %d nodes", last.LineCount(), nodes)
		}
		return
	}
	backspace := func() {
		if err := h.Press("backspace"); err != nil {
			b.Fatal(err)
		}
	}
	publish := func() { h.do(func() { update() }) }
	totalNodes := 0
	b.ResetTimer()
	b.StopTimer()
	for i := range b.N {
		switch scenario {
		case "Append":
			h.do(func() {
				value += fmt.Sprintf("\n"+line, size+i)
				w.invalidate(root)
			})
		case "InsertBreak":
			if i > 0 {
				backspace()
				publish()
			}
			h.Type("\n")
		case "DeleteBreak":
			h.Type("\n")
			publish()
			backspace()
		case "Unrelated":
			h.do(func() {
				if i%2 == 0 {
					label = "Draft"
				} else {
					label = "Saved"
				}
				w.invalidate(status)
			})
		default:
			if i%2 == 0 {
				h.Type("x")
			} else {
				backspace()
			}
		}
		var nodes int
		h.do(func() {
			// The stand-in window records text input for other tests.
			// Drop that history before each timed sample.
			host.inputs = nil
			b.StartTimer()
			nodes = update()
			b.StopTimer()
		})
		if nodes == 0 || scenario == "Unrelated" && nodes != 1 {
			b.Fatalf("unexpected %d changed nodes for %s", nodes, scenario)
		}
		totalNodes += nodes
	}
	b.ReportMetric(float64(totalNodes)/float64(b.N), "nodes/op")
}
