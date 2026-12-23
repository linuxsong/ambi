package dev_test

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestPublicAPIZeroInternalLeakage(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dev directory: %v", err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		banned := collectBannedImportAliases(t, fset, name, file)
		checkExportedDecls(t, fset, name, file, banned)
	}
	if checked == 0 {
		t.Fatal("expected at least one production Go file in dev/")
	}
}

func collectBannedImportAliases(t *testing.T, fset *token.FileSet, fileName string, file *ast.File) map[string]string {
	t.Helper()
	banned := make(map[string]string)
	for _, imp := range file.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatalf("%s: unquote import %s: %v", fileName, imp.Path.Value, err)
		}
		if !isBannedImportPath(impPath) {
			continue
		}
		alias := path.Base(impPath)
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		if alias == "_" {
			continue
		}
		if alias == "." {
			pos := fset.Position(imp.Pos())
			t.Fatalf("%s:%d: dot-import of forbidden package %q", pos.Filename, pos.Line, impPath)
		}
		banned[alias] = impPath
	}
	return banned
}

func isBannedImportPath(impPath string) bool {
	return strings.HasPrefix(impPath, "internal/") ||
		strings.Contains(impPath, "/internal/") ||
		strings.Contains(impPath, "corebridge")
}

func checkExportedDecls(t *testing.T, fset *token.FileSet, fileName string, file *ast.File, banned map[string]string) {
	t.Helper()
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if !d.Name.IsExported() {
				continue
			}
			checkFieldList(t, fset, fileName, d.Name.Name, d.Type.TypeParams, banned, false)
			checkFieldList(t, fset, fileName, d.Name.Name, d.Recv, banned, false)
			checkFieldList(t, fset, fileName, d.Name.Name, d.Type.Params, banned, false)
			checkFieldList(t, fset, fileName, d.Name.Name, d.Type.Results, banned, false)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if !s.Name.IsExported() {
						continue
					}
					checkFieldList(t, fset, fileName, s.Name.Name, s.TypeParams, banned, false)
					checkExportedTypeExpr(t, fset, fileName, s.Name.Name, s.Type, banned, true)
				case *ast.ValueSpec:
					hasExported := false
					for _, n := range s.Names {
						if n.IsExported() {
							hasExported = true
							break
						}
					}
					if !hasExported {
						continue
					}
					checkExprForBanned(t, fset, fileName, s.Names[0].Name, s.Type, banned)
					for _, v := range s.Values {
						checkExprForBanned(t, fset, fileName, s.Names[0].Name, v, banned)
					}
				}
			}
		}
	}
}

func checkExportedTypeExpr(t *testing.T, fset *token.FileSet, fileName, sym string, expr ast.Expr, banned map[string]string, allowUnexportedStructFields bool) {
	t.Helper()
	switch x := expr.(type) {
	case *ast.StructType:
		checkFieldList(t, fset, fileName, sym, x.Fields, banned, allowUnexportedStructFields)
	case *ast.InterfaceType:
		checkFieldList(t, fset, fileName, sym, x.Methods, banned, false)
	default:
		checkExprForBanned(t, fset, fileName, sym, expr, banned)
	}
}

func checkFieldList(t *testing.T, fset *token.FileSet, fileName, sym string, fl *ast.FieldList, banned map[string]string, exportedOnly bool) {
	t.Helper()
	if fl == nil {
		return
	}
	for _, f := range fl.List {
		if exportedOnly && !fieldIsExported(f) {
			continue
		}
		checkExportedTypeExpr(t, fset, fileName, sym, f.Type, banned, false)
	}
}

func fieldIsExported(f *ast.Field) bool {
	if len(f.Names) == 0 {
		return isExportedEmbeddedType(f.Type)
	}
	for _, n := range f.Names {
		if n.IsExported() {
			return true
		}
	}
	return false
}

func isExportedEmbeddedType(expr ast.Expr) bool {
	switch x := expr.(type) {
	case *ast.Ident:
		return x.IsExported()
	case *ast.StarExpr:
		return isExportedEmbeddedType(x.X)
	case *ast.SelectorExpr:
		return x.Sel.IsExported()
	case *ast.IndexExpr:
		return isExportedEmbeddedType(x.X)
	case *ast.IndexListExpr:
		return isExportedEmbeddedType(x.X)
	default:
		return false
	}
}

func checkExprForBanned(t *testing.T, fset *token.FileSet, fileName, sym string, expr ast.Expr, banned map[string]string) {
	t.Helper()
	if expr == nil {
		return
	}
	ast.Inspect(expr, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if ident, ok := x.X.(*ast.Ident); ok {
				if impPath, forbidden := banned[ident.Name]; forbidden {
					pos := fset.Position(x.Pos())
					t.Fatalf("%s:%d: exported symbol %s references forbidden package %s (%s.%s)",
						filepath.Base(fileName), pos.Line, sym, impPath, ident.Name, x.Sel.Name)
				}
			}
		case *ast.Ident:
			if x.Name == "corebridge" {
				pos := fset.Position(x.Pos())
				t.Fatalf("%s:%d: exported symbol %s mentions corebridge", filepath.Base(fileName), pos.Line, sym)
			}
		}
		return true
	})
}

