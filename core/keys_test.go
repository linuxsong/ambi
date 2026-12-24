package core

import (
	"errors"
	"strings"
	"testing"
)

func TestParseKeystrokeNamedAndPrintableKeys(t *testing.T) {
	t.Parallel()
	allNamed := []KeyName{
		KeyEnter, KeyEscape, KeyTab, KeyBackspace, KeyDelete, KeyInsert, KeySpace,
		KeyLeft, KeyRight, KeyUp, KeyDown, KeyHome, KeyEnd, KeyPageUp, KeyPageDown,
		KeyMenu,
		KeyF1, KeyF2, KeyF3, KeyF4, KeyF5, KeyF6, KeyF7, KeyF8, KeyF9, KeyF10, KeyF11, KeyF12,
	}
	if len(allNamed) != 28 {
		t.Fatalf("expected 28 named keys, got %d", len(allNamed))
	}
	for _, nk := range allNamed {
		got, err := ParseKeystroke(strings.ToUpper(string(nk)))
		if err != nil {
			t.Fatalf("ParseKeystroke(%q) unexpected error: %v", nk, err)
		}
		if got.Key != nk || got.Modifiers != ModifierNone {
			t.Fatalf("ParseKeystroke(%q) = %+v, want {Modifiers:0 Key:%q}", nk, got, nk)
		}
		if err := got.check(); err != nil {
			t.Fatalf("Keystroke(%q).check() failed: %v", nk, err)
		}
	}

	cases := []struct {
		name string
		in   string
		goos string
		want Keystroke
	}{
		{name: "single letter upper", in: "K", goos: "darwin", want: Keystroke{Key: "k"}},
		{name: "unicode printable", in: "ß", goos: "linux", want: Keystroke{Key: "ß"}},
		{name: "dotted capital I stays single rune", in: "İ", goos: "darwin", want: Keystroke{Key: "i"}},
		{name: "bare minus", in: "-", goos: "darwin", want: Keystroke{Key: "-"}},
		{name: "trimmed space around key", in: "  Enter  ", goos: "linux", want: Keystroke{Key: KeyEnter}},
		{name: "ctrl minus", in: "ctrl--", goos: "linux", want: Keystroke{Modifiers: ModifierControl, Key: "-"}},
		{name: "ctrl shift minus", in: "Control-Shift--", goos: "windows", want: Keystroke{Modifiers: ModifierControl | ModifierShift, Key: "-"}},
		{name: "mod darwin", in: "mod-k", goos: "darwin", want: Keystroke{Modifiers: ModifierCommand, Key: "k"}},
		{name: "mod linux", in: "mod-k", goos: "linux", want: Keystroke{Modifiers: ModifierControl, Key: "k"}},
		{name: "wordMod darwin alt alias", in: "option-left", goos: "darwin", want: Keystroke{Modifiers: ModifierAlt, Key: KeyLeft}},
		{name: "super alias", in: "super-alt-shift-/", goos: "linux", want: Keystroke{Modifiers: ModifierCommand | ModifierAlt | ModifierShift, Key: "/"}},
		{name: "command alias", in: "Command-z", goos: "windows", want: Keystroke{Modifiers: ModifierCommand, Key: "z"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseKeystrokeForOS(tc.in, tc.goos)
			if err != nil {
				t.Fatalf("parseKeystrokeForOS(%q, %q) err = %v", tc.in, tc.goos, err)
			}
			if got != tc.want {
				t.Fatalf("parseKeystrokeForOS(%q, %q) = %+v, want %+v", tc.in, tc.goos, got, tc.want)
			}
		})
	}
}

func TestParseKeystrokeErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in      string
		wantSub string
	}{
		{in: "", wantSub: "has no key"},
		{in: "   ", wantSub: "has no key"},
		{in: "ctrl-", wantSub: "has no key"},
		{in: "SHIFT", wantSub: "has no key"},
		{in: "mod-SHIFT", wantSub: "has no key"},
		{in: "--", wantSub: "bad modifier"},
		{in: "-a", wantSub: "bad modifier"},
		{in: "ctrl--a", wantSub: "bad modifier"},
		{in: "bogus-a", wantSub: "bad modifier"},
		{in: "ab", wantSub: "unknown key"},
		{in: "\t", wantSub: "has no key"},
		{in: "\x07", wantSub: "unknown key"},
		{in: "\x80", wantSub: "unknown key"},
		{in: "ctrl-\x00", wantSub: "unknown key"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			_, err := ParseKeystroke(tc.in)
			if err == nil {
				t.Fatalf("ParseKeystroke(%q) expected error containing %q, got nil", tc.in, tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("ParseKeystroke(%q) error = %q, want substring %q", tc.in, err.Error(), tc.wantSub)
			}
		})
	}
}

