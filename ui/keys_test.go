package ui

import (
	"encoding/json"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

// TestMain gives text fields the same Home and End everywhere;
// TestMacTextHomeEnd checks the macOS bindings.
func TestMain(m *testing.M) {
	maybeRunDarwinGUIThreadedChild()
	maybeRunDarwinGUIOnNextFrameChild()
	maybeRunMetalNativeGUIChild()
	macTextKeys = false
	os.Exit(m.Run())
}

// On macOS, Home and End leave a text field's caret where it is (they
// scroll to the text's ends, and a field keeps its caret in view);
// Shift-Home and Shift-End select to the text's ends, not the line's. A
// bounded number field still goes to its minimum and maximum.
func TestMacTextHomeEnd(t *testing.T) {
	macTextKeys = true
	defer func() { macTextKeys = false }()
	line, notes, port := "abc def", "one\ntwo\nthree", 8080.0
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Column().Child(
			TextField("f", line).OnChange(func(_ *Cx, s string) { line = s }).Width(200),
			TextArea("a", notes).OnChange(func(_ *Cx, s string) { notes = s }).Width(200).Rows(4),
			NumberField("port", port).Min(1).Max(65535).
				OnChange(func(cx *Cx, x float64) { port = x }))
	}))
	for _, c := range []struct {
		id      string
		at, end int // the caret, the text's end
	}{{"f", 4, len(line)}, {"a", 5, len(notes)}} {
		h.Focus(c.id)
		h.Press("mod-a")
		h.Press("left")
		for range c.at {
			h.Press("right")
		}
		for _, k := range []string{"home", "end"} {
			h.Press(k)
			if _, caret, anchor := h.FieldText(c.id); caret != c.at || anchor != c.at {
				t.Fatalf("%s %s: caret %d anchor %d, want %d", c.id, k, caret, anchor, c.at)
			}
		}
		h.Press("shift-home")
		if _, caret, anchor := h.FieldText(c.id); caret != 0 || anchor != c.at {
			t.Fatalf("%s shift-home: caret %d anchor %d", c.id, caret, anchor)
		}
		h.Press("right")
		h.Press("shift-end")
		if _, caret, anchor := h.FieldText(c.id); caret != c.end || anchor != c.at {
			t.Fatalf("%s shift-end: caret %d anchor %d", c.id, caret, anchor)
		}
	}
	h.Focus("port")
	h.Press("home")
	if port != 1 {
		t.Fatalf("number field home: %v", port)
	}
}

func TestHeadlessPressShiftUSKeys(t *testing.T) {
	var text string
	var key KeyEvent
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
			key = e
			return false
		}).Child(TextField("field", text).OnChange(func(_ *Cx, s string) { text = s }))
	}))
	h.Focus("field")
	const keys = "`1234567890-=[]\\;',./a"
	const shifted = "~!@#$%^&*()_+{}|:\"<>?A"
	for i, r := range keys {
		must(t, h.Press("shift-"+string(r)))
		want := KeyEvent{Key: KeyName(r), Text: string(shifted[i]), Mods: ModShift}
		if key != want {
			t.Fatalf("shift-%c: event %+v, want %+v", r, key, want)
		}
	}
	must(t, h.Press("1"))
	must(t, h.Press("/"))
	must(t, h.Press("shift-space"))
	if got, _, _ := h.FieldText("field"); got != shifted+"1/ " || text != got {
		t.Fatalf("field %q, OnChange %q", got, text)
	}
	noErrors(t, h)
}