func TestHeadlessLifecycleOptionsAndGuards(t *testing.T) {
	t.Parallel()

	// Default 640x480 @ 1.0x and initial render on construction.
	h := dev.NewHeadless(core.Div().Style(core.NewStyle().SizeFull().Build()).ID("root"), nil)
	defer h.Close()
	if h.App() == nil || h.Window() == nil {
		t.Fatal("expected non-nil App and Window")
	}
	if c := h.Counters(); c.Renders != 1 {
		t.Fatalf("initial Renders = %d, want 1", c.Renders)
	}
	info, err := dev.Inspect(h, "root")
	if err != nil {
		t.Fatalf("Inspect(root): %v", err)
	}
	if info.Bounds != (core.Rect{X: 0, Y: 0, Width: 640, Height: 480}) {
		t.Fatalf("default root bounds = %+v, want 640x480", info.Bounds)
	}
	if got := h.Errors(); len(got) != 0 {
		t.Fatalf("unexpected initial errors: %v", got)
	}

	// Options: WithRoot overrides constructor root, WithSize/Scale/Locale/Direction/ManualClock.
	hOpts := dev.NewHeadless(
		core.Div().ID("old"),
		dev.WithRoot(core.Div().Style(core.NewStyle().SizeFull().Build()).ID("new")),
		dev.WithSize(320, 200),
		dev.WithScale(2),
		dev.WithLocale("en-US"),
		dev.WithDirection(core.LayoutDirectionRightToLeft),
		dev.WithManualClock(),
	)
	defer hOpts.Close()
	if _, err := dev.Inspect(hOpts, "old"); err == nil {
		t.Fatal("expected WithRoot to replace initial root")
	}
	newInfo, err := dev.Inspect(hOpts, "new")
	if err != nil {
		t.Fatalf("Inspect(new): %v", err)
	}
	if newInfo.Bounds != (core.Rect{X: 0, Y: 0, Width: 320, Height: 200}) {
		t.Fatalf("WithSize root bounds = %+v, want 320x200", newInfo.Bounds)
	}
	hOpts.Resize(400, 300, 1.5)
	resizedInfo, err := dev.Inspect(hOpts, "new")
	if err != nil {
		t.Fatalf("Inspect(new) after Resize: %v", err)
	}
	if resizedInfo.Bounds != (core.Rect{X: 0, Y: 0, Width: 400, Height: 300}) {
		t.Fatalf("resized bounds = %+v, want 400x300", resizedInfo.Bounds)
	}
	hOpts.EnableManualClock()

	// Exercise RTL, LTR, Automatic, and out-of-range directions end-to-end.
	for _, tc := range []struct {
		input      core.LayoutDirection
		wantDir    core.LayoutDirection
		wantBorder [4]float32
	}{
		{core.LayoutDirectionRightToLeft, core.LayoutDirectionRightToLeft, [4]float32{0, 6, 0, 0}},
		{core.LayoutDirectionLeftToRight, core.LayoutDirectionLeftToRight, [4]float32{0, 0, 0, 6}},
		{core.LayoutDirectionAutomatic, core.LayoutDirectionLeftToRight, [4]float32{0, 0, 0, 6}},
		{core.LayoutDirection(255), core.LayoutDirectionLeftToRight, [4]float32{0, 0, 0, 6}},
	} {
		var gotDir core.LayoutDirection
		hd := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			gotDir = cx.LayoutDirection()
			return core.Div().ID("r").Style(core.NewStyle().BorderStartWidth(6).Build())
		}), dev.WithDirection(tc.input))
		rInfo, err := dev.Inspect(hd, "r")
		hd.Close()
		if err != nil {
			t.Fatalf("direction %d Inspect(r): %v", tc.input, err)
		}
		if gotDir != tc.wantDir {
			t.Fatalf("direction %d resolved cx.LayoutDirection() = %v, want %v", tc.input, gotDir, tc.wantDir)
		}
		if rInfo.Style.BorderWidths != tc.wantBorder {
			t.Fatalf("direction %d BorderWidths = %v, want %v", tc.input, rInfo.Style.BorderWidths, tc.wantBorder)
		}
	}

	// Run(nil) drains dirty state and renders just like Frame().
	count := core.NewState(1)
	hRun := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return core.Text(strconv.Itoa(count.Get(cx))).ID("count")
	}))
	defer hRun.Close()
	beforeRun := hRun.Counters()
	count.Set(2)
	hRun.Run(nil)
	if hRun.Counters().Renders != beforeRun.Renders+1 {
		t.Fatalf("Run(nil) did not render dirty frame: before=%d after=%d", beforeRun.Renders, hRun.Counters().Renders)
	}
	cInfo, err := dev.Inspect(hRun, "count")
	if err != nil || cInfo.Text == nil || cInfo.Text.Content != "2" {
		t.Fatalf("Run(nil) inspect count = %+v, err = %v", cInfo, err)
	}

	// NewHeadlessApp: panics on nil and closed app; Close() leaves external app alive.
	expectPanicContaining(t, "non-nil", func() {
		dev.NewHeadlessApp(nil)
	})
	owned := dev.NewHeadless(core.Text("owned"))
	closedApp := owned.App()
	owned.Close()
	owned.Close() // idempotent
	expectPanicContaining(t, "closed", func() {
		dev.NewHeadlessApp(closedApp)
	})

	extHost := dev.NewHeadless(core.Text("ext-host"))
	defer extHost.Close()
	extApp := extHost.App()
	hEmptyApp := dev.NewHeadlessApp(extApp)
	if hEmptyApp.App() != extApp {
		t.Fatal("NewHeadlessApp did not attach to supplied app")
	}
	hEmptyApp.Close()
	hEmptyApp.Close()

	// Re-attaching to extApp succeeds, proving hEmptyApp.Close() did not destroy it.
	hReused := dev.NewHeadlessApp(extApp, dev.WithRoot(core.Text("alive").ID("alive")))
	defer hReused.Close()
	aliveInfo, err := dev.Inspect(hReused, "alive")
	if err != nil || aliveInfo.Text == nil || aliveInfo.Text.Content != "alive" {
		t.Fatalf("reused app inspect = %+v, err = %v", aliveInfo, err)
	}
}

