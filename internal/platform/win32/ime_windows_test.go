//go:build windows

package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type resultHandler struct {
	platform.Handler
	focus  string
	onText func()
}

func (h resultHandler) Text(string)                     { h.onText() }
func (h resultHandler) TextInputFocused(id string) bool { return h.focus == id }

func TestIMEResultRechecksTarget(t *testing.T) {
	for _, change := range []string{"same", "switch", "back", "pending", "disable", "close"} {
		t.Run(change, func(t *testing.T) {
			w := &window{ime: imeState{enabled: true, focused: true, field: true, id: "a"}}
			h := &resultHandler{focus: "a"}
			w.h = h
			h.onText = func() {
				switch change {
				case "same":
					w.SetTextInput(&platform.TextInput{ID: "a", Text: "字"})
				case "switch", "back":
					w.SetTextInput(&platform.TextInput{ID: "b"})
					if change == "back" {
						w.SetTextInput(&platform.TextInput{ID: "a"})
					}
				case "pending":
					h.focus = "b"
				case "disable":
					w.ime.enabled = false
				case "close":
					w.closed = true
				}
			}
			if got := w.imeResult("字"); got != (change == "same") {
				t.Fatalf("continue to GCS_COMPSTR = %v", got)
			}
		})
	}
}
