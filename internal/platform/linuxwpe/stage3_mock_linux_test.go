//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

func writeFakeExecutable(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
}

func TestConfigureBundledExecPathMock(t *testing.T) {
	t.Run("absolute_sibling_libexec", func(t *testing.T) {
		t.Setenv("WEBKIT_EXEC_PATH", "")
		root := t.TempDir()
		libPath := filepath.Join(root, "lib", "libWPEWebKit-2.0.so.1")
		execDir := filepath.Join(root, "libexec", "wpe-webkit-2.0")
		writeFakeExecutable(t, filepath.Join(execDir, "WPEWebProcess"), 0o755)
		writeFakeExecutable(t, filepath.Join(execDir, "WPENetworkProcess"), 0o755)

		var gotVar, gotVal string
		var gotOverwrite int32
		var calls int
		r := &Runtime{
			wpePath: libPath,
			gGetenv: func(string) uintptr { return 0 },
			gSetenv: func(k, v string, ow int32) int32 {
				calls++
				gotVar, gotVal, gotOverwrite = k, v, ow
				return 1
			},
		}
		r.configureBundledExecPath()
		if calls != 1 || gotVar != "WEBKIT_EXEC_PATH" || gotVal != execDir || gotOverwrite != 0 {
			t.Fatalf("gSetenv = (%d, %q, %q, %d), want (1, WEBKIT_EXEC_PATH, %q, 0)", calls, gotVar, gotVal, gotOverwrite, execDir)
		}
		if got := os.Getenv("WEBKIT_EXEC_PATH"); got != execDir {
			t.Fatalf("os.Getenv(WEBKIT_EXEC_PATH) = %q, want %q", got, execDir)
		}
	})

	t.Run("relative_ambient_override_and_colocated_dir", func(t *testing.T) {
		t.Setenv("WEBKIT_EXEC_PATH", "")
		root := t.TempDir()
		t.Chdir(root)
		execDir := filepath.Join(root, "bundle", "wpe-webkit-2.0")
		writeFakeExecutable(t, filepath.Join(execDir, "WPEWebProcess"), 0o755)
		writeFakeExecutable(t, filepath.Join(execDir, "WPENetworkProcess"), 0o755)

		var gotVal string
		r := &Runtime{
			wpePath: filepath.Join("bundle", "libWPEWebKit-2.0.so.1"),
			gGetenv: func(string) uintptr { return 0 },
			gSetenv: func(_ string, v string, _ int32) int32 {
				gotVal = v
				return 1
			},
		}
		r.configureBundledExecPath()
		if gotVal != execDir || os.Getenv("WEBKIT_EXEC_PATH") != execDir {
			t.Fatalf("relative wpePath resolved to (%q, %q), want %q", gotVal, os.Getenv("WEBKIT_EXEC_PATH"), execDir)
		}
	})

	t.Run("bare_soname_never_probes", func(t *testing.T) {
		t.Setenv("WEBKIT_EXEC_PATH", "")
		root := t.TempDir()
		t.Chdir(root)
		// Even if a matching libexec directory exists nearby, bare SONAME must not probe.
		writeFakeExecutable(t, filepath.Join(root, "libexec", "wpe-webkit-2.0", "WPEWebProcess"), 0o755)
		writeFakeExecutable(t, filepath.Join(root, "libexec", "wpe-webkit-2.0", "WPENetworkProcess"), 0o755)

		calls := 0
		r := &Runtime{
			wpePath: "libWPEWebKit-2.0.so.1",
			gGetenv: func(string) uintptr { return 0 },
			gSetenv: func(string, string, int32) int32 { calls++; return 1 },
		}
		r.configureBundledExecPath()
		if calls != 0 || os.Getenv("WEBKIT_EXEC_PATH") != "" {
			t.Fatalf("bare SONAME probed exec path: calls=%d env=%q", calls, os.Getenv("WEBKIT_EXEC_PATH"))
		}
	})

	t.Run("preserves_existing_go_or_c_env", func(t *testing.T) {
		root := t.TempDir()
		libPath := filepath.Join(root, "lib", "libWPEWebKit-2.0.so.1")
		execDir := filepath.Join(root, "libexec", "wpe-webkit-2.0")
		writeFakeExecutable(t, filepath.Join(execDir, "WPEWebProcess"), 0o755)
		writeFakeExecutable(t, filepath.Join(execDir, "WPENetworkProcess"), 0o755)

		// 1. Go env already set.
		t.Setenv("WEBKIT_EXEC_PATH", "/custom/go-exec")
		calls := 0
		r := &Runtime{
			wpePath: libPath,
			gGetenv: func(string) uintptr { return 0 },
			gSetenv: func(string, string, int32) int32 { calls++; return 1 },
		}
		r.configureBundledExecPath()
		if calls != 0 || os.Getenv("WEBKIT_EXEC_PATH") != "/custom/go-exec" {
			t.Fatalf("existing Go env overwritten: calls=%d env=%q", calls, os.Getenv("WEBKIT_EXEC_PATH"))
		}

		// 2. Go env empty, but C g_getenv returns non-NULL.
		t.Setenv("WEBKIT_EXEC_PATH", "")
		cStr := cStringBytes("/custom/c-exec")
		r.gGetenv = func(string) uintptr { return uintptr(unsafe.Pointer(&cStr[0])) }
		r.configureBundledExecPath()
		runtime.KeepAlive(cStr)
		if calls != 0 || os.Getenv("WEBKIT_EXEC_PATH") != "" {
			t.Fatalf("existing C env overwritten: calls=%d env=%q", calls, os.Getenv("WEBKIT_EXEC_PATH"))
		}
	})

	t.Run("skips_missing_or_non_executable_helpers", func(t *testing.T) {
		t.Setenv("WEBKIT_EXEC_PATH", "")
		root := t.TempDir()
		libPath := filepath.Join(root, "lib", "libWPEWebKit-2.0.so.1")
		execDir := filepath.Join(root, "libexec", "wpe-webkit-2.0")

		// Missing WPENetworkProcess.
		writeFakeExecutable(t, filepath.Join(execDir, "WPEWebProcess"), 0o755)
		calls := 0
		r := &Runtime{
			wpePath: libPath,
			gGetenv: func(string) uintptr { return 0 },
			gSetenv: func(string, string, int32) int32 { calls++; return 1 },
		}
		r.configureBundledExecPath()
		if calls != 0 || os.Getenv("WEBKIT_EXEC_PATH") != "" {
			t.Fatalf("missing WPENetworkProcess still set env: calls=%d", calls)
		}

		// Present but non-executable WPENetworkProcess.
		writeFakeExecutable(t, filepath.Join(execDir, "WPENetworkProcess"), 0o644)
		r.configureBundledExecPath()
		if calls != 0 || os.Getenv("WEBKIT_EXEC_PATH") != "" {
			t.Fatalf("non-executable WPENetworkProcess still set env: calls=%d", calls)
		}

		// Nil runtime never panics.
		var nilRT *Runtime
		nilRT.configureBundledExecPath()
	})
}

