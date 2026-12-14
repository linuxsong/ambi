package accesskit

import (
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

type mappedEditor struct {
	state     editorState
	unfocused platform.UnfocusedText
}

func hasFieldText(source *platform.AXNode) bool {
	return isTextInput(source.Role) || source.Role == "combobox" && source.Editable
}

// updateUnix adds text to each published field. Only the focused field's
// state is available to action decoding.
func (m *mapper) updateUnix(root *platform.AXNode, focused platform.TextLinesHandler, unfocused platform.UnfocusedTextLinesHandler) treeUpdate {
	return m.updateUnixWithAnnounce(root, focused, unfocused, true)
}

func (m *mapper) updateUnixWithAnnounce(root *platform.AXNode, focused platform.TextLinesHandler, unfocused platform.UnfocusedTextLinesHandler, applyAnnounce bool) treeUpdate {
	if unfocused != nil && m.textFields == nil {
		m.textFields = make(map[uint64]*mappedEditor)
	}
	result := m.updateTree(root, true, applyAnnounce)
	if unfocused == nil {
		var textLines func(string) (platform.AccessibleText, bool)
		if focused != nil {
			textLines = focused.TextLines
		}
		m.updateFocusedText(textLines, &result)
		return result
	}
	m.editor = editorState{}
	for id, editor := range m.textFields {
		field := m.byID[id]
		name := field.source.ID
		if id == result.focus && focused != nil {
			if snapshot, ok := focused.TextLines(name); ok && snapshot.ID == name {
				m.updateText(&editor.state, snapshot, field, true, &result)
				m.editor = editor.state
				editor.unfocused = platform.UnfocusedText{}
				continue
			}
		}
		var snapshot platform.AccessibleText
		if read, ok := unfocused.UnfocusedTextLines(name, editor.unfocused); ok {
			snapshot = platform.AccessibleText{ID: name, Text: read.Text, Source: read.Source, Anchor: -1, Caret: -1}
			if field.source.Secure {
				snapshot.Text, snapshot.Source = editor.passwordLines(read.MaskedLength)
				read = platform.UnfocusedText{MaskedLength: read.MaskedLength}
			}
			editor.unfocused = read
		} else {
			editor.unfocused = platform.UnfocusedText{}
		}
		m.updateText(&editor.state, snapshot, field, false, &result)
	}
	return result
}

func (e *mappedEditor) passwordLines(count int) (string, *platform.TextLineSource) {
	count = max(0, count)
	if !e.state.interactive && e.state.secure && e.state.source != nil && count == e.unfocused.MaskedLength {
		return e.state.text, e.state.source
	}
	value := strings.Repeat(passwordBullet, count)
	clusters := make([]int, count)
	for i := range clusters {
		clusters[i] = len(passwordBullet)
	}
	line := platform.TextLine{ID: 1, End: len(value), Clusters: clusters}
	return value, &platform.TextLineSource{Count: 1, At: func(int) platform.TextLine { return line }}
}
