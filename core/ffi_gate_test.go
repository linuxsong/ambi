package core

import (
	"context"
	"errors"
	"fmt"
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

const ffiGatePlatformImportPath = "github.com/linuxsong/ambi/internal/platform"

var (
	// Frozen platform FFI symbol -> allowed non-test core/*.go files map.
	ffiGatePlatformAllowed = map[string]map[string]bool{
		"ActiveFFITripped":            {"ffi_gate.go": true},
		"CatchActiveFFIPanic":         {"real_app.go": true},
		"ActiveFFIGuard":              nil,
		"BeginActiveFFIGuard":         nil,
		"EndActiveFFIGuard":           nil,
		"HandleUnscopedFFIPanic":      nil,
		"ResetProcessFFIFatalForTest": nil,
		"NewFFIGuard":                 nil,
		"FFIGuard":                    nil,
	}

	// Frozen core-internal FFI gate symbols -> allowed non-test core/*.go files (8 files max).
	ffiGateApproved8Files = map[string]bool{
		"ffi_gate.go":    true,
		"real_app.go":    true,
		"real_window.go": true,
		"real_input.go":  true,
		"bridge.go":      true,
		"context.go":     true,
		"cursor.go":      true,
		"system_env.go":  true,
	}

	ffiGateApproved3GPUFiles = map[string]bool{
		"ffi_gate.go":    true,
		"real_app.go":    true,
		"real_window.go": true,
	}

	ffiGateInternalSymbolFiles = map[string]map[string]bool{
		"ffiOutboundAllowed":      ffiGateApproved8Files,
		"acquirePlatformOutbound": ffiGateApproved8Files,
		"acquireWindowOutbound":   ffiGateApproved8Files,
		"admitPlatformOutbound":   ffiGateApproved8Files,
		"admitWindowOutbound":     ffiGateApproved8Files,
		"admitUserCallback":       ffiGateApproved8Files,
		"outboundPermit":          ffiGateApproved8Files,
		"outboundAborted":         ffiGateApproved8Files,
		"outboundHeadless":        ffiGateApproved8Files,
		"outboundNative":          ffiGateApproved8Files,
		"withGPUOp":               ffiGateApproved3GPUFiles,
		"withGPUOpVoid":           ffiGateApproved3GPUFiles,
	}
)

func isPlatformGuardTypeExpr(expr ast.Expr, platIdents map[string]bool) bool {
	for {
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.ParenExpr:
			expr = e.X
		case *ast.SelectorExpr:
			id, ok := e.X.(*ast.Ident)
			return ok && platIdents[id.Name] && e.Sel.Name == "FFIGuard"
		default:
			return false
		}
	}
}

func isPlatformGuardConstructorCall(expr ast.Expr, platIdents map[string]bool) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || !platIdents[id.Name] {
		return false
	}
	return sel.Sel.Name == "NewFFIGuard" || sel.Sel.Name == "ActiveFFIGuard"
}

func collectPlatformGuardBindings(f *ast.File, platIdents map[string]bool) (idents, fields map[string]bool) {
	idents = make(map[string]bool)
	fields = make(map[string]bool)
	if len(platIdents) == 0 {
		return idents, fields
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ValueSpec:
			isGuardType := isPlatformGuardTypeExpr(node.Type, platIdents)
			for i, name := range node.Names {
				if isGuardType || (i < len(node.Values) && isPlatformGuardConstructorCall(node.Values[i], platIdents)) {
					idents[name.Name] = true
				}
			}
		case *ast.FieldList:
			for _, fld := range node.List {
				if !isPlatformGuardTypeExpr(fld.Type, platIdents) {
					continue
				}
				for _, name := range fld.Names {
					idents[name.Name] = true
					fields[name.Name] = true
				}
			}
		case *ast.AssignStmt:
			for i, lhs := range node.Lhs {
				id, ok := lhs.(*ast.Ident)
				if !ok || i >= len(node.Rhs) {
					continue
				}
				if isPlatformGuardConstructorCall(node.Rhs[i], platIdents) {
					idents[id.Name] = true
				}
			}
		}
		return true
	})
	return idents, fields
}