func TestPopupOptionAndContextMenuMock(t *testing.T) {
	type mockOptItem struct {
		label    []byte
		group    int32
		enabled  int32
		selected int32
	}
	type mockCtxItem struct {
		title   []byte
		sep     int32
		stock   uint32
		gact    uintptr
		target  uintptr
		submenu uintptr
	}
	type mockCtxMenu struct {
		items []uintptr
	}

	var objRefs, objUnrefs int
	var varRefs, varUnrefs int
	refCount := make(map[uintptr]int)
	varCount := make(map[uintptr]int)
	var closedMenus []uintptr
	var activatedOpt []uint32
	var activatedGAct []uintptr
	var executedCmds []string

	optItems := map[uintptr]*mockOptItem{
		0x101: {label: cStringBytes("First"), enabled: 1},
		0x102: {label: cStringBytes("Third"), enabled: 1, selected: 1},
	}
	optNative := []uintptr{0x101, 0, 0x102} // index 1 is NULL hole -> UI index 1 maps to native 2

	ctxItems := make(map[uintptr]*mockCtxItem)
	ctxMenus := make(map[uintptr]*mockCtxMenu)
	disabledGAct := uintptr(0x7001)
	enabledGAct := uintptr(0x7002)
	targetVar := uintptr(0x8001)

	rt := &Runtime{
		gObjectRef: func(o uintptr) uintptr {
			objRefs++
			refCount[o]++
			return o
		},
		gObjectUnref: func(o uintptr) {
			objUnrefs++
			refCount[o]--
		},
		gVariantRef: func(v uintptr) uintptr {
			varRefs++
			varCount[v]++
			return v
		},
		gVariantUnref: func(v uintptr) {
			varUnrefs++
			varCount[v]--
		},
		gActionGetEnabled: func(a uintptr) int32 {
			if a == disabledGAct {
				return 0
			}
			return 1
		},
		gActionActivate: func(a, target uintptr) {
			if target != targetVar {
				t.Errorf("GAction target = %#x, want %#x", target, targetVar)
			}
			activatedGAct = append(activatedGAct, a)
		},
		webkitOptionMenuGetNItems: func(uintptr) uint32 {
			return uint32(len(optNative))
		},
		webkitOptionMenuGetItem: func(_ uintptr, idx uint32) uintptr {
			return optNative[idx]
		},
		webkitOptionMenuItemGetLabel: func(item uintptr) uintptr {
			return uintptr(unsafe.Pointer(&optItems[item].label[0]))
		},
		webkitOptionMenuItemIsGroupLabel: func(item uintptr) int32 { return optItems[item].group },
		webkitOptionMenuItemIsEnabled:    func(item uintptr) int32 { return optItems[item].enabled },
		webkitOptionMenuItemIsSelected:   func(item uintptr) int32 { return optItems[item].selected },
		webkitOptionMenuActivateItem: func(_ uintptr, idx uint32) {
			activatedOpt = append(activatedOpt, idx)
		},
		webkitOptionMenuClose: func(m uintptr) {
			closedMenus = append(closedMenus, m)
		},
		webkitContextMenuGetNItems: func(m uintptr) uint32 {
			if cm := ctxMenus[m]; cm != nil {
				return uint32(len(cm.items))
			}
			return 0
		},
		webkitContextMenuGetItemAtPosition: func(m uintptr, pos uint32) uintptr {
			cm := ctxMenus[m]
			if cm == nil || int(pos) >= len(cm.items) {
				return 0
			}
			return cm.items[pos]
		},
		webkitContextMenuItemIsSeparator: func(item uintptr) int32 { return ctxItems[item].sep },
		webkitContextMenuItemGetTitle: func(item uintptr) uintptr {
			it := ctxItems[item]
			if len(it.title) == 0 {
				return 0
			}
			return uintptr(unsafe.Pointer(&it.title[0]))
		},
		webkitContextMenuItemGetStockAction:   func(item uintptr) uint32 { return ctxItems[item].stock },
		webkitContextMenuItemGetGAction:       func(item uintptr) uintptr { return ctxItems[item].gact },
		webkitContextMenuItemGetGActionTarget: func(item uintptr) uintptr { return ctxItems[item].target },
		webkitContextMenuItemGetSubmenu:       func(item uintptr) uintptr { return ctxItems[item].submenu },
		webkitWebViewExecEditingCommand: func(_ uintptr, cmd string) {
			executedCmds = append(executedCmds, cmd)
		},
	}

	var events []platform.WebViewEvent
	mgr := NewManager(func(fn func()) { fn() })
	mgr.available = true
	mgr.rt = rt
	wh := mgr.NewWindowHosts(WindowCallbacks{
		Live: func() bool { return true },
		Handler: func() platform.Handler {
			return &testEvalHandler{onEvent: func(ev platform.WebViewEvent) {
				events = append(events, ev)
			}}
		},
	})
	h := &webViewHost{wh: wh, mgr: mgr, rt: rt, wv: 0x10}
	// Balance destroy()'s final gObjectUnref against the initial borrowed ref.
	refCount[h.wv] = 1
	objRefs++

	// 1. Option menu sparse index mapping + stale/duplicate/destroyed protection + ref/unref pairing.
	const optMenuObj uintptr = 0x2000
	if !h.onOptionMenu(optMenuObj, 0) {
		t.Fatal("onOptionMenu returned false")
	}
	if len(events) != 1 || events[0].Kind != platform.WebViewEventOptionMenu || len(events[0].OptionMenu.Items) != 2 {
		t.Fatalf("unexpected option menu event: %+v", events)
	}
	reqOpt := events[0].ReqID
	h.selectOptionMenu(reqOpt+99, true, 0) // stale reqID ignored
	h.selectOptionMenu(reqOpt, true, 1)    // UI index 1 -> native index 2
	h.selectOptionMenu(reqOpt, true, 0)    // duplicate answer ignored
	if !slices.Equal(activatedOpt, []uint32{2}) || !slices.Equal(closedMenus, []uintptr{optMenuObj}) {
		t.Fatalf("option menu mismatch: activated=%v closed=%v", activatedOpt, closedMenus)
	}

	// 2. Context menu depth=maxContextMenuDepth (8 levels: depth 0..7 kept, depth 8 truncated) + self-loop.
	// Build a chain: menu 0x3000 (depth 0) -> ... -> menu 0x3008 (depth 8).
	// Depth 7 (0x3007) has both a leaf item ("Leaf7") and a submenu pointing to depth 8 (0x3008, "TooDeep").
	for d := 0; d <= maxContextMenuDepth; d++ {
		mPtr := uintptr(0x3000 + d)
		itemPtr := uintptr(0x4000 + d)
		if d < maxContextMenuDepth-1 {
			ctxItems[itemPtr] = &mockCtxItem{
				title:   cStringBytes("Sub"),
				submenu: uintptr(0x3000 + d + 1),
			}
			ctxMenus[mPtr] = &mockCtxMenu{items: []uintptr{itemPtr}}
		} else if d == maxContextMenuDepth-1 {
			leaf7 := uintptr(0x4100)
			ctxItems[leaf7] = &mockCtxItem{title: cStringBytes("Leaf7"), gact: enabledGAct, target: targetVar}
			ctxItems[itemPtr] = &mockCtxItem{
				title:   cStringBytes("Sub8"),
				submenu: uintptr(0x3000 + d + 1),
			}
			ctxMenus[mPtr] = &mockCtxMenu{items: []uintptr{leaf7, itemPtr}}
		} else {
			ctxItems[itemPtr] = &mockCtxItem{title: cStringBytes("TooDeep"), gact: enabledGAct}
			ctxMenus[mPtr] = &mockCtxMenu{items: []uintptr{itemPtr}}
		}
	}
	// Also attach a self-loop item (sub == 0x3000) and disabled stock/GAction items to root menu 0x3000.
	selfLoopItem := uintptr(0x4200)
	disabledItem := uintptr(0x4201)
	disabledGActItem := uintptr(0x4202)
	ctxItems[selfLoopItem] = &mockCtxItem{title: cStringBytes("_Loop"), submenu: 0x3000}
	ctxItems[disabledItem] = &mockCtxItem{title: cStringBytes("_Disabled"), gact: disabledGAct, stock: webkitContextMenuActionCopy}
	ctxItems[disabledGActItem] = &mockCtxItem{title: cStringBytes("Disabled_GAct"), gact: disabledGAct}
	ctxMenus[0x3000].items = append(ctxMenus[0x3000].items, selfLoopItem, disabledItem, disabledGActItem)

	events = nil
	if !h.onContextMenu(0x3000, 0) || len(events) != 1 || events[0].Kind != platform.WebViewEventContextMenu {
		t.Fatalf("context menu events = %+v", events)
	}
	// The depth-7 leaf stays reachable in the first submenu. Prune the
	// depth-8 item and the self-loop before flattening.
	cur := events[0].ContextMenu.Items
	if len(cur) != 3 || cur[0].Label != "Sub" || cur[1].Label != "Disabled" || !cur[1].Disabled || cur[2].Label != "DisabledGAct" || !cur[2].Disabled {
		t.Fatalf("root context menu items = %+v, want [Sub, Disabled, DisabledGAct]", cur)
	}
	disabledID := cur[1].Action
	disabledGActID := cur[2].Action
	cur = cur[0].Submenu
	wantLabel := strings.Repeat("Sub / ", maxContextMenuDepth-2) + "Leaf7"
	if len(cur) != 1 || cur[0].Label != wantLabel || len(cur[0].Submenu) != 0 {
		t.Fatalf("flattened items = %+v, want only %q", cur, wantLabel)
	}
	leaf7ID := cur[0].Action
	reqCtx := events[0].ReqID
	// Attempt to activate disabled stock action -> blocked, no ExecEditingCommand or gActionActivate.
	h.activateContextMenu(reqCtx, true, disabledID)
	// Stale/duplicate activations after close -> harmless no-ops.
	h.activateContextMenu(reqCtx, true, leaf7ID)
	h.activateContextMenu(reqCtx-1, true, leaf7ID)
	if len(executedCmds) != 0 || len(activatedGAct) != 0 {
		t.Fatalf("disabled stock item triggered commands=%v gactions=%v", executedCmds, activatedGAct)
	}

	// Open menu again and attempt to activate stock-less disabled GAction item -> blocked by act.disabled.
	events = nil
	if !h.onContextMenu(0x3000, 0) {
		t.Fatal("disabledGAct onContextMenu failed")
	}
	h.activateContextMenu(events[0].ReqID, true, disabledGActID)
	if len(executedCmds) != 0 || len(activatedGAct) != 0 {
		t.Fatalf("disabled GAction item triggered commands=%v gactions=%v", executedCmds, activatedGAct)
	}

	// Open another menu, activate leaf7ID legitimately, then destroy host and verify post-destroy calls are no-ops.
	events = nil
	if !h.onContextMenu(0x3000, 0) {
		t.Fatal("second onContextMenu failed")
	}
	h.activateContextMenu(events[0].ReqID, true, leaf7ID)
	if !slices.Equal(activatedGAct, []uintptr{enabledGAct}) {
		t.Fatalf("enabled leaf7 activation = %v, want [%#x]", activatedGAct, enabledGAct)
	}

	// Keep direct children, flatten deeper groups and propagate disabled
	// ancestors to both the visible items and the action table.
	ctxMenus[0x3500] = &mockCtxMenu{items: []uintptr{0x4500}}
	ctxMenus[0x3501] = &mockCtxMenu{items: []uintptr{0x4501, 0x4502, 0x4503, 0x4504}}
	ctxMenus[0x3502] = &mockCtxMenu{items: []uintptr{0x4505, 0x4502, 0x4501}}
	ctxItems[0x4500] = &mockCtxItem{title: cStringBytes("_More"), submenu: 0x3501}
	ctxItems[0x4501] = &mockCtxItem{title: cStringBytes("_Copy"), stock: webkitContextMenuActionCopy}
	ctxItems[0x4502] = &mockCtxItem{sep: 1}
	ctxItems[0x4503] = &mockCtxItem{title: cStringBytes("_Group"), submenu: 0x3502}
	ctxItems[0x4504] = &mockCtxItem{title: cStringBytes("Locked"), submenu: 0x3502, gact: disabledGAct}
	ctxItems[0x4505] = &mockCtxItem{title: cStringBytes("_Leaf"), gact: enabledGAct, target: targetVar}
	for _, tc := range []struct {
		index int
		cmds  []string
		acts  []uintptr
	}{
		{0, []string{"Copy"}, nil},
		{2, nil, []uintptr{enabledGAct}},
		{4, []string{"Copy"}, nil},
		{5, nil, nil},
		{7, nil, nil},
	} {
		events, executedCmds, activatedGAct = nil, nil, nil
		if !h.onContextMenu(0x3500, 0) || len(events) != 1 {
			t.Fatalf("missing menu: %+v", events)
		}
		root := events[0].ContextMenu.Items
		if len(root) != 1 || root[0].Label != "More" || root[0].Disabled {
			t.Fatalf("root = %+v, want More", root)
		}
		items := root[0].Submenu
		labels := []string{"Copy", "", "Group / Leaf", "", "Group / Copy", "Locked / Leaf", "", "Locked / Copy"}
		if len(items) != len(labels) {
			t.Fatalf("items = %+v, want %v", items, labels)
		}
		for i, item := range items {
			if item.Label != labels[i] || item.Separator != (labels[i] == "") || len(item.Submenu) != 0 ||
				(!item.Separator && (item.Action == 0 || item.Disabled != (i >= 5))) {
				t.Fatalf("item %d = %+v, want %q with inherited state", i, item, labels[i])
			}
		}
		req := events[0].ReqID
		h.activateContextMenu(req, true, items[tc.index].Action)
		h.activateContextMenu(req, true, items[0].Action)
		if h.ctxMenu != nil || !slices.Equal(executedCmds, tc.cmds) || !slices.Equal(activatedGAct, tc.acts) {
			t.Fatalf("item %d: commands=%v actions=%v pending=%v", tc.index, executedCmds, activatedGAct, h.ctxMenu)
		}
	}

	// Empty / self-loop-only context menu rolls back cleanly with zero retained refs.
	const emptyMenuObj uintptr = 0x3900
	sepItem := uintptr(0x4900)
	loopOnly := uintptr(0x4901)
	ctxItems[sepItem] = &mockCtxItem{sep: 1}
	ctxItems[loopOnly] = &mockCtxItem{title: cStringBytes("Self"), submenu: emptyMenuObj}
	ctxMenus[emptyMenuObj] = &mockCtxMenu{items: []uintptr{sepItem, loopOnly}}
	events = nil
	if !h.onContextMenu(emptyMenuObj, 0) || len(events) != 0 || h.ctxMenu != nil {
		t.Fatalf("empty/loop-only context menu was not rolled back: events=%+v ctx=%v", events, h.ctxMenu)
	}

	// Verify destroy cleans up open option menu + ignores subsequent replies.
	if !h.onOptionMenu(optMenuObj, 0) {
		t.Fatal("third onOptionMenu failed")
	}
	pendingOptReq := h.optMenu.reqID
	h.destroy()
	h.selectOptionMenu(pendingOptReq, true, 0)

	if objRefs != objUnrefs || objRefs == 0 {
		t.Fatalf("GObject ref/unref mismatch: refs=%d unrefs=%d map=%v", objRefs, objUnrefs, refCount)
	}
	if varRefs != varUnrefs || varRefs == 0 {
		t.Fatalf("GVariant ref/unref mismatch: refs=%d unrefs=%d map=%v", varRefs, varUnrefs, varCount)
	}
	for ptr, cnt := range refCount {
		if cnt != 0 {
			t.Fatalf("leaked GObject ref %#x count=%d", ptr, cnt)
		}
	}
	for ptr, cnt := range varCount {
		if cnt != 0 {
			t.Fatalf("leaked GVariant ref %#x count=%d", ptr, cnt)
		}
	}
}