// Elsewhere, Control-Home and Control-End go to the text's ends, not the
// line's, and with Shift select to there. On macOS Command-Up and
// Command-Down do this, and Control-Home and Control-End leave the caret.
func TestControlHomeEnd(t *testing.T) {
	line, notes := "abc def", "one\ntwo\nthree"
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Column().Child(
			TextField("f", line).OnChange(func(_ *Cx, s string) { line = s }).Width(200),
			TextArea("a", notes).OnChange(func(_ *Cx, s string) { notes = s }).Width(200).Rows(4))
	}))
	fields := []struct {
		id      string
		at, end int // the caret, the text's end
	}{{"f", 4, len(line)}, {"a", 5, len(notes)}}
	press := func(id string, at int, keys string) (caret, anchor int) {
		t.Helper()
		h.Focus(id)
		must(t, h.Press("mod-a"))
		must(t, h.Press("left"))
		for range at {
			must(t, h.Press("right"))
		}
		must(t, h.Press(keys))
		_, caret, anchor = h.FieldText(id)
		return caret, anchor
	}
	for _, c := range fields {
		for _, k := range []struct {
			keys          string
			caret, anchor int
		}{
			{"ctrl-home", 0, 0},
			{"ctrl-end", c.end, c.end},
			{"ctrl-shift-home", 0, c.at},
			{"ctrl-shift-end", c.end, c.at},
		} {
			if caret, anchor := press(c.id, c.at, k.keys); caret != k.caret || anchor != k.anchor {
				t.Errorf("%s %s: caret %d anchor %d, want %d %d", c.id, k.keys, caret, anchor, k.caret, k.anchor)
			}
		}
	}
	if line != "abc def" || notes != "one\ntwo\nthree" {
		t.Fatalf("the keys changed the text: %q %q", line, notes)
	}
	h.Run(func(app *App) {
		for _, k := range []Keystroke{
			{Mods: ModCtrl, Key: KeyHome}, {Mods: ModCtrl | ModShift, Key: KeyEnd},
			{Key: KeyPageUp}, {Mods: ModShift, Key: KeyPageDown},
		} {
			if !slices.ContainsFunc(app.KeyUses(k), func(u KeyUse) bool { return u.Builtin == "text editing" }) {
				t.Errorf("KeyUses(%v) has no text editing", k)
			}
		}
	})

	macTextKeys = true
	defer func() { macTextKeys = false }()
	for _, c := range fields {
		for _, keys := range []string{"ctrl-home", "ctrl-end", "ctrl-shift-home", "ctrl-shift-end"} {
			if caret, anchor := press(c.id, c.at, keys); caret != c.at || anchor != c.at {
				t.Errorf("macOS %s %s: caret %d anchor %d, want %d", c.id, keys, caret, anchor, c.at)
			}
		}
	}
	h.Run(func(app *App) {
		k := Keystroke{Mods: ModAlt | ModShift, Key: KeyPageDown}
		if !slices.ContainsFunc(app.KeyUses(k), func(u KeyUse) bool { return u.Builtin == "text editing" }) {
			t.Errorf("macOS KeyUses(%v) has no text editing", k)
		}
	})
}