func TestNilZeroAndClosedHeadlessGuards(t *testing.T) {
	t.Parallel()

	var nilH *dev.Headless
	var zeroH dev.Headless
	for _, tc := range []struct {
		name string
		h    *dev.Headless
	}{
		{"nil", nilH},
		{"zero", &zeroH},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.h.App() != nil || tc.h.Window() != nil || tc.h.Errors() != nil {
				t.Fatal("expected nil App, Window, and Errors")
			}
			if got := tc.h.Counters(); got != (dev.FrameCounters{}) {
				t.Fatalf("Counters = %+v, want zero", got)
			}
			called := false
			tc.h.Run(func(*core.App) { called = true })
			if called {
				t.Fatal("Run must not invoke callback on nil or zero handle")
			}
			tc.h.Frame()
			tc.h.Resize(100, 100, 1)
			tc.h.EnableManualClock()
			tc.h.Close()
			if err := tc.h.VerifyIncremental(); err == nil {
				t.Fatal("VerifyIncremental must return non-nil error on nil or zero handle")
			}
			if _, err := dev.Inspect(tc.h, "x"); err == nil {
				t.Fatal("Inspect must return non-nil error on nil or zero handle")
			}
			if _, err := dev.InspectPath(tc.h, "x"); err == nil {
				t.Fatal("InspectPath must return non-nil error on nil or zero handle")
			}
		})
	}

	// Closed handle returns errors on inspection/oracle and retains pre-close error snapshot.
	h := dev.NewHeadless(core.Div(
		core.Div().ID("dup"),
		core.Div().ID("dup"),
	))
	preCloseErrs := h.Errors()
	if len(preCloseErrs) == 0 {
		t.Fatal("expected duplicate ID error before Close")
	}
	h.Close()
	postCloseErrs := h.Errors()
	if len(postCloseErrs) != len(preCloseErrs) {
		t.Fatalf("post-close Errors len = %d, want %d", len(postCloseErrs), len(preCloseErrs))
	}
	for i := range preCloseErrs {
		if postCloseErrs[i].Error() != preCloseErrs[i].Error() {
			t.Fatalf("post-close Errors[%d] = %q, want %q", i, postCloseErrs[i].Error(), preCloseErrs[i].Error())
		}
	}
	closedCalled := false
	h.Run(func(*core.App) { closedCalled = true })
	if closedCalled {
		t.Fatal("Run must not invoke callback on closed handle")
	}
	h.Frame()
	h.Resize(100, 100, 1)
	h.EnableManualClock()
	if _, err := dev.Inspect(h, "dup"); err == nil {
		t.Fatal("Inspect on closed handle must return error")
	}
	if _, err := dev.InspectPath(h, "dup"); err == nil {
		t.Fatal("InspectPath on closed handle must return error")
	}
	if err := h.VerifyIncremental(); err == nil {
		t.Fatal("VerifyIncremental on closed handle must return error")
	}
}

func TestHeadlessParallelIsolation(t *testing.T) {
	t.Parallel()

	for i := range 4 {
		label := "instance-" + strconv.Itoa(i)
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			state := core.NewState(i)
			h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
				return core.Text(label + ":" + strconv.Itoa(state.Get(cx))).ID("msg")
			}))
			defer h.Close()

			h.Run(func(*core.App) { state.Set(i + 10) })
			info, err := dev.Inspect(h, "msg")
			if err != nil {
				t.Fatalf("Inspect(msg): %v", err)
			}
			want := label + ":" + strconv.Itoa(i+10)
			if info.Text == nil || info.Text.Content != want {
				t.Fatalf("content = %+v, want %q", info.Text, want)
			}
			if err := h.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental: %v", err)
			}
		})
	}
}