func TestViewDestroyIndependentIMAndStopLoadingGuards(t *testing.T) {
	var stopCalls int
	var setIMCalls []uintptr
	var unrefCalls []uintptr

	rtStopOnly := &Runtime{
		webkitWebViewStopLoading: func(uintptr) { stopCalls++ },
		gObjectUnref:             func(o uintptr) { unrefCalls = append(unrefCalls, o) },
	}
	h1 := &webViewHost{rt: rtStopOnly, wv: 0x11, im: &imContext{rt: rtStopOnly, obj: 0x21}}
	h1.destroy()
	if stopCalls != 1 || !slices.Equal(unrefCalls, []uintptr{0x21, 0x11}) {
		t.Fatalf("stopOnly destroy: stop=%d unref=%v", stopCalls, unrefCalls)
	}

	unrefCalls = nil
	rtIMOnly := &Runtime{
		webkitWebViewSetIMContext: func(_ uintptr, im uintptr) { setIMCalls = append(setIMCalls, im) },
		gObjectUnref:              func(o uintptr) { unrefCalls = append(unrefCalls, o) },
	}
	h2 := &webViewHost{rt: rtIMOnly, wv: 0x12, im: &imContext{rt: rtIMOnly, obj: 0x22}}
	h2.destroy()
	if !slices.Equal(setIMCalls, []uintptr{0}) || !slices.Equal(unrefCalls, []uintptr{0x22, 0x12}) {
		t.Fatalf("imOnly destroy: setIM=%v unref=%v", setIMCalls, unrefCalls)
	}
}

