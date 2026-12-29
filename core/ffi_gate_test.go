package core

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

// TestFFIGateASTClosure ensures core/ffi_gate.go is the sole consumer of
// platform FFI fatal state across all non-test core/*.go files (including
// aliased or dot-imported platform references).
func TestFFIGateASTClosure(t *testing.T) {
	const platformImportPath = "github.com/linuxsong/ambi/internal/platform"
	forbiddenPlatformSyms := map[string]bool{
		"ActiveFFITripped":            true,
		"ActiveFFIGuard":              true,
		"BeginActiveFFIGuard":         true,
		"EndActiveFFIGuard":           true,
		"HandleUnscopedFFIPanic":      true,
		"ResetProcessFFIFatalForTest": true,
		"NewFFIGuard":                 true,
		"CatchActiveFFIPanic":         true,
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir(.): %v", err)
	}
	fset := token.NewFileSet()
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "ffi_gate.go" {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		platIdents := make(map[string]bool)
		dotImported := false
		for _, imp := range f.Imports {
			path, uerr := strconv.Unquote(imp.Path.Value)
			if uerr != nil || path != platformImportPath {
				continue
			}
			if imp.Name == nil {
				platIdents["platform"] = true
			} else if imp.Name.Name == "." {
				dotImported = true
				t.Errorf("%s: dot-import of %s is forbidden in core/", fset.Position(imp.Pos()), platformImportPath)
			} else if imp.Name.Name != "_" {
				platIdents[imp.Name.Name] = true
			}
		}

		ast.Inspect(f, func(n ast.Node) bool {
			if dotImported {
				if id, ok := n.(*ast.Ident); ok && forbiddenPlatformSyms[id.Name] {
					t.Errorf("%s: dot-imported %s is forbidden; route through core/ffi_gate.go",
						fset.Position(id.Pos()), id.Name)
				}
			}
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			selName := sel.Sel.Name
			if id, ok := sel.X.(*ast.Ident); ok && platIdents[id.Name] && forbiddenPlatformSyms[selName] {
				if selName == "CatchActiveFFIPanic" && name == "real_app.go" {
					return true
				}
				t.Errorf("%s: direct reference to %s.%s is forbidden; route through core/ffi_gate.go",
					fset.Position(sel.Pos()), id.Name, selName)
			}
			if selName == "Tripped" || selName == "Fatal" {
				t.Errorf("%s: direct .%s() call is forbidden outside core/ffi_gate.go",
					fset.Position(sel.Pos()), selName)
			}
			return true
		})
	}
}

type ffiGateSpyPlatform struct {
	*fakeRealPlatform
	notifCapCalls          int
	notifSendCalls         int
	notifDismissCalls      int
	notifDismissAllCalls   int
	watchClipboardCalls    int
	setWriteHandlerCalls   int
	offerTokenCalls        int
	onOfferToken           func(string)
	shareSupportCalls      int
	shareStreamChecks      int
	shareCalls             int
	onShareSupport         func(platform.Window) platform.CapabilitySupport
	onSupportsShareStreams func() bool
	openURLCalls           int
	permStatusCalls        int
	permSettingsCalls      int
}

func newFFIGateSpyPlatform() *ffiGateSpyPlatform {
	return &ffiGateSpyPlatform{fakeRealPlatform: newFakeRealPlatform()}
}

func (p *ffiGateSpyPlatform) NotificationCapabilities() platform.NotificationCapabilities {
	p.notifCapCalls++
	return platform.NotificationCapabilities{Supported: true, Actions: true, MaxActions: 2}
}

func (p *ffiGateSpyPlatform) SendNotification(_ context.Context, _ platform.NotificationSpec, _ func(error)) {
	p.notifSendCalls++
}

func (p *ffiGateSpyPlatform) DismissNotification(string) error {
	p.notifDismissCalls++
	return nil
}

func (p *ffiGateSpyPlatform) DismissAllNotifications() error {
	p.notifDismissAllCalls++
	return nil
}

func (p *ffiGateSpyPlatform) WatchClipboard(func()) {
	p.watchClipboardCalls++
}

func (p *ffiGateSpyPlatform) SetClipboardWriteHandler(func(platform.ClipboardWriteResult)) {
	p.setWriteHandlerCalls++
}

func (p *ffiGateSpyPlatform) OfferActivationToken(tok string) {
	p.offerTokenCalls++
	if p.onOfferToken != nil {
		p.onOfferToken(tok)
	}
}