func TestInspectFiveDimensionsAndPathRoundTrip(t *testing.T) {
	t.Parallel()

	type rowItem struct {
		key  string
		text string
	}
	list := core.NewList(
		rowItem{key: "a/b%c", text: "first"},
		rowItem{key: "d/e%f", text: "second"},
	)

	root := core.Div(
		core.Div(
			core.Div().Style(core.NewStyle().Width(20).Height(10).Build()),
			core.Text("anon-text"),
		).ID("anon-host").ScopeID("anon-host").Style(core.NewStyle().Column().Build()),
		core.Div(
			core.Div().ID("clip-child").Style(core.NewStyle().Width(120).Height(90).Shrink(0).Build()),
		).ID("styled").Key("styled-key").Style(core.NewStyle().
			Row().
			Width(80).
			Height(60).
			GapX(6).
			GapY(8).
			Grow(2).
			Shrink(3).
			Background(core.RGB(0x224466)).
			BorderColor(core.RGB(0x88aa00)).
			BorderTopWidth(1).
			BorderRightWidth(2).
			BorderBottomWidth(3).
			BorderLeftWidth(4).
			RadiusTopLeft(5).
			RadiusTopRight(6).
			RadiusBottomRight(7).
			RadiusBottomLeft(8).
			Opacity(0.5).
			OverflowHidden().
			Elevation(core.ElevationRaised).
			Cursor(core.CursorPointer).
			Build()),
		core.Div().ID("scroll-box").Style(core.NewStyle().OverflowScroll().RowReverse().Elevation(core.ElevationFloating).Cursor(core.CursorText).Build()),
		core.Div().ID("col-rev").Style(core.NewStyle().ColumnReverse().Elevation(core.ElevationModal).Cursor(core.CursorResizeEW).Build()),
		core.Div().ID("grid-box").Style(core.NewStyle().Grid().Elevation(core.ElevationNone).Cursor(core.CursorResizeNS).Build()),
		core.Div().ID("grab-box").Style(core.NewStyle().Cursor(core.CursorGrab).Build()),
		core.Div().ID("grabbing-box").Style(core.NewStyle().Cursor(core.CursorGrabbing).Build()),
		core.Div().ID("default-box").Style(core.NewStyle().Cursor(core.CursorDefault).Build()),
		core.Text("hello\nworld").ID("label").Private().Style(core.NewStyle().FontSize(14).Build()),
		core.Text("very long truncating headline text").ID("trunc").Style(core.NewStyle().Width(24).MaxLines(1).Truncate().Build()),
		core.Each([]rowItem{{key: "x/y%z", text: "each-row"}}, func(r rowItem) string { return r.key }, func(_ *core.Cx, _ int, r rowItem) core.Element {
			return core.Text(r.text).ID("each-leaf")
		}),
		core.EachList(list, func(r rowItem) string { return r.key }, func(_ *core.Cx, _ int, r rowItem) core.Element {
			return core.Text(r.text).ID("list-leaf")
		}),
	).ID("root").ScopeID("root").Style(core.NewStyle().Column().Width(300).Height(400).Build())

	h := dev.NewHeadless(root, dev.WithSize(400, 500))
	defer h.Close()

	// Explicit ID + round-trip via InspectPath.
	styled, err := dev.Inspect(h, "styled")
	if err != nil {
		t.Fatalf("Inspect(styled): %v", err)
	}
	styledByPath, err := dev.InspectPath(h, styled.Path)
	if err != nil {
		t.Fatalf("InspectPath(%q): %v", styled.Path, err)
	}
	if styledByPath.NodeID != styled.NodeID || styledByPath.Bounds != styled.Bounds {
		t.Fatalf("round-trip mismatch: byID=%+v byPath=%+v", styled, styledByPath)
	}
	if styled.NodeID == 0 || styled.ExplicitID != "styled" || styled.Key != "styled-key" || styled.Hidden || styled.Disabled {
		t.Fatalf("unexpected styled identity/flags: %+v", styled)
	}
	if styled.Bounds.Width != 80 || styled.Bounds.Height < 60 {
		t.Fatalf("unexpected styled bounds: %+v", styled.Bounds)
	}
	if styled.Role != core.RoleGroup || styled.ChildCount != 1 {
		t.Fatalf("styled role/children = %q/%d, want group/1", styled.Role, styled.ChildCount)
	}
	if styled.Text != nil {
		t.Fatalf("expected nil Text on div, got %+v", styled.Text)
	}
	if styled.Style.BorderWidths != [4]float32{1, 2, 3, 4} {
		t.Fatalf("BorderWidths = %v, want [1 2 3 4]", styled.Style.BorderWidths)
	}
	if styled.Style.CornerRadii != [4]float32{5, 6, 7, 8} {
		t.Fatalf("CornerRadii = %v, want [5 6 7 8]", styled.Style.CornerRadii)
	}
	if !approx(styled.Style.Background.R, float32(0x22)/255) ||
		!approx(styled.Style.Background.G, float32(0x44)/255) ||
		!approx(styled.Style.Background.B, float32(0x66)/255) ||
		!approx(styled.Style.Background.A, 1) {
		t.Fatalf("unexpected Background: %+v", styled.Style.Background)
	}
	if !approx(styled.Style.BorderColor.R, float32(0x88)/255) ||
		!approx(styled.Style.BorderColor.G, float32(0xaa)/255) ||
		!approx(styled.Style.BorderColor.B, 0) ||
		!approx(styled.Style.BorderColor.A, 1) {
		t.Fatalf("unexpected BorderColor: %+v", styled.Style.BorderColor)
	}
	if !approx(styled.Style.Opacity, 0.5) || !approx(styled.Style.EffectiveOpacity, 0.5) {
		t.Fatalf("unexpected Opacity=%v EffectiveOpacity=%v", styled.Style.Opacity, styled.Style.EffectiveOpacity)
	}
	if styled.Style.OverflowX != dev.OverflowHidden || styled.Style.OverflowY != dev.OverflowHidden {
		t.Fatalf("overflow = (%v, %v), want Hidden", styled.Style.OverflowX, styled.Style.OverflowY)
	}
	if styled.Style.Direction != dev.DirectionRow || styled.Style.GapX != 6 || styled.Style.GapY != 8 || styled.Style.FlexGrow != 2 || styled.Style.FlexShrink != 3 {
		t.Fatalf("layout style mismatch: %+v", styled.Style)
	}
	if styled.Style.Elevation != core.ElevationRaised || styled.Style.Cursor != core.CursorPointer {
		t.Fatalf("elevation/cursor = %v/%v", styled.Style.Elevation, styled.Style.Cursor)
	}

	// Clipped child overflows parent padding box and inherits effective opacity.
	clipChild, err := dev.Inspect(h, "clip-child")
	if err != nil {
		t.Fatalf("Inspect(clip-child): %v", err)
	}
	if clipChild.NodeID == 0 || clipChild.Bounds.Width != 120 || clipChild.Bounds.Height != 90 {
		t.Fatalf("unexpected clip-child identity/bounds: %+v", clipChild)
	}
	wantClip := core.Rect{
		X:      styled.Bounds.X + 4,
		Y:      styled.Bounds.Y + 1,
		Width:  styled.Bounds.Width - 6,
		Height: styled.Bounds.Height - 4,
	}
	if clipChild.ClipRect != wantClip {
		t.Fatalf("clip-child ClipRect = %+v, want %+v", clipChild.ClipRect, wantClip)
	}
	wantVisible := clipChild.Bounds.Intersect(clipChild.ClipRect)
	if clipChild.VisibleRect != wantVisible || clipChild.VisibleRect.Width <= 0 || clipChild.VisibleRect.Height <= 0 || clipChild.VisibleRect.Width >= clipChild.Bounds.Width {
		t.Fatalf("clip-child VisibleRect = %+v, want clipped %+v (bounds=%+v)", clipChild.VisibleRect, wantVisible, clipChild.Bounds)
	}
	if !approx(clipChild.Style.Opacity, 1) || !approx(clipChild.Style.EffectiveOpacity, 0.5) {
		t.Fatalf("clip-child opacity=%v effective=%v, want 1 / 0.5", clipChild.Style.Opacity, clipChild.Style.EffectiveOpacity)
	}

	// Enum mapping coverage across Overflow, Direction, Elevation, Cursor.
	enumChecks := []struct {
		id   string
		ovX  dev.Overflow
		dir  dev.Direction
		elev core.Elevation
		cur  core.Cursor
	}{
		{"scroll-box", dev.OverflowScroll, dev.DirectionRowReverse, core.ElevationFloating, core.CursorText},
		{"col-rev", dev.OverflowVisible, dev.DirectionColumnReverse, core.ElevationModal, core.CursorResizeEW},
		{"grid-box", dev.OverflowVisible, dev.DirectionGrid, core.ElevationNone, core.CursorResizeNS},
		{"grab-box", dev.OverflowVisible, dev.DirectionRow, core.ElevationNone, core.CursorGrab},
		{"grabbing-box", dev.OverflowVisible, dev.DirectionRow, core.ElevationNone, core.CursorGrabbing},
		{"default-box", dev.OverflowVisible, dev.DirectionRow, core.ElevationNone, core.CursorDefault},
	}
	for _, tc := range enumChecks {
		got, err := dev.Inspect(h, tc.id)
		if err != nil {
			t.Fatalf("Inspect(%s): %v", tc.id, err)
		}
		if got.Style.OverflowX != tc.ovX || got.Style.Direction != tc.dir || got.Style.Elevation != tc.elev || got.Style.Cursor != tc.cur {
			t.Fatalf("%s style = %+v, want ov=%v dir=%v elev=%v cur=%v", tc.id, got.Style, tc.ovX, tc.dir, tc.elev, tc.cur)
		}
	}

	// Anonymous canonical paths (~div[0], ~text[0]) and Column direction.
	anonHost, err := dev.Inspect(h, "anon-host")
	if err != nil {
		t.Fatalf("Inspect(anon-host): %v", err)
	}
	if anonHost.Style.Direction != dev.DirectionColumn {
		t.Fatalf("anon-host direction = %v, want DirectionColumn", anonHost.Style.Direction)
	}
	anonDiv, err := dev.InspectPath(h, "root/anon-host/~div[0]")
	if err != nil {
		t.Fatalf("InspectPath anon div: %v", err)
	}
	if anonDiv.Path != "root/anon-host/~div[0]" {
		t.Fatalf("anon div path = %q", anonDiv.Path)
	}
	if anonDiv.Style.Direction != dev.DirectionRow {
		t.Fatalf("anon div default direction = %v, want DirectionRow", anonDiv.Style.Direction)
	}
	anonText, err := dev.InspectPath(h, "root/anon-host/~text[0]")
	if err != nil {
		t.Fatalf("InspectPath anon text: %v", err)
	}
	if anonText.Text == nil || anonText.Text.Content != "anon-text" {
		t.Fatalf("anon text = %+v, want anon-text", anonText.Text)
	}

	// Text content, lines, role, and Private flag preservation.
	label, err := dev.Inspect(h, "label")
	if err != nil {
		t.Fatalf("Inspect(label): %v", err)
	}
	if label.Role != core.RoleText || !label.Private {
		t.Fatalf("label role=%q private=%v, want statictext/true", label.Role, label.Private)
	}
	if label.Text == nil || label.Text.Content != "hello\nworld" || label.Text.Lines != 2 || label.Text.Redacted {
		t.Fatalf("label text = %+v", label.Text)
	}
	if label.Text.FontSize != 14 {
		t.Fatalf("label FontSize = %v, want 14", label.Text.FontSize)
	}
	if label.Text.LineHeight <= 0 || label.Text.Truncated {
		t.Fatalf("label LineHeight=%v Truncated=%v, want >0 / false", label.Text.LineHeight, label.Text.Truncated)
	}

	trunc, err := dev.Inspect(h, "trunc")
	if err != nil {
		t.Fatalf("Inspect(trunc): %v", err)
	}
	if trunc.Text == nil || !trunc.Text.Truncated || trunc.Text.LineHeight <= 0 || trunc.Text.Lines != 1 {
		t.Fatalf("trunc text = %+v, want truncated single line with LineHeight>0", trunc.Text)
	}

	// Escaped '/' and '%' keys in Each and EachList round-trip cleanly.
	eachInfo, err := dev.Inspect(h, "each-leaf")
	if err != nil {
		t.Fatalf("Inspect(each-leaf): %v", err)
	}
	if !strings.Contains(eachInfo.Path, "x%2Fy%25z") {
		t.Fatalf("each-leaf path %q missing escaped key x%%2Fy%%25z", eachInfo.Path)
	}
	eachRound, err := dev.InspectPath(h, eachInfo.Path)
	if err != nil || eachRound.NodeID != eachInfo.NodeID {
		t.Fatalf("InspectPath(each-leaf) = %+v, err = %v", eachRound, err)
	}

	listInfo, err := dev.InspectPath(h, "root/a%2Fb%25c/list-leaf")
	if err != nil {
		t.Fatalf("InspectPath(list-leaf): %v", err)
	}
	if listInfo.Text == nil || listInfo.Text.Content != "first" {
		t.Fatalf("list-leaf text = %+v, want first", listInfo.Text)
	}
	if _, err := dev.Inspect(h, "nonexistent"); err == nil {
		t.Fatal("expected error for unknown ID")
	}
	if _, err := dev.InspectPath(h, "root/nonexistent"); err == nil {
		t.Fatal("expected error for unknown path")
	}
}