func isPlatformGuardReceiver(expr ast.Expr, platIdents, guardIdents, guardFields map[string]bool) bool {
	if isPlatformGuardConstructorCall(expr, platIdents) {
		return true
	}
	switch x := expr.(type) {
	case *ast.Ident:
		return guardIdents[x.Name]
	case *ast.SelectorExpr:
		return guardFields[x.Sel.Name]
	case *ast.ParenExpr:
		return isPlatformGuardReceiver(x.X, platIdents, guardIdents, guardFields)
	default:
		return false
	}
}

func checkFFIGateAST(fset *token.FileSet, fileName string, f *ast.File) []string {
	var errs []string
	platIdents := make(map[string]bool)
	dotImported := false
	for _, imp := range f.Imports {
		path, uerr := strconv.Unquote(imp.Path.Value)
		if uerr != nil || path != ffiGatePlatformImportPath {
			continue
		}
		if imp.Name == nil {
			platIdents["platform"] = true
		} else if imp.Name.Name == "." {
			dotImported = true
			errs = append(errs, fmt.Sprintf("%s: dot-import of %s is forbidden in core/",
				fset.Position(imp.Pos()), ffiGatePlatformImportPath))
		} else if imp.Name.Name != "_" {
			platIdents[imp.Name.Name] = true
		}
	}

	guardIdents, guardFields := collectPlatformGuardBindings(f, platIdents)

	// 1. Definition-file closure: all restricted core FFI gate symbols may only be defined in ffi_gate.go.
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if _, restricted := ffiGateInternalSymbolFiles[d.Name.Name]; restricted && fileName != "ffi_gate.go" {
				errs = append(errs, fmt.Sprintf("%s: definition of %s is only allowed in core/ffi_gate.go",
					fset.Position(d.Name.Pos()), d.Name.Name))
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if _, restricted := ffiGateInternalSymbolFiles[s.Name.Name]; restricted && fileName != "ffi_gate.go" {
						errs = append(errs, fmt.Sprintf("%s: type definition of %s is only allowed in core/ffi_gate.go",
							fset.Position(s.Name.Pos()), s.Name.Name))
					}
				case *ast.ValueSpec:
					for _, nm := range s.Names {
						if _, restricted := ffiGateInternalSymbolFiles[nm.Name]; restricted && fileName != "ffi_gate.go" {
							errs = append(errs, fmt.Sprintf("%s: value definition of %s is only allowed in core/ffi_gate.go",
								fset.Position(nm.Pos()), nm.Name))
						}
					}
				}
			}
		}
	}

	// 2. Usage closure across platform symbols, narrowed FFI guard methods, and core FFI gate symbols.
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			selName := node.Sel.Name
			if id, ok := node.X.(*ast.Ident); ok && platIdents[id.Name] {
				if allowed, forbidden := ffiGatePlatformAllowed[selName]; forbidden && !allowed[fileName] {
					errs = append(errs, fmt.Sprintf("%s: direct reference to %s.%s is forbidden in %s; route through core/ffi_gate.go",
						fset.Position(node.Pos()), id.Name, selName, fileName))
				}
			}
			if (selName == "Tripped" || selName == "Fatal") &&
				isPlatformGuardReceiver(node.X, platIdents, guardIdents, guardFields) {
				errs = append(errs, fmt.Sprintf("%s: direct platform.FFIGuard.%s() call is forbidden outside core/ffi_gate.go",
					fset.Position(node.Pos()), selName))
			}
			if allowed, restricted := ffiGateInternalSymbolFiles[selName]; restricted && !allowed[fileName] {
				errs = append(errs, fmt.Sprintf("%s: call/reference to %s is forbidden in %s (D4678 whitelist)",
					fset.Position(node.Sel.Pos()), selName, fileName))
			}
		case *ast.Ident:
			if dotImported {
				if allowed, forbidden := ffiGatePlatformAllowed[node.Name]; forbidden && !allowed[fileName] {
					errs = append(errs, fmt.Sprintf("%s: dot-imported %s is forbidden in %s",
						fset.Position(node.Pos()), node.Name, fileName))
				}
			}
			if allowed, restricted := ffiGateInternalSymbolFiles[node.Name]; restricted && !allowed[fileName] {
				errs = append(errs, fmt.Sprintf("%s: reference to %s is forbidden in %s (D4678 whitelist)",
					fset.Position(node.Pos()), node.Name, fileName))
			}
		}
		return true
	})
	return errs
}