func TestParseKeystroke(t *testing.T) {
	mod := modKey()
	for in, want := range map[string]Keystroke{
		"enter":                               {Key: KeyEnter},
		"shift-tab":                           {Mods: ModShift, Key: KeyTab},
		"mod-shift-z":                         {Mods: mod | ModShift, Key: "z"},
		"Mod-K":                               {Mods: mod, Key: "k"},
		" ctrl-alt-f12 ":                      {Mods: ModCtrl | ModAlt, Key: KeyF12},
		"control-option-command-super-insert": {Mods: ModCtrl | ModAlt | ModCmd, Key: KeyInsert},
		"ctrl--":                              {Mods: ModCtrl, Key: "-"},
		"-":                                   {Key: "-"},
		"mod-+":                               {Mods: mod, Key: "+"},
		"*":                                   {Key: "*"},
		"alt-ß":                               {Mods: ModAlt, Key: "ß"},
		"shift-/":                             {Mods: ModShift, Key: "/"},
		"pagedown":                            {Key: KeyPageDown},
		"menu":                                {Key: KeyMenu},
		"cmd-space":                           {Mods: ModCmd, Key: KeySpace},
		"mod-ctrl-é":                          {Mods: mod | ModCtrl, Key: "é"},
	} {
		got, err := ParseKeystroke(in)
		if err != nil || got != want {
			t.Errorf("ParseKeystroke(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for in, msg := range map[string]string{
		"":         "no key",
		"shift":    "no key",
		"mod-":     "no key",
		"mod-ctrl": "no key",
		"esc":      "unknown key",
		"return":   "unknown key",
		"del":      "unknown key",
		"pgup":     "unknown key",
		"f13":      "unknown key",
		"plus":     "unknown key",
		"mod-ab":   "unknown key",
		"mod-\t":   "no key",
		"hyper-x":  "bad modifier",
		"mod--x":   "bad modifier",
	} {
		if _, err := ParseKeystroke(in); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("ParseKeystroke(%q) error %v, want %q", in, err, msg)
		}
	}
}

func TestKeystrokeStringAndLabel(t *testing.T) {
	mod := modKey()
	other := ModCtrl // the modifier that is not "mod"
	if mod == ModCtrl {
		other = ModCmd
	}
	otherName := map[Modifiers]string{ModCtrl: "ctrl", ModCmd: "cmd"}[other]
	for _, c := range []struct {
		k    Keystroke
		want string
	}{
		{Keystroke{}, ""},
		{Keystroke{Key: KeyEnter}, "enter"},
		{Keystroke{Mods: ModShift | mod, Key: "k"}, "mod-shift-k"},
		{Keystroke{Mods: ModShift | ModAlt | other | mod, Key: KeyF5}, "mod-" + map[string]string{"ctrl": "ctrl-alt-shift", "cmd": "alt-shift-cmd"}[otherName] + "-f5"},
		{Keystroke{Mods: mod, Key: "-"}, "mod--"},
		{Keystroke{Key: "-"}, "-"},
	} {
		if got := c.k.String(); got != c.want {
			t.Errorf("%+v.String() = %q, want %q", c.k, got, c.want)
		}
		if c.k == (Keystroke{}) {
			continue
		}
		if back, err := ParseKeystroke(c.k.String()); err != nil || back != c.k {
			t.Errorf("round trip of %q: %+v, %v", c.want, back, err)
		}
	}
	app := newApp(nil, nil)
	k := Keystroke{Mods: ModShift | mod, Key: "k"}
	want := "Ctrl+Shift+K"
	if runtime.GOOS == "darwin" {
		want = "⇧⌘K"
	}
	if got := app.KeystrokeLabel(k); got != want {
		t.Errorf("KeystrokeLabel = %q, want %q", got, want)
	}
	if got := app.KeystrokeLabel(Keystroke{Key: KeyPageDown}); got != map[bool]string{true: "⇟", false: "PgDn"}[runtime.GOOS == "darwin"] {
		t.Errorf("pagedown label %q", got)
	}
	if got := app.KeystrokeLabel(Keystroke{Key: KeyF10, Mods: ModShift}); !strings.HasSuffix(got, "F10") {
		t.Errorf("f10 label %q", got)
	}
}

func TestKeystrokeText(t *testing.T) {
	type settings struct {
		Save  Keystroke `json:"save"`
		Unset Keystroke `json:"unset"`
	}
	s := settings{Save: Keystroke{Mods: modKey(), Key: "s"}}
	b, err := json.Marshal(s)
	if err != nil || string(b) != `{"save":"mod-s","unset":""}` {
		t.Fatalf("marshal %s %v", b, err)
	}
	var back settings
	if err := json.Unmarshal(b, &back); err != nil || back != s {
		t.Fatalf("unmarshal %+v %v", back, err)
	}
	if err := json.Unmarshal([]byte(`{"save":"mod-esc"}`), &back); err == nil || !strings.Contains(err.Error(), "unknown key") {
		t.Fatalf("bad keystroke accepted: %v", err)
	}
}

// Bindings with unknown keys or without an action never fire and never
// panic: BindKeys, SetKeyBindings and SetMenus return the error and report
// it to OnError, and the valid bindings of the same call still work.
func TestInvalidBindingsAreReported(t *testing.T) {
	var log []string
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().ID("root").On(testKeyA.Handle(func(cx *Cx) error { log = append(log, "a"); return nil }))
	}))
	var bindErr, setErr, menuErr error
	var uses []KeyUse
	h.Run(func(app *App) {
		bindErr = app.BindKeys(Key("mod-esc", testKeyA), Key("mod-j", testKeyA))
		setErr = app.SetKeyBindings(Key("mod-j", testKeyA), Keystroke{Key: "esc"}.Bind(testKeyA),
			Keystroke{}.Bind(testKeyA), Key("f5", nil), Keystroke{Mods: 1 << 6, Key: "a"}.Bind(testKeyA))
		menuErr = app.SetMenus(Menu{Title: "T", Items: []MenuItem{
			{Title: "Bad", Keys: "mod-pgup", Action: testKeyA},
			{Title: "Good", Keys: "mod-g", Action: testKeyA},
		}})
		uses = app.KeyBindings()
	})
	for _, c := range []struct {
		name string
		err  error
		want []string
	}{
		{"BindKeys", bindErr, []string{`ui: key binding for test.keys_a: unknown key "esc" in keystroke "mod-esc"`}},
		{"SetKeyBindings", setErr, []string{`ui: key binding for test.keys_a: unknown key "esc"`,
			"ui: key binding for test.keys_a: keystroke has no key", `ui: key binding "f5" has no action`,
			"ui: key binding for test.keys_a: keystroke has unknown modifiers 0x40"}},
		{"SetMenus", menuErr, []string{`ui: menu item "T > Bad": unknown key "pgup" in keystroke "mod-pgup"`}},
	} {
		for _, w := range c.want {
			if c.err == nil || !strings.Contains(c.err.Error(), w) {
				t.Errorf("%s error %v, want %q", c.name, c.err, w)
			}
		}
	}
	if errs := h.Errors(); len(errs) != 6 {
		t.Fatalf("OnError got %d errors: %v", len(errs), errs)
	}
	var got []string
	for _, u := range uses {
		got = append(got, u.Keys.String()+"@"+u.Menu)
	}
	if !slices.Equal(got, []string{"mod-j@", "mod-g@T > Good"}) {
		t.Fatalf("KeyBindings %v", got)
	}
	for _, k := range []string{"mod-j", "mod-g", "mod-pageup", "f5"} {
		if err := h.Press(k); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(log, ",") != "a,a" {
		t.Fatalf("dispatched %v", log)
	}
	if err := h.Press("esc"); err == nil {
		t.Fatal("Press accepted an unknown key")
	}
}