func TestDuplicateIDStrictAndAllowModes(t *testing.T) {
	t.Parallel()

	// Strict mode (default): same-scope active non-hidden duplicate .ID() fails.
	hStrict := dev.NewHeadless(core.Div(
		core.Div().ID("dup"),
		core.Div().ID("dup"),
	))
	defer hStrict.Close()
	if len(hStrict.Errors()) == 0 {
		t.Fatal("strict mode must record duplicate ID error")
	}
	if _, err := dev.Inspect(hStrict, "dup"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("strict mode Inspect(dup) err = %v, want ambiguous error", err)
	}

	// Hidden node and keyed Each row template IDs do not trigger false duplicates.
	hClean := dev.NewHeadless(core.Div(
		core.Text("shown").ID("only-one"),
		core.Text("concealed").ID("only-one").Style(core.NewStyle().Hidden(true).Build()),
		core.Each([]string{"r1", "r2"}, func(s string) string { return s }, func(_ *core.Cx, _ int, s string) core.Element {
			return core.Text(s).ID("row-label")
		}),
	))
	defer hClean.Close()
	if errs := hClean.Errors(); len(errs) != 0 {
		t.Fatalf("hidden/keyed IDs must not report duplicates, got: %v", errs)
	}
	onlyInfo, err := dev.Inspect(hClean, "only-one")
	if err != nil || onlyInfo.Hidden || onlyInfo.Text == nil || onlyInfo.Text.Content != "shown" {
		t.Fatalf("Inspect(only-one) = %+v text=%+v, err = %v", onlyInfo, onlyInfo.Text, err)
	}
	if _, err := dev.InspectPath(hClean, "r1/row-label"); err != nil {
		t.Fatalf("InspectPath(r1/row-label) failed: %v", err)
	}
	if _, err := dev.InspectPath(hClean, "r2/row-label"); err != nil {
		t.Fatalf("InspectPath(r2/row-label) failed: %v", err)
	}

	// WithAllowDuplicateIDs(true): allows duplicates and supports dup / dup#2 queries.
	hAllow := dev.NewHeadless(
		core.Div(
			core.Text("first").ID("dup"),
			core.Text("second").ID("dup"),
		),
		dev.WithAllowDuplicateIDs(true),
	)
	defer hAllow.Close()
	if errs := hAllow.Errors(); len(errs) != 0 {
		t.Fatalf("allow mode must not report duplicate ID errors, got: %v", errs)
	}
	d1, err := dev.Inspect(hAllow, "dup")
	if err != nil || d1.Text == nil || d1.Text.Content != "first" {
		t.Fatalf("Inspect(dup) = %+v, err = %v", d1, err)
	}
	d2, err := dev.Inspect(hAllow, "dup#2")
	if err != nil || d2.Text == nil || d2.Text.Content != "second" {
		t.Fatalf("Inspect(dup#2) = %+v, err = %v", d2, err)
	}
}

