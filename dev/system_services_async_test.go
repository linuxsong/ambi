package dev_test

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func assertPanicsPhase(t *testing.T, label string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("%s: expected lifecycle phase panic, got none", label)
		}
	}()
	fn()
}

func TestAsyncServicesPhaseGuardsAndHeadlessStubDeepCopyIsolation(t *testing.T) {
	t.Run("public_api_surface_reflection_lock", func(t *testing.T) {
		otType := reflect.TypeFor[dev.OpenedTarget]()
		wantFields := []string{"Kind", "URL", "Path", "File", "Data"}
		if otType.NumField() != len(wantFields) {
			t.Fatalf("dev.OpenedTarget has %d fields, want %d", otType.NumField(), len(wantFields))
		}
		for i, want := range wantFields {
			if got := otType.Field(i).Name; got != want {
				t.Fatalf("dev.OpenedTarget field[%d] = %q, want %q", i, got, want)
			}
		}

		// Verify all 12 approved methods exist on *dev.Headless.
		hType := reflect.TypeFor[*dev.Headless]()
		approved12 := []string{
			"SetShareSupport",
			"OpenedTargets",
			"ClearOpenedTargets",
			"Activate",
			"Notifications",
			"ClearNotifications",
			"ClickNotification",
			"TriggerNotificationAction",
			"DismissNotificationEvent",
			"SetPermissionStatus",
			"SetPermissionRequestResult",
			"PermissionSettingsOpened",
		}
		for _, name := range approved12 {
			if _, ok := hType.MethodByName(name); !ok {
				t.Fatalf("*dev.Headless missing approved method %q", name)
			}
		}

		// Tightly lock all exported symbols declared in dev/system_services_async.go
		// to ONLY OpenedTarget + the exact 12 approved *Headless methods, and verify
		// unapproved symbols such as WithIdentity are absent across package dev.
		fset := token.NewFileSet()
		asyncFile, err := parser.ParseFile(fset, "system_services_async.go", nil, 0)
		if err != nil {
			t.Fatalf("parse system_services_async.go: %v", err)
		}
		var gotExportedTypes, gotExportedFuncs, gotExportedMethods []string
		for _, decl := range asyncFile.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.IsExported() {
						gotExportedTypes = append(gotExportedTypes, ts.Name.Name)
					}
				}
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				if d.Recv == nil {
					gotExportedFuncs = append(gotExportedFuncs, d.Name.Name)
				} else {
					gotExportedMethods = append(gotExportedMethods, d.Name.Name)
				}
			}
		}
		if !slices.Equal(gotExportedTypes, []string{"OpenedTarget"}) {
			t.Fatalf("system_services_async.go exported types = %v, want [OpenedTarget]", gotExportedTypes)
		}
		if len(gotExportedFuncs) != 0 {
			t.Fatalf("system_services_async.go exported package funcs = %v, want none", gotExportedFuncs)
		}
		slices.Sort(gotExportedMethods)
		wantMethods := slices.Clone(approved12)
		slices.Sort(wantMethods)
		if !slices.Equal(gotExportedMethods, wantMethods) {
			t.Fatalf("system_services_async.go exported methods = %v, want exact 12 %v", gotExportedMethods, wantMethods)
		}

		entries, err := os.ReadDir(".")
		if err != nil {
			t.Fatalf("ReadDir(dev): %v", err)
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, ent.Name(), nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", ent.Name(), err)
			}
			for _, decl := range f.Decls {
				if fd, ok := decl.(*ast.FuncDecl); ok && fd.Name.Name == "WithIdentity" {
					t.Fatalf("forbidden unapproved symbol WithIdentity found in %s", ent.Name())
				}
			}
		}
	})

	t.Run("nil_and_zero_value_headless_12_methods_safe", func(t *testing.T) {
		var nilH *dev.Headless
		var zeroH dev.Headless
		for _, h := range []*dev.Headless{nilH, &zeroH} {
			h.SetShareSupport(core.CapabilityUnsupported)
			if got := h.OpenedTargets(); got != nil {
				t.Fatalf("nil/zero OpenedTargets = %+v", got)
			}
			h.ClearOpenedTargets()
			if h.Activate(core.ActivationEvent{Kind: core.ActivationReopen}) {
				t.Fatal("nil/zero Activate must return false")
			}
			if got := h.Notifications(); got != nil {
				t.Fatalf("nil/zero Notifications = %+v", got)
			}
			h.ClearNotifications()
			h.ClickNotification("id")
			h.TriggerNotificationAction("id", "act", "txt")
			h.DismissNotificationEvent("id")
			h.SetPermissionStatus(core.PermissionNotifications, core.PermissionDenied)
			h.SetPermissionRequestResult(core.PermissionNotifications, core.PermissionDenied)
			if got := h.PermissionSettingsOpened(); got != nil {
				t.Fatalf("nil/zero PermissionSettingsOpened = %+v", got)
			}
		}
	})

	t.Run("all_12_stubs_enums_simulation_auto_settle_and_deep_copy_isolation", func(t *testing.T) {
		h := dev.NewHeadless(core.Div().ID("root"), dev.WithVerifyIncremental(true))
		defer h.Close()

		// 1. SetShareSupport all 3 enum branches.
		h.SetShareSupport(core.CapabilityUnsupported)
		if h.App().ShareSupport() != core.CapabilityUnsupported {
			t.Fatal("SetShareSupport(Unsupported) mismatch")
		}
		h.SetShareSupport(core.CapabilityRequiresPackage)
		if h.App().ShareSupport() != core.CapabilityRequiresPackage {
			t.Fatal("SetShareSupport(RequiresPackage) mismatch")
		}
		// Unknown CapabilitySupport enum fails closed to CapabilityUnsupported.
		h.SetShareSupport(core.CapabilitySupport(99))
		if h.App().ShareSupport() != core.CapabilityUnsupported {
			t.Fatalf("SetShareSupport(99) = %v, want CapabilityUnsupported", h.App().ShareSupport())
		}
		var unsupShareErr error
		h.Window().Share(t.Context(), core.TextPackage("fail-closed"), core.Rect{}, func(err error) {
			unsupShareErr = err
		})
		h.Settle()
		if !errors.Is(unsupShareErr, core.ErrUnsupported) {
			t.Fatalf("Window.Share under SetShareSupport(99) err = %v, want ErrUnsupported", unsupShareErr)
		}
		h.SetShareSupport(core.CapabilitySupported)
		if h.App().ShareSupport() != core.CapabilitySupported {
			t.Fatal("SetShareSupport(Supported) mismatch")
		}

		// 2. Outbound URL, local files, and mixed local+virtual Share + TextPackage("").
		if got := h.OpenedTargets(); got != nil {
			t.Fatalf("initial OpenedTargets = %+v, want nil", got)
		}
		sample := filepath.Join(t.TempDir(), "doc.txt")
		if err := os.WriteFile(sample, []byte("disk-data"), 0o600); err != nil {
			t.Fatal(err)
		}
		virt := &devVirtualFile{name: "v.txt", mimeType: "text/plain", data: []byte("virt-data")}
		srcImg := makeTestImage()

		h.App().OpenURL(t.Context(), "https://example.com/1", nil)
		h.Settle()
		h.App().OpenFile(t.Context(), core.LocalFile(sample), nil)
		h.Settle()
		h.App().RevealFile(t.Context(), core.LocalFile(sample), nil)
		h.Settle()
		h.App().TrashFile(t.Context(), core.LocalFile(sample), nil)
		h.Settle()
		h.Window().Share(t.Context(), core.TextPackage(""), core.Rect{}, nil)
		h.Settle()

		sharePkg := core.DataPackage{
			Text:  "shared",
			HTML:  "<b>shared</b>",
			Image: srcImg,
			URLs:  []string{"https://example.com/s"},
			Files: []core.FileHandle{core.LocalFile(sample), virt},
		}
		h.Window().Share(t.Context(), sharePkg, core.Rect{}, nil)
		h.Settle()

		t1 := h.OpenedTargets()
		if len(t1) != 6 {
			t.Fatalf("OpenedTargets len = %d, want 6", len(t1))
		}
		if t1[0].Kind != "url" || t1[0].URL != "https://example.com/1" || t1[0].File != nil {
			t.Fatalf("target[0] = %+v", t1[0])
		}
		if t1[1].Kind != "open" || t1[1].Path != sample || t1[1].File == nil || t1[1].File.Path() != sample {
			t.Fatalf("target[1] = %+v", t1[1])
		}
		if t1[2].Kind != "reveal" || t1[3].Kind != "trash" {
			t.Fatalf("target[2..3] = (%+v, %+v)", t1[2], t1[3])
		}
		if t1[4].Kind != "share" || t1[4].Data.Formats() != core.DataFormatText || t1[4].Data.Text != "" {
			t.Fatalf("target[4] empty TextPackage mismatch: %+v", t1[4])
		}
		if t1[5].Kind != "share" || len(t1[5].Data.Files) != 2 ||
			t1[5].Data.Files[0].Path() != sample || t1[5].Data.Files[1].Name() != "v.txt" {
			t.Fatalf("target[5] mixed share mismatch: %+v", t1[5])
		}
		// Deep-copy & independent handle isolation: mutate and close snapshot 1,
		// then verify snapshot 2 is completely intact.
		t1[5].Data.URLs[0] = "MUTATED"
		if rgba, ok := t1[5].Data.Image.(*image.RGBA); ok {
			rgba.SetRGBA(0, 0, color.RGBA{R: 0, G: 0, B: 0, A: 255})
		}
		_ = t1[1].File.Close()
		_ = t1[5].Data.Close()

		t2 := h.OpenedTargets()
		if t2[5].Data.URLs[0] != "https://example.com/s" {
			t.Fatalf("OpenedTargets URLs not isolated: %v", t2[5].Data.URLs)
		}
		r, _, _, _ := t2[5].Data.Image.At(0, 0).RGBA()
		if r == 0 {
			t.Fatal("OpenedTargets Image not deep-copied")
		}
		rc, err := t2[5].Data.Files[1].OpenRead()
		if err != nil {
			t.Fatalf("second snapshot virtual file OpenRead err = %v", err)
		}
		vb, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(vb) != "virt-data" {
			t.Fatalf("second snapshot virtual file data = %q", vb)
		}
		_ = t2[1].File.Close()
		_ = t2[5].Data.Close()

		h.ClearOpenedTargets()
		if got := h.OpenedTargets(); got != nil {
			t.Fatalf("after ClearOpenedTargets = %+v, want nil", got)
		}

		// 3. Notifications: all Urgency/Presentation enums + Actions + Icon deep-copy isolation.
		if got := h.Notifications(); got != nil {
			t.Fatalf("initial Notifications = %+v, want nil", got)
		}
		for _, n := range []core.Notification{
			{
				ID:           "n-low",
				Title:        "Low",
				Urgency:      core.NotificationUrgencyLow,
				Presentation: core.NotificationPresentationDefault,
				Icon:         makeTestImage(),
				Actions:      []core.NotificationAction{{ID: "ok", Label: "OK", Destructive: false}},
			},
			{
				ID:           "n-norm",
				Title:        "Norm",
				Urgency:      core.NotificationUrgencyNormal,
				Presentation: core.NotificationPresentationBanner,
			},
			{
				ID:           "n-crit",
				Title:        "Crit",
				Urgency:      core.NotificationUrgencyCritical,
				Presentation: core.NotificationPresentationSilent,
			},
		} {
			h.App().SendNotification(t.Context(), n, nil)
			h.Settle()
		}

		n1 := h.Notifications()
		if len(n1) != 3 ||
			n1[0].Urgency != core.NotificationUrgencyLow || n1[0].Presentation != core.NotificationPresentationDefault ||
			n1[1].Urgency != core.NotificationUrgencyNormal || n1[1].Presentation != core.NotificationPresentationBanner ||
			n1[2].Urgency != core.NotificationUrgencyCritical || n1[2].Presentation != core.NotificationPresentationSilent {
			t.Fatalf("Notifications enum round-trip mismatch: %+v", n1)
		}
		// Mutate snapshot 1 Icon and Actions; snapshot 2 must stay clean.
		n1[0].Actions[0].Label = "MUTATED"
		if rgba, ok := n1[0].Icon.(*image.RGBA); ok {
			rgba.SetRGBA(0, 0, color.RGBA{R: 0, G: 0, B: 0, A: 255})
		}
		n2 := h.Notifications()
		if n2[0].Actions[0].Label != "OK" {
			t.Fatalf("Notifications Actions not isolated: %+v", n2[0].Actions)
		}
		nr, _, _, _ := n2[0].Icon.At(0, 0).RGBA()
		if nr == 0 {
			t.Fatal("Notifications Icon not deep-copied")
		}

		// 4. All 4 simulation methods auto-settle before returning (NO caller h.Settle() needed).
		var events []core.ActivationEvent
		h.App().OnActivation(func(ev core.ActivationEvent) {
			events = append(events, ev)
			for _, f := range ev.Files {
				_ = f.Close()
			}
		})

		// Activate: cover all 7 valid ActivationKind enum values + invalid 99 + HasVisibleWindows + Files + Notification.
		for _, ev := range []core.ActivationEvent{
			{Kind: core.ActivationLaunch, HasVisibleWindows: true},
			{Kind: core.ActivationReopen, HasVisibleWindows: false},
			{Kind: core.ActivationFiles, Files: []core.FileHandle{&devVirtualFile{name: "act.txt", data: []byte("a")}}},
			{Kind: core.ActivationURL, URL: "myapp://test"},
			{Kind: core.ActivationNotification, Notification: &core.NotificationResponse{ID: "nx", ActionID: "go", InputText: "hi"}},
			{Kind: core.ActivationShortcut, ShortcutID: "sc-1"},
			{Kind: core.ActivationSecondInstance, Arguments: []string{"--a"}, WorkingDirectory: "/d", ActivationToken: "tok"},
		} {
			if !h.Activate(ev) {
				t.Fatalf("Activate(%v) returned false", ev.Kind)
			}
		}
		if h.Activate(core.ActivationEvent{Kind: core.ActivationKind(99)}) {
			t.Fatal("Activate(invalid kind 99) must return false")
		}
		// Immediately observable without calling h.Settle()!
		if len(events) != 7 || !events[0].HasVisibleWindows || events[1].HasVisibleWindows ||
			events[2].Kind != core.ActivationFiles || events[4].Notification.ActionID != "go" {
			t.Fatalf("Activate immediate observation mismatch: %+v", events)
		}

		// ClickNotification, TriggerNotificationAction (empty actionID sentinel + non-empty + invalid),
		// DismissNotificationEvent (valid + invalid) — all observable immediately without h.Settle().
		events = nil
		h.ClickNotification("n-low")
		h.TriggerNotificationAction("n-norm", "", "")
		h.TriggerNotificationAction("n-norm", "reply", "hello")
		h.TriggerNotificationAction("   ", "reply", "ignored")
		h.TriggerNotificationAction("n-bad\x00", "reply", "ignored")
		h.DismissNotificationEvent("n-crit")
		h.DismissNotificationEvent("   ")
		if len(events) != 4 {
			t.Fatalf("notification simulation immediate events len = %d, want 4 (%+v)", len(events), events)
		}
		if events[0].Notification.ID != "n-low" || events[0].Notification.ActionID != "" || events[0].Notification.Dismissed ||
			events[1].Notification.ID != "n-norm" || events[1].Notification.ActionID != "" ||
			events[2].Notification.ActionID != "reply" || events[2].Notification.InputText != "hello" ||
			events[3].Notification.ID != "n-crit" || !events[3].Notification.Dismissed {
			t.Fatalf("notification simulation payloads mismatch: %+v", events)
		}
		h.ClearNotifications()
		if got := h.Notifications(); got != nil {
			t.Fatalf("after ClearNotifications = %+v, want nil", got)
		}

		// 5. Permissions: cover all 5 PermissionStatus values + unknown kind (99) + PermissionSettingsOpened.
		if got := h.PermissionSettingsOpened(); got != nil {
			t.Fatalf("initial PermissionSettingsOpened = %+v, want nil", got)
		}
		for _, st := range []core.PermissionStatus{
			core.PermissionUnknown,
			core.PermissionNotDetermined,
			core.PermissionGranted,
			core.PermissionDenied,
			core.PermissionUnsupported,
		} {
			h.SetPermissionStatus(core.PermissionNotifications, st)
			h.SetPermissionRequestResult(core.PermissionNotifications, st)
			var gotSt core.PermissionStatus
			h.App().PermissionStatus(t.Context(), core.PermissionNotifications, func(s core.PermissionStatus, err error) {
				if err != nil {
					t.Errorf("PermissionStatus(%v) err = %v", st, err)
				}
				gotSt = s
			})
			h.Settle()
			if gotSt != st {
				t.Fatalf("SetPermissionStatus(%v) read back %v", st, gotSt)
			}
		}
		h.SetPermissionStatus(core.PermissionKind(99), core.PermissionDenied)
		h.SetPermissionRequestResult(core.PermissionKind(99), core.PermissionDenied)
		if err := h.App().OpenPermissionSettings(core.PermissionNotifications); err != nil {
			t.Fatalf("OpenPermissionSettings err = %v", err)
		}
		if got := h.PermissionSettingsOpened(); !slices.Equal(got, []core.PermissionKind{core.PermissionNotifications}) {
			t.Fatalf("PermissionSettingsOpened = %v", got)
		}

		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental err = %v", err)
		}
	})

	t.Run("phase_guards_in_build_computed_and_closed_window", func(t *testing.T) {
		var h *dev.Headless
		checkBuild := false
		trigger := core.NewState(0)
		buildChecks := 0

		comp := core.NewComputed(func(rc core.ReadContext) int {
			v := trigger.Get(rc)
			if checkBuild && h != nil {
				assertPanicsPhase(t, "Computed.SetShareSupport", func() { h.SetShareSupport(core.CapabilitySupported) })
				assertPanicsPhase(t, "Computed.Activate", func() { _ = h.Activate(core.ActivationEvent{Kind: core.ActivationReopen}) })
				assertPanicsPhase(t, "Computed.ClickNotification", func() { h.ClickNotification("x") })
				assertPanicsPhase(t, "Computed.SetPermissionStatus", func() { h.SetPermissionStatus(core.PermissionNotifications, core.PermissionGranted) })
				if buildChecks == 0 {
					assertPanicsPhase(t, "Computed.OpenedTargets", func() { _ = h.OpenedTargets() })
					assertPanicsPhase(t, "Computed.Notifications", func() { _ = h.Notifications() })
					assertPanicsPhase(t, "Computed.PermissionSettingsOpened", func() { _ = h.PermissionSettingsOpened() })
				}
			}
			return v
		})

		h = dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			_ = comp.Get(cx)
			if checkBuild && h != nil {
				buildChecks++
				// Write methods always panic in both Build and VerifyReadOnly passes.
				assertPanicsPhase(t, "Build.SetShareSupport", func() { h.SetShareSupport(core.CapabilitySupported) })
				assertPanicsPhase(t, "Build.ClearOpenedTargets", func() { h.ClearOpenedTargets() })
				assertPanicsPhase(t, "Build.Activate", func() { _ = h.Activate(core.ActivationEvent{Kind: core.ActivationReopen}) })
				assertPanicsPhase(t, "Build.ClearNotifications", func() { h.ClearNotifications() })
				assertPanicsPhase(t, "Build.ClickNotification", func() { h.ClickNotification("x") })
				assertPanicsPhase(t, "Build.TriggerNotificationAction", func() { h.TriggerNotificationAction("x", "a", "") })
				assertPanicsPhase(t, "Build.DismissNotificationEvent", func() { h.DismissNotificationEvent("x") })
				assertPanicsPhase(t, "Build.SetPermissionStatus", func() { h.SetPermissionStatus(core.PermissionNotifications, core.PermissionGranted) })
				assertPanicsPhase(t, "Build.SetPermissionRequestResult", func() { h.SetPermissionRequestResult(core.PermissionNotifications, core.PermissionGranted) })
				assertPanicsPhase(t, "Build.OpenURL", func() { h.App().OpenURL(t.Context(), "https://example.com", nil) })
				if buildChecks == 1 {
					// Real Build pass forbids peek-guarded read stubs as well.
					assertPanicsPhase(t, "Build.OpenedTargets", func() { _ = h.OpenedTargets() })
					assertPanicsPhase(t, "Build.Notifications", func() { _ = h.Notifications() })
					assertPanicsPhase(t, "Build.PermissionSettingsOpened", func() { _ = h.PermissionSettingsOpened() })
					assertPanicsPhase(t, "Build.ShareSupport", func() { _ = h.App().ShareSupport() })
					assertPanicsPhase(t, "Build.NotificationCapabilities", func() { _ = h.App().NotificationCapabilities() })
				} else if h.App().ShareSupport() != core.CapabilityUnsupported || h.App().NotificationCapabilities() != (core.NotificationCapabilities{}) {
					// VerifyReadOnly oracle replay permits peek reads and reports safe cold/unsupported values.
					t.Error("VerifyReadOnly capability queries must return Unsupported/zero")
				}
			}
			return core.Div().ID("phase-root")
		}), dev.WithVerifyIncremental(true))
		defer h.Close()

		checkBuild = true
		h.Run(func(*core.App) { trigger.Set(1) })
		checkBuild = false

		// Closed headless handle: all 12 methods stay safe no-ops / zero returns.
		h.Close()
		h.SetShareSupport(core.CapabilityUnsupported)
		if h.OpenedTargets() != nil || h.Activate(core.ActivationEvent{Kind: core.ActivationReopen}) ||
			h.Notifications() != nil || h.PermissionSettingsOpened() != nil {
			t.Fatal("closed Headless stubs must return zero/false")
		}
		h.ClearOpenedTargets()
		h.ClearNotifications()
		h.ClickNotification("x")
		h.TriggerNotificationAction("x", "", "")
		h.DismissNotificationEvent("x")
		h.SetPermissionStatus(core.PermissionNotifications, core.PermissionDenied)
		h.SetPermissionRequestResult(core.PermissionNotifications, core.PermissionDenied)

		// Closed window on live shared App still enforces phase guards inside Build on sibling window.
		sharedApp := core.NewApp()
		closedH := dev.NewHeadlessApp(sharedApp, dev.WithRoot(core.Div().ID("c1")))
		closedH.Close()
		sibCheck := false
		sibPass := 0
		sibTrigger := core.NewState(0)
		sibH := dev.NewHeadlessApp(sharedApp, dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
			_ = sibTrigger.Get(cx)
			if sibCheck {
				sibPass++
				assertPanicsPhase(t, "ClosedHandleDuringSiblingBuild.SetShareSupport", func() {
					closedH.SetShareSupport(core.CapabilityUnsupported)
				})
				if sibPass == 1 {
					assertPanicsPhase(t, "ClosedHandleDuringSiblingBuild.OpenedTargets", func() {
						_ = closedH.OpenedTargets()
					})
				}
			}
			return core.Div().ID("sib")
		})), dev.WithVerifyIncremental(true))
		defer sibH.Close()
		sibCheck = true
		sibH.Run(func(*core.App) { sibTrigger.Set(1) })
		sibCheck = false

	})
}