var (
	testKeyA = NewAction("test.keys_a", Interact)
	testKeyB = NewActionOf[int]("test.keys_b", Interact)
)

func TestEditableTextInputKey(t *testing.T) {
	for key := range namedKeys {
		if editableTextInputKey(platform.KeyEvent{Key: string(key)}) != (key == KeySpace) {
			t.Errorf("unexpected text input classification for %q", key)
		}
	}
	for _, c := range []struct {
		event platform.KeyEvent
		want  bool
	}{
		{platform.KeyEvent{Key: "q"}, true},
		{platform.KeyEvent{Key: "é", Mods: platform.ModShift}, true},
		{platform.KeyEvent{Key: string(KeySpace), Mods: platform.ModShift}, true},
		{platform.KeyEvent{Key: "\t"}, false},
		{platform.KeyEvent{Key: "ab"}, false},
		{platform.KeyEvent{Key: "k", Mods: platform.ModAlt, Text: "k"}, false},
		{platform.KeyEvent{Key: "k", Mods: platform.ModAlt, Text: "k", TextInputCandidate: true}, true},
		{platform.KeyEvent{Key: "k", Mods: platform.ModAlt, Text: "\t˚", TextInputCandidate: true}, true},
		{platform.KeyEvent{Key: "k", Mods: platform.ModAlt, Text: "\t", TextInputCandidate: true}, false},
		{platform.KeyEvent{Key: "k", Mods: platform.ModCtrl, Text: "k", TextInputCandidate: true}, false},
		{platform.KeyEvent{Key: "s", Mods: platform.ModCmd, Text: "s", TextInputCandidate: true}, false},
	} {
		if got := editableTextInputKey(c.event); got != c.want {
			t.Errorf("editableTextInputKey(%+v) = %v, want %v", c.event, got, c.want)
		}
	}
}

func TestEditableLayoutText(t *testing.T) {
	var value string
	var calls int
	h := headless(t, newView(func(*Cx) Element {
		return Div().On(testKeyA.Handle(func(*Cx) error { calls++; return nil })).
			Child(TextField("field", value).OnChange(func(_ *Cx, s string) { value = s }))
	}))
	h.Run(func(a *App) { a.BindKeys(Key("q", testKeyA), Key("alt-k", testKeyA)) })
	h.Focus("field")
	alt := platform.KeyEvent{Down: true, Key: "k", Mods: platform.ModAlt, Text: "k"}
	var handled bool
	h.do(func() { handled = h.w.key(alt) })
	if !handled || calls != 1 || value != "" {
		t.Fatalf("Alt+K: handled %v, shortcut calls %d, text %q", handled, calls, value)
	}
	alt.TextInputCandidate = true
	for _, e := range []platform.KeyEvent{
		alt, // Same layout text, but the backend will commit it.
		{Down: true, Key: "q", Text: "@", TextInputCandidate: true},                        // German AltGr+Q.
		{Down: true, Key: "k", Mods: platform.ModAlt, Text: "˚", TextInputCandidate: true}, // Option+K.
	} {
		want := value + e.Text
		h.do(func() { handled = h.w.key(e) })
		if handled || calls != 1 {
			t.Fatalf("%+v: handled %v, shortcut calls %d", e, handled, calls)
		}
		h.do(func() { h.w.textInput(e.Text) })
		if value != want {
			t.Fatalf("%+v: field = %q, want %q", e, value, want)
		}
	}
	noErrors(t, h)
}

func TestEditablePrintableShortcuts(t *testing.T) {
	var line, area, password, document, query string
	var bound, menu int
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().
			On(testKeyA.Handle(func(*Cx) error { bound++; return nil })).
			On(testKeyB.Handle(func(*Cx, int) error { menu++; return nil })).
			Child(
				TextField("line", line).OnChange(func(_ *Cx, s string) { line = s }),
				TextArea("area", area).Rows(2).OnChange(func(_ *Cx, s string) { area = s }),
				TextField("password", password).Secure().OnChange(func(_ *Cx, s string) { password = s }),
				Editor("document", document).Rows(2).OnChange(func(_ *Cx, s string) { document = s }),
				SearchField("query", query).OnChange(func(_ *Cx, s string) { query = s }),
				NumberField("number", 0))
	}))
	keys := []string{"q", "shift-q", "space"}
	h.Run(func(a *App) {
		m := Menu{Title: "Edit"}
		for _, key := range keys {
			a.BindKeys(Key(key, testKeyA))
			m.Items = append(m.Items, MenuItem{Title: key, Keys: key, Action: testKeyB.With(1)})
		}
		a.SetMenus(m)
	})
	for _, id := range []string{"line", "area", "password", "document", "query"} {
		h.Focus(id)
		for _, key := range keys {
			must(t, h.Press(key))
		}
		if text, _, _ := h.FieldText(id); text != "qQ " || bound != 0 || menu != 0 {
			t.Fatalf("%s: text %q, binding calls %d, menu calls %d", id, text, bound, menu)
		}
	}
	// A number field owns typing even when it will reject the character.
	h.Focus("number")
	must(t, h.Press("q"))
	if h.Focused() != "number" || bound != 0 || menu != 0 {
		t.Fatalf("focus %q, binding calls %d, menu calls %d", h.Focused(), bound, menu)
	}
	noErrors(t, h)
}

