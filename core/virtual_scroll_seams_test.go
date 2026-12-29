package core

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func makeTransientRowCx(win *Window, live bool) (*Cx, *ctxLiveness) {
	tok := &ctxLiveness{}
	tok.live.Store(live)
	base := win.pipeline.tree.baseCx()
	rowCx := *base
	rowCx.scope = nil
	rowCx.liveness = tok
	return &rowCx, tok
}

func assertCrossAppPanic(t *testing.T, label string, fn func()) {
	t.Helper()
	var caught any
	func() {
		defer func() {
			caught = recover()
		}()
		fn()
	}()
	if caught == nil {
		t.Fatalf("%s: expected cross-app panic, got nil", label)
	}
	lpe, ok := caught.(lifecyclePhaseError)
	if !ok || !strings.Contains(lpe.phase, "cross-app") {
		t.Fatalf("%s: panic = %T(%v), want lifecyclePhaseError with cross-app", label, caught, caught)
	}
}

func assertNoPanic(t *testing.T, label string, fn func()) {
	t.Helper()
	var caught any
	func() {
		defer func() {
			caught = recover()
		}()
		fn()
	}()
	if caught != nil {
		t.Fatalf("%s: unexpected panic %T(%v)", label, caught, caught)
	}
}

type cxMethodTestCase struct {
	invoke func(cx *Cx)
	verify func(cx *Cx)
}