// TestFFIGateASTClosure enforces the frozen D4678 file x symbol whitelist across
// all non-test core/*.go files (including ffi_gate.go self-check and negative
// fixtures covering direct calls, aliased imports, definition-file spoofing, and
// narrowed FFIGuard .Tripped/.Fatal matching).
func TestFFIGateASTClosure(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir(.): %v", err)
	}
	fset := token.NewFileSet()
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		for _, msg := range checkFFIGateAST(fset, name, f) {
			t.Error(msg)
		}
	}

	t.Run("NegativeFixturesAndNarrowedGuardMethodRules", func(t *testing.T) {
		fixtures := []struct {
			name      string
			fileName  string
			src       string
			wantErr   bool
			wantSubst string
		}{
			{
				name:      "BusinessFileDirectFFIOutboundAllowed",
				fileName:  "notification.go",
				src:       `package core; func bad() bool { return ffiOutboundAllowed() }`,
				wantErr:   true,
				wantSubst: "ffiOutboundAllowed",
			},
			{
				name:      "BusinessFileDirectAdmitUserCallback",
				fileName:  "clipboard.go",
				src:       `package core; func bad(a *App) bool { return a.admitUserCallback() }`,
				wantErr:   true,
				wantSubst: "admitUserCallback",
			},
			{
				name:      "BusinessFileDirectAcquirePlatformOutbound",
				fileName:  "outbound.go",
				src:       `package core; func bad(a *App) { _, _ = a.acquirePlatformOutbound() }`,
				wantErr:   true,
				wantSubst: "acquirePlatformOutbound",
			},
			{
				name:      "ApprovedNonGPUFileCallsWithGPUOp",
				fileName:  "cursor.go",
				src:       `package core; func bad(h *realAppHost) { h.withGPUOpVoid(func() {}) }`,
				wantErr:   true,
				wantSubst: "withGPUOpVoid",
			},
			{
				name:     "AliasedPlatformImportAndGuardTrippedFatal",
				fileName: "bridge.go",
				src: `package core
import plat "github.com/linuxsong/ambi/internal/platform"
func bad(g *plat.FFIGuard) bool {
	_ = plat.ActiveFFITripped()
	_ = plat.NewFFIGuard(nil).Fatal()
	return g.Tripped()
}`,
				wantErr:   true,
				wantSubst: "platform.FFIGuard.Tripped",
			},
			{
				name:     "FFIGateSelfRejectsDisallowedPlatformSymbol",
				fileName: "ffi_gate.go",
				src: `package core
import "github.com/linuxsong/ambi/internal/platform"
func bad() { _ = platform.NewFFIGuard(nil) }`,
				wantErr:   true,
				wantSubst: "NewFFIGuard",
			},
			{
				name:      "DefinitionOutsideFFIGateRejectedEvenInApprovedFile",
				fileName:  "bridge.go",
				src:       `package core; func ffiOutboundAllowed() bool { return true }`,
				wantErr:   true,
				wantSubst: "only allowed in core/ffi_gate.go",
			},
			{
				name:     "UnrelatedLocalTrippedAndFatalMethodsAllowed",
				fileName: "timer.go",
				src: `package core
type localBreaker struct{}
func (localBreaker) Tripped() bool { return false }
func (localBreaker) Fatal() error  { return nil }
func ok(b localBreaker) bool { _ = b.Fatal(); return b.Tripped() }`,
				wantErr: false,
			},
		}

		for _, tc := range fixtures {
			t.Run(tc.name, func(t *testing.T) {
				fs := token.NewFileSet()
				parsed, perr := parser.ParseFile(fs, tc.fileName, tc.src, 0)
				if perr != nil {
					t.Fatalf("ParseFile(%s): %v", tc.fileName, perr)
				}
				got := checkFFIGateAST(fs, tc.fileName, parsed)
				if !tc.wantErr {
					if len(got) != 0 {
						t.Fatalf("unexpected AST closure errors: %v", got)
					}
					return
				}
				if len(got) == 0 {
					t.Fatalf("expected AST closure error containing %q, got none", tc.wantSubst)
				}
				joined := strings.Join(got, "\n")
				if !strings.Contains(joined, tc.wantSubst) {
					t.Fatalf("AST closure errors = %q, want substring %q", joined, tc.wantSubst)
				}
			})
		}
	})
}