func TestEditableShortcutPriority(t *testing.T) {
	var value string
	var calls, local int
	var lastKey KeyEvent
	var recorded []string
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().On(testKeyA.Handle(func(*Cx) error { calls++; return nil })).Child(
			Div().ID("parent").OnKeyDown(func(_ *Cx, e KeyEvent) bool {
				lastKey = e
				if e.Key != "q" {
					return false
				}
				local++
				return true
			}).Child(TextField("field", value).OnChange(func(_ *Cx, s string) { value = s })),
			Div().ID("rec").RecordKeys(func(_ *Cx, k Keystroke) { recorded = append(recorded, k.String()) }).
				Child(TextField("field", value).OnChange(func(_ *Cx, s string) { value = s })),
			TextField("readonly", "").ReadOnly(true), TextField("disabled", "").Disabled(true), Button("button", "OK"))
	}))
	h.Run(func(a *App) {
		a.BindKeys(Key("q", testKeyA), Key("shift-/", testKeyA), Key("mod-s", testKeyA),
			Key("ctrl-k", testKeyA), Key("f5", testKeyA))
		a.SetMenus(Menu{Title: "Edit", Items: []MenuItem{
			{Title: "Cancel", Keys: "escape", Action: testKeyA},
			{Title: "Action", Keys: "alt-k", Action: testKeyA},
		}})
	})
	h.Focus("parent/field")
	must(t, h.Press("q"))
	if local != 1 || calls != 0 || value != "" {
		t.Fatalf("local calls %d, shortcut calls %d, text %q", local, calls, value)
	}
	for i, key := range []string{"mod-s", "ctrl-k", "alt-k", "f5", "escape"} {
		must(t, h.Press(key))
		if calls != i+1 || h.Focused() != "parent/field" {
			t.Fatalf("%s: shortcut calls %d, focus %q", key, calls, h.Focused())
		}
	}
	alt := platform.KeyEvent{Down: true, Key: "k", Mods: platform.ModAlt, Text: "k"}
	beforeMenu := calls
	var handled bool
	h.do(func() { handled = h.w.key(alt) })
	if !handled || calls != beforeMenu+1 || lastKey != (KeyEvent{Key: "k", Mods: ModAlt, Text: "k"}) {
		t.Fatalf("Alt+K: local key %+v, handled %v, menu calls %d", lastKey, handled, calls-beforeMenu)
	}
	alt.TextInputCandidate = true
	h.do(func() { handled = h.w.key(alt) })
	if handled || calls != beforeMenu+1 || value != "" {
		t.Fatalf("Option+K: handled %v, menu calls %d, text %q", handled, calls-beforeMenu, value)
	}
	for _, id := range []string{"readonly", "disabled", "button"} {
		h.Focus(id)
		if id != "disabled" && h.Focused() != id {
			t.Fatalf("focus %q, want %q", h.Focused(), id)
		}
		before := calls
		must(t, h.Press("q"))
		if calls != before+1 {
			t.Fatalf("%s: q did not trigger the binding", id)
		}
	}
	h.Focus("rec/field")
	before := calls
	must(t, h.Press("q"))
	must(t, h.Press("shift-/"))
	if !slices.Equal(recorded, []string{"q", "shift-/"}) || calls != before || value != "" {
		t.Fatalf("recorded %v, shortcut calls %d, text %q", recorded, calls-before, value)
	}
	noErrors(t, h)
}