func buildAll56CxMethodCases(t *testing.T, win *Window) map[string]cxMethodTestCase {
	t.Helper()
	rootID := win.pipeline.tree.rootNode().id
	noopDoneErr := func(*Cx, error) {}
	noopDoneClip := func(*Cx, DataPackage, error) {}
	noopDonePerm := func(*Cx, PermissionStatus, error) {}
	noopDoneOpenFiles := func(*Cx, []FileHandle, error) {}
	noopDoneSaveFile := func(*Cx, FileHandle, error) {}
	testAct := NewAction("cx.guard.ping", Interact)
	var pkg DataPackage
	var fileHandle FileHandle

	return map[string]cxMethodTestCase{
		"App": {
			invoke: func(cx *Cx) { _ = cx.App() },
			verify: func(cx *Cx) {
				if cx.App() != nil {
					t.Fatal("expired Cx.App() must return nil")
				}
			},
		},
		"Theme": {
			invoke: func(cx *Cx) { _ = cx.Theme() },
			verify: func(cx *Cx) {
				if !reflect.DeepEqual(cx.Theme(), LightTheme()) {
					t.Fatal("expired Cx.Theme() must return LightTheme() fallback")
				}
			},
		},
		"LayoutDirection": {
			invoke: func(cx *Cx) { _ = cx.LayoutDirection() },
			verify: func(cx *Cx) {
				if cx.LayoutDirection() != LayoutDirectionLeftToRight {
					t.Fatalf("expired Cx.LayoutDirection() = %v, want LayoutDirectionLeftToRight", cx.LayoutDirection())
				}
			},
		},
		"ControlSize": {
			invoke: func(cx *Cx) { _ = cx.ControlSize() },
			verify: func(cx *Cx) {
				if cx.ControlSize() != ControlSizeRegular {
					t.Fatalf("expired Cx.ControlSize() = %v, want ControlSizeRegular", cx.ControlSize())
				}
			},
		},
		"ComponentStyles": {
			invoke: func(cx *Cx) { _ = cx.ComponentStyles() },
			verify: func(cx *Cx) {
				if cx.ComponentStyles() != nil {
					t.Fatal("expired Cx.ComponentStyles() must return nil")
				}
			},
		},
		"Batch": {
			invoke: func(cx *Cx) { cx.Batch(func() {}) },
			verify: func(cx *Cx) {
				ran := false
				cx.Batch(func() { ran = true })
				if ran {
					t.Fatal("expired Cx.Batch() must not invoke fn")
				}
			},
		},
		"NodeBounds": {
			invoke: func(cx *Cx) { _, _ = cx.NodeBounds(rootID) },
			verify: func(cx *Cx) {
				if r, ok := cx.NodeBounds(rootID); ok || r != (Rect{}) {
					t.Fatalf("expired Cx.NodeBounds() = (%+v, %v), want zero/false", r, ok)
				}
			},
		},
		"CapturePointer": {
			invoke: func(cx *Cx) { _ = cx.CapturePointer(rootID, 1, nil) },
			verify: func(cx *Cx) {
				if h := cx.CapturePointer(rootID, 1, nil); h.Valid() {
					t.Fatal("expired Cx.CapturePointer() must return invalid handle")
				}
			},
		},
		"ReleasePointer": {
			invoke: func(cx *Cx) { cx.ReleasePointer(CaptureHandle{}) },
			verify: func(cx *Cx) { cx.ReleasePointer(CaptureHandle{}) },
		},
		"FocusedNode": {
			invoke: func(cx *Cx) { _ = cx.FocusedNode() },
			verify: func(cx *Cx) {
				if cx.FocusedNode() != 0 {
					t.Fatal("expired Cx.FocusedNode() must return 0")
				}
			},
		},
		"FocusVisible": {
			invoke: func(cx *Cx) { _ = cx.FocusVisible() },
			verify: func(cx *Cx) {
				if cx.FocusVisible() {
					t.Fatal("expired Cx.FocusVisible() must return false")
				}
			},
		},
		"Focus": {
			invoke: func(cx *Cx) { cx.Focus(rootID) },
			verify: func(cx *Cx) { cx.Focus(rootID) },
		},
		"Blur": {
			invoke: func(cx *Cx) { cx.Blur() },
			verify: func(cx *Cx) { cx.Blur() },
		},
		"ScrollIntoView": {
			invoke: func(cx *Cx) { cx.ScrollIntoView(rootID, ScrollOptions{}) },
			verify: func(cx *Cx) { cx.ScrollIntoView(rootID, ScrollOptions{}) },
		},
		"SafeAreaInsets": {
			invoke: func(cx *Cx) { _ = cx.SafeAreaInsets() },
			verify: func(cx *Cx) {
				if cx.SafeAreaInsets() != (EdgeInsets{}) {
					t.Fatal("expired Cx.SafeAreaInsets() must return zero")
				}
			},
		},
		"KeyboardInsets": {
			invoke: func(cx *Cx) { _ = cx.KeyboardInsets() },
			verify: func(cx *Cx) {
				if cx.KeyboardInsets() != (EdgeInsets{}) {
					t.Fatal("expired Cx.KeyboardInsets() must return zero")
				}
			},
		},
		"WindowInsets": {
			invoke: func(cx *Cx) { _ = cx.WindowInsets() },
			verify: func(cx *Cx) {
				if cx.WindowInsets() != (WindowInsets{}) {
					t.Fatal("expired Cx.WindowInsets() must return zero")
				}
			},
		},
		"After": {
			invoke: func(cx *Cx) { _ = cx.After(time.Millisecond, func(*Cx) {}) },
			verify: func(cx *Cx) {
				if h := cx.After(time.Millisecond, func(*Cx) {}); h != (TimerHandle{}) {
					t.Fatal("expired Cx.After() must return zero TimerHandle")
				}
			},
		},
		"Announce": {
			invoke: func(cx *Cx) { cx.Announce("hi", LivePolite) },
			verify: func(cx *Cx) { cx.Announce("hi", LivePolite) },
		},
		"WindowContext": {
			invoke: func(cx *Cx) { _ = cx.WindowContext() },
			verify: func(cx *Cx) {
				if ctx := cx.WindowContext(); ctx == nil || ctx.Err() == nil {
					t.Fatal("expired Cx.WindowContext() must return pre-canceled context")
				}
			},
		},
		"Handle": {
			invoke: func(cx *Cx) { _ = cx.Handle() },
			verify: func(cx *Cx) {
				h := cx.Handle()
				if h == nil || h.Update(func(*Cx) {}) {
					t.Fatal("expired Cx.Handle() must return non-nil inert handle")
				}
			},
		},
		"Task": {
			invoke: func(cx *Cx) { cx.Task("k", func(TaskContext) func(*Cx) { return nil }) },
			verify: func(cx *Cx) { cx.Task("k", func(TaskContext) func(*Cx) { return nil }) },
		},
		"CancelTask": {
			invoke: func(cx *Cx) { cx.CancelTask("k") },
			verify: func(cx *Cx) { cx.CancelTask("k") },
		},
		"TaskRunning": {
			invoke: func(cx *Cx) { _ = cx.TaskRunning("k") },
			verify: func(cx *Cx) {
				if cx.TaskRunning("k") {
					t.Fatal("expired Cx.TaskRunning() must return false")
				}
			},
		},
		"WriteClipboard": {
			invoke: func(cx *Cx) { _ = cx.WriteClipboard(pkg) },
			verify: func(cx *Cx) {
				if !errors.Is(cx.WriteClipboard(pkg), ErrUnavailable) {
					t.Fatal("expired Cx.WriteClipboard() must return ErrUnavailable")
				}
			},
		},
		"ClearClipboard": {
			invoke: func(cx *Cx) { _ = cx.ClearClipboard() },
			verify: func(cx *Cx) {
				if !errors.Is(cx.ClearClipboard(), ErrUnavailable) {
					t.Fatal("expired Cx.ClearClipboard() must return ErrUnavailable")
				}
			},
		},
		"ClipboardFormats": {
			invoke: func(cx *Cx) { _ = cx.ClipboardFormats() },
			verify: func(cx *Cx) {
				if cx.ClipboardFormats() != 0 {
					t.Fatal("expired Cx.ClipboardFormats() must return 0")
				}
			},
		},
		"OwnsClipboard": {
			invoke: func(cx *Cx) { _ = cx.OwnsClipboard() },
			verify: func(cx *Cx) {
				if cx.OwnsClipboard() {
					t.Fatal("expired Cx.OwnsClipboard() must return false")
				}
			},
		},
		"ReadClipboard": {
			invoke: func(cx *Cx) { cx.ReadClipboard(context.Background(), DataFormatText, noopDoneClip) },
			verify: func(cx *Cx) {
				called := false
				cx.ReadClipboard(context.Background(), DataFormatText, func(*Cx, DataPackage, error) { called = true })
				if called {
					t.Fatal("expired Cx.ReadClipboard() must not invoke done")
				}
			},
		},
		"SendNotification": {
			invoke: func(cx *Cx) { cx.SendNotification(context.Background(), Notification{Title: "t"}, noopDoneErr) },
			verify: func(cx *Cx) {
				cx.SendNotification(context.Background(), Notification{Title: "t"}, noopDoneErr)
			},
		},
		"NotificationCapabilities": {
			invoke: func(cx *Cx) { _ = cx.NotificationCapabilities() },
			verify: func(cx *Cx) {
				if cx.NotificationCapabilities() != (NotificationCapabilities{}) {
					t.Fatal("expired Cx.NotificationCapabilities() must return zero")
				}
			},
		},
		"DismissNotification": {
			invoke: func(cx *Cx) { _ = cx.DismissNotification("id") },
			verify: func(cx *Cx) {
				if !errors.Is(cx.DismissNotification("id"), ErrUnavailable) {
					t.Fatal("expired Cx.DismissNotification() must return ErrUnavailable")
				}
			},
		},
		"DismissAllNotifications": {
			invoke: func(cx *Cx) { _ = cx.DismissAllNotifications() },
			verify: func(cx *Cx) {
				if !errors.Is(cx.DismissAllNotifications(), ErrUnavailable) {
					t.Fatal("expired Cx.DismissAllNotifications() must return ErrUnavailable")
				}
			},
		},
		"OpenURL": {
			invoke: func(cx *Cx) { cx.OpenURL(context.Background(), "https://example.com", noopDoneErr) },
			verify: func(cx *Cx) { cx.OpenURL(context.Background(), "https://example.com", noopDoneErr) },
		},
		"OpenFile": {
			invoke: func(cx *Cx) { cx.OpenFile(context.Background(), fileHandle, noopDoneErr) },
			verify: func(cx *Cx) { cx.OpenFile(context.Background(), fileHandle, noopDoneErr) },
		},
		"RevealFile": {
			invoke: func(cx *Cx) { cx.RevealFile(context.Background(), fileHandle, noopDoneErr) },
			verify: func(cx *Cx) { cx.RevealFile(context.Background(), fileHandle, noopDoneErr) },
		},
		"TrashFile": {
			invoke: func(cx *Cx) { cx.TrashFile(context.Background(), fileHandle, noopDoneErr) },
			verify: func(cx *Cx) { cx.TrashFile(context.Background(), fileHandle, noopDoneErr) },
		},
		"Share": {
			invoke: func(cx *Cx) { cx.Share(context.Background(), pkg, Rect{}, noopDoneErr) },
			verify: func(cx *Cx) { cx.Share(context.Background(), pkg, Rect{}, noopDoneErr) },
		},
		"PermissionStatus": {
			invoke: func(cx *Cx) { cx.PermissionStatus(context.Background(), PermissionNotifications, noopDonePerm) },
			verify: func(cx *Cx) {
				cx.PermissionStatus(context.Background(), PermissionNotifications, noopDonePerm)
			},
		},
		"RequestPermission": {
			invoke: func(cx *Cx) { cx.RequestPermission(context.Background(), PermissionNotifications, noopDonePerm) },
			verify: func(cx *Cx) {
				cx.RequestPermission(context.Background(), PermissionNotifications, noopDonePerm)
			},
		},
		"OpenPermissionSettings": {
			invoke: func(cx *Cx) { _ = cx.OpenPermissionSettings(PermissionNotifications) },
			verify: func(cx *Cx) {
				if !errors.Is(cx.OpenPermissionSettings(PermissionNotifications), ErrUnavailable) {
					t.Fatal("expired Cx.OpenPermissionSettings() must return ErrUnavailable")
				}
			},
		},
		"Dispatch": {
			invoke: func(cx *Cx) { _ = cx.Dispatch(testAct) },
			verify: func(cx *Cx) {
				if !errors.Is(cx.Dispatch(testAct), context.Canceled) {
					t.Fatal("expired Cx.Dispatch() must return context.Canceled")
				}
			},
		},
		"OpenFiles": {
			invoke: func(cx *Cx) { cx.OpenFiles(context.Background(), OpenFileOptions{}, noopDoneOpenFiles) },
			verify: func(cx *Cx) { cx.OpenFiles(context.Background(), OpenFileOptions{}, noopDoneOpenFiles) },
		},
		"SaveFile": {
			invoke: func(cx *Cx) { cx.SaveFile(context.Background(), SaveFileOptions{}, noopDoneSaveFile) },
			verify: func(cx *Cx) { cx.SaveFile(context.Background(), SaveFileOptions{}, noopDoneSaveFile) },
		},
		"WindowScale": {
			invoke: func(cx *Cx) { _ = cx.WindowScale() },
			verify: func(cx *Cx) {
				if got := cx.WindowScale(); got != 1 {
					t.Fatalf("expired Cx.WindowScale() = %v, want 1", got)
				}
			},
		},
		"Locale": {
			invoke: func(cx *Cx) { _ = cx.Locale() },
			verify: func(cx *Cx) {
				if got := cx.Locale(); !reflect.DeepEqual(got, Locale{}) {
					t.Fatalf("expired Cx.Locale() = %+v, want zero", got)
				}
			},
		},
		"Appearance": {
			invoke: func(cx *Cx) { _ = cx.Appearance() },
			verify: func(cx *Cx) {
				if got := cx.Appearance(); got != AppearanceLight {
					t.Fatalf("expired Cx.Appearance() = %v, want AppearanceLight", got)
				}
			},
		},
		"AccentColor": {
			invoke: func(cx *Cx) { _, _ = cx.AccentColor() },
			verify: func(cx *Cx) {
				if col, ok := cx.AccentColor(); col != (Color{}) || ok {
					t.Fatalf("expired Cx.AccentColor() = (%+v, %v), want zero/false", col, ok)
				}
			},
		},
		"ReducedMotion": {
			invoke: func(cx *Cx) { _ = cx.ReducedMotion() },
			verify: func(cx *Cx) {
				if cx.ReducedMotion() {
					t.Fatal("expired Cx.ReducedMotion() must return false")
				}
			},
		},
		"ReducedTransparency": {
			invoke: func(cx *Cx) { _ = cx.ReducedTransparency() },
			verify: func(cx *Cx) {
				if cx.ReducedTransparency() {
					t.Fatal("expired Cx.ReducedTransparency() must return false")
				}
			},
		},
		"HighContrast": {
			invoke: func(cx *Cx) { _ = cx.HighContrast() },
			verify: func(cx *Cx) {
				if cx.HighContrast() {
					t.Fatal("expired Cx.HighContrast() must return false")
				}
			},
		},
		"ForcedColors": {
			invoke: func(cx *Cx) { _ = cx.ForcedColors() },
			verify: func(cx *Cx) {
				if cx.ForcedColors() {
					t.Fatal("expired Cx.ForcedColors() must return false")
				}
			},
		},
		"BoldText": {
			invoke: func(cx *Cx) { _ = cx.BoldText() },
			verify: func(cx *Cx) {
				if cx.BoldText() {
					t.Fatal("expired Cx.BoldText() must return false")
				}
			},
		},
		"TextScale": {
			invoke: func(cx *Cx) { _ = cx.TextScale() },
			verify: func(cx *Cx) {
				if got := cx.TextScale(); got != defaultTextScale {
					t.Fatalf("expired Cx.TextScale() = %v, want %v", got, defaultTextScale)
				}
			},
		},
		"FullKeyboardAccess": {
			invoke: func(cx *Cx) { _ = cx.FullKeyboardAccess() },
			verify: func(cx *Cx) {
				if !cx.FullKeyboardAccess() {
					t.Fatal("expired Cx.FullKeyboardAccess() must return true")
				}
			},
		},
		"ScreenReaderActive": {
			invoke: func(cx *Cx) { _ = cx.ScreenReaderActive() },
			verify: func(cx *Cx) {
				if cx.ScreenReaderActive() {
					t.Fatal("expired Cx.ScreenReaderActive() must return false")
				}
			},
		},
	}
}