func TestKeystrokeStringCheckAndTextMarshaling(t *testing.T) {
	t.Parallel()
	if got := (Keystroke{}).String(); got != "" {
		t.Fatalf("zero Keystroke.String() = %q, want empty", got)
	}
	if got := (Keystroke{Modifiers: ModifierCommand | ModifierControl | ModifierAlt | ModifierShift, Key: "k"}).stringForOS("darwin"); got != "mod-ctrl-alt-shift-k" {
		t.Fatalf("darwin String() = %q, want mod-ctrl-alt-shift-k", got)
	}
	if got := (Keystroke{Modifiers: ModifierCommand | ModifierControl | ModifierAlt | ModifierShift, Key: "k"}).stringForOS("linux"); got != "mod-alt-shift-cmd-k" {
		t.Fatalf("linux String() = %q, want mod-alt-shift-cmd-k", got)
	}
	if got := modKeyForOS("darwin"); got != ModifierCommand {
		t.Fatalf("modKeyForOS(darwin) = %v", got)
	}
	if got := modKeyForOS("windows"); got != ModifierControl {
		t.Fatalf("modKeyForOS(windows) = %v", got)
	}
	if got := wordModForOS("darwin"); got != ModifierAlt {
		t.Fatalf("wordModForOS(darwin) = %v", got)
	}
	if got := wordModForOS("linux"); got != ModifierControl {
		t.Fatalf("wordModForOS(linux) = %v", got)
	}

	ev := KeyEvent{Key: "k", Text: "K", Modifiers: ModifierShift | modKey(), Repeat: true, Target: packNodeID(1, 3)}
	if got := ev.Keystroke(); got != (Keystroke{Modifiers: ev.Modifiers, Key: "k"}) {
		t.Fatalf("KeyEvent.Keystroke() = %+v", got)
	}

	orig := Keystroke{Modifiers: modKey() | ModifierShift, Key: "z"}
	raw, err := orig.MarshalText()
	if err != nil {
		t.Fatalf("MarshalText err = %v", err)
	}
	if string(raw) != "mod-shift-z" {
		t.Fatalf("MarshalText = %q, want mod-shift-z", raw)
	}
	var roundTrip Keystroke
	if err := roundTrip.UnmarshalText(raw); err != nil {
		t.Fatalf("UnmarshalText err = %v", err)
	}
	if roundTrip != orig {
		t.Fatalf("roundTrip = %+v, want %+v", roundTrip, orig)
	}
	if err := roundTrip.UnmarshalText(nil); err != nil || roundTrip != (Keystroke{}) {
		t.Fatalf("UnmarshalText(nil) = (%+v, %v), want zero nil", roundTrip, err)
	}
	if err := roundTrip.UnmarshalText([]byte("")); err != nil || roundTrip != (Keystroke{}) {
		t.Fatalf("UnmarshalText(\"\") = (%+v, %v), want zero nil", roundTrip, err)
	}
	if err := roundTrip.UnmarshalText([]byte("-a")); err == nil {
		t.Fatal("UnmarshalText(\"-a\") expected error")
	}

	if err := (Keystroke{Modifiers: 0x80, Key: "a"}).check(); err == nil || !strings.Contains(err.Error(), "unknown modifiers") {
		t.Fatalf("high modifier bit check err = %v", err)
	}
	if err := (Keystroke{}).check(); err == nil || !strings.Contains(err.Error(), "has no key") {
		t.Fatalf("empty key check err = %v", err)
	}
	if err := (Keystroke{Key: "A"}).check(); err == nil || !strings.Contains(err.Error(), "unknown key") {
		t.Fatalf("upper key check err = %v", err)
	}
	if err := (Keystroke{Key: "\x80"}).check(); err == nil || !strings.Contains(err.Error(), "unknown key") {
		t.Fatalf("invalid utf8 key check err = %v", err)
	}
}

func TestKeyBindingValidation(t *testing.T) {
	t.Parallel()
	save := NewAction("file.save", Mutate)
	unnamed := NewAction("", Read)
	unnamedArg := NewActionOf[int]("", Read).With(1)
	var typedNil *Action

	b := Key("mod-s", save)
	if b.Keystroke().Key != "s" || b.Action() != save {
		t.Fatalf("Key() = (%+v, %v)", b.Keystroke(), b.Action())
	}
	if err := b.validate(); err != nil {
		t.Fatalf("valid Key() validate err = %v", err)
	}

	validBind := (Keystroke{Modifiers: modKey(), Key: "s"}).Bind(save)
	if err := validBind.validate(); err != nil {
		t.Fatalf("Bind() validate err = %v", err)
	}

	errCases := []struct {
		name    string
		binding KeyBinding
		wantSub string
		notSub  string
	}{
		{name: "bad parse with action", binding: Key("bad--key", save), wantSub: "for file.save"},
		{name: "bad parse with nil action", binding: Key("bad--key", nil), wantSub: "key binding:", notSub: " for "},
		{name: "bad parse with typed nil", binding: Key("bad--key", typedNil), wantSub: "key binding:", notSub: " for "},
		{name: "bad parse with unnamed", binding: Key("bad--key", unnamed), wantSub: "key binding:", notSub: " for "},
		{name: "nil action", binding: Key("mod-a", nil), wantSub: "has no action"},
		{name: "typed nil action", binding: Key("mod-a", typedNil), wantSub: "has no action"},
		{name: "unnamed action", binding: Key("mod-a", unnamed), wantSub: "action has no name"},
		{name: "unnamed arg call", binding: Key("mod-a", unnamedArg), wantSub: "action has no name"},
		{name: "invalid keystroke via Bind", binding: (Keystroke{Modifiers: 0x40, Key: "a"}).Bind(save), wantSub: "unknown modifiers"},
		{name: "unknown key via Bind", binding: (Keystroke{Key: "A"}).Bind(save), wantSub: "unknown key"},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.binding.validate()
			if err == nil {
				t.Fatalf("expected error containing %q", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantSub)
			}
			if tc.notSub != "" && strings.Contains(err.Error(), tc.notSub) {
				t.Fatalf("err = %q must not contain %q", err.Error(), tc.notSub)
			}
			if errors.Is(err, ErrInvalidInput) {
				t.Fatalf("unexpected ErrInvalidInput in %v", err)
			}
		})
	}
}