// SetKeyBindings replaces BindKeys bindings; KeyBindings, KeyUses and
// KeyConflicts report them with menu items and framework keys.
func TestKeyBindingQueries(t *testing.T) {
	var log []string
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").
			On(testKeyA.Handle(func(cx *Cx) error { log = append(log, "a"); return nil })).
			On(testKeyB.Handle(func(cx *Cx, n int) error { log = append(log, "b"+string(rune('0'+n))); return nil }))
	})
	h := headless(t, v)
	var uses, enterUses []KeyUse
	var conflicts []Keystroke
	modK := Keystroke{Mods: modKey(), Key: "k"}
	h.Run(func(app *App) {
		app.BindKeys(Key("mod-j", testKeyA))
		app.SetKeyBindings(modK.Bind(testKeyA), Key("mod-l", testKeyB.With(1)))
		app.SetMenus(Menu{Title: "Edit", Items: []MenuItem{
			{Title: "Kill", Keys: "mod-k", Action: testKeyB.With(2)},
			{Title: "No keys", Action: testKeyA},
			MenuSeparator,
		}})
		uses = app.KeyBindings()
		conflicts = app.KeyConflicts()
		enterUses = app.KeyUses(Keystroke{Key: KeyEnter})
	})
	var got []string
	for _, u := range uses {
		got = append(got, u.Keys.String()+"="+u.Action.Name()+"@"+u.Menu)
	}
	if want := []string{"mod-k=test.keys_a@", "mod-l=test.keys_b@", "mod-k=test.keys_b@Edit > Kill"}; !slices.Equal(got, want) {
		t.Fatalf("KeyBindings %v, want %v", got, want)
	}
	if !slices.Equal(conflicts, []Keystroke{modK}) {
		t.Fatalf("KeyConflicts %v", conflicts)
	}
	var what []string
	for _, u := range enterUses {
		what = append(what, u.Builtin)
	}
	if !slices.Contains(what, "text editing") || !slices.Contains(what, "activate") || slices.Index(what, "text editing") > slices.Index(what, "activate") {
		t.Fatalf("KeyUses(enter) %v", what)
	}
	for _, k := range []string{"mod-j", "mod-k", "mod-l"} {
		if err := h.Press(k); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(log, ",") != "a,b1" {
		t.Fatalf("dispatched %v (mod-j must be gone, mod-k goes to the binding)", log)
	}
	var kUses []KeyUse
	h.Run(func(app *App) { kUses = app.KeyUses(modK) })
	// A macOS menu item with Command takes the key before the window.
	menuFirst := runtime.GOOS == "darwin"
	if len(kUses) != 2 || (kUses[0].Menu != "") != menuFirst || (kUses[1].Menu == "Edit > Kill") == menuFirst {
		t.Fatalf("KeyUses(mod-k) %+v", kUses)
	}
	if runtime.GOOS == "darwin" {
		var quit []KeyUse
		var macConflicts []Keystroke
		h.Run(func(app *App) {
			app.SetKeyBindings(Key("mod-q", testKeyA))
			quit = app.KeyUses(Keystroke{Mods: ModCmd, Key: "q"})
			macConflicts = app.KeyConflicts()
		})
		if len(quit) != 2 || quit[0].Builtin != "macOS menu: Quit" || quit[1].Action == nil {
			t.Fatalf("KeyUses(mod-q) %+v", quit)
		}
		if !slices.Contains(macConflicts, Keystroke{Mods: ModCmd, Key: "q"}) {
			t.Fatalf("mod-q not reported: %v", macConflicts)
		}
	}
	if runtime.GOOS == "windows" {
		// A binding takes Alt+F4 before Windows closes the window.
		altF4 := Keystroke{Mods: ModAlt, Key: KeyF4}
		var closeUses []KeyUse
		var winConflicts []Keystroke
		h.Run(func(app *App) {
			app.SetKeyBindings(altF4.Bind(testKeyA))
			closeUses = app.KeyUses(altF4)
			winConflicts = app.KeyConflicts()
		})
		if len(closeUses) != 2 || closeUses[0].Action == nil || closeUses[1].Builtin != "Windows: close window" {
			t.Fatalf("KeyUses(alt-f4) %+v", closeUses)
		}
		if !slices.Contains(winConflicts, altF4) {
			t.Fatalf("alt-f4 not reported: %v", winConflicts)
		}
	}
}

func TestSubmenuKeyBindings(t *testing.T) {
	var calls []int
	h := headless(t, newView(func(*Cx) Element {
		return Div().On(testKeyB.Handle(func(_ *Cx, n int) error {
			calls = append(calls, n)
			return nil
		}))
	}))
	h.Run(func(app *App) {
		must(t, app.SetMenus(Menu{Title: "Edit", Items: []MenuItem{
			{Title: "Find", Keys: "f6", Action: testKeyB.With(2), Items: []MenuItem{
				{Title: "Find Next", Keys: "f6", Action: testKeyB.With(1)},
				{Title: "Locked item", Keys: "f6", Action: testKeyB.With(3), Disabled: true},
				{Title: "Disabled shortcut", Keys: "f7", Action: testKeyB.With(4), Disabled: true},
			}},
			{Title: "Locked submenu", Disabled: true, Items: []MenuItem{
				{Title: "Duplicate key", Keys: "f6", Action: testKeyB.With(5)},
				{Title: "Hidden shortcut", Keys: "f8", Action: testKeyB.With(6)},
			}},
		}}))
		bindings, uses, conflicts := app.KeyBindings(), app.KeyUses(Keystroke{Key: "f6"}), app.KeyConflicts()
		const want = "Edit > Find > Find Next"
		for _, list := range [][]KeyUse{bindings, uses} {
			if len(list) != 1 || list[0].Menu != want {
				t.Errorf("bindings/uses = %+v, want just %q", list, want)
			}
		}
		if len(conflicts) != 0 {
			t.Errorf("conflicts = %v", conflicts)
		}
		for _, key := range []KeyName{"f7", "f8"} {
			if uses := app.KeyUses(Keystroke{Key: key}); len(uses) != 0 {
				t.Errorf("disabled %s uses = %+v", key, uses)
			}
		}
	})
	for _, key := range []string{"f6", "f7", "f8"} {
		must(t, h.Press(key))
	}
	if !slices.Equal(calls, []int{1}) {
		t.Errorf("shortcut callbacks = %v", calls)
	}
}