func TestExpiredCxAllExportedMethodsGuarded(t *testing.T) {
	hcA := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 Div(),
		Width:                200,
		Height:               120,
		Scale:                2,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hcA.Close()
	nonDefaultPrefs := SystemPreferences{
		Appearance:          AppearanceDark,
		HasAccentColor:      true,
		AccentColor:         RGB(0x3366cc),
		ReducedMotion:       true,
		ReducedTransparency: true,
		HighContrast:        true,
		ForcedColors:        true,
		BoldText:            true,
		TextScale:           1.5,
		FullKeyboardAccess:  false,
		ScreenReaderActive:  true,
	}
	hcA.app.applySystemPreferences(nonDefaultPrefs, false)
	hcA.SetSystemLocale(corebridge.LocaleDTO{
		Languages:         []string{"fr-FR"},
		RegionalFormat:    "fr-FR",
		DecimalSeparator:  ",",
		GroupingSeparator: " ",
	})
	hcA.Frame()
	appB := NewApp()

	cases := buildAll56CxMethodCases(t, hcA.win)
	cxType := reflect.TypeFor[*Cx]()
	if cxType.NumMethod() != 56 {
		t.Fatalf("exported *Cx method count = %d, want 56 (update 7-gate guards and this lock test)", cxType.NumMethod())
	}
	for m := range cxType.Methods() {
		name := m.Name
		if _, ok := cases[name]; !ok {
			t.Fatalf("exported *Cx method %q is missing from TestExpiredCxAllExportedMethodsGuarded", name)
		}
	}
	for name := range cases {
		if _, ok := cxType.MethodByName(name); !ok {
			t.Fatalf("stale test entry %q not found on *Cx", name)
		}
	}

	expiredCx, _ := makeTransientRowCx(hcA.win, false)
	liveCx, tok := makeTransientRowCx(hcA.win, true)
	defer tok.live.Store(false)

	// Verify liveCx actually observes every non-default scale, locale, and preference
	// before testing that expiredCx falls back to safe defaults (anti-tautology guard).
	if got := liveCx.WindowScale(); got != 2 {
		t.Fatalf("live Cx.WindowScale() = %v, want 2", got)
	}
	if got := liveCx.Locale(); got.RegionalFormat != "fr-FR" {
		t.Fatalf("live Cx.Locale().RegionalFormat = %q, want fr-FR", got.RegionalFormat)
	}
	if got := liveCx.Appearance(); got != AppearanceDark {
		t.Fatalf("live Cx.Appearance() = %v, want AppearanceDark", got)
	}
	if col, ok := liveCx.AccentColor(); !ok || col != nonDefaultPrefs.AccentColor {
		t.Fatalf("live Cx.AccentColor() = (%+v, %v), want (%+v, true)", col, ok, nonDefaultPrefs.AccentColor)
	}
	if !liveCx.ReducedMotion() || !liveCx.ReducedTransparency() || !liveCx.HighContrast() ||
		!liveCx.ForcedColors() || !liveCx.BoldText() || liveCx.TextScale() != 1.5 ||
		liveCx.FullKeyboardAccess() || !liveCx.ScreenReaderActive() {
		t.Fatalf("live Cx did not reflect all non-default system preferences: rm=%v rt=%v hc=%v fc=%v bt=%v ts=%v fka=%v sr=%v",
			liveCx.ReducedMotion(), liveCx.ReducedTransparency(), liveCx.HighContrast(),
			liveCx.ForcedColors(), liveCx.BoldText(), liveCx.TextScale(),
			liveCx.FullKeyboardAccess(), liveCx.ScreenReaderActive())
	}

	for m := range cxType.Methods() {
		name := m.Name
		tc := cases[name]
		assertNoPanic(t, "expired-idle:"+name, func() { tc.verify(expiredCx) })

		prevPhase := hcA.app.phase
		hcA.app.phase = phaseBuild
		assertNoPanic(t, "expired-phaseBuild:"+name, func() { tc.verify(expiredCx) })
		hcA.app.phase = prevPhase

		appB.Batch(func() {
			assertCrossAppPanic(t, "expired-crossApp:"+name, func() { tc.invoke(expiredCx) })
			assertCrossAppPanic(t, "live-crossApp:"+name, func() { tc.invoke(liveCx) })
		})
	}

	// PermissionStatus / RequestPermission must also guard cross-App when done == nil.
	appB.Batch(func() {
		assertCrossAppPanic(t, "expired-PermissionStatus-nilDone", func() {
			expiredCx.PermissionStatus(context.Background(), PermissionNotifications, nil)
		})
		assertCrossAppPanic(t, "live-PermissionStatus-nilDone", func() {
			liveCx.PermissionStatus(context.Background(), PermissionNotifications, nil)
		})
		assertCrossAppPanic(t, "expired-RequestPermission-nilDone", func() {
			expiredCx.RequestPermission(context.Background(), PermissionNotifications, nil)
		})
		assertCrossAppPanic(t, "live-RequestPermission-nilDone", func() {
			liveCx.RequestPermission(context.Background(), PermissionNotifications, nil)
		})
	})

	// Live transient rowCx.Handle() returns inert handle (never leaks live window handle).
	liveHandle := liveCx.Handle()
	if liveHandle == nil || liveHandle.Update(func(*Cx) {}) {
		t.Fatal("live transient rowCx.Handle() must return inert handle")
	}

	// Effect / NewResource on expiredCx in both phaseIdle and phaseBuild return disposed/discarded handles.
	for _, ph := range []framePhase{phaseIdle, phaseBuild} {
		prev := hcA.app.phase
		hcA.app.phase = ph
		assertNoPanic(t, "expired-Effect", func() {
			eh := Effect(expiredCx, func(*Cx) func() { return nil })
			if eh.node == nil || !eh.node.disposed {
				t.Fatalf("phase=%v: expired Effect must return disposed EffectHandle", ph)
			}
		})
		assertNoPanic(t, "expired-NewResource", func() {
			res := NewResource(
				expiredCx,
				func(ReadContext) (int, bool) { return 1, true },
				func(ResourceContext, int) (int, error) { return 1, nil },
			)
			if res == nil || (!res.discarded && !res.disposed) {
				t.Fatalf("phase=%v: expired NewResource must return discarded Resource", ph)
			}
		})
		hcA.app.phase = prev
	}

	// Ref.Activate must guard expired Cx in both phaseIdle and phaseBuild and panic cross-app.
	actRef := NewRef()
	for _, ph := range []framePhase{phaseIdle, phaseBuild} {
		prev := hcA.app.phase
		hcA.app.phase = ph
		assertNoPanic(t, "expired-Ref.Activate", func() { actRef.Activate(expiredCx) })
		hcA.app.phase = prev
	}
	appB.Batch(func() {
		assertCrossAppPanic(t, "expired-crossApp:Ref.Activate", func() { actRef.Activate(expiredCx) })
		assertCrossAppPanic(t, "live-crossApp:Ref.Activate", func() { actRef.Activate(liveCx) })
	})

	// P0-2: CustomState.UpdateWith must guard expired Cx (phaseIdle no-op, phaseBuild no-panic)
	// and panic cross-app when invoked from another App's Batch with appA's rowCx.
	cs := NewCustomState([]int{1}, func(a, b []int) bool {
		return reflect.DeepEqual(a, b)
	})
	for _, ph := range []framePhase{phaseIdle, phaseBuild} {
		prev := hcA.app.phase
		hcA.app.phase = ph
		ran := false
		assertNoPanic(t, "expired-CustomState.UpdateWith", func() {
			cs.UpdateWith(expiredCx, func(cur []int) []int {
				ran = true
				return append(cur, 2)
			})
		})
		if ran {
			t.Fatalf("phase=%v: expired CustomState.UpdateWith must not invoke fn", ph)
		}
		if got := cs.Peek(); len(got) != 1 || got[0] != 1 {
			t.Fatalf("phase=%v: expired CustomState.UpdateWith mutated value to %v", ph, got)
		}
		hcA.app.phase = prev
	}
	appB.Batch(func() {
		assertCrossAppPanic(t, "expired-crossApp:CustomState.UpdateWith", func() {
			cs.UpdateWith(expiredCx, func(cur []int) []int { return cur })
		})
		assertCrossAppPanic(t, "live-crossApp:CustomState.UpdateWith", func() {
			cs.UpdateWith(liveCx, func(cur []int) []int { return cur })
		})
	})

	// Non-expired Cx with scope == nil must preserve the original panic.
	nonExp := *hcA.win.pipeline.tree.baseCx()
	nonExp.scope = nil
	nonExp.liveness = nil
	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		nonExp.registerScopeResource(&effectNode{})
	}()
	if gotPanic != "core: Cx has no active component scope" {
		t.Fatalf("non-expired nil-scope panic = %v, want scope panic", gotPanic)
	}

	// VirtualScrollContext live/expired cross-App and nil-check seams.
	var nilVC *VirtualScrollContext
	if !isNilReadContext(nilVC) {
		t.Fatal("isNilReadContext((*VirtualScrollContext)(nil)) must be true")
	}
	vcTok := &ctxLiveness{}
	vcTok.live.Store(true)
	vcCold := newVirtualScrollCold()
	vcCold.itemCount = 3
	vcCold.itemExtent = 20
	vcCtx := &VirtualScrollContext{
		app:          hcA.app,
		cx:           liveCx,
		vc:           vcCold,
		viewport:     Size{Width: 100, Height: 60},
		scale:        2,
		scrollOffset: Point{Y: 12},
		liveness:     vcTok,
	}
	st := NewState(7)
	if got := st.Get(vcCtx); got != 7 {
		t.Fatalf("live VirtualScrollContext State.Get = %d, want 7", got)
	}
	appB.Batch(func() {
		assertCrossAppPanic(t, "live-vc-Viewport", func() { _ = vcCtx.Viewport() })
		assertCrossAppPanic(t, "live-vc-State.Get", func() { _ = st.Get(vcCtx) })
	})
	vcTok.live.Store(false)
	if vcCtx.Cx() != nil || vcCtx.Viewport() != (Size{}) || vcCtx.Scale() != 0 || vcCtx.ScrollOffset() != (Point{}) {
		t.Fatal("expired VirtualScrollContext getters must return zero values")
	}
	if ext, ok := vcCtx.ItemExtent(0); ext != 0 || ok {
		t.Fatal("expired VirtualScrollContext.ItemExtent must return (0, false)")
	}
	appB.Batch(func() {
		assertCrossAppPanic(t, "expired-vc-Cx", func() { _ = vcCtx.Cx() })
		assertCrossAppPanic(t, "expired-vc-State.Get", func() { _ = st.Get(vcCtx) })
	})
}