type counterProps struct {
	prefix string
	value  int
}

type counterComp struct {
	props core.ReadSource[counterProps]
	env   core.EnvironmentKey[string]
}

func (c *counterComp) Build(cx *core.Cx) core.Element {
	p := c.props.Get(cx)
	tag := core.ReadEnvironment(cx, c.env)
	return core.Text(p.prefix + ":" + tag + ":" + strconv.Itoa(p.value)).ID("comp-text")
}

func TestCountersVerifyIncrementalAndDynamicOracle(t *testing.T) {
	t.Parallel()

	envKey := core.NewEnvironmentKey("default-env")
	count := core.NewState(0)
	bg := core.NewState(core.RGB(0x112233))
	items := core.NewList("a", "b")
	useDark := core.NewState(false)

	root := core.Func(func(cx *core.Cx) core.Element {
		v := count.Get(cx)
		th := core.LightTheme()
		if useDark.Get(cx) {
			th = core.DarkTheme()
		}
		return core.WithTheme(th, core.WithEnvironment(envKey, "env-"+strconv.Itoa(v), core.Column(
			core.Div().ID("paint-box").Style(core.NewStyle().Width(30).Height(20).Build()).Paint(core.PaintBindings{
				Background: bg,
			}),
			core.MountWith(counterProps{prefix: "p", value: v}, func(_ *core.InitContext, props core.ReadSource[counterProps]) *counterComp {
				return &counterComp{props: props, env: envKey}
			}),
			core.EachList(items, func(s string) string { return s }, func(_ *core.Cx, _ int, s string) core.Element {
				return core.Text(s)
			}),
			core.ErrorBoundary(
				func(*core.Cx) core.Element { return core.Text("healthy").ID("eb-ok") },
				func(err error, _ func()) core.Element { return core.Text(err.Error()) },
			),
		)))
	})

	h := dev.NewHeadless(root, dev.WithVerifyIncremental(true))
	defer h.Close()

	// Static Frame() must leave Renders, Layouts, and Paints unchanged.
	c0 := h.Counters()
	h.Frame()
	c1 := h.Counters()
	if c1 != c0 {
		t.Fatalf("static Frame incremented counters: before=%+v after=%+v", c0, c1)
	}

	// PaintBindings-only mutation advances Paints without Render or Layout.
	bg.Set(core.RGB(0x445566))
	h.Frame()
	c2 := h.Counters()
	if c2.Renders != c1.Renders || c2.Layouts != c1.Layouts || c2.Paints != c1.Paints+1 {
		t.Fatalf("paint-only update counters: before=%+v after=%+v", c1, c2)
	}
	box, err := dev.Inspect(h, "paint-box")
	if err != nil {
		t.Fatalf("Inspect(paint-box): %v", err)
	}
	if !approx(box.Style.Background.R, float32(0x44)/255) {
		t.Fatalf("paint-box background did not update: %+v", box.Style.Background)
	}

	// Dynamic state, list, theme, environment, MountWith, and ErrorBoundary stay oracle-clean.
	h.Run(func(*core.App) {
		count.Set(1)
		useDark.Set(true)
		items.Splice(1, 0, "mid")
	})
	compInfo, err := dev.Inspect(h, "comp-text")
	if err != nil || compInfo.Text == nil || compInfo.Text.Content != "p:env-1:1" {
		t.Fatalf("MountWith dynamic update inspect = %+v text=%+v, err = %v", compInfo, compInfo.Text, err)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after dynamic update (enabled): %v", err)
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors after dynamic update: %v", errs)
	}

	// Unsettled dirty work makes VerifyIncremental fail until Frame() settles it.
	count.Set(2)
	if err := h.VerifyIncremental(); err == nil {
		t.Fatal("VerifyIncremental must return error when state is dirty and unsettled")
	}
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after Frame(): %v", err)
	}

	// Explicit VerifyIncremental still executes the read-only oracle when WithVerifyIncremental(false).
	s := core.NewState(10)
	seenRO := 0
	hOff := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		if core.IsVerifyReadOnly(cx) {
			seenRO++
		}
		return core.Text(strconv.Itoa(s.Get(cx))).ID("v")
	}), dev.WithVerifyIncremental(false))
	defer hOff.Close()
	if seenRO != 0 {
		t.Fatalf("expected auto oracle disabled on initial frame, seenRO = %d", seenRO)
	}
	s.Set(11)
	if err := hOff.VerifyIncremental(); err == nil || seenRO != 0 {
		t.Fatalf("dirty VerifyIncremental err=%v seenRO=%d, want non-nil err and seenRO=0", err, seenRO)
	}
	hOff.Frame()
	if seenRO != 0 {
		t.Fatalf("expected auto oracle disabled on Frame(), seenRO = %d", seenRO)
	}
	if err := hOff.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental with option disabled: %v", err)
	}
	if seenRO == 0 {
		t.Fatal("explicit VerifyIncremental must actually run the read-only oracle pass")
	}
}