func TestNativeUnavailableMenuKeyUses(t *testing.T) {
	app := newApp(nil, nil)
	key, _ := ParseKeystroke("mod-h")
	must(t, app.SetKeyBindings(key.Bind(testKeyA)))
	must(t, app.SetMenus(
		Menu{Title: "File", Items: []MenuItem{
			{Title: "Locked", Keys: "mod-h", Disabled: true, Action: testKeyA},
			{Title: "Inactive parent", Disabled: true, Items: []MenuItem{
				{Title: "Child", Keys: "mod-h", Action: testKeyA},
				{Title: "Control child", Keys: "ctrl-f9", Action: testKeyA},
			}},
			{Title: "Settings…", Role: MenuItemRoleSettings, Keys: "mod-h", Action: testKeyA},
			{Title: "Without action", Keys: "ctrl-f9"},
			{Title: "Plain disabled", Keys: "f8", Disabled: true, Action: testKeyA},
		}},
		Menu{Title: "Help", Role: MenuRoleHelp, Items: []MenuItem{{Title: "About…", Role: MenuItemRoleAbout, Keys: "mod-h", Disabled: true}}},
	))
	bindings := app.KeyBindings()
	if len(bindings) != 2 || bindings[0].Menu != "" || bindings[1].Menu != "File > Settings…" {
		t.Fatalf("KeyBindings = %+v", bindings)
	}
	uses := app.KeyUses(key)
	if runtime.GOOS == "darwin" {
		want := []string{"Help > About…", "File > Settings…", "macOS menu: Hide", "File > Locked", "File > Inactive parent > Child", ""}
		if len(uses) != len(want) {
			t.Fatalf("KeyUses(mod-h) = %+v", uses)
		}
		for i, u := range uses {
			if u.Menu+u.Builtin != want[i] || (u.Action != nil) != (i == 1 || i == 5) {
				t.Errorf("KeyUses(mod-h)[%d] = %+v, want %q", i, u, want[i])
			}
		}
	} else if len(uses) != 2 || uses[0].Menu != "" || uses[1].Menu != "File > Settings…" {
		t.Errorf("KeyUses(mod-h) = %+v", uses)
	}

	ctrl := Keystroke{Mods: ModCtrl, Key: KeyF9}
	uses = app.KeyUses(ctrl)
	macOS := runtime.GOOS == "darwin"
	if macOS {
		if len(uses) != 2 || uses[0].Menu != "File > Inactive parent > Control child" ||
			uses[1].Menu != "File > Without action" || uses[0].Action != nil || uses[1].Action != nil {
			t.Errorf("KeyUses(ctrl-f9) = %+v", uses)
		}
	} else if len(uses) != 0 {
		t.Errorf("KeyUses(ctrl-f9) = %+v", uses)
	}
	if conflicts := app.KeyConflicts(); !slices.Contains(conflicts, key) || slices.Contains(conflicts, ctrl) != macOS {
		t.Errorf("KeyConflicts = %v", conflicts)
	}
	if uses := app.KeyUses(Keystroke{Key: KeyF8}); len(uses) != 0 {
		t.Errorf("KeyUses(f8) = %+v", uses)
	}
	fullScreen := Keystroke{Mods: ModCtrl | ModCmd, Key: "f"}
	checkFullScreen := func(want bool) {
		if got := slices.ContainsFunc(app.KeyUses(fullScreen), func(u KeyUse) bool { return u.Builtin == "macOS menu: Enter Full Screen" }); got != want {
			t.Errorf("default full screen shortcut listed = %v, want %v", got, want)
		}
	}
	checkFullScreen(macOS)
	// English title without MenuRoleWindow no longer suppresses default Window.
	must(t, app.SetMenus(Menu{Title: "Window", Items: []MenuItem{{Title: "Custom"}}}))
	checkFullScreen(macOS)
	must(t, app.SetMenus(Menu{Title: "窗口", Role: MenuRoleWindow, Items: []MenuItem{{Title: "Custom"}}}))
	checkFullScreen(false)
	must(t, app.SetMenus(Menu{Title: "窗口", Role: MenuRoleWindow, Items: []MenuItem{{Title: "About", Role: MenuItemRoleAbout}}}))
	checkFullScreen(macOS)
}