func TestVirtualScrollSeamUnboundVerifyReadContext(t *testing.T) {
	app := NewApp()
	src := NewState(10)
	_ = src.Get(newCx(app))
	expiredTok := &ctxLiveness{}
	expiredUnboundCx := &Cx{liveness: expiredTok}

	// Computed.Get(expiredUnboundCx) activates unbound write-protection guard lazily on first read and releases it cleanly.
	comp := NewComputed(func(rc ReadContext) int {
		v := src.Get(rc)
		var caught any
		func() {
			defer func() { caught = recover() }()
			src.Set(99)
		}()
		if caught == nil {
			t.Error("State.Set inside unbound read-only Computed.Get must panic after observing app")
		}
		return v * 2
	})
	if got := comp.Get(expiredUnboundCx); got != 20 {
		t.Fatalf("comp.Get(expiredUnboundCx) = %d, want 20", got)
	}
	// After Get returns, write-protection guard must be released.
	src.Set(11)

	sel := NewSelector(func(rc ReadContext) int { return src.Get(rc) })
	if !sel.Is(expiredUnboundCx, 11) {
		t.Fatal("sel.Is(expiredUnboundCx, 11) = false, want true")
	}

	var tr ReadTracker
	val := 0
	tr.Track(expiredUnboundCx, func(rc ReadContext) {
		val = src.Get(rc) + 1
		var caught any
		func() {
			defer func() { caught = recover() }()
			src.Set(88)
		}()
		if caught == nil {
			t.Error("State.Set inside unbound read-only Track must panic after observing app")
		}
	})
	if val != 12 {
		t.Fatalf("Track(expiredUnboundCx) = %d, want 12", val)
	}
	// Bind tracker once via normal Track so Version(expiredUnboundCx) exercises read-only unbound path.
	tr.Track(newCx(app), func(rc ReadContext) { _ = src.Get(rc) })
	src.Set(12)
	if got := tr.Version(expiredUnboundCx); got != 1 {
		t.Fatalf("ReadTracker.Version(expiredUnboundCx) = %d, want 1", got)
	}
	if tr.version != 0 {
		t.Fatalf("read-only Version mutated tr.version to %d, want 0", tr.version)
	}
	tr.Replace(expiredUnboundCx, func(rc ReadContext) { val = src.Get(rc) + 2 })
	if val != 14 {
		t.Fatalf("Replace(expiredUnboundCx) = %d, want 14", val)
	}
	// Early return path in Replace(expiredUnboundCx, nil) must also release guard cleanly.
	tr.Replace(expiredUnboundCx, nil)
	if got := tr.Version(expiredUnboundCx); got != 1 {
		t.Fatalf("ReadTracker.Version(expiredUnboundCx) after Replace(nil) = %d, want 1", got)
	}
	src.Set(15)
}