func (p *ffiGateSpyPlatform) ShareSupport(w platform.Window) platform.CapabilitySupport {
	p.shareSupportCalls++
	if p.onShareSupport != nil {
		return p.onShareSupport(w)
	}
	return platform.CapabilitySupported
}

func (p *ffiGateSpyPlatform) SupportsShareStreams() bool {
	p.shareStreamChecks++
	if p.onSupportsShareStreams != nil {
		return p.onSupportsShareStreams()
	}
	return true
}

func (p *ffiGateSpyPlatform) Share(_ context.Context, _ platform.Window, _ platform.ShareData, _ platform.Rect, _ func(error)) {
	p.shareCalls++
}

func (p *ffiGateSpyPlatform) OpenURL(_ context.Context, _ string, _ platform.Window, _ func(error)) {
	p.openURLCalls++
}

func (p *ffiGateSpyPlatform) PermissionStatus(_ context.Context, _ platform.PermissionKind, _ func(platform.PermissionStatus, error)) {
	p.permStatusCalls++
}

func (p *ffiGateSpyPlatform) RequestPermission(_ context.Context, _ platform.PermissionKind, _ func(platform.PermissionStatus, error)) {
	p.permStatusCalls++
}

func (p *ffiGateSpyPlatform) OpenPermissionSettings(platform.PermissionKind) error {
	p.permSettingsCalls++
	return nil
}