func TestWithVerifyIncrementalEnvInheritanceAndOverride(t *testing.T) {
	t.Run("env_enabled", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "1")

		seenInherit := make(map[bool]int)
		hInherit := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			seenInherit[core.IsVerifyReadOnly(cx)]++
			return core.Text("inherit")
		}))
		defer hInherit.Close()
		if seenInherit[true] == 0 {
			t.Fatalf("expected env=1 to enable read-only oracle pass, saw %v", seenInherit)
		}

		seenOverride := make(map[bool]int)
		hOverride := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			seenOverride[core.IsVerifyReadOnly(cx)]++
			return core.Text("override")
		}), dev.WithVerifyIncremental(false))
		defer hOverride.Close()
		if seenOverride[true] != 0 || seenOverride[false] == 0 {
			t.Fatalf("expected WithVerifyIncremental(false) to disable oracle pass, saw %v", seenOverride)
		}
		if got := os.Getenv("AMBI_VERIFY_INCREMENTAL"); got != "1" {
			t.Fatalf("AMBI_VERIFY_INCREMENTAL mutated to %q, want \"1\"", got)
		}
	})

	t.Run("env_disabled", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")

		seenInherit := make(map[bool]int)
		hInherit := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			seenInherit[core.IsVerifyReadOnly(cx)]++
			return core.Text("inherit")
		}))
		defer hInherit.Close()
		if seenInherit[true] != 0 || seenInherit[false] == 0 {
			t.Fatalf("expected env=\"\" to leave oracle pass disabled, saw %v", seenInherit)
		}

		seenOverride := make(map[bool]int)
		hOverride := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			seenOverride[core.IsVerifyReadOnly(cx)]++
			return core.Text("override")
		}), dev.WithVerifyIncremental(true))
		defer hOverride.Close()
		if seenOverride[true] == 0 {
			t.Fatalf("expected WithVerifyIncremental(true) to enable oracle pass, saw %v", seenOverride)
		}
	})
}