func TestVirtualScrollSeamDeferredBoundariesHostIDAndPhases(t *testing.T) {
	// 1. advanceNodeIDScope anti-spoofing (%i, %k, %t vs literal "%i42" -> "%25i42").
	sInt := advanceNodeIDScope(idScope{}, &nodeCold{virtualRowKind: vRowInt, virtualRowIdx: 42})
	sKey := advanceNodeIDScope(idScope{}, &nodeCold{virtualRowKind: vRowKey, virtualRowKey: "a/b%c"})
	sTmp := advanceNodeIDScope(idScope{}, &nodeCold{virtualRowKind: vRowTempIdx, virtualRowIdx: 7})
	sLit := advanceNodeIDScope(idScope{}, &nodeCold{scopeIDs: []string{"%i42"}})
	if sInt.prefix != "%i42" || sTmp.prefix != "%t7" || sLit.prefix != "%25i42" {
		t.Fatalf("scope prefixes: int=%q tmp=%q lit=%q", sInt.prefix, sTmp.prefix, sLit.prefix)
	}
	if sKey.prefix != "%k"+EscapePathSegment("a/b%c") {
		t.Fatalf("key scope prefix = %q", sKey.prefix)
	}
	if sInt.prefix == sLit.prefix {
		t.Fatal("literal scopeID must not spoof %i segment")
	}

	// 2. Reconcile VirtualScroll, scrollbar normalization, Phase 2 style caching, Phase 3a bounds/contentSize protection.
	ctrl := NewScrollController()
	showVS := NewState(true)
	axisState := NewState(ScrollAxisBoth)
	sbVis := NewState(ScrollbarVisibilityAutomatic)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			if !showVS.Get(cx) {
				return Div()
			}
			return VirtualScroll(VirtualScrollSpec{
				Axis:       axisState.Get(cx),
				Controller: ctrl,
				ScrollbarX: sbVis.Get(cx),
				ScrollbarY: sbVis.Get(cx),
				ItemCount:  10,
				ItemExtent: 20,
				Overscan:   999,
				BuildItem:  func(*VirtualScrollContext, int) Element { return Div() },
			}).Style(NewStyle().Width(120).Height(80).Padding(4).Build())
		}),
		Width:                200,
		Height:               120,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hc.Close()
	hc.Frame()

	tree := hc.win.pipeline.tree
	if tree.virtualScrollCount != 1 {
		t.Fatalf("virtualScrollCount = %d, want 1", tree.virtualScrollCount)
	}
	vsNode := tree.rootNode().children[0]
	if vsNode == nil || vsNode.kind != kindVirtualScroll || !vsNode.isDeferredReconcileHost() {
		t.Fatalf("root = %+v, want kindVirtualScroll deferred host", vsNode)
	}
	vc := vsNode.virtualCold()
	sc := vsNode.scrollCold()
	if vc == nil || sc == nil {
		t.Fatal("expected non-nil virtualCold and scrollCold")
	}
	if !vc.rawAxisInvalid || sc.axis != ScrollAxisVertical || vc.overscan != maxVirtualOverscan {
		t.Fatalf("axis/overscan = (%v, %v, %d), want (true, Vertical, %d)", vc.rawAxisInvalid, sc.axis, vc.overscan, maxVirtualOverscan)
	}
	if vsNode.flags&flagClips == 0 || vsNode.flags&flagScrollable == 0 || sc.canScrollX || !sc.canScrollY {
		t.Fatalf("flags/scroll = (%#x, %v, %v)", vsNode.flags, sc.canScrollX, sc.canScrollY)
	}
	if !vc.hasInheritedCtx {
		t.Fatal("Phase 2 resolveStyleNode must cache vc.inheritedCtx")
	}
	if defaultSemanticRole(kindVirtualScroll) != RoleGroup {
		t.Fatal("defaultSemanticRole(kindVirtualScroll) must be RoleGroup")
	}
	rs, isRes := vsNode.effectiveResolvedStyle()
	inspStyle := buildInspectStyle(vsNode, rs, isRes, hc.app.Theme())
	if inspStyle.OverflowX != corebridge.OverflowHidden || inspStyle.OverflowY != corebridge.OverflowScroll {
		t.Fatalf("inspect overflow = (%v, %v)", inspStyle.OverflowX, inspStyle.OverflowY)
	}

	// Verify placeNode and nodeSelfSummaryBounds do not overwrite n.contentSize on kindVirtualScroll.
	sentinelContent := Size{Width: 112, Height: 200}
	vsNode.contentSize = sentinelContent
	hc.win.pipeline.placeNode(vsNode, 0, 0, 1, false)
	_, _ = hc.win.pipeline.nodeSelfSummaryBounds(vsNode, hc.app.Theme())
	if vsNode.contentSize != sentinelContent {
		t.Fatalf("contentSize overwritten to %+v, want %+v", vsNode.contentSize, sentinelContent)
	}

	// Verify M1.4c scrollbar visibility change triggers dirtyPaint.
	vsNode.dirty = 0
	sbVis.Set(ScrollbarVisibilityVisible)
	hc.Frame()
	if sc.scrollbarY != ScrollbarVisibilityVisible {
		t.Fatalf("scrollbarY = %v, want ScrollbarVisibilityVisible", sc.scrollbarY)
	}

	// Verify resetLayoutIDs invalidates placed snapshot and sets dirtyPostLayout.
	vc.hasPlacedWindow = true
	vsNode.dirty = 0
	resetLayoutIDs(tree, vsNode)
	if vc.hasPlacedWindow || vsNode.dirty&dirtyPostLayout == 0 {
		t.Fatalf("resetLayoutIDs: hasPlaced=%v dirty=%#x", vc.hasPlacedWindow, vsNode.dirty)
	}

	// Verify setSubtreeCollapsed stops at kindVirtualScroll and marks dirtyPostLayout.
	vsNode.dirty = 0
	hc.win.pipeline.setSubtreeCollapsed(vsNode, true)
	if vsNode.dirty&dirtyPostLayout == 0 {
		t.Fatal("setSubtreeCollapsed must mark dirtyPostLayout on kindVirtualScroll")
	}
	hc.win.pipeline.setSubtreeCollapsed(vsNode, false)

	// Verify applyNodeCommon writes 3-field virtual row identity and scopedGlobalKey.hostID isolates slots.
	gk := NewGlobalKey()
	shellNode := tree.arena.alloc()
	shellNode.kind = kindDiv
	rowNode := tree.arena.alloc()
	rowNode.kind = kindDiv
	rowNode.parentPtr = vsNode
	vsNode.children = []*RenderNode{rowNode}

	st := newPhase1State(tree)
	tree.applyNodeCommon(st, shellNode, reconcileContext{
		meta: elemMeta{globalKey: gk},
	}, nil, false, false, false, nil, false)
	stRow := newPhase1State(tree)
	tree.applyNodeCommon(stRow, rowNode, reconcileContext{
		parent:         vsNode,
		slotIndex:      0,
		virtualRowKind: vRowKey,
		virtualRowIdx:  5,
		virtualRowKey:  "row-5",
		meta:           elemMeta{globalKey: gk},
	}, nil, false, false, false, nil, false)
	if tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}] != shellNode.id {
		t.Fatal("shell globalKey slot (hostID=0) overwritten")
	}
	if tree.globalKeys[scopedGlobalKey{hostID: vsNode.id, key: gk}] != rowNode.id {
		t.Fatal("virtual row globalKey slot (hostID=vsNode.id) missing")
	}
	if rowNode.cold.virtualRowKind != vRowKey || rowNode.cold.virtualRowIdx != 5 || rowNode.cold.virtualRowKey != "row-5" {
		t.Fatalf("row identity = (%d, %d, %q)", rowNode.cold.virtualRowKind, rowNode.cold.virtualRowIdx, rowNode.cold.virtualRowKey)
	}

	// Verify markDirty absorption: pure check-only vs hard dirty + kept paint flag.
	vsNode.dirty = 0
	tree.markDirty(rowNode, subDirtyReconcile|dirtyPaint)
	if vsNode.dirty&dirtyPostLayout != 0 || vsNode.dirty&subDirtyPostLayout == 0 || vsNode.dirty&subDirtyPaint == 0 {
		t.Fatalf("check-only bubble on vsNode = %#x, want subDirtyPostLayout|subDirtyPaint without dirtyPostLayout", vsNode.dirty)
	}
	vsNode.dirty = 0
	tree.markDirty(rowNode, dirtyStyle)
	if vsNode.dirty&dirtyPostLayout == 0 {
		t.Fatalf("hard style bubble on vsNode = %#x, want dirtyPostLayout", vsNode.dirty)
	}

	// Verify markScrollOffsetDirty and subVirtualRow subscriber routing.
	vsNode.dirty = 0
	tree.markScrollOffsetDirty(vsNode)
	if vsNode.dirty&dirtyPostLayout == 0 {
		t.Fatal("markScrollOffsetDirty on kindVirtualScroll must set dirtyPostLayout")
	}
	vsNode.dirty = 0
	sub := &nodeSubscriber{tree: tree, nodeID: vsNode.id, kind: subVirtualRow}
	sub.onInvalidate(nil, false)
	if vsNode.dirty&dirtyPostLayout != 0 || vsNode.dirty&subDirtyPostLayout == 0 {
		t.Fatalf("subVirtualRow check-only dirty = %#x", vsNode.dirty)
	}
	sub.onInvalidate(nil, true)
	if vsNode.dirty&dirtyPostLayout == 0 {
		t.Fatalf("subVirtualRow hard dirty = %#x", vsNode.dirty)
	}

	// Clean up synthetic test nodes and verify unmount decrements virtualScrollCount to 0.
	markNodeDead(tree, shellNode)
	vsNode.children = nil
	markNodeDead(tree, rowNode)
	showVS.Set(false)
	hc.Frame()
	if tree.virtualScrollCount != 0 {
		t.Fatalf("virtualScrollCount after unmount = %d, want 0", tree.virtualScrollCount)
	}
}

