package core

import (
	"errors"
	"reflect"
	"runtime"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestNumberGroupingAndNumberFormatPublicAPI(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(NumberGrouping{}); got != 11 {
			t.Fatalf("sizeof(NumberGrouping) = %d, want 11", got)
		}
		if got := unsafe.Sizeof(NumberFormat{}); got != 48 {
			t.Fatalf("sizeof(NumberFormat) = %d, want 48", got)
		}
		if got := unsafe.Sizeof(Locale{}); got != 136 {
			t.Fatalf("sizeof(Locale) = %d, want 136", got)
		}
		if typeContainsPointer(reflect.TypeFor[NumberGrouping]()) {
			t.Fatal("NumberGrouping must be pointer-free")
		}
	}

	var def NumberGrouping
	if !def.IsDefault() || def.Disabled() || def.GroupCount() != 0 || def.GroupSize(0) != 0 || def.RepeatLast() {
		t.Fatalf("zero NumberGrouping unexpected state: %+v", def)
	}

	dis := DisabledNumberGrouping()
	if dis.IsDefault() || !dis.Disabled() || dis.GroupCount() != 0 || dis.GroupSize(0) != 0 || dis.RepeatLast() {
		t.Fatalf("DisabledNumberGrouping unexpected state: %+v", dis)
	}

	for _, bad := range [][]int{
		nil,
		{},
		{0},
		{-3},
		{3, 0},
		{10},
		{1, 2, 3, 4, 5, 6, 7, 8, 9},
	} {
		if g, ok := NewNumberGrouping(true, bad...); ok || !g.IsDefault() {
			t.Fatalf("NewNumberGrouping(true, %v) = (%+v, %v), want (zero, false)", bad, g, ok)
		}
	}

	pat, ok := NewNumberGrouping(true, 3, 2)
	if !ok || pat.IsDefault() || pat.Disabled() || pat.GroupCount() != 2 || !pat.RepeatLast() {
		t.Fatalf("NewNumberGrouping(true, 3, 2) = (%+v, %v)", pat, ok)
	}
	if pat.GroupSize(-1) != 0 || pat.GroupSize(0) != 3 || pat.GroupSize(1) != 2 || pat.GroupSize(2) != 0 {
		t.Fatalf("GroupSize bounds mismatch: %d %d %d %d", pat.GroupSize(-1), pat.GroupSize(0), pat.GroupSize(1), pat.GroupSize(2))
	}
	nonRepeat, okNon := NewNumberGrouping(false, 3)
	if !okNon || nonRepeat.GroupCount() != 1 || nonRepeat.GroupSize(0) != 3 || nonRepeat.RepeatLast() {
		t.Fatalf("NewNumberGrouping(false, 3) = (%+v, %v)", nonRepeat, okNon)
	}

	// numberGroupingFromPlatform covers disabled, valid pattern, invalid patterns, and unset.
	if got := numberGroupingFromPlatform(platform.NumberGrouping{Kind: platform.NumberGroupingDisabled}); !got.Disabled() {
		t.Fatalf("disabled platform grouping = %+v", got)
	}
	if got := numberGroupingFromPlatform(platform.NumberGrouping{Kind: platform.NumberGroupingPattern, Sizes: [8]uint8{4, 2}, Count: 2}); got.GroupCount() != 2 || got.RepeatLast() || got.GroupSize(0) != 4 || got.GroupSize(1) != 2 {
		t.Fatalf("pattern platform grouping = %+v", got)
	}
	for _, badPlat := range []platform.NumberGrouping{
		{},
		{Kind: platform.NumberGroupingPattern, Count: 0},
		{Kind: platform.NumberGroupingPattern, Count: 9},
		{Kind: platform.NumberGroupingPattern, Count: 1, Sizes: [8]uint8{0}},
		{Kind: platform.NumberGroupingPattern, Count: 1, Sizes: [8]uint8{10}},
	} {
		if got := numberGroupingFromPlatform(badPlat); !got.IsDefault() {
			t.Fatalf("invalid platform grouping %+v decoded to %+v, want default", badPlat, got)
		}
	}

	// Manual NumberGrouping alone pairs with RegionalFormat so direct RegionalFormat mutation drops it.
	manual := normalizeLocale(Locale{RegionalFormat: "de-DE", NumberGrouping: DisabledNumberGrouping()})
	if nf := manual.ResolvedNumberFormat(); !nf.CustomGrouping || !nf.Grouping.Disabled() {
		t.Fatalf("manual DisabledNumberGrouping not honored: %+v", nf)
	}
	mut := manual
	mut.RegionalFormat = "en-US"
	if nf := mut.ResolvedNumberFormat(); nf.CustomGrouping || nf.Grouping.Disabled() {
		t.Fatalf("mutated RegionalFormat did not drop manual NumberGrouping: %+v", nf)
	}

	// ResolvedNumberFormat must be 0 allocs/op on steady calls for ASCII tags.
	de := Locale{RegionalFormat: "de-DE"}
	allocs := testing.AllocsPerRun(100, func() {
		_ = de.ResolvedNumberFormat()
	})
	if allocs != 0 {
		t.Fatalf("Locale.ResolvedNumberFormat allocs/op = %v, want 0", allocs)
	}
	// Fallback paths (already lowercase, underscore/suffix, non-ASCII, over-64B tag) stay equivalent.
	if nf := (Locale{RegionalFormat: "de_DE.UTF-8"}).ResolvedNumberFormat(); nf.DecimalSeparator != "," || nf.GroupingSeparator != "." {
		t.Fatalf("de_DE.UTF-8 = %+v", nf)
	}
	if nf := (Locale{RegionalFormat: "fr-fr"}).ResolvedNumberFormat(); nf.DecimalSeparator != "," {
		t.Fatalf("fr-fr = %+v", nf)
	}
	if nf := (Locale{RegionalFormat: "de-DE-x-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}).ResolvedNumberFormat(); nf.DecimalSeparator != "," {
		t.Fatalf("long tag fallback = %+v", nf)
	}
	if nf := (Locale{RegionalFormat: "DE-é"}).ResolvedNumberFormat(); nf.DecimalSeparator != "," {
		t.Fatalf("non-ASCII tag fallback = %+v", nf)
	}
}

type windowActiveTestComp struct {
	build func(*Cx) Element
}

func (c *windowActiveTestComp) Build(cx *Cx) Element {
	return c.build(cx)
}

func TestWindowActiveReactiveBuildEffectOracleAndClose(t *testing.T) {
	var buildVals []bool
	var effectVals []bool
	var pointerCancelActive *bool

	root := Mount(func(ic *InitContext) *windowActiveTestComp {
		Effect(ic, func(cx *Cx) func() {
			effectVals = append(effectVals, cx.WindowActive())
			return nil
		})
		return &windowActiveTestComp{
			build: func(cx *Cx) Element {
				buildVals = append(buildVals, cx.WindowActive())
				return Div().ID("box").
					Style(NewStyle().Width(100).Height(40).Build()).
					OnPointer(func(pcx *Cx, ev PointerEvent) bool {
						if ev.Phase == PointerCancel {
							v := pcx.WindowActive()
							pointerCancelActive = &v
						}
						return true
					})
			},
		}
	})

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                200,
		Height:               100,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root:                 root,
	})
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental initial active=true failed: %v", err)
	}
	if len(buildVals) == 0 || !buildVals[len(buildVals)-1] {
		t.Fatalf("initial buildVals = %v, want trailing true", buildVals)
	}
	if len(effectVals) == 0 || !effectVals[len(effectVals)-1] {
		t.Fatalf("initial effectVals = %v, want trailing true", effectVals)
	}

	// Capture pointer on "box" so SetWindowActive(false) triggers PointerCancel where
	// cx.WindowActive() must already observe false atomically with w.active.
	hc.win.sendPointer(PointerEvent{
		Phase:     PointerDown,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Button:    PointerButtonPrimary,
		Buttons:   PointerButtonsPrimary,
		Position:  Point{X: 20, Y: 20},
	})
	hc.SetWindowActive(false)
	if pointerCancelActive == nil || *pointerCancelActive {
		t.Fatalf("PointerCancel saw WindowActive=%v, want false", pointerCancelActive)
	}
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental active=false failed: %v", err)
	}
	if buildVals[len(buildVals)-1] || effectVals[len(effectVals)-1] {
		t.Fatalf("after deactivate: build=%v effect=%v, want trailing false", buildVals, effectVals)
	}

	hc.SetWindowActive(true)
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental active=true failed: %v", err)
	}
	if !buildVals[len(buildVals)-1] || !effectVals[len(effectVals)-1] {
		t.Fatalf("after reactivate: build=%v effect=%v, want trailing true", buildVals, effectVals)
	}

	// Nil / windowless / offline / verify-arena / closed guards.
	if (*Cx)(nil).WindowActive() {
		t.Fatal("nil Cx.WindowActive() must be false")
	}
	if (&Cx{app: hc.app}).WindowActive() {
		t.Fatal("windowless Cx.WindowActive() must be false")
	}
	if got := (&Cx{app: hc.app, win: hc.win, offline: &offlineNodeCtx{}}).WindowActive(); !got {
		t.Fatal("offline Cx.WindowActive() on active window must be true")
	}
	vTree := newVerifyTreeStore(hc.app)
	vTree.verifyWindowActive = false
	if got := (&Cx{app: hc.app, win: hc.win, tree: vTree}).WindowActive(); got {
		t.Fatal("verify-arena Cx.WindowActive() must read verifyWindowActive")
	}
	vTree.verifyWindowActive = true
	vTree.verifySourceTree = newTreeStore(hc.app)
	if got := (&Cx{app: hc.app, tree: vTree}).WindowActive(); got {
		t.Fatal("windowless verify-arena Cx.WindowActive() must return false")
	}

	// Closing one window in a shared app notifies WindowActive subscribers with false.
	sharedApp := NewApp()
	defer sharedApp.closeApp()
	var subVals []bool
	hcA := newTestHeadless(t, corebridge.HeadlessConfig{App: sharedApp, Width: 80, Height: 40, Root: Div()})
	var winActiveState bool
	hcB := newTestHeadless(t, corebridge.HeadlessConfig{
		App:    sharedApp,
		Width:  80,
		Height: 40,
		Root: Func(func(cx *Cx) Element {
			winActiveState = hcA.win.env.active.Get(cx)
			subVals = append(subVals, winActiveState)
			return Div()
		}),
	})
	defer hcB.Close()
	hcA.Frame()
	hcB.Frame()
	if !winActiveState {
		t.Fatal("expected hcB to observe hcA active=true before close")
	}
	hcA.Close()
	hcB.Frame()
	if len(subVals) == 0 || subVals[len(subVals)-1] {
		t.Fatalf("closing hcA did not notify WindowActive subscriber: %v", subVals)
	}
	if got := (&Cx{app: sharedApp, win: hcA.win}).WindowActive(); got {
		t.Fatal("closed window Cx.WindowActive() must return false")
	}
	hc.Close()

	// Real-window initial active=false -> true wakes reactive subscriber without dropping notification.
	rwApp := NewApp()
	defer rwApp.closeApp()
	var rwVals []bool
	rwWin := &Window{
		app: rwApp,
		env: newWindowEnvValues(rwApp, WindowInsets{}, 1, false),
	}
	rwApp.windows = append(rwApp.windows, rwWin)
	rwObs := newTestHeadless(t, corebridge.HeadlessConfig{
		App:    rwApp,
		Width:  80,
		Height: 40,
		Root: Func(func(cx *Cx) Element {
			rwVals = append(rwVals, rwWin.env.active.Get(cx))
			return Div()
		}),
	})
	defer rwObs.Close()
	wakes := 0
	rwObs.win.setOnNeedsFrame(func() { wakes++ })
	rwObs.Frame()
	if len(rwVals) == 0 || rwVals[len(rwVals)-1] {
		t.Fatalf("real_window initial active = %v, want false", rwVals)
	}
	wakes = 0
	rwWin.setActive(true)
	rwObs.Frame()
	if !rwVals[len(rwVals)-1] || wakes == 0 {
		t.Fatalf("real_window false->true did not wake/update subscriber: vals=%v wakes=%d", rwVals, wakes)
	}
}

