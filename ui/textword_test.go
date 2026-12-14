package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestUAX29TextWordNavigationDeletionAndSelection(t *testing.T) {
	t.Run("double_click_and_extend_multi_script", func(t *testing.T) {
		cases := []struct {
			name     string
			text     string
			probe    string
			probeOff int
			want     string
		}{
			{"contraction", "say don't stop", "don't", 3, "don't"},
			{"decimal", "pi is 3.14 now", "3.14", 1, "3.14"},
			{"thousands", "count 1,000 items", "1,000", 1, "1,000"},
			{"identifier", "call foo_bar_baz()", "foo_bar_baz", 4, "foo_bar_baz"},
			{"devanagari_mc", "नमस्ते हिन्दी संसार", "हिन्दी", len("हि"), "हिन्दी"},
			{"devanagari_zwj", "word क्\u200dष next", "क्\u200dष", len("क"), "क्\u200dष"},
			{"cjk_han", "你好世界", "好", 0, "好"},
			{"japanese_katakana", "東京タワー", "タ", 0, "タワー"},
			{"zwj_emoji", "hi 👩‍💻 ok", "👩‍💻", len("👩"), "👩‍💻"},
			{"flag_pair", "🇯🇵🇨🇳", "🇨🇳", 0, "🇨🇳"},
			{"rtl_hebrew", "שלום עולם", "עולם", 2, "עולם"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				caret := strings.Index(tc.text, tc.probe) + tc.probeOff
				ed := &editState{text: tc.text, caret: caret, anchor: caret}
				ed.selectWord()
				a, b := ed.selRange()
				if got := tc.text[a:b]; got != tc.want {
					t.Fatalf("selectWord(%q at %d) = %q, want %q", tc.text, caret, got, tc.want)
				}
			})
		}

		// Dragging after double-clicking "don't" across " 3.14" extends cleanly by UAX #29 words.
		s := "don't 3.14 foo_bar_baz"
		ed := &editState{text: s, caret: 1, anchor: 1}
		u := ed.selectClicks(2, false, false)
		a, b := ed.selRange()
		if s[a:b] != "don't" {
			t.Fatalf("initial double-click = %q, want don't", s[a:b])
		}
		ed.extendUnit(u, strings.Index(s, "3.14")+2)
		a, b = ed.selRange()
		if s[a:b] != "don't 3.14" {
			t.Fatalf("extend across decimal = %q, want %q", s[a:b], "don't 3.14")
		}
		ed.extendUnit(u, len(s))
		a, b = ed.selRange()
		if s[a:b] != s {
			t.Fatalf("extend to identifier end = %q, want %q", s[a:b], s)
		}
	})

	t.Run("move_and_delete_word_multi_script", func(t *testing.T) {
		val := "don't 3.14 foo_bar_baz हिन्दी 你好 👩‍💻 🇯🇵🇨🇳 שלום"
		h := headless(t, newView(func(*Cx) Element {
			return TextField("tf", val).OnChange(func(_ *Cx, s string) { val = s }).Width(500)
		}))
		h.Focus("tf")
		must(t, h.Press("home"))

		mod := "ctrl"
		if wordMod() == ModAlt {
			mod = "alt"
		}

		// Step forward word by word from 0.
		var ends []string
		prevCaret := 0
		for {
			must(t, h.Press(mod+"-right"))
			_, caret, _ := h.FieldText("tf")
			if caret == prevCaret {
				break
			}
			a, _ := wordAround(val, caret)
			if a < caret {
				ends = append(ends, val[a:caret])
			} else {
				ends = append(ends, val[wordStart(val, caret):caret])
			}
			prevCaret = caret
		}
		wantWords := []string{"don't", "3.14", "foo_bar_baz", "हिन्दी", "你", "好", "👩‍💻", "🇯🇵", "🇨🇳", "שלום"}
		if !slices.Equal(ends, wantWords) {
			t.Fatalf("word-right stops = %q, want %q", ends, wantWords)
		}

		// Delete backwards word by word.
		must(t, h.Press("end"))
		for range 4 { // deletes "שלום", "🇨🇳", "🇯🇵", "👩‍💻"
			must(t, h.Press(mod+"-backspace"))
		}
		if got, _, _ := h.FieldText("tf"); got != "don't 3.14 foo_bar_baz हिन्दी 你好 " {
			t.Fatalf("after 4 word-backspaces = %q", got)
		}

		// Jump to start and delete forward word ("don't").
		must(t, h.Press("home"))
		must(t, h.Press(mod+"-delete"))
		if got, _, _ := h.FieldText("tf"); !strings.HasPrefix(got, " 3.14") {
			t.Fatalf("after word-delete at start = %q", got)
		}
	})

	t.Run("double_click_selectable_text_multi_script", func(t *testing.T) {
		sample := "don't 3.14 foo_bar हिन्दी 你好 👩‍💻 🇯🇵🇨🇳"
		h := headless(t, newView(func(*Cx) Element {
			return Div().Column().AlignItems(Start).Child(
				Text(sample).ID("txt").Selectable().Width(420),
			)
		}))
		for _, want := range []string{"don't", "3.14", "foo_bar", "हिन्दी", "好", "👩‍💻", "🇨🇳"} {
			off := strings.Index(sample, want) + 1
			if want == "好" || want == "🇨🇳" || want == "👩‍💻" {
				off = strings.Index(sample, want)
			}
			p := selectableTextPoint(h, "txt", 0, off)
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Clicks: 2, Button: platform.PointerButtonPrimary})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Clicks: 2, Button: platform.PointerButtonPrimary})
			})
			h.App().writeClipboardText("")
			must(t, h.Press("mod-c"))
			if got := h.Clipboard(); got != want {
				t.Fatalf("double-click at %q copied %q, want %q", want, got, want)
			}
		}
	})
}