func TestIMContextVTableAndLifecycleMock(t *testing.T) {
	imMu.Lock()
	origBase, origSize := imClassBase, imClassSize
	imMu.Unlock()
	t.Cleanup(func() {
		imMu.Lock()
		imClassBase, imClassSize = origBase, origSize
		imMu.Unlock()
	})

	ptrSize := unsafe.Sizeof(uintptr(0))
	gobjSize := uint32(2 * ptrSize)
	validClassSize := uint32(15 * ptrSize) // 2 GObject slots + 13 WebKitInputMethodContext slots
	const imParentType uintptr = 0x501

	// 1. Reject invalid parent chain, zero GTypes, unaligned GObjectClass, or truncated class/instance sizes.
	badCases := []struct {
		name    string
		parent  uintptr
		gobjQ   GTypeQuery
		parentQ GTypeQuery
	}{
		{"wrong_parent", 0x999, GTypeQuery{Type: gTypeObject, ClassSize: gobjSize}, GTypeQuery{Type: imParentType, ClassSize: validClassSize, InstanceSize: 32}},
		{"zero_gobj_type", gTypeObject, GTypeQuery{Type: 0, ClassSize: gobjSize}, GTypeQuery{Type: imParentType, ClassSize: validClassSize, InstanceSize: 32}},
		{"zero_parent_type", gTypeObject, GTypeQuery{Type: gTypeObject, ClassSize: gobjSize}, GTypeQuery{Type: 0, ClassSize: validClassSize, InstanceSize: 32}},
		{"unaligned_gobj_class", gTypeObject, GTypeQuery{Type: gTypeObject, ClassSize: gobjSize + 1}, GTypeQuery{Type: imParentType, ClassSize: validClassSize, InstanceSize: 32}},
		{"truncated_class", gTypeObject, GTypeQuery{Type: gTypeObject, ClassSize: gobjSize}, GTypeQuery{Type: imParentType, ClassSize: validClassSize - uint32(ptrSize), InstanceSize: 32}},
		{"zero_instance", gTypeObject, GTypeQuery{Type: gTypeObject, ClassSize: gobjSize}, GTypeQuery{Type: imParentType, ClassSize: validClassSize, InstanceSize: 0}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			regCalls := 0
			r := &Runtime{
				webkitIMContextGetType: func() uintptr { return imParentType },
				gTypeParent:            func(uintptr) uintptr { return tc.parent },
				gTypeQuery: func(gt uintptr, q *GTypeQuery) {
					if gt == gTypeObject {
						*q = tc.gobjQ
					} else {
						*q = tc.parentQ
					}
				},
				gTypeRegisterSimple: func(uintptr, string, uint32, uintptr, uint32, uintptr, uint32) uintptr {
					regCalls++
					return 0x600
				},
				gObjectNewWithProps: func(uintptr, uint32, **byte, *GValue) uintptr { return 0x700 },
			}
			if ctx := r.newIMContext(&webViewHost{}); ctx != nil || regCalls != 0 {
				t.Fatalf("%s: newIMContext = %v regCalls=%d, want nil and 0", tc.name, ctx, regCalls)
			}
		})
	}

	// 2. Valid class layout populates slots 5..12 without touching slots 0..4 or trailing sentinel.
	const sentinel uintptr = 0xfeedfacecafebeef
	klassBuf := make([]uintptr, 16)
	klassBuf[0], klassBuf[1] = 0xA0, 0xA1 // GObjectClass
	for i := 2; i < 7; i++ {
		klassBuf[i] = uintptr(0xB0 + i) // signals 0..4
	}
	klassBuf[15] = sentinel

	var emittedSignals []string
	var emittedCommit string
	var events []platform.WebViewEvent
	var dupBytes [][]byte
	const fakeIMType uintptr = 0x601
	const fakeIMObj uintptr = 0x701
	const fakeUnderline uintptr = 0x801
	const fakeGList uintptr = 0x901

	rt := &Runtime{
		webkitIMContextGetType:         func() uintptr { return imParentType },
		webkitIMContextGetInputPurpose: func(uintptr) uint32 { return webkitInputPurposePassword },
		webkitIMUnderlineNew:           func(start, end uint32) uintptr { return fakeUnderline },
		gTypeParent:                    func(uintptr) uintptr { return gTypeObject },
		gTypeQuery: func(gt uintptr, q *GTypeQuery) {
			if gt == gTypeObject {
				*q = GTypeQuery{Type: gTypeObject, ClassSize: gobjSize}
			} else {
				*q = GTypeQuery{Type: imParentType, ClassSize: validClassSize, InstanceSize: 64}
			}
		},
		gTypeRegisterSimple: func(_ uintptr, _ string, _ uint32, classInit uintptr, _ uint32, _ uintptr, _ uint32) uintptr {
			purego.SyscallN(classInit, uintptr(unsafe.Pointer(&klassBuf[0])), 0)
			return fakeIMType
		},
		gObjectNewWithProps: func(uintptr, uint32, **byte, *GValue) uintptr { return fakeIMObj },
		gObjectUnref:        func(uintptr) {},
		gStrdup: func(s string) uintptr {
			b := cStringBytes(s)
			dupBytes = append(dupBytes, b)
			return uintptr(unsafe.Pointer(&b[0]))
		},
		gListAppend: func(_ uintptr, _ uintptr) uintptr { return fakeGList },
		gSignalLookup: func(name string, _ uintptr) uint32 {
			switch name {
			case "preedit-started":
				return 1
			case "preedit-changed":
				return 2
			case "preedit-finished":
				return 3
			case "committed":
				return 4
			}
			return 0
		},
		gValueInit:      func(v *GValue, gt uintptr) uintptr { v.GType = gt; return 0 },
		gValueSetObject: func(v *GValue, obj uintptr) { v.Data[0] = uint64(obj) },
		gValueSetString: func(v *GValue, s string) { emittedCommit = s },
		gSignalEmitv: func(_ *GValue, sigID uint32, _ uint32, _ *GValue) {
			names := map[uint32]string{1: "preedit-started", 2: "preedit-changed", 3: "preedit-finished", 4: "committed"}
			emittedSignals = append(emittedSignals, names[sigID])
		},
		gValueUnset: func(*GValue) {},
	}

	mgr := NewManager(func(fn func()) { fn() })
	mgr.available = true
	mgr.rt = rt
	wh := mgr.NewWindowHosts(WindowCallbacks{
		Live: func() bool { return true },
		Handler: func() platform.Handler {
			return &testEvalHandler{onEvent: func(ev platform.WebViewEvent) { events = append(events, ev) }}
		},
	})
	host := &webViewHost{wh: wh, mgr: mgr, rt: rt}
	im := rt.newIMContext(host)
	runtime.KeepAlive(klassBuf)
	if im == nil {
		t.Fatal("valid newIMContext returned nil")
	}
	for i := 2; i < 7; i++ {
		if klassBuf[i] != uintptr(0xB0+i) {
			t.Fatalf("signal slot %d overwritten: %#x", i-2, klassBuf[i])
		}
	}
	for slot := 5; slot <= 12; slot++ {
		if klassBuf[2+slot] == 0 {
			t.Fatalf("vtable slot %d was not populated", slot)
		}
	}
	if klassBuf[15] != sentinel {
		t.Fatalf("trailing sentinel overwritten: %#x", klassBuf[15])
	}

	// 3. Focus, cursor area, handleIME preedit/commit, and getPreedit output.
	purego.SyscallN(imVTable.notifyFocusIn, fakeIMObj)
	purego.SyscallN(imVTable.notifyCursor, fakeIMObj, 12, 34, 0, 0)
	if len(events) != 2 || !events[1].TextInput.Active || !events[1].TextInput.Secure ||
		events[1].TextInput.Caret != (platform.Rect{X: 12, Y: 34, W: 1, H: 1}) {
		t.Fatalf("IM focus/cursor events = %+v", events)
	}
	if !im.handleIME(platform.HostIMEEvent{Kind: platform.HostIMEPreedit, Text: "你好", Caret: 3}) {
		t.Fatal("handleIME Preedit failed")
	}
	var outText, outUL uintptr
	var outCursor uint32
	purego.SyscallN(imVTable.getPreedit, fakeIMObj,
		uintptr(unsafe.Pointer(&outText)),
		uintptr(unsafe.Pointer(&outUL)),
		uintptr(unsafe.Pointer(&outCursor)))
	if goString(outText) != "你好" || outUL != fakeGList || outCursor != 1 {
		t.Fatalf("getPreedit = (text=%q ul=%#x cursor=%d)", goString(outText), outUL, outCursor)
	}
	runtime.KeepAlive(dupBytes)
	if !im.handleIME(platform.HostIMEEvent{Kind: platform.HostIMECommit, Text: "中文"}) {
		t.Fatal("handleIME Commit failed")
	}
	wantSigs := []string{"preedit-started", "preedit-changed", "preedit-finished", "committed"}
	if !slices.Equal(emittedSignals, wantSigs) || emittedCommit != "中文" {
		t.Fatalf("IME signals=%v commit=%q, want %v / 中文", emittedSignals, emittedCommit, wantSigs)
	}

	// 4. After close(), getPreedit MUST zero out caller out-parameters instead of leaving garbage.
	im.close()
	outText = 0xdeadbeef
	outUL = 0xdeadbeef
	outCursor = 99
	purego.SyscallN(imVTable.getPreedit, fakeIMObj,
		uintptr(unsafe.Pointer(&outText)),
		uintptr(unsafe.Pointer(&outUL)),
		uintptr(unsafe.Pointer(&outCursor)))
	if outText != 0 || outUL != 0 || outCursor != 0 {
		t.Fatalf("getPreedit after close left non-zero out params: text=%#x ul=%#x cursor=%d", outText, outUL, outCursor)
	}
}