func TestVirtualScrollMergeEditableTextSeams(t *testing.T) {
	t.Run("virtual_scroll_clips_without_explicit_css_overflow", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  10,
					ItemExtent: 20,
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						return Div(Text(strconv.Itoa(idx)))
					},
				}).ID("vs-static").Style(NewStyle().Width(180).Height(60).Build()),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  10,
					ItemExtent: 20,
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						return Div(Text(strconv.Itoa(idx)))
					},
				}).ID("vs-dyn").Style(NewStyle().Width(180).Height(60).Hover(NewStyle().Opacity(0.9).Build()).Build()),
			).Style(NewStyle().Width(200).Height(140).Build()),
			Width:                200,
			Height:               140,
			VerifyIncrementalSet: true,
			VerifyIncremental:    true,
		})
		defer hc.Close()
		for _, idStr := range []string{"vs-static", "vs-dyn"} {
			id, err := hc.liveTree().lookupByID(idStr)
			if err != nil {
				t.Fatalf("missing %s: %v", idStr, err)
			}
			n := hc.liveTree().arena.resolve(id)
			if n == nil || n.flags&flagClips == 0 {
				t.Fatalf("%s missing flagClips without explicit CSS overflow", idStr)
			}
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("multiline_editable_typing_with_overlay_virtual_scroll_fast_path_and_oracle", func(t *testing.T) {
		edState := NewTextFieldState(makeNumberedLines(40))
		ovCtrl := NewScrollController()
		ovBuilds := 0
		ovPos := Point{X: 210, Y: 10}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				EditableText(EditableTextSpec{
					State:      edState,
					LineLimits: MultiLine(2, 3),
				}).ID("main-ed").Style(NewStyle().Width(180).Height(60).Build()),
				Overlay(OverlaySpec{
					Position: &ovPos,
					Content: func(_ *Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  100,
							ItemExtent: 30,
							Controller: ovCtrl,
							BuildItem: func(vc *VirtualScrollContext, idx int) Element {
								if !IsVerifyReadOnly(vc) {
									ovBuilds++
								}
								return Div(Text(strconv.Itoa(idx)))
							},
						}).ID("ov-vs").Style(NewStyle().Width(160).Height(90).Build())
					},
				}),
			).Style(NewStyle().Width(400).Height(200).Build()),
			Width:                400,
			Height:               200,
			VerifyIncrementalSet: true,
			VerifyIncremental:    true,
		})
		defer hc.Close()

		edID, err := hc.liveTree().lookupByID("main-ed")
		if err != nil {
			t.Fatalf("missing main-ed: %v", err)
		}
		edNode := hc.liveTree().arena.resolve(edID)
		hc.Focus(uint64(edID))
		hc.Frame()

		// Type at the end of the 40-line editable to enqueue scrollCmdRevealEditableCaret.
		// Overlay VirtualScroll must remain on the fast path with 0 row rebuilds and full Oracle parity.
		edState.SetSelection(CollapsedSelection(len(edState.text)))
		hc.Frame()
		ovBuildsBefore := ovBuilds
		hc.SendText("!")
		hc.Frame()
		if edNode.scrollCold().offset.Y <= 0 {
			t.Fatalf("expected caret reveal scroll offset > 0, got %v", edNode.scrollCold().offset)
		}
		if ovBuilds != ovBuildsBefore {
			t.Fatalf("typing in main EditableText broke Overlay VirtualScroll fast path: ovBuilds %d -> %d", ovBuildsBefore, ovBuilds)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("Oracle mismatch after editable reveal + overlay fast path: %v", err)
		}

		// Same frame: ScrollController command on Overlay VirtualScroll + caret reveal on EditableText.
		// preprojectScrollCommandContainers and hasUnconsumed must ignore scrollCmdRevealEditableCaret.
		hc.SendText("\nnext")
		hc.Run(func(any) {
			ovCtrl.ScrollTo(hc.win.pipeline.tree.baseCx(), Point{Y: 120}, ScrollOptions{})
		})
		if ovCtrl.Offset().Y != 120 {
			t.Fatalf("overlay VirtualScroll offset = %v, want 120", ovCtrl.Offset())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("Oracle mismatch after combined VirtualScroll cmd + editable reveal: %v", err)
		}
	})

	t.Run("overlay_257_virtual_scroll_overflow_with_same_frame_editable_caret_reveal", func(t *testing.T) {
		edState := NewTextFieldState(makeNumberedLines(40))
		showOverflow := NewState(false)
		built256 := 0
		ovPos := Point{X: 10, Y: 10}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				Overlay(OverlaySpec{
					Position: &ovPos,
					Content: func(cx *Cx) Element {
						ed := EditableText(EditableTextSpec{
							State:      edState,
							LineLimits: MultiLine(2, 3),
						}).ID("ov-ed").Style(NewStyle().Width(180).Height(60).Build())
						if !showOverflow.Get(cx) {
							return Div(ed).Style(NewStyle().Width(220).Height(180).Build())
						}
						kids := make([]Element, 0, 258)
						kids = append(kids, ed)
						for i := range 257 {
							idx := i
							kids = append(kids, VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 10,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									if idx == 256 && !IsVerifyReadOnly(vc) {
										built256++
									}
									return Div()
								},
							}).Style(NewStyle().Width(100).Height(10).Build()))
						}
						return Div(kids...).Style(NewStyle().Width(220).Height(180).Build())
					},
				}),
			).Style(NewStyle().Width(300).Height(240).Build()),
			Width:                300,
			Height:               240,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hc.Close()

		edID, err := hc.liveTree().lookupByID("ov-ed")
		if err != nil {
			t.Fatalf("missing ov-ed: %v", err)
		}
		edNode := hc.liveTree().arena.resolve(edID)
		hc.Focus(uint64(edID))
		hc.Frame()
		if edNode.scrollCold().offset.Y != 0 {
			t.Fatalf("initial overlay editable offset = %v, want 0", edNode.scrollCold().offset)
		}

		// Trigger 257 VirtualScroll siblings (>256 overflow) AND editable caret reveal inside the same Overlay frame.
		edState.SetSelection(CollapsedSelection(len(edState.text)))
		hc.Frame()
		if edNode.scrollCold().offset.Y != 0 {
			t.Fatalf("offset before typing = %v, want 0", edNode.scrollCold().offset)
		}
		hc.SendText("!")
		hc.Run(func(any) {
			showOverflow.Set(true)
		})
		if edNode.scrollCold().offset.Y <= 0 {
			t.Fatalf("expected overlay editable caret reveal offset > 0, got %v", edNode.scrollCold().offset)
		}
		if built256 != 0 {
			t.Fatalf("257th VirtualScroll in Overlay unexpectedly built in frame 1: built256=%d", built256)
		}
		if !hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("hasUnsettledFrameWork() must remain true when Overlay VirtualScroll overflow coincides with editable caret reveal")
		}
		ovNode := enclosingOverlay(edNode)
		if ovNode == nil || ovNode.overlayCold() == nil || ovNode.overlayCold().ovDirty&ovDirtyPostLayout == 0 {
			t.Fatal("settleOverlayEditableReveal must preserve ovDirtyPostLayout while overlayHasPendingPostLayout is true")
		}
		if hc.liveTree().rootNode().dirty&subDirtyOverlay == 0 {
			t.Fatal("processEditableCaretReveals must restore subDirtyOverlay on root via restorePendingOverlayPostLayoutSubDirty")
		}

		// Next frame must converge the 257th VirtualScroll and settle frame work cleanly.
		hc.Frame()
		if built256 != 1 {
			t.Fatalf("257th VirtualScroll did not converge on next frame: built256=%d", built256)
		}
		if hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("hasUnsettledFrameWork() must be false after 257th VirtualScroll converges")
		}
		if ovNode.overlayCold().ovDirty&ovDirtyPostLayout != 0 {
			t.Fatalf("ovDirtyPostLayout not cleared after convergence: %#x", ovNode.overlayCold().ovDirty)
		}
		if hc.liveTree().rootNode().dirty&subDirtyOverlay != 0 {
			t.Fatalf("root subDirtyOverlay not cleared after convergence: %#x", hc.liveTree().rootNode().dirty)
		}
	})
}