func TestErrorBoundaryCrossPackage(t *testing.T) {
	t.Parallel()

	// 1. Fail(err) capture, OnError callback, Private preservation, and retry().
	mode := core.NewState("fail")
	resetKey := core.NewState(0)
	var gotErr error
	var retryFn func()
	boom := errors.New("boundary-boom")

	hFail := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		m := mode.Get(cx)
		rk := resetKey.Get(cx)
		return core.ErrorBoundary(
			func(*core.Cx) core.Element {
				switch m {
				case "fail":
					return core.Fail(boom)
				case "panic":
					panic("boundary-panic")
				default:
					return core.Text("recovered:" + m).ID("ok").Private()
				}
			},
			func(err error, retry func()) core.Element {
				return core.Func(func(bcx *core.Cx) core.Element {
					if !core.IsVerifyReadOnly(bcx) {
						retryFn = retry
					}
					return core.Column(
						core.Text("fallback:"+err.Error()).ID("fb").Private(),
						core.Text("visible:"+err.Error()).ID("fb-msg"),
					)
				})
			},
		).ResetKey(rk).OnError(func(err error) {
			gotErr = err
		})
	}))
	defer hFail.Close()

	fb, err := dev.Inspect(hFail, "fb")
	if err != nil {
		t.Fatalf("Inspect(fb): %v", err)
	}
	if !fb.Private || fb.Text == nil || !fb.Text.Redacted || fb.Text.Content != "" {
		t.Fatalf("expected redacted fallback inspect, got: %+v text=%+v", fb, fb.Text)
	}
	fbMsg, err := dev.Inspect(hFail, "fb-msg")
	if err != nil || fbMsg.Private || fbMsg.Text == nil || fbMsg.Text.Redacted || !strings.Contains(fbMsg.Text.Content, "boundary-boom") {
		t.Fatalf("unexpected non-private fallback message: %+v text=%+v err=%v", fbMsg, fbMsg.Text, err)
	}
	if !errors.Is(gotErr, boom) {
		t.Fatalf("OnError got %v, want %v", gotErr, boom)
	}
	if retryFn == nil {
		t.Fatal("expected non-nil retry function")
	}

	// Recover via retry().
	hFail.Run(func(*core.App) {
		mode.Set("after-retry")
		retryFn()
	})
	okInfo, err := dev.Inspect(hFail, "ok")
	if err != nil || !okInfo.Private || okInfo.Text == nil || okInfo.Text.Content != "recovered:after-retry" {
		t.Fatalf("inspect after retry = %+v, err = %v", okInfo, err)
	}

	// Trigger panic inside build, then recover via ResetKey change.
	gotErr = nil
	hFail.Run(func(*core.App) { mode.Set("panic") })
	fbPanic, err := dev.Inspect(hFail, "fb")
	if err != nil || !fbPanic.Private || fbPanic.Text == nil || !fbPanic.Text.Redacted || fbPanic.Text.Content != "" {
		t.Fatalf("expected redacted panic fallback inspect, got: %+v text=%+v err=%v", fbPanic, fbPanic.Text, err)
	}
	fbPanicMsg, err := dev.Inspect(hFail, "fb-msg")
	if err != nil || fbPanicMsg.Private || fbPanicMsg.Text == nil || fbPanicMsg.Text.Redacted || !strings.Contains(fbPanicMsg.Text.Content, "boundary-panic") {
		t.Fatalf("unexpected panic fallback message: %+v text=%+v err=%v", fbPanicMsg, fbPanicMsg.Text, err)
	}
	if gotErr == nil || !strings.Contains(gotErr.Error(), "boundary-panic") {
		t.Fatalf("panic OnError got %v", gotErr)
	}

	hFail.Run(func(*core.App) {
		mode.Set("after-reset")
		resetKey.Set(1)
	})
	okReset, err := dev.Inspect(hFail, "ok")
	if err != nil || okReset.Text == nil || okReset.Text.Content != "recovered:after-reset" {
		t.Fatalf("inspect after ResetKey = %+v, err = %v", okReset, err)
	}

	// 2. Without an enclosing ErrorBoundary, panics propagate natively.
	expectPanicContaining(t, "unbounded-panic", func() {
		dev.NewHeadless(core.Func(func(*core.Cx) core.Element {
			panic("unbounded-panic")
		}))
	})
}

func approx(a, b float32) bool {
	return float32(math.Abs(float64(a-b))) < 0.002
}

func expectPanicContaining(t *testing.T, wantSub string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic containing %q, got none", wantSub)
		}
		if got := fmt.Sprint(r); !strings.Contains(got, wantSub) {
			t.Fatalf("panic %q does not contain %q", got, wantSub)
		}
	}()
	fn()
}