func TestOutboundPermitZeroValueFailClosedAndGateCoverage(t *testing.T) {
	var zero outboundPermit
	if zero != outboundAborted {
		t.Fatalf("zero outboundPermit = %d, want outboundAborted (%d)", zero, outboundAborted)
	}

	var nilApp *App
	if plat, p := nilApp.acquirePlatformOutbound(); plat != nil || p != outboundAborted {
		t.Fatalf("nilApp.acquirePlatformOutbound = (%v, %d), want (nil, outboundAborted)", plat, p)
	}
	var nilWin *Window
	if pw, p := nilWin.acquireWindowOutbound(); pw != nil || p != outboundAborted {
		t.Fatalf("nilWin.acquireWindowOutbound = (%v, %d), want (nil, outboundAborted)", pw, p)
	}

	// Headless permits when process latch is clear.
	headless := NewApp()
	defer headless.closeApp()
	if plat, p := headless.acquirePlatformOutbound(); plat != nil || p != outboundHeadless {
		t.Fatalf("headless.acquirePlatformOutbound = (%v, %d), want (nil, outboundHeadless)", plat, p)
	}
	hc := newHeadlessCore(corebridge.HeadlessConfig{App: headless, Width: 100, Height: 80, Root: Div()})
	defer hc.Close()
	if pw, p := hc.win.acquireWindowOutbound(); pw != nil || p != outboundHeadless {
		t.Fatalf("headless win.acquireWindowOutbound = (%v, %d), want (nil, outboundHeadless)", pw, p)
	}

	t.Run("NotificationClipboardActivationShareAbortOnFFIFatal", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		spy := newFFIGateSpyPlatform()
		app := NewApp()
		app.attachPlatform(spy)
		// Subscribe clipboard change so watcherAttached == true before closeAll.
		_ = app.OnClipboardChange(func(DataFormat) {})
		spy.watchClipboardCalls = 0
		spy.setWriteHandlerCalls = 0

		// Headless app should also refuse to fake capabilities or mutate headlessAsync after fatal.
		hApp := NewApp()
		defer func() {
			platform.EndActiveFFIGuard(g)
			platform.ResetProcessFFIFatalForTest()
			hApp.closeApp()
		}()
		hApp.ensureSysOps().ensureHeadlessAsync().upsertNotification(notificationRecord{id: "keep-me"})

		g.Catch("ffi-gate-abort")

		if caps := app.NotificationCapabilities(); caps != (NotificationCapabilities{}) {
			t.Fatalf("native NotificationCapabilities after fatal = %+v, want zero", caps)
		}
		if caps := hApp.NotificationCapabilities(); caps != (NotificationCapabilities{}) {
			t.Fatalf("headless NotificationCapabilities after fatal = %+v, want zero", caps)
		}
		if err := app.DismissNotification("n1"); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("native DismissNotification after fatal = %v, want ErrUnavailable", err)
		}
		if err := app.DismissAllNotifications(); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("native DismissAllNotifications after fatal = %v, want ErrUnavailable", err)
		}
		if err := hApp.DismissNotification("keep-me"); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("headless DismissNotification after fatal = %v, want ErrUnavailable", err)
		}
		if err := hApp.DismissAllNotifications(); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("headless DismissAllNotifications after fatal = %v, want ErrUnavailable", err)
		}
		if got := len(hApp.sysOps.Load().headlessAsync.activeNotifs); got != 1 {
			t.Fatalf("headless notifications mutated after fatal: len=%d, want 1", got)
		}
		if err := app.OpenPermissionSettings(PermissionNotifications); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("OpenPermissionSettings after fatal = %v, want ErrUnavailable", err)
		}
		if sup := app.ShareSupport(); sup != CapabilityUnsupported {
			t.Fatalf("ShareSupport after fatal = %v, want CapabilityUnsupported", sup)
		}
		var notifDone, urlDone, permDone bool
		app.SendNotification(context.Background(), Notification{Title: "x"}, func(error) { notifDone = true })
		app.OpenURL(context.Background(), "https://example.com", func(error) { urlDone = true })
		app.PermissionStatus(context.Background(), PermissionNotifications, func(PermissionStatus, error) { permDone = true })
		if notifDone || urlDone || permDone {
			t.Fatalf("callbacks ran after fatal: notif=%v url=%v perm=%v", notifDone, urlDone, permDone)
		}

		// clipboard.closeAll must perform zero native outbound calls when fatal.
		app.clipboard.closeAll(app)

		if spy.notifCapCalls != 0 || spy.notifSendCalls != 0 || spy.notifDismissCalls != 0 ||
			spy.notifDismissAllCalls != 0 || spy.watchClipboardCalls != 0 || spy.setWriteHandlerCalls != 0 ||
			spy.shareSupportCalls != 0 || spy.openURLCalls != 0 || spy.permStatusCalls != 0 || spy.permSettingsCalls != 0 {
			t.Fatalf("native outbound leaked after fatal: %+v", spy)
		}
	})

	t.Run("ActivationOfferTokenFFITripBlocksUserCallback", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		spy := newFFIGateSpyPlatform()
		spy.onOfferToken = func(string) {
			g.Catch("ffi-during-offer-token")
		}
		app := NewApp()
		app.attachPlatform(spy)
		var cbCalls int
		app.OnActivation(func(ActivationEvent) { cbCalls++ })

		s := app.ensureSysOps()
		app.deliverOneActivation(s, queuedActivation{
			ev: ActivationEvent{ActivationToken: "tok-1"},
		})
		if spy.offerTokenCalls != 1 || cbCalls != 0 {
			t.Fatalf("activation after OfferActivationToken trip: offer=%d cb=%d, want 1/0",
				spy.offerTokenCalls, cbCalls)
		}
	})

	t.Run("ShareDoublePermitAndPostSupportFFITrip", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		spy := newFFIGateSpyPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		spy.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: spy.fakeRealPlatform, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}
		spy.onShareSupport = func(platform.Window) platform.CapabilitySupport {
			g.Catch("ffi-during-share-support")
			return platform.CapabilitySupported
		}

		app := NewApp()
		var shareDoneCalls int
		err := app.runWithPlatform(spy, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			w.Share(context.Background(), TextPackage("hello"), Rect{}, func(error) {
				shareDoneCalls++
			})
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if spy.shareSupportCalls != 1 || spy.shareCalls != 0 || shareDoneCalls != 0 {
			t.Fatalf("share after ShareSupport trip: support=%d share=%d done=%d, want 1/0/0",
				spy.shareSupportCalls, spy.shareCalls, shareDoneCalls)
		}
	})

	t.Run("WithGPUOpPreAndPostFFIGates", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		h := &realAppHost{}
		// Post-op gate: fn trips FFI fatal and returns an error -> withGPUOp returns nil.
		postErr := h.withGPUOp(func() error {
			g.Catch("ffi-during-gpu-op")
			return errors.New("post-trip-gpu-err")
		})
		if postErr != nil {
			t.Fatalf("withGPUOp post-trip err = %v, want nil", postErr)
		}
		// Pre-op gates: once tripped, neither withGPUOp nor withGPUOpVoid runs fn.
		ranOp, ranVoid := false, false
		if err := h.withGPUOp(func() error { ranOp = true; return errors.New("should-not-run") }); err != nil || ranOp {
			t.Fatalf("withGPUOp ran after fatal: ran=%v err=%v", ranOp, err)
		}
		h.withGPUOpVoid(func() { ranVoid = true })
		if ranVoid {
			t.Fatal("withGPUOpVoid ran after fatal")
		}
	})
}