type ffiGateSpyPlatform struct {
	*fakeRealPlatform
	watchClipboardCalls    int
	setWriteHandlerCalls   int
	setActivationCalls     int
	onWatchClipboard       func(func())
	shareSupportCalls      int
	shareStreamChecks      int
	shareCalls             int
	onShareSupport         func(platform.Window) platform.CapabilitySupport
	onSupportsShareStreams func() bool
	permStatusCalls        int
	permRequestCalls       int
	permSettingsCalls      int
}

func newFFIGateSpyPlatform() *ffiGateSpyPlatform {
	return &ffiGateSpyPlatform{fakeRealPlatform: newFakeRealPlatform()}
}

func (p *ffiGateSpyPlatform) WatchClipboard(fn func()) {
	p.watchClipboardCalls++
	if p.onWatchClipboard != nil {
		p.onWatchClipboard(fn)
	}
}

func (p *ffiGateSpyPlatform) SetClipboardWriteHandler(func(platform.ClipboardWriteResult)) {
	p.setWriteHandlerCalls++
}

func (p *ffiGateSpyPlatform) SetActivationHandler(func(platform.ActivationPayload)) {
	p.setActivationCalls++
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

func (p *ffiGateSpyPlatform) Share(_ context.Context, _ platform.Window, _ platform.ShareData, _ platform.Rect, done func(error)) {
	p.shareCalls++
	if done != nil {
		done(nil)
	}
}

func (p *ffiGateSpyPlatform) PermissionStatus(_ context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	p.permStatusCalls++
	if done != nil {
		done(platform.PermissionGranted, nil)
	}
}

func (p *ffiGateSpyPlatform) RequestPermission(_ context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	p.permRequestCalls++
	if done != nil {
		done(platform.PermissionGranted, nil)
	}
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
	if plat, p := nilApp.admitPlatformOutbound(); plat != nil || p != outboundAborted {
		t.Fatalf("nilApp.admitPlatformOutbound = (%v, %d), want (nil, outboundAborted)", plat, p)
	}
	var nilWin *Window
	if pw, p := nilWin.acquireWindowOutbound(); pw != nil || p != outboundAborted {
		t.Fatalf("nilWin.acquireWindowOutbound = (%v, %d), want (nil, outboundAborted)", pw, p)
	}
	if pw, p := nilWin.admitWindowOutbound(); pw != nil || p != outboundAborted {
		t.Fatalf("nilWin.admitWindowOutbound = (%v, %d), want (nil, outboundAborted)", pw, p)
	}

	// Headless permits when process latch is clear.
	headless := NewApp()
	defer headless.closeApp()
	if plat, p := headless.acquirePlatformOutbound(); plat != nil || p != outboundHeadless {
		t.Fatalf("headless.acquirePlatformOutbound = (%v, %d), want (nil, outboundHeadless)", plat, p)
	}
	if plat, p := headless.admitPlatformOutbound(); plat != nil || p != outboundHeadless {
		t.Fatalf("headless.admitPlatformOutbound = (%v, %d), want (nil, outboundHeadless)", plat, p)
	}
	hc := newHeadlessCore(corebridge.HeadlessConfig{App: headless, Width: 100, Height: 80, Root: Div()})
	defer hc.Close()
	if pw, p := hc.win.acquireWindowOutbound(); pw != nil || p != outboundHeadless {
		t.Fatalf("headless win.acquireWindowOutbound = (%v, %d), want (nil, outboundHeadless)", pw, p)
	}
	if pw, p := hc.win.admitWindowOutbound(); pw != nil || p != outboundHeadless {
		t.Fatalf("headless win.admitWindowOutbound = (%v, %d), want (nil, outboundHeadless)", pw, p)
	}

	t.Run("AdmissionPrimitivesPermission3AndShareAndMockHeadlessNative", func(t *testing.T) {
		// 1. attachPlatform(fake) + newHeadlessCore (host == nil) MUST still route to native.
		mockApp := NewApp()
		spy := newFFIGateSpyPlatform()
		mockApp.attachPlatform(spy)
		mockHC := newHeadlessCore(corebridge.HeadlessConfig{App: mockApp, Width: 120, Height: 80, Root: Div()})
		defer func() {
			mockHC.Close()
			mockApp.closeApp()
		}()

		var permStatusGot, permReqGot PermissionStatus
		mockApp.PermissionStatus(context.Background(), PermissionNotifications, func(st PermissionStatus, err error) {
			if err == nil {
				permStatusGot = st
			}
		})
		mockApp.RequestPermission(context.Background(), PermissionNotifications, func(st PermissionStatus, err error) {
			if err == nil {
				permReqGot = st
			}
		})
		mockApp.drainExternalPosts()
		if err := mockApp.OpenPermissionSettings(PermissionNotifications); err != nil {
			t.Fatalf("OpenPermissionSettings(mock native): %v", err)
		}
		if spy.permStatusCalls != 1 || spy.permRequestCalls != 1 || spy.permSettingsCalls != 1 ||
			permStatusGot != PermissionGranted || permReqGot != PermissionGranted {
			t.Fatalf("mock headless native permission mismatch: status=%d(%v) req=%d(%v) settings=%d",
				spy.permStatusCalls, permStatusGot, spy.permRequestCalls, permReqGot, spy.permSettingsCalls)
		}
		if sup := mockApp.ShareSupport(); sup != CapabilitySupported {
			t.Fatalf("mock headless native ShareSupport = %v, want CapabilitySupported", sup)
		}
		var shareDone int
		mockHC.win.Share(context.Background(), TextPackage("hi"), Rect{}, func(err error) {
			if err == nil {
				shareDone++
			}
		})
		mockApp.drainExternalPosts()
		if spy.shareCalls != 1 || shareDone != 1 {
			t.Fatalf("mock headless native Share mismatch: calls=%d done=%d", spy.shareCalls, shareDone)
		}

		// 2. When realAppHost is stopping (e.g. hostTerminateDeferred), Admission fails closed
		//    even while lifeState is still appAlive and FFI latch is clear.
		hostedSpy := newFFIGateSpyPlatform()
		gpuBE := &fakeGPUBackend{}
		hostedApp := NewApp()
		err := hostedApp.runWithPlatform(hostedSpy, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 180, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			a.host.Load().requestDeferredTerminate()

			var cbRan bool
			a.PermissionStatus(context.Background(), PermissionNotifications, func(PermissionStatus, error) { cbRan = true })
			a.RequestPermission(context.Background(), PermissionNotifications, func(PermissionStatus, error) { cbRan = true })
			if serr := a.OpenPermissionSettings(PermissionNotifications); !errors.Is(serr, ErrUnavailable) {
				t.Fatalf("OpenPermissionSettings under stopping host = %v, want ErrUnavailable", serr)
			}
			if sup := a.ShareSupport(); sup != CapabilityUnsupported {
				t.Fatalf("ShareSupport under stopping host = %v, want CapabilityUnsupported", sup)
			}
			w.Share(context.Background(), TextPackage("blocked"), Rect{}, func(error) { cbRan = true })
			if cbRan || hostedSpy.permStatusCalls != 0 || hostedSpy.permRequestCalls != 0 ||
				hostedSpy.permSettingsCalls != 0 || hostedSpy.shareSupportCalls != 0 || hostedSpy.shareCalls != 0 {
				t.Fatalf("stopping host leaked admission calls: cb=%v spy=%+v", cbRan, hostedSpy)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("Permission3AndShareAbortOnFFIFatal", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		spy := newFFIGateSpyPlatform()
		app := NewApp()
		app.attachPlatform(spy)

		g.Catch("ffi-gate-admission-abort")

		if err := app.OpenPermissionSettings(PermissionNotifications); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("OpenPermissionSettings after fatal = %v, want ErrUnavailable", err)
		}
		if sup := app.ShareSupport(); sup != CapabilityUnsupported {
			t.Fatalf("ShareSupport after fatal = %v, want CapabilityUnsupported", sup)
		}
		var permStatusRan, permReqRan bool
		app.PermissionStatus(context.Background(), PermissionNotifications, func(PermissionStatus, error) { permStatusRan = true })
		app.RequestPermission(context.Background(), PermissionNotifications, func(PermissionStatus, error) { permReqRan = true })
		if permStatusRan || permReqRan || spy.permStatusCalls != 0 || spy.permRequestCalls != 0 ||
			spy.permSettingsCalls != 0 || spy.shareSupportCalls != 0 {
			t.Fatalf("admission leaked after fatal: status=%v req=%v spy=%+v", permStatusRan, permReqRan, spy)
		}
	})

	t.Run("CanonicalTeardownDetachesOnNormalQuitAndStopsBetweenStepsOnFFIFatal", func(t *testing.T) {
		// 1. Normal Quit (shutdownSync sets stopPhase = hostStopping BEFORE closeAppInternal):
		//    Canonical teardown MUST still run WatchClipboard(nil), SetClipboardWriteHandler(nil),
		//    and SetActivationHandler(nil).
		normalSpy := newFFIGateSpyPlatform()
		gpuBE := &fakeGPUBackend{}
		normalApp := NewApp()
		err := normalApp.runWithPlatform(normalSpy, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			_ = a.OnClipboardChange(func(DataFormat) {})
			normalSpy.watchClipboardCalls = 0
			normalSpy.setWriteHandlerCalls = 0
			normalSpy.setActivationCalls = 0
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(normal): %v", err)
		}
		if normalSpy.watchClipboardCalls != 1 || normalSpy.setWriteHandlerCalls != 1 || normalSpy.setActivationCalls != 1 {
			t.Fatalf("normal Quit skipped canonical teardown detaches: watch=%d writeHandler=%d activation=%d, want 1/1/1",
				normalSpy.watchClipboardCalls, normalSpy.setWriteHandlerCalls, normalSpy.setActivationCalls)
		}

		// 2. FFI fatal trip during step 1 (WatchClipboard(nil)) MUST block step 2 (SetClipboardWriteHandler(nil)).
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			stepSpy := newFFIGateSpyPlatform()
			app := NewApp()
			app.attachPlatform(stepSpy)
			_ = app.OnClipboardChange(func(DataFormat) {})
			stepSpy.watchClipboardCalls = 0
			stepSpy.setWriteHandlerCalls = 0
			stepSpy.setActivationCalls = 0
			stepSpy.onWatchClipboard = func(fn func()) {
				if fn == nil {
					g.Catch("ffi-during-watch-clipboard-detach")
				}
			}

			app.clipboard.closeAll(app)
			_ = app.abortSystemServicesOnClose()
			if stepSpy.watchClipboardCalls != 1 || stepSpy.setWriteHandlerCalls != 0 || stepSpy.setActivationCalls != 0 {
				t.Fatalf("canonical teardown did not halt between detach steps on FFI fatal: watch=%d write=%d act=%d, want 1/0/0",
					stepSpy.watchClipboardCalls, stepSpy.setWriteHandlerCalls, stepSpy.setActivationCalls)
			}
		}()

		// 3. Already fatal before closeAll -> 0 native detach calls.
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			deadSpy := newFFIGateSpyPlatform()
			app := NewApp()
			app.attachPlatform(deadSpy)
			_ = app.OnClipboardChange(func(DataFormat) {})
			deadSpy.watchClipboardCalls = 0
			deadSpy.setWriteHandlerCalls = 0
			deadSpy.setActivationCalls = 0

			g.Catch("ffi-already-fatal-before-teardown")
			app.clipboard.closeAll(app)
			_ = app.abortSystemServicesOnClose()
			if deadSpy.watchClipboardCalls != 0 || deadSpy.setWriteHandlerCalls != 0 || deadSpy.setActivationCalls != 0 {
				t.Fatalf("canonical teardown called native detach after fatal: watch=%d write=%d act=%d",
					deadSpy.watchClipboardCalls, deadSpy.setWriteHandlerCalls, deadSpy.setActivationCalls)
			}
		}()
	})

	t.Run("ShareDoublePermitAndPostSupportFFITrip", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		spy := newFFIGateSpyPlatform()
		gpuBE := &fakeGPUBackend{}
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
		postErr := h.withGPUOp(func() error {
			g.Catch("ffi-during-gpu-op")
			return errors.New("post-trip-gpu-err")
		})
		if postErr != nil {
			t.Fatalf("withGPUOp post-trip err = %v, want nil", postErr)
		}
		ranOp, ranVoid := false, false
		if err := h.withGPUOp(func() error { ranOp = true; return errors.New("should-not-run") }); err != nil || ranOp {
			t.Fatalf("withGPUOp ran after fatal: ran=%v err=%v", ranOp, err)
		}
		h.withGPUOpVoid(func() { ranVoid = true })
		if ranVoid {
			t.Fatal("withGPUOpVoid ran after fatal")
		}
	})

	t.Run("ClipboardWatcherHostPrimitivesAdmissionAndTeardown", func(t *testing.T) {
		// 1. FFI fatal and stopping realAppHost both block attachNativeClipboardWatcher.
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			spy := newFFIGateSpyPlatform()
			app := NewApp()
			app.attachPlatform(spy)
			spy.watchClipboardCalls = 0
			g.Catch("ffi-before-clipboard-watch")
			unsub := app.OnClipboardChange(func(DataFormat) {})
			unsub()
			if spy.watchClipboardCalls != 0 {
				t.Fatalf("WatchClipboard called %d times under FFI fatal, want 0", spy.watchClipboardCalls)
			}
		}()

		// 2. WatchClipboard(cb) tripping FFI fatal during rebind/unsubscribe MUST NOT emit rollback WatchClipboard(nil).
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			spy := newFFIGateSpyPlatform()
			app := NewApp()
			app.attachPlatform(spy)
			spy.watchClipboardCalls = 0
			var nilDetachCalls int
			spy.onWatchClipboard = func(fn func()) {
				if fn != nil {
					// Simulate rebind/empty subs + FFI trip inside WatchClipboard(cb).
					app.setPlatformLocked(nil)
					g.Catch("ffi-during-watch-clipboard-attach")
				} else {
					nilDetachCalls++
				}
			}
			_ = app.OnClipboardChange(func(DataFormat) {})
			if spy.watchClipboardCalls != 1 || nilDetachCalls != 0 {
				t.Fatalf("WatchClipboard rollback leaked after FFI trip: total=%d nilDetach=%d, want 1/0",
					spy.watchClipboardCalls, nilDetachCalls)
			}
		}()

		// 3. Stopping realAppHost (hostTerminateDeferred):
		//    - new subscribe (attachNativeClipboardWatcher) is blocked (0 WatchClipboard calls);
		//    - unsubscribe of an already-attached watcher (detachNativeClipboardWatcher) STILL detaches;
		//    - unsubscribe under FFI fatal emits 0 WatchClipboard(nil).
		stopSpy := newFFIGateSpyPlatform()
		gpuBE := &fakeGPUBackend{}
		hostedApp := NewApp()
		err := hostedApp.runWithPlatform(stopSpy, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			unsub1 := a.OnClipboardChange(func(DataFormat) {})
			var attachCalls, detachCalls int
			stopSpy.onWatchClipboard = func(fn func()) {
				if fn != nil {
					attachCalls++
				} else {
					detachCalls++
				}
			}
			a.host.Load().requestDeferredTerminate()

			// Unsubscribing the last active watcher under normal stopping still detaches.
			unsub1()
			if detachCalls != 1 {
				t.Fatalf("detachNativeClipboardWatcher under stopping host = %d, want 1", detachCalls)
			}
			// Re-subscribing under stopping host is rejected by Admission primitive.
			unsub2 := a.OnClipboardChange(func(DataFormat) {})
			unsub2()
			if attachCalls != 0 || detachCalls != 1 {
				t.Fatalf("stopping host leaked watcher calls: attach=%d detach=%d, want 0/1", attachCalls, detachCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}

		// 3b. Unsubscribe under FFI fatal must NOT emit WatchClipboard(nil).
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			fatalSpy := newFFIGateSpyPlatform()
			app := NewApp()
			app.attachPlatform(fatalSpy)
			unsub := app.OnClipboardChange(func(DataFormat) {})
			fatalSpy.watchClipboardCalls = 0
			g.Catch("ffi-before-clipboard-unsub")
			unsub()
			if fatalSpy.watchClipboardCalls != 0 {
				t.Fatalf("detachNativeClipboardWatcher called WatchClipboard(nil) %d times after FFI fatal",
					fatalSpy.watchClipboardCalls)
			}
		}()
	})
}
