package web

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestTranslateKeySharedVectors(t *testing.T) {
	at := time.Unix(100, 0)

	cases := []struct {
		name      string
		msg       ControlMessage
		wantOK    bool
		wantKey   string
		wantText  string
		wantMods  platform.Modifiers
		wantCand  bool
		wantDown  bool
		wantRep   bool
		wantShort string
		chkShort  bool
	}{
		{
			name:   "composing_flag_ignored",
			msg:    ControlMessage{KeyDown: true, KeyComposing: true, Key: "a", KeyCode: "KeyA"},
			wantOK: false,
		},
		{
			name:   "dead_key_ignored",
			msg:    ControlMessage{KeyDown: true, Key: "Dead", KeyCode: "Quote"},
			wantOK: false,
		},
		{
			name:   "process_key_ignored",
			msg:    ControlMessage{KeyDown: true, Key: "Process", KeyCode: "KeyA"},
			wantOK: false,
		},
		{
			name:   "unidentified_key_ignored",
			msg:    ControlMessage{KeyDown: true, Key: "Unidentified", KeyCode: "KeyA"},
			wantOK: false,
		},
		{
			name:   "isolated_modifier_ignored",
			msg:    ControlMessage{KeyDown: true, Key: "Shift", KeyCode: "ShiftLeft"},
			wantOK: false,
		},
		{
			name:   "f13_ignored",
			msg:    ControlMessage{KeyDown: true, Key: "F13", KeyCode: "F13"},
			wantOK: false,
		},
		{
			name:   "numpad5_clear_ignored_no_fallback",
			msg:    ControlMessage{KeyDown: true, Key: "Clear", KeyCode: "Numpad5"},
			wantOK: false,
		},
		{
			name:   "empty_key_and_code_ignored",
			msg:    ControlMessage{KeyDown: true, Key: "", KeyCode: ""},
			wantOK: false,
		},
		{
			name:      "spacebar_normalized",
			msg:       ControlMessage{KeyDown: true, Key: "Spacebar", KeyCode: "Space"},
			wantOK:    true,
			wantKey:   "space",
			wantText:  " ",
			wantCand:  true,
			wantDown:  true,
			wantShort: "",
			chkShort:  true,
		},
		{
			name:     "numpad4_numlock_off_named_wins",
			msg:      ControlMessage{KeyDown: true, Key: "ArrowLeft", KeyCode: "Numpad4"},
			wantOK:   true,
			wantKey:  "left",
			wantDown: true,
		},
		{
			name:     "numpad_decimal_numlock_off_named_wins",
			msg:      ControlMessage{KeyDown: true, Key: "Delete", KeyCode: "NumpadDecimal"},
			wantOK:   true,
			wantKey:  "delete",
			wantDown: true,
		},
		{
			name:     "numpad_add_operator",
			msg:      ControlMessage{KeyDown: true, Key: "+", KeyCode: "NumpadAdd"},
			wantOK:   true,
			wantKey:  "+",
			wantText: "+",
			wantCand: true,
			wantDown: true,
		},
		{
			name:      "shift_a_separates_raw_and_norm",
			msg:       ControlMessage{KeyDown: true, Key: "A", KeyCode: "KeyA", Mods: platform.ModShift},
			wantOK:    true,
			wantKey:   "a",
			wantText:  "A",
			wantMods:  platform.ModShift,
			wantCand:  true,
			wantDown:  true,
			wantShort: "a",
			chkShort:  true,
		},
		{
			name:     "keyup_has_empty_text",
			msg:      ControlMessage{KeyDown: false, Key: "A", KeyCode: "KeyA", Mods: platform.ModShift},
			wantOK:   true,
			wantKey:  "a",
			wantText: "",
			wantMods: platform.ModShift,
			wantCand: false,
			wantDown: false,
		},
		{
			name:     "altgraph_strips_ctrl_alt_allows_candidate",
			msg:      ControlMessage{KeyDown: true, Key: "@", KeyCode: "KeyQ", Mods: platform.ModCtrl | platform.ModAlt, KeyAltGraph: true},
			wantOK:   true,
			wantKey:  "q",
			wantText: "@",
			wantMods: 0,
			wantCand: true,
			wantDown: true,
		},
		{
			name:      "dvorak_unshifted_mod_semicolon_no_code_fallback",
			msg:       ControlMessage{KeyDown: true, Key: ";", KeyCode: "KeyZ", Mods: platform.ModCtrl},
			wantOK:    true,
			wantKey:   ";",
			wantText:  ";",
			wantMods:  platform.ModCtrl,
			wantCand:  false,
			wantDown:  true,
			wantShort: "",
			chkShort:  true,
		},
		{
			name:      "shifted_punct_falls_back_to_ansi_code",
			msg:       ControlMessage{KeyDown: true, Key: ":", KeyCode: "Semicolon", Mods: platform.ModShift},
			wantOK:    true,
			wantKey:   ";",
			wantText:  ":",
			wantMods:  platform.ModShift,
			wantCand:  true,
			wantDown:  true,
			wantShort: "",
			chkShort:  true,
		},
		{
			name:      "non_latin_falls_back_to_code_key",
			msg:       ControlMessage{KeyDown: true, Key: "я", KeyCode: "KeyZ", Mods: platform.ModCtrl},
			wantOK:    true,
			wantKey:   "z",
			wantText:  "я",
			wantMods:  platform.ModCtrl,
			wantCand:  false,
			wantDown:  true,
			wantShort: "z",
			chkShort:  true,
		},
		{
			name:      "mac_option_letter_uses_code_and_allows_candidate",
			msg:       ControlMessage{KeyDown: true, Key: "ß", KeyCode: "KeyS", Mods: platform.ModAlt, KeyIsMac: true},
			wantOK:    true,
			wantKey:   "s",
			wantText:  "ß",
			wantMods:  platform.ModAlt,
			wantCand:  true,
			wantDown:  true,
			wantShort: "s",
			chkShort:  true,
		},
		{
			name:     "mac_option_ascii_letter_still_uses_code",
			msg:      ControlMessage{KeyDown: true, Key: "a", KeyCode: "KeyS", Mods: platform.ModAlt, KeyIsMac: true},
			wantOK:   true,
			wantKey:  "s",
			wantText: "a",
			wantMods: platform.ModAlt,
			wantCand: true,
			wantDown: true,
		},
		{
			name:     "non_mac_alt_letter_not_candidate",
			msg:      ControlMessage{KeyDown: true, Key: "f", KeyCode: "KeyF", Mods: platform.ModAlt, KeyIsMac: false},
			wantOK:   true,
			wantKey:  "f",
			wantText: "f",
			wantMods: platform.ModAlt,
			wantCand: false,
			wantDown: true,
		},
		{
			name:     "code_digit_fallback",
			msg:      ControlMessage{KeyDown: true, Key: "é", KeyCode: "Digit2"},
			wantOK:   true,
			wantKey:  "2",
			wantText: "é",
			wantCand: true,
			wantDown: true,
		},
		{
			name:     "code_numpad_digit_fallback",
			msg:      ControlMessage{KeyDown: true, Key: "٧", KeyCode: "Numpad7"},
			wantOK:   true,
			wantKey:  "7",
			wantText: "٧",
			wantCand: true,
			wantDown: true,
		},
		{
			name:     "intl_backslash_fallback",
			msg:      ControlMessage{KeyDown: true, Key: "|", KeyCode: "IntlBackslash", Mods: platform.ModShift},
			wantOK:   true,
			wantKey:  "\\",
			wantText: "|",
			wantMods: platform.ModShift,
			wantCand: true,
			wantDown: true,
		},
		{
			name:     "repeat_and_named_f6",
			msg:      ControlMessage{KeyDown: true, KeyRepeat: true, Key: "F6", KeyCode: "F6"},
			wantOK:   true,
			wantKey:  "f6",
			wantText: "",
			wantCand: false,
			wantDown: true,
			wantRep:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, ok := translateKey(tc.msg, at)
			if ok != tc.wantOK {
				t.Fatalf("ok = %t, want %t (ev=%+v)", ok, tc.wantOK, ev)
			}
			if !ok {
				return
			}
			if ev.Key != tc.wantKey || ev.Text != tc.wantText || ev.Mods != tc.wantMods ||
				ev.TextInputCandidate != tc.wantCand || ev.Down != tc.wantDown ||
				ev.Repeat != tc.wantRep || !ev.Time.Equal(at) {
				t.Fatalf("ev = %+v, want key=%q text=%q mods=%d cand=%t down=%t rep=%t",
					ev, tc.wantKey, tc.wantText, tc.wantMods, tc.wantCand, tc.wantDown, tc.wantRep)
			}
			if tc.chkShort {
				gotShort := shortcutLetter(tc.msg.Key, tc.msg.KeyCode, ev.Mods, tc.msg.KeyIsMac, tc.msg.KeyAltGraph)
				if gotShort != tc.wantShort {
					t.Fatalf("shortcutLetter = %q, want %q", gotShort, tc.wantShort)
				}
			}
		})
	}
}