func TestMacOSMenuKeyUseOrder(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS native menu ordering")
	}
	menu := func(title string, role MenuRole, item string) Menu {
		return Menu{Title: title, Role: role, Items: []MenuItem{{Title: item, Keys: "mod-m", Action: testKeyA}}}
	}
	file := menu("File", MenuRoleNone, "Command")
	help := menu("帮助", MenuRoleHelp, "Search")
	view := menu("View", MenuRoleNone, "Command")
	window := menu("窗口", MenuRoleWindow, "Custom")
	const minimize = "macOS menu: Minimize"
	for _, tt := range []struct {
		name  string
		menus []Menu
		want  []string
	}{
		{"default Window before Help", []Menu{file, help, view},
			[]string{"File > Command", minimize, "帮助 > Search", "View > Command"}},
		{"custom Window stays after Help", []Menu{file, help, window},
			[]string{"File > Command", "帮助 > Search", "窗口 > Custom"}},
		{"no Help", []Menu{file, view}, []string{"File > Command", "View > Command", minimize}},
		{"relocated item from Help", []Menu{file, {Title: "帮助", Role: MenuRoleHelp, Items: []MenuItem{
			{Title: "Settings", Keys: "mod-m", Role: MenuItemRoleSettings, Action: testKeyA},
		}}, view}, []string{"帮助 > Settings", "File > Command", minimize, "View > Command"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := newApp(nil, nil)
			must(t, app.SetMenus(tt.menus...))
			var got []string
			for _, use := range app.KeyUses(Keystroke{Mods: ModCmd, Key: "m"}) {
				got = append(got, use.Menu+use.Builtin)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("KeyUses(Command+M) = %v, want %v", got, tt.want)
			}
		})
	}
}

// A focused recorder gets every key press, before text fields, OnKeyDown,
// bindings, menus and framework keys; modifier-only presses and repeats
// are dropped.
func TestRecordKeys(t *testing.T) {
	var log []string
	var got []string
	recording := true
	text := ""
	v := newView(func(cx *Cx) Element {
		rec := Div().ID("rec").Width(100).Height(20)
		if recording {
			rec.RecordKeys(func(cx *Cx, k Keystroke) {
				got = append(got, k.String())
				if k == (Keystroke{Key: KeyEscape}) {
					recording = false
				}
			})
		}
		return Div().ID("root").Column().
			On(testKeyA.Handle(func(cx *Cx) error { log = append(log, "binding"); return nil })).
			OnKeyDown(func(cx *Cx, e KeyEvent) bool { log = append(log, "keydown "+string(e.Key)); return false }).
			Child(rec).
			Child(TextField("t", text).OnChange(func(_ *Cx, s string) { text = s }).Width(100))
	})
	h := headless(t, v)
	h.Run(func(app *App) {
		app.BindKeys(Key("mod-k", testKeyA))
		app.SetMenus(Menu{Title: "T", Items: []MenuItem{{Title: "M", Keys: "mod-m", Action: testKeyA}}})
	})
	fw := &fakeWindow{}
	h.do(func() { h.w.plat = fw })
	if err := h.Click("root/rec"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fw.captures, []bool{true}) {
		t.Fatalf("capture after focusing the recorder: %v", fw.captures)
	}
	for _, k := range []string{"mod-k", "mod-m", "tab", "shift-tab", "a", "mod-shift-/"} {
		if err := h.Press(k); err != nil {
			t.Fatal(err)
		}
	}
	h.do(func() {
		h.w.key(platform.KeyEvent{Down: true, Key: "shift", Mods: platform.ModShift})
		h.w.key(platform.KeyEvent{Down: true, Key: "a", Text: "a", Repeat: true})
		h.w.key(platform.KeyEvent{Down: true, Key: ""})
	})
	if len(log) != 0 || text != "" || h.w.focus != "root/rec" {
		t.Fatalf("keys leaked while recording: log %v text %q focus %q", log, text, h.w.focus)
	}
	if err := h.Press("escape"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"mod-k", "mod-m", "tab", "shift-tab", "a", "mod-shift-/", "escape"}; !slices.Equal(got, want) {
		t.Fatalf("recorded %v, want %v", got, want)
	}
	if !slices.Equal(fw.captures, []bool{true, false}) {
		t.Fatalf("capture after recording: %v", fw.captures)
	}
	if err := h.Press("mod-k"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(log, []string{"keydown k", "binding"}) {
		t.Fatalf("after recording: %v", log)
	}
}
