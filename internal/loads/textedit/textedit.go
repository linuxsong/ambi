// Package textedit is the text editing load (D1174): a window-filling
// TextArea holding a long document of mixed Chinese and English
// paragraphs, edited key by key. Each keystroke changes the area's value,
// so the frame after it lays the document out again.
package textedit

import (
	"fmt"

	"github.com/linuxsong/ambi/ui"
)

// The load's logical window size.
const (
	Width  = 1000
	Height = 800
	// Lines is the number of lines (paragraphs) of the document.
	Lines = 5000
)

// Doc is the window content of textedit.
type Doc struct {
	text  string
	lines int
	edits int
}

// NewDoc returns textedit with a document of lines lines generated from
// seed.
func NewDoc(seed uint64, lines int) *Doc {
	return &Doc{text: newDocument(seed, lines), lines: lines}
}

// Name returns the load's name, as internal/cmd/load knows it.
func (*Doc) Name() string { return "textedit" }

// Summary describes what the load showed and how often it was edited.
func (d *Doc) Summary() string {
	return fmt.Sprintf("textedit: %d lines, %d bytes, %d edits", d.lines, len(d.text), d.edits)
}

// Text returns the document as edited so far.
func (d *Doc) Text() string { return d.text }

// Render describes the window: the text area "doc", filling it.
func (d *Doc) Render(cx *ui.Cx) ui.Element {
	return ui.Div().Column().Padding(16).Background(cx.Theme().Background).Child(
		ui.TextArea("doc", d.text).Label("Notes").Grow(1).
			OnChange(func(_ *ui.Cx, s string) { d.text = s; d.edits++ }))
}