func TestDivFocusTextInputAndPasteHooks(t *testing.T) {
	t.Run("nil_receivers_pruning_and_compareNodeInteract", func(t *testing.T) {
		var nilDiv *DivElement
		if nilDiv.OnFocus(func(*Cx) {}) != nil ||
			nilDiv.OnBlur(func(*Cx) {}) != nil ||
			nilDiv.OnTextInput(func(*Cx, string) {}) != nil ||
			nilDiv.OnPaste(func(*Cx, PasteEvent) bool { return true }) != nil {
			t.Fatal("nil DivElement callbacks must return nil")
		}
		d := Div()
		d.OnFocus(nil).OnBlur(nil).OnTextInput(nil).OnPaste(nil)
		if d.interact != nil {
			t.Fatal("nil callbacks must not allocate divInteract")
		}
		d.OnFocus(func(*Cx) {}).OnFocus(nil)
		d.OnBlur(func(*Cx) {}).OnBlur(nil)
		d.OnTextInput(func(*Cx, string) {}).OnTextInput(nil)
		d.OnPaste(func(*Cx, PasteEvent) bool { return true }).OnPaste(nil)
		if d.interact != nil {
			t.Fatal("clearing sole callback must prune divInteract to nil")
		}
		mk := func(ic *interactCold) *RenderNode {
			return &RenderNode{cold: &nodeCold{interact: ic}}
		}
		fn := func(*Cx) {}
		ti := func(*Cx, string) {}
		pa := func(*Cx, PasteEvent) bool { return true }
		for name, pair := range map[string][2]*interactCold{
			"focus":     {{onFocus: fn}, {}},
			"blur":      {{onBlur: fn}, {}},
			"textInput": {{onTextInput: ti}, {}},
			"paste":     {{onPaste: pa}, {}},
		} {
			if err := compareNodeInteract("/"+name, mk(pair[0]), mk(pair[1])); err == nil {
				t.Fatalf("compareNodeInteract(%s) unexpectedly matched", name)
			}
			if err := compareNodeInteract("/"+name+"-eq", mk(pair[0]), mk(pair[0])); err != nil {
				t.Fatalf("compareNodeInteract(%s-eq) failed: %v", name, err)
			}
		}
	})

	t.Run("focus_blur_order_disabled_dead_and_window_close_guards", func(t *testing.T) {
		var log []string
		var focusedDuringBlur, focusedDuringFocus NodeID
		aRef, bRef, dRef := NewRef(), NewRef(), NewRef()
		disableA := NewState(false)
		removeB := NewState(false)
		closeOnBlur := false
		var hc *headlessCore
		hc = newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				items := []Element{
					Div().ID("a").Ref(aRef).Focusable(true).Disabled(disableA.Get(cx)).
						Style(NewStyle().Width(60).Height(30).Build()).
						OnFocus(func(cx *Cx) {
							log = append(log, "a:focus")
						}).
						OnBlur(func(cx *Cx) {
							focusedDuringBlur = cx.FocusedNode()
							log = append(log, "a:blur")
							if closeOnBlur {
								hc.Close()
							}
						}),
				}
				if !removeB.Get(cx) {
					items = append(items, Div().ID("b").Ref(bRef).Focusable(true).
						Style(NewStyle().Width(60).Height(30).Build()).
						OnFocus(func(cx *Cx) {
							focusedDuringFocus = cx.FocusedNode()
							log = append(log, "b:focus")
						}).
						OnBlur(func(cx *Cx) {
							log = append(log, "b:blur")
						}))
				}
				items = append(items, Div().ID("d").Ref(dRef).Focusable(true).
					Style(NewStyle().Width(60).Height(30).Build()).
					OnFocus(func(cx *Cx) { log = append(log, "d:focus") }))
				return Column(items...)
			}),
		})
		defer hc.Close()
		hc.Frame()

		hc.Focus(uint64(aRef.NodeID()))
		hc.Frame()
		if len(log) != 1 || log[0] != "a:focus" {
			t.Fatalf("after focus a: log=%v", log)
		}
		// Refocusing same node does not re-emit blur/focus.
		hc.Focus(uint64(aRef.NodeID()))
		hc.Frame()
		if len(log) != 1 {
			t.Fatalf("same-node focus re-emitted callbacks: %v", log)
		}

		// Move a -> b: old.onBlur runs before new.onFocus, both observing FocusedNode == b.
		log = nil
		hc.Focus(uint64(bRef.NodeID()))
		hc.Frame()
		if len(log) != 2 || log[0] != "a:blur" || log[1] != "b:focus" {
			t.Fatalf("a->b order mismatch: %v", log)
		}
		if focusedDuringBlur != bRef.NodeID() || focusedDuringFocus != bRef.NodeID() {
			t.Fatalf("FocusedNode during blur/focus = (%d,%d), want %d",
				focusedDuringBlur, focusedDuringFocus, bRef.NodeID())
		}

		// Unmounting focused node b skips b:blur (flagDead).
		log = nil
		removeB.Set(true)
		hc.Focus(uint64(aRef.NodeID()))
		hc.Frame()
		if len(log) != 1 || log[0] != "a:focus" {
			t.Fatalf("dead node blur not skipped: %v", log)
		}

		// Disabling focused node a skips a:blur (flagDisabled).
		log = nil
		disableA.Set(true)
		hc.Focus(uint64(dRef.NodeID()))
		hc.Settle()
		if len(log) != 1 || log[0] != "d:focus" {
			t.Fatalf("disabled node blur not skipped: %v", log)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after div focus transitions failed: %v", err)
		}

		// Closing window during old.onBlur suppresses new.onFocus.
		disableA.Set(false)
		hc.Frame()
		hc.Focus(uint64(aRef.NodeID()))
		hc.Frame()
		log = nil
		closeOnBlur = true
		hc.Focus(uint64(dRef.NodeID()))
		hc.Frame()
		if len(log) != 1 || log[0] != "a:blur" {
			t.Fatalf("closed window during onBlur still dispatched onFocus: %v", log)
		}
	})

	t.Run("text_input_L15_hotkey_protection_utf8_and_sync_async_paste", func(t *testing.T) {
		var typed []string
		var pasted []string
		var hotkeyCount int
		divRef := NewRef()
		plainRef := NewRef()
		hotAct := NewAction("core_pre_1.hotkey", Interact)
		app := NewApp()
		defer app.closeApp()
		app.On(hotAct.Handle(func(*Cx) error {
			hotkeyCount++
			return nil
		}))
		if err := app.BindKeys(
			Key("x", hotAct),
			Key(string(KeySpace), hotAct),
		); err != nil {
			t.Fatal(err)
		}
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:                  app,
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				return Column(
					Div().ID("inp").Ref(divRef).Focusable(true).
						Style(NewStyle().Width(120).Height(30).Build()).
						OnTextInput(func(cx *Cx, s string) { typed = append(typed, s) }).
						OnPaste(func(cx *Cx, ev PasteEvent) bool {
							pasted = append(pasted, ev.Text)
							return true
						}),
					Div().ID("plain").Ref(plainRef).Focusable(true).
						Style(NewStyle().Width(120).Height(30).Build()),
				)
			}),
		})
		defer hc.Close()
		hc.Frame()

		// Focus div with OnTextInput + OnPaste.
		hc.Focus(uint64(divRef.NodeID()))
		hc.Frame()

		// 1. SendText delivers valid UTF-8 and rejects invalid UTF-8 with errInvalidUTF8Text.
		hc.SendText("hi")
		if len(typed) != 1 || typed[0] != "hi" {
			t.Fatalf("SendText typed = %v, want [hi]", typed)
		}
		var lastErr error
		hc.app.OnError(func(err error) { lastErr = err })
		hc.SendText("\xff")
		hc.app.flushPendingOnErrors()
		if !errors.Is(lastErr, errInvalidUTF8Text) {
			t.Fatalf("invalid UTF-8 SendText err = %v, want errInvalidUTF8Text", lastErr)
		}

		// 2. L1.5 printable key, space fallback, non-text/control filtering, and invalid UTF-8 key text.
		typed = nil
		sendKey := func(ev KeyEvent) bool {
			consumed, _, _ := hc.win.dispatchKeySync(ev, "", false, false)
			return consumed
		}
		if !sendKey(KeyEvent{Key: "x", Text: "x"}) {
			t.Fatal("L1.5 did not consume printable Div key")
		}
		if !sendKey(KeyEvent{Key: KeySpace}) {
			t.Fatal("L1.5 did not consume Space on Div OnTextInput")
		}
		if hotkeyCount != 0 {
			t.Fatalf("global hotkeys stole keys from Div OnTextInput: %d", hotkeyCount)
		}
		// Empty Text on single printable key still protects L4 global hotkey.
		if sendKey(KeyEvent{Key: "x"}) {
			t.Fatal("empty-Text key unexpectedly consumed")
		}
		if hotkeyCount != 0 {
			t.Fatalf("global hotkey stole empty-Text printable key from Div OnTextInput: %d", hotkeyCount)
		}
		// Invalid UTF-8 KeyEvent.Text reports error and consumes.
		lastErr = nil
		if !sendKey(KeyEvent{Key: "a", Text: "\xff"}) {
			t.Fatal("invalid UTF-8 key text must be consumed")
		}
		hc.app.flushPendingOnErrors()
		if !errors.Is(lastErr, errInvalidUTF8Text) {
			t.Fatalf("invalid UTF-8 key err = %v, want errInvalidUTF8Text", lastErr)
		}
		if len(typed) != 2 || typed[0] != "x" || typed[1] != " " {
			t.Fatalf("L1.5 typed = %v, want [x, ' ']", typed)
		}
		// Control/newline text is not consumed by OnTextInput (neither via SendText nor L1.5).
		typed = nil
		hc.SendText("\n")
		if len(typed) != 0 {
			t.Fatalf("SendText newline reached OnTextInput: %v", typed)
		}
		if sendKey(KeyEvent{Key: KeyEnter, Text: "\n"}) {
			t.Fatal("newline unexpectedly consumed by OnTextInput")
		}
		if sendKey(KeyEvent{Key: "a", Text: "\x01"}) {
			t.Fatal("control char on printable key unexpectedly consumed by OnTextInput")
		}
		if len(typed) != 0 {
			t.Fatalf("control char reached OnTextInput: %v", typed)
		}

		// 3. Plain div without OnTextInput lets global hotkey fire normally.
		hc.Focus(uint64(plainRef.NodeID()))
		hc.Settle()
		if !sendKey(KeyEvent{Key: "x"}) || hotkeyCount != 1 {
			t.Fatalf("plain div should let global hotkey fire: hotkeyCount=%d", hotkeyCount)
		}

		// 4. Sync paste and async Mod+V paste on Div with OnPaste (plus epoch cancellation on deactivate).
		hc.Focus(uint64(divRef.NodeID()))
		hc.Settle()
		hc.win.dispatchPasteSync(platform.PasteData{HasText: true, Text: "sync-clip"})
		if len(pasted) != 1 || pasted[0] != "sync-clip" {
			t.Fatalf("sync paste = %v, want [sync-clip]", pasted)
		}
		// Async Mod+V paste completes and delivers.
		if err := hc.app.WriteClipboard(TextPackage("async-clip")); err != nil {
			t.Fatal(err)
		}
		mod := modKeyForOS(runtime.GOOS)
		if !sendKey(KeyEvent{Key: "v", Modifiers: mod}) {
			t.Fatal("Mod+V was not consumed by Div OnPaste")
		}
		hc.Settle()
		if len(pasted) != 2 || pasted[1] != "async-clip" {
			t.Fatalf("async Mod+V paste = %v, want [sync-clip async-clip]", pasted)
		}
		// Pending Mod+V canceled when window deactivates; stale epoch silently dropped.
		if !sendKey(KeyEvent{Key: "v", Modifiers: mod}) {
			t.Fatal("second Mod+V was not consumed by Div OnPaste")
		}
		if len(hc.win.async.pasteQueue) != 1 {
			t.Fatalf("expected 1 queued async paste on Div, got %d", len(hc.win.async.pasteQueue))
		}
		hc.SetWindowActive(false)
		if len(hc.win.async.pasteQueue) != 0 || hc.win.async.pending.Load() != 0 {
			t.Fatalf("SetWindowActive(false) leaked Div paste queue=%d pending=%d",
				len(hc.win.async.pasteQueue), hc.win.async.pending.Load())
		}
		hc.SetWindowActive(true)
		hc.win.processAsyncPasteResult(&asyncPasteEntry{
			ctx: pasteContext{
				targetID: divRef.NodeID(),
				epoch:    hc.win.focus.nextPasteEpoch - 1,
				focusSeq: hc.win.focus.pendingSeq,
			},
			pkg: DataPackage{Text: "stale-clip", hasText: true},
		})
		hc.Settle()
		if len(pasted) != 2 {
			t.Fatalf("stale async paste delivered after deactivate: %v", pasted)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after Div text/paste failed: %v", err)
		}
	})

	t.Run("div_async_paste_invalidated_by_overlay_roundtrip_and_onPaste_nil_edge", func(t *testing.T) {
		var pasted []string
		showOv := NewState(false)
		hasPaste := NewState(true)
		divRef, ovChildRef := NewRef(), NewRef()
		mod := modKeyForOS(runtime.GOOS)

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				inp := Div().ID("inp").Ref(divRef).Focusable(true).
					Style(NewStyle().Width(120).Height(30).Build())
				if hasPaste.Get(cx) {
					inp.OnPaste(func(_ *Cx, ev PasteEvent) bool {
						pasted = append(pasted, ev.Text)
						return true
					})
				}
				children := []Element{inp}
				if showOv.Get(cx) {
					pos := Point{X: 10, Y: 10}
					children = append(children, Overlay(OverlaySpec{
						Position:     &pos,
						FocusOnOpen:  true,
						RestoreFocus: true,
						Content: func(*Cx) Element {
							return Div().ID("ov").Ref(ovChildRef).Focusable(true).
								Style(NewStyle().Width(80).Height(30).Build())
						},
					}))
				}
				return Column(children...)
			}),
		})
		defer hc.Close()
		if err := hc.app.WriteClipboard(TextPackage("stale-roundtrip")); err != nil {
			t.Fatal(err)
		}
		hc.Frame()
		hc.Focus(uint64(divRef.NodeID()))
		hc.Settle()

		// 1. Pending Mod+V canceled by Overlay FocusOnOpen -> RestoreFocus round-trip.
		consumed, _, _ := hc.win.dispatchKeySync(KeyEvent{Key: "v", Modifiers: mod}, "", false, false)
		if !consumed || len(hc.win.async.pasteQueue) != 1 {
			t.Fatalf("expected queued Mod+V before overlay round-trip: consumed=%v q=%d", consumed, len(hc.win.async.pasteQueue))
		}
		showOv.Set(true)
		hc.Settle()
		if len(hc.win.async.pasteQueue) != 0 || hc.win.async.pending.Load() != 0 {
			t.Fatalf("FocusOnOpen leaked pasteQueue=%d pending=%d", len(hc.win.async.pasteQueue), hc.win.async.pending.Load())
		}
		showOv.Set(false)
		hc.Settle()
		if hc.FocusedNode() != uint64(divRef.NodeID()) {
			t.Fatalf("RestoreFocus did not return to div: got %d want %d", hc.FocusedNode(), divRef.NodeID())
		}
		if len(pasted) != 0 {
			t.Fatalf("stale paste delivered after overlay round-trip: %v", pasted)
		}

		// 2. Same-focus OnPaste(fn1) -> nil -> fn2 edge aborts queue and advances nextPasteEpoch.
		consumed, _, _ = hc.win.dispatchKeySync(KeyEvent{Key: "v", Modifiers: mod}, "", false, false)
		if !consumed || len(hc.win.async.pasteQueue) != 1 {
			t.Fatalf("expected queued Mod+V before OnPaste(nil): consumed=%v q=%d", consumed, len(hc.win.async.pasteQueue))
		}
		staleEpoch := hc.win.focus.nextPasteEpoch
		hasPaste.Set(false)
		hc.Settle()
		if len(hc.win.async.pasteQueue) != 0 || hc.win.focus.nextPasteEpoch <= staleEpoch {
			t.Fatalf("OnPaste(nil) did not abort queue/bump epoch: q=%d epoch=%d stale=%d",
				len(hc.win.async.pasteQueue), hc.win.focus.nextPasteEpoch, staleEpoch)
		}
		hasPaste.Set(true)
		hc.Settle()
		hc.win.processAsyncPasteResult(&asyncPasteEntry{
			ctx: pasteContext{
				targetID: divRef.NodeID(),
				epoch:    staleEpoch,
				focusSeq: hc.win.focus.pendingSeq,
			},
			pkg: DataPackage{Text: "stale-after-nil", hasText: true},
		})
		hc.Settle()
		if len(pasted) != 0 {
			t.Fatalf("stale paste delivered after OnPaste(fn1)->nil->fn2: %v", pasted)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after Div paste round-trip/nil edge failed: %v", err)
		}
	})
}