func TestClipboardBoundaryAndReentrancyMock(t *testing.T) {
	// 1. Nil Manager / nil content safety.
	var nilMgr *Manager
	if txt, ok := nilMgr.extractClipboardText(0x10); ok || txt != "" {
		t.Fatalf("nil manager extractClipboardText = (%q, %v)", txt, ok)
	}

	// 2. attachClipboard sigID == 0 rolls back notifyHandlers and clears m.clip = 0.
	var sigResult uintptr
	var disconnected uintptr
	var bytesPtr uintptr
	var bytesLen uintptr
	var textPtr uintptr
	mimePayload := cStringBytes("fallback plain")
	var setContentCalls int
	var notifyEvents int

	rt := &Runtime{
		wpeDisplayGetClipboard: func(uintptr) uintptr { return 0x444 },
		gSignalConnectData: func(uintptr, string, uintptr, uintptr, uintptr, uint32) uintptr {
			return sigResult
		},
		gSignalDisconnect:         func(_ uintptr, id uintptr) { disconnected = id },
		wpeClipboardGetContent:    func(uintptr) uintptr { return 0x555 },
		wpeClipboardContentGetTxt: func(uintptr) uintptr { return textPtr },
		wpeClipboardContentGetB: func(_ uintptr, mime string) uintptr {
			if mime == "text/plain" {
				return 0x666
			}
			return 0
		},
		gBytesGetData: func(_ uintptr, sz *uintptr) uintptr {
			*sz = bytesLen
			return bytesPtr
		},
		wpeClipboardContentNew:    func() uintptr { return 0x777 },
		wpeClipboardContentUnref:  func(uintptr) {},
		wpeClipboardContentSetTxt: func(uintptr, string) {},
	}
	mgr := NewManager(nil)
	mgr.rt = rt
	mgr.display = 0x111
	mgr.clipboard = ClipboardCallbacks{
		ReadText:  func() (string, bool) { return "hello", true },
		WriteText: func(string) { notifyEvents++ },
	}

	sigResult = 0
	mgr.attachClipboard()
	if mgr.clip != 0 {
		t.Fatalf("attachClipboard with sigID=0 kept m.clip=%#x", mgr.clip)
	}
	sigResult = 99
	mgr.attachClipboard()
	if mgr.clip != 0x444 || mgr.clipSigID != 99 {
		t.Fatalf("attachClipboard failed: clip=%#x sig=%d", mgr.clip, mgr.clipSigID)
	}

	// 3. extractClipboardText boundary checks: size==0, size>MaxInt, MIME fallback.
	bytesPtr = uintptr(unsafe.Pointer(&mimePayload[0]))
	bytesLen = 0
	if txt, ok := mgr.extractClipboardText(0x555); ok || txt != "" {
		t.Fatalf("size=0 returned (%q, %v)", txt, ok)
	}
	bytesLen = ^uintptr(0) // > math.MaxInt
	if txt, ok := mgr.extractClipboardText(0x555); ok || txt != "" {
		t.Fatalf("size>MaxInt returned (%q, %v)", txt, ok)
	}
	bytesLen = uintptr(len("fallback plain"))
	if txt, ok := mgr.extractClipboardText(0x555); !ok || txt != "fallback plain" {
		t.Fatalf("MIME fallback = (%q, %v), want (fallback plain, true)", txt, ok)
	}
	runtime.KeepAlive(mimePayload)
	if math.MaxInt == 0 {
		t.Fatal("unreachable")
	}

	// 4. Reentrant setContent keeps syncingClipboard true until outermost frame exits.
	var innerSawSync bool
	rt.wpeClipboardSetContent = func(clip, _ uintptr) {
		setContentCalls++
		if setContentCalls == 1 {
			mgr.writeClipboardText("nested")
			innerSawSync = mgr.syncingClipboard
		}
		// Firing notify::change-count while syncingClipboard==true must be ignored.
		mgr.onWPEClipboardChanged(clip)
	}
	mgr.syncExternalClipboardToWPE()
	if !innerSawSync || mgr.syncingClipboard || setContentCalls != 2 || notifyEvents != 1 {
		t.Fatalf("reentrant syncingClipboard mismatch: inner=%v outerAfter=%v setCalls=%d writeCalls=%d",
			innerSawSync, mgr.syncingClipboard, setContentCalls, notifyEvents)
	}

	// 5. An unreadable selection must invalidate the previous paste without
	// echoing the clear to the system. Empty text is a valid new selection.
	var contents []uintptr
	rt.wpeClipboardSetContent = func(clip, content uintptr) {
		contents = append(contents, content)
		mgr.onWPEClipboardChanged(clip)
	}
	mgr.syncExternalClipboardToWPE()
	mgr.clipboard.ReadText = func() (string, bool) { return "stale", false }
	mgr.syncExternalClipboardToWPE()
	mgr.clipboard.ReadText = func() (string, bool) { return "", true }
	mgr.syncExternalClipboardToWPE()
	if !slices.Equal(contents, []uintptr{0x777, 0, 0x777}) || notifyEvents != 1 || mgr.syncingClipboard {
		t.Fatalf("clipboard sync: contents=%#x writes=%d syncing=%v", contents, notifyEvents, mgr.syncingClipboard)
	}

	mgr.detachClipboard()
	if disconnected != 99 || mgr.clip != 0 {
		t.Fatalf("detachClipboard mismatch: disconnected=%d clip=%#x", disconnected, mgr.clip)
	}
	rt.wpeClipboardGetContent = func(uintptr) uintptr {
		t.Fatal("late notification read a detached clipboard")
		return 0
	}
	mgr.onWPEClipboardChanged(0x444)
}
