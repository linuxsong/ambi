package ui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func actionNames(list []agent.ActionInfo) []string {
	out := make([]string, len(list))
	for i, a := range list {
		out[i] = a.Name
	}
	return out
}

func TestAppScopedActionsConcurrent(t *testing.T) {
	const workers = 4
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ping := NewAction("shared.ping", Interact)
			// Intentionally use different payload types across apps for the same name.
			var itemAny ActionCall
			var itemHandler ActionHandler
			var extra ActionDescriptor
			var hits int
			if id%2 == 0 {
				a := NewActionOf[int]("shared.item", Mutate)
				itemAny = a.With(id + 10)
				itemHandler = a.Handle(func(_ *Cx, v int) error {
					hits += v
					return nil
				})
				if id == 0 {
					extra = NewAction("app0.only", Mutate)
				}
			} else {
				a := NewActionOf[string]("shared.item", Mutate)
				itemAny = a.With(fmt.Sprintf("k%d", id))
				itemHandler = a.Handle(func(_ *Cx, _ string) error {
					hits++
					return nil
				})
			}
			_ = NewAction("unmounted.anywhere", Mutate)

			v := newView(func(cx *Cx) Element {
				return Div().ID("root").
					On(ping.Handle(func(*Cx) error { hits++; return nil })).
					On(itemHandler).
					Child(Button("go", "Go").Action(itemAny))
			})
			h := NewHeadless(v, HeadlessOptions{Hidden: true})
			defer h.Close()
			h.Run(func(a *App) {
				a.SetAgentHiddenWindowCapability(Mutate)
				if extra != nil {
					a.RegisterActions(extra)
				}
			})
			c := h.Agent()
			defer c.Close()

			res, err := c.Hello(agent.HelloParams{Client: fmt.Sprintf("w%d", id), Capabilities: []string{agent.CapMutate}})
			if err != nil {
				errs <- fmt.Errorf("worker %d hello: %w", id, err)
				return
			}
			names := actionNames(res.Actions)
			if !slices.Contains(names, "shared.ping") || !slices.Contains(names, "shared.item") {
				errs <- fmt.Errorf("worker %d missing shared actions: %v", id, names)
				return
			}
			if slices.Contains(names, "unmounted.anywhere") {
				errs <- fmt.Errorf("worker %d leaked unmounted action: %v", id, names)
				return
			}
			if id == 0 && !slices.Contains(names, "app0.only") {
				errs <- fmt.Errorf("worker 0 missing app0.only: %v", names)
				return
			}
			if id != 0 && slices.Contains(names, "app0.only") {
				errs <- fmt.Errorf("worker %d leaked app0.only: %v", id, names)
				return
			}
			if id != 0 {
				if _, err := c.Invoke(agent.InvokeParams{Action: "app0.only"}); agent.ErrorCode(err) != agent.ErrNotFound {
					errs <- fmt.Errorf("worker %d invoke app0.only: got %v, want ErrNotFound", id, err)
					return
				}
			}
			if _, err := c.Invoke(agent.InvokeParams{Action: "shared.ping"}); err != nil {
				errs <- fmt.Errorf("worker %d invoke ping: %w", id, err)
				return
			}
			arg := json.RawMessage(`7`)
			if id%2 != 0 {
				arg = json.RawMessage(`"ok"`)
			}
			if _, err := c.Invoke(agent.InvokeParams{Action: "shared.item", Arg: arg}); err != nil {
				errs <- fmt.Errorf("worker %d invoke item: %w", id, err)
				return
			}
			if len(h.Errors()) != 0 {
				errs <- fmt.Errorf("worker %d unexpected errors: %v", id, h.Errors())
				return
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestAppActionEntriesAndConflicts(t *testing.T) {
	actA := NewAction("conflict.name", Interact)
	actADup := NewActionOf[int]("conflict.name", Mutate)
	keyAct := NewAction("entry.key", Mutate)
	keyActReplacement := NewAction("entry.key_next", Mutate)
	menuAct := NewAction("entry.menu", Mutate)
	menuSubAct := NewAction("entry.menusub", Mutate)
	trayAct := NewAction("entry.tray", Mutate)
	trayNextAct := NewAction("entry.tray_next", Mutate)
	onAct := NewAction("entry.on", Interact)
	winConflict := NewActionOf[string]("conflict.name", Mutate)

	h := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
	defer h.Close()

	var tray *Tray
	wantErrCount := 0
	checkNewErrors := func(step string, wantMore int) {
		t.Helper()
		errs := h.Errors()
		wantErrCount += wantMore
		if len(errs) != wantErrCount {
			t.Fatalf("%s: errors = %d (%v), want %d", step, len(errs), errs, wantErrCount)
		}
		if wantMore > 0 && !strings.Contains(errs[len(errs)-1].Error(), "conflicting definitions") {
			t.Fatalf("%s: last error = %v, want conflict error", step, errs[len(errs)-1])
		}
	}

	h.Run(func(a *App) {
		// Nil and idempotent RegisterActions must not error.
		a.RegisterActions(nil, actA, actA)
		checkNewErrors("RegisterActions idempotent", 0)

		// Different ActionDescriptor with same name reports via error channel without panic.
		a.RegisterActions(actADup)
		checkNewErrors("RegisterActions conflict", 1)

		// App.On works for new action and updates same descriptor without error,
		// but rejects a conflicting descriptor with the same name.
		a.On(onAct.Handle(func(*Cx) error { return nil }))
		a.On(onAct.Handle(func(*Cx) error { return nil }))
		checkNewErrors("App.On same descriptor", 0)
		a.On(NewAction("entry.on", Read).Handle(func(*Cx) error { return nil }))
		checkNewErrors("App.On conflict", 1)

		// BindKeys / SetKeyBindings.
		var bindValidErr, bindConflictErr, setMenusErr, trayErr error
		if err := a.BindKeys(Key("ctrl-k", keyAct)); err != nil {
			bindValidErr = err
		}
		if err := a.BindKeys(Key("ctrl-l", NewAction("entry.key", Read))); err == nil {
			bindConflictErr = fmt.Errorf("BindKeys conflicting action succeeded")
		}
		if bindValidErr != nil {
			a.reportError(bindValidErr)
		}
		if bindConflictErr != nil {
			a.reportError(bindConflictErr)
		}
		checkNewErrors("BindKeys conflict", 1)

		// SetMenus registers and validates menu actions.
		setMenusErr = a.SetMenus(Menu{
			Title: "File",
			Items: []MenuItem{
				{Title: "Run", Action: menuAct},
				{Title: "Sub", Items: []MenuItem{{Title: "Deep", Action: menuSubAct}}},
			},
		})
		if setMenusErr != nil {
			a.reportError(setMenusErr)
		}

		// NewTray registers tray actions.
		tray, trayErr = a.NewTray(TrayOptions{
			Icon: trayIcon(),
			Menu: []MenuItem{{Title: "Tray", Action: trayAct}},
		})
		if trayErr != nil {
			a.reportError(trayErr)
		}
	})
	if tray == nil {
		t.Fatalf("NewTray setup failed: %v", h.Errors())
	}

	c := h.Agent()
	defer c.Close()
	hello, err := c.Hello(agent.HelloParams{Client: "scope", Capabilities: []string{agent.CapMutate}})
	if err != nil {
		t.Fatal(err)
	}
	got := actionNames(hello.Actions)
	for _, want := range []string{actA.Name(), onAct.Name(), keyAct.Name(), menuAct.Name(), menuSubAct.Name(), trayAct.Name()} {
		if !slices.Contains(got, want) {
			t.Fatalf("hello missing %q: %v", want, got)
		}
	}

	// Replace key bindings and tray menu: old exclusive actions disappear, new ones appear;
	// conflicting Tray.SetMenu leaves old tray menu intact.
	var setKeyErr, badTrayErr, goodTrayErr, clearMenuErr error
	h.Run(func(a *App) {
		setKeyErr = a.SetKeyBindings(Key("ctrl-j", keyActReplacement))
		if err := tray.SetMenu([]MenuItem{{Title: "Bad", Action: NewAction("conflict.name", Read)}}); err == nil {
			badTrayErr = fmt.Errorf("Tray.SetMenu conflicting action succeeded")
		}
		goodTrayErr = tray.SetMenu([]MenuItem{{Title: "Next", Action: trayNextAct}})
		clearMenuErr = a.SetMenus()
	})
	if setKeyErr != nil {
		t.Fatalf("SetKeyBindings: %v", setKeyErr)
	}
	if badTrayErr != nil {
		t.Fatal(badTrayErr)
	}
	if goodTrayErr != nil {
		t.Fatalf("Tray.SetMenu valid: %v", goodTrayErr)
	}
	if clearMenuErr != nil {
		t.Fatalf("clear SetMenus: %v", clearMenuErr)
	}
	checkNewErrors("Tray.SetMenu conflict", 1)

	hello2, err := c.Hello(agent.HelloParams{Client: "scope2", Capabilities: []string{agent.CapMutate}})
	if err != nil {
		t.Fatal(err)
	}
	got2 := actionNames(hello2.Actions)
	if !slices.Contains(got2, keyActReplacement.Name()) || !slices.Contains(got2, trayNextAct.Name()) {
		t.Fatalf("hello2 missing replacements: %v", got2)
	}
	for _, old := range []string{keyAct.Name(), menuAct.Name(), menuSubAct.Name(), trayAct.Name()} {
		if slices.Contains(got2, old) {
			t.Fatalf("hello2 kept stale action %q: %v", old, got2)
		}
	}

	// Closing the tray removes tray actions immediately.
	h.Run(func(a *App) { tray.Close() })
	hello3, err := c.Hello(agent.HelloParams{Client: "scope3", Capabilities: []string{agent.CapMutate}})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(actionNames(hello3.Actions), trayNextAct.Name()) {
		t.Fatalf("closed tray leaked %q", trayNextAct.Name())
	}

	// Mounting a conflicting action in a second window reports an error without panicking.
	h.Run(func(a *App) {
		w2 := a.OpenWindow(WindowOptions{Title: "Conflict", Hidden: true}, newView(func(*Cx) Element {
			return Div().ID("r2").Child(Button("b", "B").Action(winConflict.With("x")))
		}))
		_ = w2
	})
	h.Settle()
	checkNewErrors("cross-window conflict", 1)
}

func TestTreeMountedActionsAndWindowLifecycle(t *testing.T) {
	// Window with zero actions must leave f.mountedActions nil (zero allocations).
	emptyH := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
	emptyH.do(func() {
		if emptyH.w.presented.mountedActions != nil {
			t.Fatalf("actionless window allocated mountedActions map: %v", emptyH.w.presented.mountedActions)
		}
		if emptyH.w.app.actions != nil {
			t.Fatalf("actionless App allocated actions registry: %v", emptyH.w.app.actions)
		}
	})
	emptyH.Close()

	btnAct := NewAction("tree.btn", Interact)
	onAct := NewAction("tree.on", Mutate)
	menuAct := NewAction("tree.closedmenu", Mutate)
	menuSubAct := NewAction("tree.closedsubmenu", Mutate)
	menuRadioAct := NewActionOf[string]("tree.menuradio", Interact)
	linkAct := NewAction("tree.link", Read)
	dlgAct := NewAction("tree.dialog", Mutate)
	barAct := NewAction("tree.infobar", Interact)
	radioAct := NewActionOf[int]("tree.radiogroup", Interact)
	barMenuAct := NewAction("tree.menubar", Interact)
	hiddenAct := NewAction("tree.hidden", Mutate)
	orphanAct := NewAction("tree.orphan", Mutate)
	win2Act := NewAction("tree.win2only", Interact)

	v := newView(func(cx *Cx) Element {
		return Div().ID("root").On(onAct.Handle(func(*Cx) error { return nil })).
			Child(MenuBar()).
			Child(Button("b", "Run").Action(btnAct)).
			Child(Button("mb", "More").Menu(
				MenuItem{Title: "Closed", Action: menuAct},
				MenuItem{Title: "Nested", Items: []MenuItem{{Title: "Deep", Action: menuSubAct}}},
				MenuRadioGroup("rg", "a").Item("a", MenuItem{Title: "A"}).Action(menuRadioAct),
			)).
			Child(Rich(Span("Read me").LinkAction(linkAct)).ID("rich")).
			Child(Text("Selectable").ID("sel").Selectable()).
			Child(InfoBar("bar", InfoBarInformational).Title("Note").ButtonAction("Fix", barAct)).
			Child(RadioGroup("rgrp", 1).Action(radioAct)).
			Child(Div().ID("hide").Hidden(true).Child(Button("hb", "H").Action(hiddenAct))).
			Child(Dialog("dlg").Title("Confirm").ConfirmAction("OK", dlgAct))
	})
	h := NewHeadless(v, HeadlessOptions{Hidden: true, verifyIncremental: true})
	defer h.Close()
	var menuErr error
	h.Run(func(a *App) {
		a.SetAgentCapability(Sensitive)
		a.SetAgentHiddenWindowCapability(Sensitive)
		menuErr = a.SetMenus(Menu{Title: "App", Items: []MenuItem{{Title: "Bar", Action: barMenuAct}}})
	})
	if menuErr != nil {
		t.Fatalf("SetMenus: %v", menuErr)
	}

	c := h.Agent()
	defer c.Close()
	hello, err := c.Hello(agent.HelloParams{Client: "tree", Capabilities: []string{agent.CapSensitive}})
	if err != nil {
		t.Fatal(err)
	}
	names := actionNames(hello.Actions)
	for _, want := range []string{
		btnAct.Name(), onAct.Name(), menuAct.Name(), menuSubAct.Name(),
		menuRadioAct.Name(), linkAct.Name(), dlgAct.Name(), barAct.Name(), radioAct.Name(), barMenuAct.Name(),
	} {
		if !slices.Contains(names, want) {
			t.Fatalf("missing tree-mounted action %q in %v", want, names)
		}
	}
	for _, forbid := range []string{hiddenAct.Name(), orphanAct.Name()} {
		if slices.Contains(names, forbid) {
			t.Fatalf("unexpected non-mounted/hidden action %q in %v", forbid, names)
		}
	}
	for _, name := range names {
		if strings.HasPrefix(name, "ui.textmenu.") {
			t.Fatalf("internal builtin textmenu action %q leaked in hello: %v", name, names)
		}
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: orphanAct.Name()}); agent.ErrorCode(err) != agent.ErrNotFound {
		t.Fatalf("invoke orphan action: got %v, want ErrNotFound", err)
	}

	// Open second window with a unique mounted action, then close it.
	var win2 *Window
	win2Runs := 0
	h.Run(func(a *App) {
		a.SetQuitOnLastWindowClosed(false)
		win2 = a.OpenWindow(WindowOptions{Title: "Two", Hidden: true}, newView(func(*Cx) Element {
			return Div().ID("w2root").
				On(win2Act.Handle(func(*Cx) error { win2Runs++; return nil })).
				Child(Button("b2", "B2").Action(win2Act))
		}))
	})
	h.Settle()

	helloWithWin2, err := c.Hello(agent.HelloParams{Client: "tree2", Capabilities: []string{agent.CapMutate}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(actionNames(helloWithWin2.Actions), win2Act.Name()) {
		t.Fatalf("hello missing win2 action %q", win2Act.Name())
	}
	var win2ID string
	for _, winfo := range helloWithWin2.Windows {
		if winfo.Title == "Two" {
			win2ID = winfo.ID
			break
		}
	}
	if _, err := c.Invoke(agent.InvokeParams{Window: win2ID, Action: win2Act.Name()}); err != nil || win2Runs != 1 {
		t.Fatalf("invoke win2 action: err=%v runs=%d", err, win2Runs)
	}
	// Closing win2 removes win2Act immediately.
	h.Run(func(a *App) { win2.Close() })
	h.Settle()

	helloAfterClose, err := c.Hello(agent.HelloParams{Client: "tree3", Capabilities: []string{agent.CapMutate}})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(actionNames(helloAfterClose.Actions), win2Act.Name()) {
		t.Fatalf("closed window retained action %q: %v", win2Act.Name(), actionNames(helloAfterClose.Actions))
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: win2Act.Name()}); agent.ErrorCode(err) != agent.ErrNotFound {
		t.Fatalf("invoke closed-window action: got %v, want ErrNotFound", err)
	}
	noErrors(t, h)
}

type staticActionSubView struct {
	act  *Action
	link *Action
}

func (s *staticActionSubView) Render(cx *Cx) Element {
	return Div().ID("sub").Child(
		Button("sb", "Sub").Action(s.act),
		Rich(Span("SubLink").LinkAction(s.link)).ID("slink"),
	)
}

type forEachActionRow struct {
	key  string
	text string
	act  *Action
}

func TestIncrementalReuseMountedActions(t *testing.T) {
	t.Run("Memo and kept child View preserve mountedActions across incremental skips", func(t *testing.T) {
		memoAct := NewAction("incr.memo", Interact)
		rootAct := NewAction("incr.root", Interact)
		subAct := NewAction("incr.sub", Interact)
		subLinkAct := NewAction("incr.sublink", Interact)
		memoActive := true
		parentCount := 0
		leafCount := 0
		memoRuns := 0
		sub := &staticActionSubView{act: subAct, link: subLinkAct}
		leafView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("leaf=%d", leafCount)).ID("leaf")
		})

		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().
				On(rootAct.Handle(func(*Cx) error { return nil })).
				Child(Text(fmt.Sprintf("count=%d", parentCount)).ID("cnt")).
				Child(Embed(leafView)).
				Child(Embed(sub)).
				Child(Memo(memoActive, func(cx *Cx) Element {
					box := Div().ID("mbox").On(memoAct.Handle(func(*Cx) error { memoRuns++; return nil }))
					if memoActive {
						return box.Child(Button("mb", "MemoBtn").Action(memoAct))
					}
					return Div().ID("mbox_off")
				}))
		})
		h := NewHeadless(v, HeadlessOptions{Hidden: true, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Interact) })

		c := h.Agent()
		defer c.Close()

		// Step 1a: leaf-only update hits rebuildPath + keepView on untouched siblings.
		update(h, leafView, func() { leafCount++ })
		var pathViews int
		h.do(func() { pathViews = h.w.pathViews })
		if pathViews == 0 {
			t.Fatalf("expected pathViews > 0 on leaf update")
		}
		noErrors(t, h)
		resPath, err := c.Hello(agent.HelloParams{Client: "incr-path", Capabilities: []string{agent.CapInteract}})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{memoAct.Name(), subAct.Name(), subLinkAct.Name()} {
			if !slices.Contains(actionNames(resPath.Actions), want) {
				t.Fatalf("after rebuildPath frame missing %q in %v", want, actionNames(resPath.Actions))
			}
		}

		// Step 1b: force parent rebuild while Memo key and sub View inputs do not change.
		update(h, v, func() { parentCount++ })
		var reused int
		h.do(func() { reused = h.w.reusedViews })
		if reused == 0 {
			t.Fatalf("expected incremental reuse for untouched sub/Memo views, got reusedViews=0")
		}
		noErrors(t, h)

		res, err := c.Hello(agent.HelloParams{Client: "incr", Capabilities: []string{agent.CapInteract}})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{memoAct.Name(), subAct.Name(), subLinkAct.Name()} {
			if !slices.Contains(actionNames(res.Actions), want) {
				t.Fatalf("after kept frame missing %q in %v", want, actionNames(res.Actions))
			}
		}
		if _, err := c.Invoke(agent.InvokeParams{Action: memoAct.Name(), Target: "root/mbox"}); err != nil || memoRuns != 1 {
			t.Fatalf("invoke skipped memo action: err=%v runs=%d", err, memoRuns)
		}

		// Step 2: remove action inside Memo while kept child View stays skipped.
		update(h, v, func() { memoActive = false })
		noErrors(t, h)
		res2, err := c.Hello(agent.HelloParams{Client: "incr2", Capabilities: []string{agent.CapInteract}})
		if err != nil {
			t.Fatal(err)
		}
		names2 := actionNames(res2.Actions)
		if slices.Contains(names2, memoAct.Name()) {
			t.Fatalf("removed memo action still exposed: %v", names2)
		}
		if !slices.Contains(names2, subAct.Name()) || !slices.Contains(names2, subLinkAct.Name()) {
			t.Fatalf("kept sub actions lost on Memo toggle: %v", names2)
		}
	})

	t.Run("ForEach partial row updates and splice preserve mountedActions", func(t *testing.T) {
		rowAct := NewAction("fe.row", Interact)
		model := NewModel(func(r forEachActionRow) string { return r.key },
			forEachActionRow{key: "a", text: "alpha", act: rowAct},
			forEachActionRow{key: "b", text: "beta"},
		)
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(model, func(cx *Cx, item forEachActionRow) Element {
					d := Div().ID("item").Child(Text(item.text))
					if item.act != nil {
						d.Child(Button("act", "Act").Action(item.act))
					}
					return d
				}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Hidden: true, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Interact) })

		c := h.Agent()
		defer c.Close()

		// Mutate only row "b" (forEachRowUpdates must keep row "a"'s rowAct).
		h.do(func() { model.Set(1, forEachActionRow{key: "b", text: "beta-2"}) })
		h.Settle()
		noErrors(t, h)

		res1, err := c.Hello(agent.HelloParams{Client: "fe1", Capabilities: []string{agent.CapInteract}})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(actionNames(res1.Actions), rowAct.Name()) {
			t.Fatalf("ForEach partial update dropped untouched row action: %v", actionNames(res1.Actions))
		}

		// Splice remove row "a" (forEachSplicePath must drop rowAct cleanly).
		h.do(func() { model.Remove(0, 1) })
		h.Settle()
		noErrors(t, h)

		res2, err := c.Hello(agent.HelloParams{Client: "fe2", Capabilities: []string{agent.CapInteract}})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(actionNames(res2.Actions), rowAct.Name()) {
			t.Fatalf("ForEach splice remove leaked deleted row action: %v", actionNames(res2.Actions))
		}
	})
}

func TestActionConflictDispatchAndP2Guards(t *testing.T) {
	t.Run("P1-3 same-name conflict cannot escalate capability or cross-dispatch mismatched meta", func(t *testing.T) {
		lowAct := NewAction("priv.shared", Read)
		highAct := NewAction("priv.shared", Mutate)
		highRuns := 0

		mountLow := false
		v := newView(func(cx *Cx) Element {
			if !mountLow {
				return Div().ID("root")
			}
			return Div().ID("root").Child(Button("go", "Go").Action(lowAct))
		})
		h := NewHeadless(v, HeadlessOptions{Hidden: true})
		defer h.Close()
		h.Run(func(a *App) {
			a.SetAgentCapability(Sensitive)
			a.SetAgentHiddenWindowCapability(Sensitive)
			// App handler holds Mutate meta first.
			a.On(highAct.Handle(func(*Cx) error { highRuns++; return nil }))
		})
		// Window attempts to mount Read meta with the same name.
		update(h, v, func() { mountLow = true })
		if len(h.Errors()) == 0 {
			t.Fatal("expected conflict error when mounting Read action over App Mutate handler")
		}

		c := h.Agent()
		defer c.Close()
		helloRead, err := c.Hello(agent.HelloParams{Client: "low", Capabilities: []string{agent.CapRead}})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(actionNames(helloRead.Actions), "priv.shared") {
			t.Fatalf("Read session saw Mutate action: %v", helloRead.Actions)
		}
		if _, err := c.Invoke(agent.InvokeParams{Action: "priv.shared"}); agent.ErrorCode(err) != agent.ErrDenied {
			t.Fatalf("Read invoke escalated past App Mutate cap: err=%v, want ErrDenied", err)
		}
		// Negotiate Interact so Act passes the baseline Interact gate and reaches dispatch.
		cInter := h.Agent()
		defer cInter.Close()
		if _, err := cInter.Hello(agent.HelloParams{Client: "interact", Capabilities: []string{agent.CapInteract}}); err != nil {
			t.Fatal(err)
		}
		if _, err := cInter.Invoke(agent.InvokeParams{Action: "priv.shared"}); agent.ErrorCode(err) != agent.ErrDenied {
			t.Fatalf("Interact invoke escalated past App Mutate cap: err=%v, want ErrDenied", err)
		}
		obs, err := cInter.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		// Activating button holding mismatched lowAct meta must not invoke App highAct handler.
		if _, err := cInter.Act(agent.ActParams{Target: "root/go", Op: agent.OpActivate, Rev: obs.Rev}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("activating button with mismatched lowAct meta = %v, want ErrNotFound", err)
		}
		if highRuns != 0 {
			t.Fatalf("App Mutate handler ran %d times via mismatched Read call", highRuns)
		}

		// Same-tree conflict: both Read button and Mutate handler mounted in the same frame.
		treeLow := NewAction("tree.priv", Read)
		treeHigh := NewActionOf[int]("tree.priv", Mutate)
		treeRuns := 0
		h2 := NewHeadless(newView(func(cx *Cx) Element {
			return Div().ID("root").
				On(treeHigh.Handle(func(_ *Cx, _ int) error { treeRuns++; return nil })).
				Child(Button("b", "B").Action(treeLow))
		}), HeadlessOptions{Hidden: true})
		defer h2.Close()
		h2.Run(func(a *App) {
			a.SetAgentCapability(Sensitive)
			a.SetAgentHiddenWindowCapability(Sensitive)
		})
		if len(h2.Errors()) == 0 {
			t.Fatal("expected same-tree conflict error")
		}
		c2 := h2.Agent()
		defer c2.Close()
		helloAll, err := c2.Hello(agent.HelloParams{Client: "all", Capabilities: []string{agent.CapSensitive}})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(actionNames(helloAll.Actions), "tree.priv") {
			t.Fatalf("conflicted same-tree action leaked to hello: %v", helloAll.Actions)
		}
		if _, err := c2.Invoke(agent.InvokeParams{Action: "tree.priv"}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("invoke conflicted same-tree action = %v, want ErrNotFound", err)
		}
		obs2, err := c2.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c2.Act(agent.ActParams{Target: "root/b", Op: agent.OpActivate, Rev: obs2.Rev}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("activating button with conflicted low meta = %v, want ErrNotFound", err)
		}
		if treeRuns != 0 {
			t.Fatalf("conflicted Mutate handler ran %d times", treeRuns)
		}
	})

	t.Run("P1-4 incremental rebuild with conflicting sibling views matches full rebuild", func(t *testing.T) {
		a1 := NewAction("dup.view", Read)
		a2 := NewAction("dup.view", Mutate)
		cur1 := a1
		tick := 0
		runs := 0
		sub1 := newView(func(cx *Cx) Element {
			return Div().ID("sub1").Child(Button("b1", fmt.Sprintf("B1-%d", tick)).Action(cur1))
		})
		sub2 := newView(func(cx *Cx) Element {
			return Div().ID("sub2").
				On(a2.Handle(func(*Cx) error { runs++; return nil })).
				Child(Button("b2", "B2").Action(a2))
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Row().Child(Embed(sub1)).Child(Embed(sub2))
		})

		h := NewHeadless(root, HeadlessOptions{Hidden: true, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Mutate) })
		// Frame 2: only sub1 rebuilds (restores sub2 first, then builds sub1 -> must match full build).
		update(h, sub1, func() { tick++ })
		var pathViews int
		h.do(func() { pathViews = h.w.pathViews })
		if pathViews == 0 {
			t.Fatalf("expected pathViews > 0 on sub1 partial update")
		}

		c := h.Agent()
		defer c.Close()
		res, err := c.Hello(agent.HelloParams{Client: "p14", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(actionNames(res.Actions), "dup.view") {
			t.Fatalf("conflicted dup.view leaked into hello during incremental rebuild: %v", res.Actions)
		}
		if _, err := c.Invoke(agent.InvokeParams{Target: "root/sub2/b2", Action: "dup.view"}); agent.ErrorCode(err) != agent.ErrNotFound || runs != 0 {
			t.Fatalf("invoke conflicted dup.view: err=%v runs=%d", err, runs)
		}

		// Resolving the conflict on sub1 restores dup.view cleanly in App.actions.
		update(h, sub1, func() { cur1 = a2; tick++ })
		res2, err := c.Hello(agent.HelloParams{Client: "p14b", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(actionNames(res2.Actions), "dup.view") {
			t.Fatalf("resolved dup.view missing from hello: %v", res2.Actions)
		}
		if _, err := c.Invoke(agent.InvokeParams{Target: "root/sub2/b2", Action: "dup.view"}); err != nil || runs != 1 {
			t.Fatalf("invoke resolved dup.view: err=%v runs=%d", err, runs)
		}
	})

	t.Run("P2 typed-nil Name, dead Button.Menu Action, submenu parent Action, and zero-action App", func(t *testing.T) {
		var nilAct *Action
		var nilOf *ActionOf[int]
		if got := nilAct.Name(); got != "" {
			t.Fatalf("(*Action)(nil).Name() = %q, want empty", got)
		}
		if got := nilOf.Name(); got != "" {
			t.Fatalf("(*ActionOf[int])(nil).Name() = %q, want empty", got)
		}
		if got := (&Action{}).Name(); got != "" {
			t.Fatalf("(&Action{}).Name() = %q, want empty", got)
		}
		if got := (&ActionOf[int]{}).Name(); got != "" {
			t.Fatalf("(&ActionOf[int]{}).Name() = %q, want empty", got)
		}

		deadBtnAct := NewAction("p2.dead_btn", Mutate)
		menuLeafAct := NewAction("p2.menu_leaf", Interact)
		deadPopSubParent := NewAction("p2.dead_pop_sub_parent", Mutate)
		popSubLeaf := NewAction("p2.pop_sub_leaf", Interact)
		deadBarSubParent := NewAction("p2.dead_bar_sub_parent", Mutate)
		barSubLeaf := NewAction("p2.bar_sub_leaf", Interact)

		h := NewHeadless(newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Button("mb", "MenuBtn").Action(deadBtnAct).Menu(
					MenuItem{Title: "Leaf", Action: menuLeafAct},
					MenuItem{Title: "Parent", Action: deadPopSubParent, Items: []MenuItem{
						{Title: "SubLeaf", Action: popSubLeaf},
					}},
				),
			)
		}), HeadlessOptions{Hidden: true, verifyIncremental: true})
		defer h.Close()

		var setMenuErr error
		h.Run(func(a *App) {
			a.RegisterActions(nil)
			setMenuErr = a.SetMenus(Menu{
				Title: "M",
				Items: []MenuItem{{
					Title:  "Sub",
					Action: deadBarSubParent,
					Items:  []MenuItem{{Title: "BarLeaf", Action: barSubLeaf}},
				}},
			})
		})
		if setMenuErr != nil {
			t.Fatalf("SetMenus: %v", setMenuErr)
		}
		noErrors(t, h)

		c := h.Agent()
		defer c.Close()
		res, err := c.Hello(agent.HelloParams{Client: "p2", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		names := actionNames(res.Actions)
		for _, want := range []string{menuLeafAct.Name(), popSubLeaf.Name(), barSubLeaf.Name()} {
			if !slices.Contains(names, want) {
				t.Fatalf("missing valid menu leaf action %q in %v", want, names)
			}
		}
		for _, forbid := range []string{deadBtnAct.Name(), deadPopSubParent.Name(), deadBarSubParent.Name()} {
			if slices.Contains(names, forbid) {
				t.Fatalf("dead action %q leaked to hello: %v", forbid, names)
			}
			if _, err := c.Invoke(agent.InvokeParams{Action: forbid}); agent.ErrorCode(err) != agent.ErrNotFound {
				t.Fatalf("invoke dead action %q = %v, want ErrNotFound", forbid, err)
			}
		}

		// An App with zero actions (even after empty RegisterActions/BindKeys/SetMenus) keeps actions == nil.
		emptyH := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer emptyH.Close()
		emptyH.Run(func(a *App) {
			a.RegisterActions(nil)
			_ = a.BindKeys()
			_ = a.SetMenus(Menu{Title: "Empty", Items: []MenuItem{{Title: "NoAct"}}})
		})
		emptyH.do(func() {
			if emptyH.w.presented.mountedActions != nil {
				t.Fatalf("empty window mountedActions = %v, want nil", emptyH.w.presented.mountedActions)
			}
			if emptyH.w.app.actions != nil {
				t.Fatalf("empty app actions registry = %v, want nil", emptyH.w.app.actions)
			}
		})
	})
}

func TestR2ActionRegistryEdgeCases(t *testing.T) {
	t.Run("P1-3 window action auto-recovers once conflicting binding is cleared without rebuild", func(t *testing.T) {
		actBind := NewAction("recover.act", Read)
		actWin := NewAction("recover.act", Mutate)
		winRuns := 0

		h := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer h.Close()
		h.Run(func(a *App) {
			a.SetQuitOnLastWindowClosed(false)
			a.SetAgentCapability(Mutate)
			a.SetAgentHiddenWindowCapability(Mutate)
			if err := a.BindKeys(Key("ctrl-k", actBind)); err != nil {
				t.Fatalf("BindKeys: %v", err)
			}
		})

		var win2 *Window
		h.Run(func(a *App) {
			win2 = a.OpenWindow(WindowOptions{Title: "W2", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w2root").
					On(actWin.Handle(func(*Cx) error { winRuns++; return nil })).
					Child(Button("b", "B").Action(actWin))
			}))
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected conflict error when window mounts actWin over binding actBind")
		}

		// Clear key bindings WITHOUT rebuilding win2: win2's actWin must recover immediately.
		var clearErr error
		h.Run(func(a *App) { clearErr = a.SetKeyBindings() })
		if clearErr != nil {
			t.Fatalf("SetKeyBindings clear: %v", clearErr)
		}

		c := h.Agent()
		defer c.Close()
		hello, err := c.Hello(agent.HelloParams{Client: "recover", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(actionNames(hello.Actions), "recover.act") {
			t.Fatalf("recover.act missing after clearing conflicting binding: %v", hello.Actions)
		}
		var capFound string
		for _, a := range hello.Actions {
			if a.Name == "recover.act" {
				capFound = a.Capability
			}
		}
		if capFound != agent.CapMutate {
			t.Fatalf("recover.act capability = %q, want %q", capFound, agent.CapMutate)
		}
		if _, err := c.Invoke(agent.InvokeParams{Window: win2.ID(), Action: "recover.act"}); err != nil || winRuns != 1 {
			t.Fatalf("invoke recovered window action: err=%v runs=%d", err, winRuns)
		}

		// Cross-window recovery: win3 mounts conflicting actWin3 over win2's actWin; closing win2 reveals actWin3 without rebuild.
		actWin3 := NewAction("recover.act", Read)
		win3Runs := 0
		var win3 *Window
		h.Run(func(a *App) {
			win3 = a.OpenWindow(WindowOptions{Title: "W3", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w3root").
					On(actWin3.Handle(func(*Cx) error { win3Runs++; return nil })).
					Child(Button("b3", "B3").Action(actWin3))
			}))
		})
		h.Settle()
		h.Run(func(*App) { win2.Close() })
		h.Settle()

		hello2, err := c.Hello(agent.HelloParams{Client: "recover2", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		capFound = ""
		for _, a := range hello2.Actions {
			if a.Name == "recover.act" {
				capFound = a.Capability
			}
		}
		if capFound != agent.CapRead {
			t.Fatalf("recover.act after closing win2 = %q, want %q", capFound, agent.CapRead)
		}
		if _, err := c.Invoke(agent.InvokeParams{Window: win3.ID(), Action: "recover.act"}); err != nil || win3Runs != 1 {
			t.Fatalf("invoke win3 recovered action: err=%v runs=%d", err, win3Runs)
		}
	})

	t.Run("P1-4 closed Tray.SetMenu is a no-op and never registers actions", func(t *testing.T) {
		ghostAct := NewAction("tray.closed.ghost", Mutate)
		h := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer h.Close()

		var tray *Tray
		var newErr, afterErr error
		h.Run(func(a *App) {
			tray, newErr = a.NewTray(TrayOptions{Icon: trayIcon()})
			if newErr == nil && tray != nil {
				tray.Close()
				afterErr = tray.SetMenu([]MenuItem{{Title: "Ghost", Action: ghostAct}})
			}
		})
		if newErr != nil || afterErr != nil {
			t.Fatalf("tray errors: new=%v setAfterClose=%v", newErr, afterErr)
		}
		noErrors(t, h)

		c := h.Agent()
		defer c.Close()
		hello, err := c.Hello(agent.HelloParams{Client: "tray_closed", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(actionNames(hello.Actions), ghostAct.Name()) {
			t.Fatalf("closed tray leaked action %q: %v", ghostAct.Name(), hello.Actions)
		}
		if _, err := c.Invoke(agent.InvokeParams{Action: ghostAct.Name()}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("invoke closed tray ghost action = %v, want ErrNotFound", err)
		}
	})

	t.Run("P1-5 window closed synchronously inside OnError never writes back frame actions", func(t *testing.T) {
		// Case A: f.reportErrs triggers OnError which closes the window -> safeAct must not leak.
		safeA := NewAction("onerror.safe_a", Interact)
		dup1 := NewAction("onerror.dup", Interact)
		dup2 := NewAction("onerror.dup", Mutate)

		h1 := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer h1.Close()
		var w1 *Window
		closed1 := false
		h1.Run(func(a *App) {
			a.SetQuitOnLastWindowClosed(false)
			a.OnError(func(error) {
				if w1 != nil {
					closed1 = true
					w1.Close()
				}
			})
			w1 = a.OpenWindow(WindowOptions{Title: "CloseOnBuildErr", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("r").
					Child(Button("s", "Safe").Action(safeA)).
					Child(Button("d1", "D1").Action(dup1)).
					Child(Button("d2", "D2").Action(dup2))
			}))
		})
		h1.Settle()
		if !closed1 {
			t.Fatal("OnError did not fire to close w1 during Case A")
		}

		c1 := h1.Agent()
		defer c1.Close()
		hello1, err := c1.Hello(agent.HelloParams{Client: "p15a", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(actionNames(hello1.Actions), safeA.Name()) {
			t.Fatalf("closed window wrote back safeA via reportErrs OnError: %v", hello1.Actions)
		}

		// Case B: syncWindowActions conflict triggers OnError which closes the window -> sibling safeB must not leak.
		appConflict := NewAction("onerror.cross", Read)
		winConflict := NewAction("onerror.cross", Mutate)
		safeB := NewAction("onerror.safe_b", Interact)

		h2 := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer h2.Close()
		var w2 *Window
		closed2 := false
		h2.Run(func(a *App) {
			a.SetQuitOnLastWindowClosed(false)
			_ = a.BindKeys(Key("ctrl-m", appConflict))
			a.OnError(func(error) {
				if w2 != nil {
					closed2 = true
					w2.Close()
				}
			})
			w2 = a.OpenWindow(WindowOptions{Title: "CloseOnSyncErr", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("r2").
					Child(Button("sb", "SafeB").Action(safeB)).
					Child(Button("wc", "WC").Action(winConflict))
			}))
		})
		h2.Settle()
		if !closed2 {
			t.Fatal("OnError did not fire to close w2 during Case B")
		}

		c2 := h2.Agent()
		defer c2.Close()
		hello2, err := c2.Hello(agent.HelloParams{Client: "p15b", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(actionNames(hello2.Actions), safeB.Name()) {
			t.Fatalf("closed window wrote back safeB via syncWindowActions OnError: %v", hello2.Actions)
		}
	})

	t.Run("P2 modal containing same-name different-descriptor action still blocks outer handler", func(t *testing.T) {
		outerAct := NewAction("modal.same_name", Mutate)
		modalOtherAct := NewAction("modal.same_name", Interact)
		outerRuns := 0

		h := NewHeadless(newView(func(*Cx) Element {
			return Div().ID("root").
				On(outerAct.Handle(func(*Cx) error { outerRuns++; return nil })).
				Child(Div().ID("dlg").Modal().Child(
					Button("mb", "ModalBtn").Action(modalOtherAct),
				))
		}), HeadlessOptions{Hidden: true})
		defer h.Close()

		var dispatchErr error
		h.do(func() {
			dispatchErr = h.w.dispatchMenuItem(outerAct)
		})
		if dispatchErr == nil || !strings.Contains(dispatchErr.Error(), "modal dialog") {
			t.Fatalf("expected modal block error for mismatched descriptor inside modal, got %v", dispatchErr)
		}
		if outerRuns != 0 {
			t.Fatalf("outer handler ran %d times despite modal holding mismatched descriptor", outerRuns)
		}
	})
}

func TestD3212ActionRegistryAndRefHandoff(t *testing.T) {
	t.Run("A to A rebind preserves sequence order and updates handlers without spurious errors", func(t *testing.T) {
		actA := NewAction("rebind.act", Read)
		actB := NewAction("rebind.act", Mutate)
		tick := 0
		var w1Runs, appRuns int

		h := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer h.Close()
		h.Run(func(a *App) {
			a.SetQuitOnLastWindowClosed(false)
			a.SetAgentCapability(Mutate)
			a.SetAgentHiddenWindowCapability(Mutate)
		})

		v1 := newView(func(*Cx) Element {
			return Div().ID("w1").
				On(actA.Handle(func(*Cx) error { w1Runs++; return nil })).
				Child(Button("b1", fmt.Sprintf("B1-%d", tick)).Action(actA))
		})
		var w1, w2 *Window
		h.Run(func(a *App) {
			w1 = a.OpenWindow(WindowOptions{Title: "W1", Hidden: true}, v1)
			w2 = a.OpenWindow(WindowOptions{Title: "W2", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w2").Child(Button("b2", "B2").Action(actB))
			}))
		})
		h.Settle()
		errBefore := len(h.Errors())
		if errBefore == 0 {
			t.Fatal("expected initial conflict between W1(A) and W2(B)")
		}

		// Rebuild W1 still mounting A (A -> A): must preserve W1's earlier sequence and add no new error.
		var genBefore, genAfter uint64
		h.do(func() {
			genBefore = w1.rt.presented.gen
			tick++
			w1.rt.invalidate(v1)
		})
		h.Settle()
		h.do(func() { genAfter = w1.rt.presented.gen })
		if genAfter <= genBefore {
			t.Fatalf("W1 did not rebuild on A->A test: genBefore=%d genAfter=%d", genBefore, genAfter)
		}
		if len(h.Errors()) != errBefore {
			t.Fatalf("W1 A->A rebuild produced extra conflict error: %v", h.Errors()[errBefore:])
		}
		c := h.Agent()
		defer c.Close()
		hello, err := c.Hello(agent.HelloParams{Client: "aa", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		var capStr string
		for _, act := range hello.Actions {
			if act.Name == "rebind.act" {
				capStr = act.Capability
			}
		}
		if capStr != agent.CapRead {
			t.Fatalf("after W1 A->A rebuild, capability = %q, want Read (W2 must not overtake)", capStr)
		}
		if _, err := c.Invoke(agent.InvokeParams{Window: w1.ID(), Action: "rebind.act"}); err != nil || w1Runs != 1 {
			t.Fatalf("invoke W1 A->A: err=%v runs=%d", err, w1Runs)
		}
		h.Run(func(*App) {
			w1.Close()
			w2.Close()
		})
		h.Settle()

		// App-level A -> A rebind across BindKeys/SetKeyBindings, SetMenus, Tray.SetMenu, and App.On.
		appA := NewAction("app.rebind", Read)
		var tray *Tray
		errBefore = len(h.Errors())
		h.Run(func(a *App) {
			a.On(appA.Handle(func(*Cx) error { appRuns += 1; return nil }))
			a.On(appA.Handle(func(*Cx) error { appRuns += 10; return nil }))
			if err := a.BindKeys(Key("ctrl-1", appA)); err != nil {
				t.Fatalf("BindKeys initial: %v", err)
			}
			if err := a.SetKeyBindings(Key("ctrl-2", appA)); err != nil {
				t.Fatalf("SetKeyBindings A->A: %v", err)
			}
			if err := a.SetMenus(Menu{Title: "File", Items: []MenuItem{{Title: "First", Action: appA}}}); err != nil {
				t.Fatalf("SetMenus initial: %v", err)
			}
			if err := a.SetMenus(Menu{Title: "File", Items: []MenuItem{{Title: "Second", Action: appA}}}); err != nil {
				t.Fatalf("SetMenus A->A: %v", err)
			}
			var terr error
			tray, terr = a.NewTray(TrayOptions{Icon: trayIcon(), Menu: []MenuItem{{Title: "T1", Action: appA}}})
			if terr != nil {
				t.Fatalf("NewTray initial: %v", terr)
			}
			if err := tray.SetMenu([]MenuItem{{Title: "T2", Action: appA}}); err != nil {
				t.Fatalf("Tray.SetMenu A->A: %v", err)
			}
		})
		defer h.Run(func(*App) {
			if tray != nil {
				tray.Close()
			}
		})
		if len(h.Errors()) != errBefore {
			t.Fatalf("App-level A->A rebind errors: %v", h.Errors()[errBefore:])
		}
		if _, err := c.Invoke(agent.InvokeParams{Action: "app.rebind"}); err != nil || appRuns != 10 {
			t.Fatalf("App.On A->A handler update: err=%v runs=%d", err, appRuns)
		}
	})

	t.Run("W1_A and W2_A to W1_B keeps W2_A active then promotes W1_B on W2 close", func(t *testing.T) {
		actA := NewAction("swap.act", Read)
		actB := NewAction("swap.act", Mutate)
		w1UseB := false
		var w1BRuns, w2ARuns int

		h := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer h.Close()
		h.Run(func(a *App) {
			a.SetQuitOnLastWindowClosed(false)
			a.SetAgentCapability(Mutate)
			a.SetAgentHiddenWindowCapability(Mutate)
		})

		v1 := newView(func(*Cx) Element {
			if w1UseB {
				return Div().ID("w1").
					On(actB.Handle(func(*Cx) error { w1BRuns++; return nil })).
					Child(Button("b", "B").Action(actB))
			}
			return Div().ID("w1").Child(Button("a", "A").Action(actA))
		})
		var w1, w2 *Window
		h.Run(func(a *App) {
			w1 = a.OpenWindow(WindowOptions{Title: "W1", Hidden: true}, v1)
			w2 = a.OpenWindow(WindowOptions{Title: "W2", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w2").
					On(actA.Handle(func(*Cx) error { w2ARuns++; return nil })).
					Child(Button("a2", "A2").Action(actA))
			}))
		})
		h.Settle()
		noErrors(t, h)

		// W1 switches from A -> B while W2 still holds A: conflict error, W2(A) remains active.
		h.do(func() {
			w1UseB = true
			w1.rt.invalidate(v1)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected conflict when W1 switches A -> B while W2 still holds A")
		}
		c := h.Agent()
		defer c.Close()
		hello1, err := c.Hello(agent.HelloParams{Client: "swap1", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		var capStr string
		for _, act := range hello1.Actions {
			if act.Name == "swap.act" {
				capStr = act.Capability
			}
		}
		if capStr != agent.CapRead {
			t.Fatalf("after W1 A->B while W2 holds A, capability = %q, want Read", capStr)
		}
		if _, err := c.Invoke(agent.InvokeParams{Window: w2.ID(), Action: "swap.act"}); err != nil || w2ARuns != 1 {
			t.Fatalf("invoke W2(A): err=%v runs=%d", err, w2ARuns)
		}
		// Closing W2 promotes W1(B) without rebuilding W1.
		h.Run(func(*App) { w2.Close() })
		h.Settle()
		hello2, err := c.Hello(agent.HelloParams{Client: "swap2", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		capStr = ""
		for _, act := range hello2.Actions {
			if act.Name == "swap.act" {
				capStr = act.Capability
			}
		}
		if capStr != agent.CapMutate {
			t.Fatalf("after W2 close, promoted capability = %q, want Mutate", capStr)
		}
		if _, err := c.Invoke(agent.InvokeParams{Window: w1.ID(), Action: "swap.act"}); err != nil || w1BRuns != 1 {
			t.Fatalf("invoke promoted W1(B): err=%v runs=%d", err, w1BRuns)
		}
	})

	t.Run("multiple windows with same identity preserve candidate order on promotion", func(t *testing.T) {
		actA := NewAction("promo.act", Read)
		actB := NewAction("promo.act", Mutate)
		var w2Runs, w3Runs int

		// Case 1: W1(A), W2(A), W3(B). Closing W1 keeps W2(A) ahead of W3(B); closing W2 promotes W3(B).
		h := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer h.Close()
		h.Run(func(a *App) {
			a.SetQuitOnLastWindowClosed(false)
			a.SetAgentCapability(Mutate)
			a.SetAgentHiddenWindowCapability(Mutate)
		})
		var w1, w2, w3 *Window
		h.Run(func(a *App) {
			w1 = a.OpenWindow(WindowOptions{Title: "W1", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w1").Child(Button("b", "B").Action(actA))
			}))
			w2 = a.OpenWindow(WindowOptions{Title: "W2", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w2").
					On(actA.Handle(func(*Cx) error { w2Runs++; return nil })).
					Child(Button("b", "B").Action(actA))
			}))
			w3 = a.OpenWindow(WindowOptions{Title: "W3", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w3").
					On(actB.Handle(func(*Cx) error { w3Runs++; return nil })).
					Child(Button("b", "B").Action(actB))
			}))
		})
		h.Settle()

		c := h.Agent()
		defer c.Close()
		capOf := func(client string) string {
			res, err := c.Hello(agent.HelloParams{Client: client, Capabilities: []string{agent.CapMutate}})
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range res.Actions {
				if a.Name == "promo.act" {
					return a.Capability
				}
			}
			return ""
		}

		h.Run(func(*App) { w1.Close() })
		h.Settle()
		if got := capOf("c1"); got != agent.CapRead {
			t.Fatalf("after closing W1(A), capability = %q, want Read from remaining W2(A)", got)
		}
		if _, err := c.Invoke(agent.InvokeParams{Window: w2.ID(), Action: "promo.act"}); err != nil || w2Runs != 1 {
			t.Fatalf("invoke W2(A): err=%v runs=%d", err, w2Runs)
		}

		h.Run(func(*App) { w2.Close() })
		h.Settle()
		if got := capOf("c2"); got != agent.CapMutate {
			t.Fatalf("after closing W2(A), capability = %q, want Mutate from W3(B)", got)
		}
		if _, err := c.Invoke(agent.InvokeParams{Window: w3.ID(), Action: "promo.act"}); err != nil || w3Runs != 1 {
			t.Fatalf("invoke promoted W3(B): err=%v runs=%d", err, w3Runs)
		}

		// Case 2: W4(B), W5(A), W6(A). Closing W4 promotes A; closing W5 keeps A via W6.
		h.Run(func(*App) { w3.Close() })
		var w4, w5, w6 *Window
		var w5Runs, w6Runs int
		h.Run(func(a *App) {
			w4 = a.OpenWindow(WindowOptions{Title: "W4", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w4").Child(Button("b", "B").Action(actB))
			}))
			w5 = a.OpenWindow(WindowOptions{Title: "W5", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w5").
					On(actA.Handle(func(*Cx) error { w5Runs++; return nil })).
					Child(Button("b", "B").Action(actA))
			}))
			w6 = a.OpenWindow(WindowOptions{Title: "W6", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w6").
					On(actA.Handle(func(*Cx) error { w6Runs++; return nil })).
					Child(Button("b", "B").Action(actA))
			}))
		})
		h.Settle()
		h.Run(func(*App) { w4.Close() })
		h.Settle()
		if got := capOf("c3"); got != agent.CapRead {
			t.Fatalf("after closing W4(B), capability = %q, want Read", got)
		}
		if _, err := c.Invoke(agent.InvokeParams{Window: w5.ID(), Action: "promo.act"}); err != nil || w5Runs != 1 {
			t.Fatalf("invoke W5(A): err=%v runs=%d", err, w5Runs)
		}
		h.Run(func(*App) { w5.Close() })
		h.Settle()
		if got := capOf("c4"); got != agent.CapRead {
			t.Fatalf("after closing W5(A), W6(A) capability = %q, want Read", got)
		}
		if _, err := c.Invoke(agent.InvokeParams{Window: w6.ID(), Action: "promo.act"}); err != nil || w6Runs != 1 {
			t.Fatalf("invoke W6(A): err=%v runs=%d", err, w6Runs)
		}
	})

	t.Run("multiple distinct identities conflict masking", func(t *testing.T) {
		actA := NewAction("mask.act", Read)
		actB := NewAction("mask.act", Interact)
		actC := NewAction("mask.act", Mutate)
		mode := 0 // 0: A only, 1: A+B+C conflicted, 2: C only
		cRuns := 0

		v := newView(func(*Cx) Element {
			switch mode {
			case 0:
				return Div().ID("root").Child(Button("a", "A").Action(actA))
			case 1:
				return Div().ID("root").
					Child(Button("a", "A").Action(actA)).
					Child(Button("b", "B").Action(actB)).
					Child(Button("c", "C").Action(actC))
			default:
				return Div().ID("root").
					On(actC.Handle(func(*Cx) error { cRuns++; return nil })).
					Child(Button("c", "C").Action(actC))
			}
		})
		h := NewHeadless(v, HeadlessOptions{Hidden: true, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Mutate) })
		c := h.Agent()
		defer c.Close()

		// Frame 2: A+B+C in same frame masks all descriptors completely.
		update(h, v, func() { mode = 1 })
		if len(h.Errors()) == 0 {
			t.Fatal("expected conflict errors for A+B+C in same frame")
		}
		hello, err := c.Hello(agent.HelloParams{Client: "mask", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(actionNames(hello.Actions), "mask.act") {
			t.Fatalf("conflicted multi-identity action leaked to hello: %v", hello.Actions)
		}
		if _, err := c.Invoke(agent.InvokeParams{Action: "mask.act"}); agent.ErrorCode(err) != agent.ErrNotFound {
			t.Fatalf("invoke masked action = %v, want ErrNotFound", err)
		}

		// Frame 3: resolve down to C only -> unmasks C.
		update(h, v, func() { mode = 2 })
		hello2, err := c.Hello(agent.HelloParams{Client: "unmask", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(actionNames(hello2.Actions), "mask.act") {
			t.Fatalf("resolved action C missing from hello: %v", hello2.Actions)
		}
		if _, err := c.Invoke(agent.InvokeParams{Action: "mask.act"}); err != nil || cRuns != 1 {
			t.Fatalf("invoke unmasked C: err=%v runs=%d", err, cRuns)
		}

		// Batch distinct identity rejection in RegisterActions and BindKeys.
		regA := NewAction("batch.reg", Read)
		regB := NewAction("batch.reg", Interact)
		regC := NewAction("batch.reg", Mutate)
		bindA := NewAction("batch.bind", Read)
		bindB := NewAction("batch.bind", Interact)
		var bindErr error
		h.Run(func(a *App) {
			a.RegisterActions(regA, regB, regC)
			bindErr = a.BindKeys(Key("ctrl-7", bindA), Key("ctrl-8", bindB))
		})
		if bindErr == nil {
			t.Fatal("expected conflict error from BindKeys with distinct descriptors")
		}
		hello3, err := c.Hello(agent.HelloParams{Client: "batch", Capabilities: []string{agent.CapMutate}})
		if err != nil {
			t.Fatal(err)
		}
		caps := map[string]string{}
		for _, act := range hello3.Actions {
			caps[act.Name] = act.Capability
		}
		if caps["batch.reg"] != agent.CapRead || caps["batch.bind"] != agent.CapRead {
			t.Fatalf("unexpected batch caps = %v, want Read for both", caps)
		}
	})

	t.Run("OnError reentrancy across Tray, BindKeys, RegisterActions, and commit", func(t *testing.T) {
		// Subcase A: Tray.Close strips both Tray and TrayPanel actions BEFORE OnOpenChange(false) runs.
		trayAct := NewAction("reenter.tray", Mutate)
		panelAct := NewAction("reenter.panel", Interact)
		var leakedInCallback []string
		var appRef *App
		var tray *Tray
		h := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer h.Close()
		h.Run(func(a *App) {
			appRef = a
			a.SetQuitOnLastWindowClosed(false)
			a.SetAgentCapability(Mutate)
			a.SetAgentHiddenWindowCapability(Mutate)
			var err error
			tray, err = a.NewTray(TrayOptions{
				Icon: trayIcon(),
				Menu: []MenuItem{{Title: "T", Action: trayAct}},
				Panel: &TrayPanelOptions{
					Root: newView(func(*Cx) Element {
						return Div().ID("tp").Child(Button("p", "P").Action(panelAct))
					}),
					OnOpenChange: func(open bool) {
						if !open {
							for _, info := range appRef.actionsUpTo(Sensitive) {
								if info.Name == trayAct.Name() || info.Name == panelAct.Name() {
									leakedInCallback = append(leakedInCallback, info.Name)
								}
							}
						}
					},
				},
			})
			if err != nil {
				t.Fatalf("NewTray: %v", err)
			}
			tray.OpenPanel()
		})
		h.Settle()
		h.Run(func(*App) { tray.Close() })
		if len(leakedInCallback) != 0 {
			t.Fatalf("tray actions still visible during OnOpenChange(false) on Close: %v", leakedInCallback)
		}

		// Subcase B: SetKeyBindings OnError reentrantly calling SetKeyBindings is not overwritten on return.
		kGood := NewAction("reenter.k_good", Interact)
		kOver := NewAction("reenter.k_over", Interact)
		reentered := false
		h2 := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer h2.Close()
		h2.Run(func(a *App) {
			a.SetQuitOnLastWindowClosed(false)
			a.OnError(func(error) {
				if !reentered {
					reentered = true
					if err := a.SetKeyBindings(Key("ctrl-3", kOver)); err != nil {
						t.Fatalf("reentrant SetKeyBindings: %v", err)
					}
				}
			})
			_ = a.SetKeyBindings(Key("not-a-valid-key", kGood), Key("ctrl-2", kGood))
		})
		if !reentered {
			t.Fatal("OnError did not fire for invalid binding")
		}
		c2 := h2.Agent()
		defer c2.Close()
		hello2, err := c2.Hello(agent.HelloParams{Client: "rk", Capabilities: []string{agent.CapInteract}})
		if err != nil {
			t.Fatal(err)
		}
		names2 := actionNames(hello2.Actions)
		if slices.Contains(names2, kGood.Name()) || !slices.Contains(names2, kOver.Name()) {
			t.Fatalf("outer SetKeyBindings clobbered reentrant bindings: got %v, want [%s]", names2, kOver.Name())
		}

		// Subcase C: RegisterActions OnError sees committed action and reentrant RegisterActions persists.
		r1 := NewAction("reenter.reg1", Read)
		r1Conflict := NewAction("reenter.reg1", Mutate)
		rExtra := NewAction("reenter.reg_extra", Interact)
		sawCommitted := false
		h2.Run(func(a *App) {
			a.OnError(func(error) {
				if a.lookupAction(r1.Name()) != nil {
					sawCommitted = true
				}
				a.RegisterActions(rExtra)
			})
			a.RegisterActions(r1, r1Conflict)
		})
		if !sawCommitted {
			t.Fatal("RegisterActions reported error before committing valid descriptors")
		}
		hello3, err := c2.Hello(agent.HelloParams{Client: "rr", Capabilities: []string{agent.CapInteract}})
		if err != nil {
			t.Fatal(err)
		}
		names3 := actionNames(hello3.Actions)
		if !slices.Contains(names3, r1.Name()) || !slices.Contains(names3, rExtra.Name()) {
			t.Fatalf("missing committed/reentrant RegisterActions: %v", names3)
		}
	})

	t.Run("commitRefs sync close unpublishes removed Ref a and newly mounted Ref b", func(t *testing.T) {
		triggers := []string{"same-frame action conflict", "cross-source action conflict", "ref focus error"}
		for _, trig := range triggers {
			t.Run(trig, func(t *testing.T) {
				var refA, refB Ref
				showB := false
				closedInOnError := false
				var capturedErr string

				appBind := NewAction("ref.cross", Read)
				winConflict := NewAction("ref.cross", Mutate)
				dup1 := NewAction("ref.dup", Interact)
				dup2 := NewAction("ref.dup", Mutate)
				safeWinAct := NewAction("ref.safe", Interact)

				h := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
				defer h.Close()
				var targetWin *Window
				h.Run(func(a *App) {
					a.SetQuitOnLastWindowClosed(false)
					a.SetAgentCapability(Mutate)
					a.SetAgentHiddenWindowCapability(Mutate)
					if trig == "cross-source action conflict" {
						if err := a.BindKeys(Key("ctrl-9", appBind)); err != nil {
							t.Fatalf("BindKeys: %v", err)
						}
					}
					v := newView(func(cx *Cx) Element {
						root := Div().ID("root").Column().
							Child(Button("go", "Go").OnClick(func(cx *Cx) {
								showB = true
								if trig == "ref focus error" {
									refA.Focus(cx)
								}
							}))
						if !showB {
							return root.Child(TextField("elA", "").Ref(&refA))
						}
						root.Child(TextField("elB", "").Ref(&refB)).
							Child(Button("safe", "Safe").Action(safeWinAct))
						switch trig {
						case "same-frame action conflict":
							root.Child(Button("d1", "D1").Action(dup1)).
								Child(Button("d2", "D2").Action(dup2))
						case "cross-source action conflict":
							root.Child(Button("wc", "WC").Action(winConflict))
						}
						return root
					})
					targetWin = a.OpenWindow(WindowOptions{Title: trig, Hidden: true}, v)
				})
				h.Settle()
				if refA.ID() != "root/elA" || refB.ID() != "" {
					t.Fatalf("initial Ref IDs: a=%q b=%q", refA.ID(), refB.ID())
				}

				c := h.Agent()
				defer c.Close()
				if _, err := c.Hello(agent.HelloParams{Client: "refs", Capabilities: []string{agent.CapMutate}}); err != nil {
					t.Fatal(err)
				}
				obs, err := c.Observe(agent.ObserveParams{Window: targetWin.ID()})
				if err != nil {
					t.Fatal(err)
				}

				h.Run(func(a *App) {
					a.OnError(func(err error) {
						capturedErr = err.Error()
						if targetWin != nil {
							closedInOnError = true
							targetWin.Close()
						}
					})
				})
				if _, err := c.Act(agent.ActParams{Window: targetWin.ID(), Target: "root/go", Op: agent.OpActivate, Rev: obs.Rev}); err != nil {
					t.Fatalf("activate root/go: %v", err)
				}
				h.Settle()

				if !closedInOnError {
					t.Fatalf("OnError did not fire to synchronously close window for %s", trig)
				}
				if refA.ID() != "" || refB.ID() != "" {
					t.Fatalf("after sync close (%s): a.ID()=%q b.ID()=%q, want both empty", trig, refA.ID(), refB.ID())
				}
				if trig == "ref focus error" && !strings.Contains(capturedErr, `last attached to "root/elA"`) {
					t.Fatalf("missing old ID diagnostic in ref focus error: %q", capturedErr)
				}
				hello, err := c.Hello(agent.HelloParams{Client: "refs-after", Capabilities: []string{agent.CapMutate}})
				if err != nil {
					t.Fatal(err)
				}
				if slices.Contains(actionNames(hello.Actions), safeWinAct.Name()) {
					t.Fatalf("closed window leaked safe action after sync close (%s): %v", trig, hello.Actions)
				}
			})
		}
	})

	t.Run("unpublish CAS preserves cross-window ownership and shutdown cleans Refs and actions", func(t *testing.T) {
		var movedRef, stayRef Ref
		keepOnW1 := true
		h := NewHeadless(emptyView(), HeadlessOptions{Hidden: true})
		defer h.Close()
		var w1, w2 *Window
		v1 := newView(func(*Cx) Element {
			if keepOnW1 {
				return Div().ID("w1").Child(TextField("el", "").Ref(&movedRef))
			}
			return Div().ID("w1")
		})
		h.Run(func(a *App) {
			a.SetQuitOnLastWindowClosed(false)
			w1 = a.OpenWindow(WindowOptions{Title: "CAS1", Hidden: true}, v1)
		})
		h.Settle()
		if movedRef.ID() != "w1/el" {
			t.Fatalf("initial movedRef.ID() = %q, want w1/el", movedRef.ID())
		}
		h.Run(func(a *App) {
			w2 = a.OpenWindow(WindowOptions{Title: "CAS2", Hidden: true}, newView(func(*Cx) Element {
				return Div().ID("w2").Child(TextField("el", "").Ref(&movedRef))
			}))
		})
		h.Settle()
		if movedRef.ID() != "w2/el" {
			t.Fatalf("after w2 steal, movedRef.ID() = %q, want w2/el", movedRef.ID())
		}
		// Dropping movedRef from w1 must not unpublish w2's ownership via CAS.
		h.do(func() {
			keepOnW1 = false
			w1.rt.invalidate(v1)
		})
		h.Settle()
		h.Run(func(*App) { w1.Close() })
		h.Settle()
		if movedRef.ID() != "w2/el" {
			t.Fatalf("w1 detach/close clobbered w2 Ref ownership: got %q, want w2/el", movedRef.ID())
		}
		h.Run(func(*App) { w2.Close() })
		h.Settle()
		if movedRef.ID() != "" {
			t.Fatalf("after w2 close, movedRef.ID() = %q, want empty", movedRef.ID())
		}

		// App.shutdown() cleans both Refs and window actions via CAS unpublish.
		shutAct := NewAction("shut.act", Read)
		app2 := newApp(&modalTestPlatform{}, nil)
		app2.gpu = &fakeGPUBackend{}
		w := app2.OpenWindow(WindowOptions{Title: "Shut"}, newView(func(*Cx) Element {
			return Div().ID("sroot").Child(Div().ID("sb").Size(20).Action(shutAct).Ref(&stayRef))
		}))
		w.rt.produceFrame(true)
		if stayRef.ID() != "sroot/sb" || app2.lookupAction(shutAct.Name()) == nil {
			t.Fatalf("before shutdown: stayRef=%q action=%v", stayRef.ID(), app2.lookupAction(shutAct.Name()))
		}
		app2.shutdown()
		if stayRef.ID() != "" || app2.lookupAction(shutAct.Name()) != nil {
			t.Fatalf("after shutdown: stayRef=%q action=%v, want empty/nil", stayRef.ID(), app2.lookupAction(shutAct.Name()))
		}
	})
}

func TestPhaseAConvergenceRegressions(t *testing.T) {
	t.Run("SetKeyBindings SetMenus Tray.SetMenu allow A->A rebind despite shadowed window B", func(t *testing.T) {
		kAct := NewAction("scoped.key", Read)
		mAct := NewAction("scoped.menu", Read)
		tAct := NewAction("scoped.tray", Read)
		kShadow := NewAction("scoped.key", Mutate)
		mShadow := NewAction("scoped.menu", Mutate)
		tShadow := NewAction("scoped.tray", Mutate)
		kOther := NewAction("scoped.key", Interact)
		mOther := NewAction("scoped.menu", Interact)
		tOther := NewAction("scoped.tray", Interact)

		showShadow := false
		h := NewHeadless(newView(func(*Cx) Element {
			root := Div().ID("r")
			if showShadow {
				root.Child(Button("kb", "KB").Action(kShadow)).
					Child(Button("mb", "MB").Action(mShadow)).
					Child(Button("tb", "TB").Action(tShadow))
			}
			return root
		}), HeadlessOptions{Hidden: true})
		defer h.Close()

		var errs []error
		var tr *Tray
		h.Run(func(a *App) {
			a.OnError(func(err error) { errs = append(errs, err) })
			if err := a.SetKeyBindings(Key("mod-1", kAct)); err != nil {
				t.Fatalf("initial SetKeyBindings: %v", err)
			}
			if err := a.SetMenus(Menu{Title: "File", Items: []MenuItem{{Title: "M", Keys: "mod-2", Action: mAct}}}); err != nil {
				t.Fatalf("initial SetMenus: %v", err)
			}
			var err error
			tr, err = a.NewTray(TrayOptions{Icon: trayIcon(), Menu: []MenuItem{{Title: "T", Action: tAct}}})
			if err != nil {
				t.Fatalf("initial NewTray: %v", err)
			}
		})
		h.Run(func(a *App) {
			showShadow = true
			a.invalidateRoots()
		})
		h.Settle() // window mounts shadowed conflicts; app sources remain active
		errs = nil

		h.Run(func(a *App) {
			if err := a.SetKeyBindings(Key("mod-shift-1", kAct)); err != nil {
				t.Fatalf("SetKeyBindings A->A failed under shadowed B: %v", err)
			}
			if err := a.SetMenus(Menu{Title: "File", Items: []MenuItem{{Title: "M2", Keys: "mod-shift-2", Action: mAct}}}); err != nil {
				t.Fatalf("SetMenus A->A failed under shadowed B: %v", err)
			}
			if err := tr.SetMenu([]MenuItem{{Title: "T2", Action: tAct}}); err != nil {
				t.Fatalf("Tray.SetMenu A->A failed under shadowed B: %v", err)
			}
			if len(errs) != 0 {
				t.Fatalf("unexpected OnError on A->A rebinds: %v", errs)
			}
			if a.menus[0].Items[0].Action == nil || a.menus[0].Items[0].Disabled {
				t.Fatalf("SetMenus A->A disabled/cleared item: %+v", a.menus[0].Items[0])
			}
			// Different descriptor C must still conflict against shadowed window candidate B.
			if err := a.SetKeyBindings(Key("mod-1", kOther)); err == nil {
				t.Fatal("SetKeyBindings A->C expected conflict error against window B")
			}
			if err := a.SetMenus(Menu{Title: "File", Items: []MenuItem{{Title: "M", Action: mOther}}}); err == nil {
				t.Fatal("SetMenus A->C expected conflict error against window B")
			}
			if err := tr.SetMenu([]MenuItem{{Title: "T", Action: tOther}}); err == nil {
				t.Fatal("Tray.SetMenu A->C expected conflict error against window B")
			}
		})
	})

	t.Run("MenuBar mirror rows dispatch Action without mounting into window mountedActions", func(t *testing.T) {
		barAct := NewAction("menubar.open", Interact)
		menuOnlyAct := NewAction("menubar.only", Read)
		dispatched := 0
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().
				Child(MenuBar()).
				Child(Div().ID("main").Size(40).Focusable())
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240})
		defer h.Close()
		h.Run(func(a *App) {
			a.On(barAct.Handle(func(*Cx) error { dispatched++; return nil }))
			if err := a.SetMenus(Menu{Title: "File", Items: []MenuItem{
				{ID: "open", Title: "Open", Action: barAct},
				{ID: "sub", Title: "More", Items: []MenuItem{{ID: "deep", Title: "Deep Open", Action: menuOnlyAct}}},
			}}); err != nil {
				t.Fatal(err)
			}
		})
		h.Settle()

		// Open top-level File menu and submenu -> rows carry mirror actions, but w.mountedActions must stay nil.
		must(t, h.Press("f10"))
		h.do(func() {
			if h.w.mountedActions != nil {
				t.Fatalf("open MenuBar double-mounted actions onto window: %+v", h.w.mountedActions)
			}
		})
		must(t, h.Press("down"))
		must(t, h.Press("right")) // opens submenu carrying menuOnlyAct
		h.do(func() {
			if h.w.mountedActions != nil {
				t.Fatalf("open MenuBar submenu double-mounted actions onto window: %+v", h.w.mountedActions)
			}
		})
		must(t, h.Click("menubar/menu0/menu/open"))
		if dispatched != 1 {
			t.Fatalf("MenuBar mirror row dispatch count = %d, want 1", dispatched)
		}

		// Clearing App.SetMenus after MenuBar was open must immediately remove menuOnlyAct from App/Agent.
		h.Run(func(a *App) {
			if err := a.SetMenus(); err != nil {
				t.Fatal(err)
			}
			if a.lookupAction(menuOnlyAct.Name()) != nil {
				t.Fatalf("menuOnlyAct still active after SetMenus(): %v", a.lookupAction(menuOnlyAct.Name()))
			}
		})
	})

	t.Run("rejected menu actions disable item including MenuItemRoleQuit and edit roles", func(t *testing.T) {
		ownerAct := NewAction("menu.owned", Read)
		conflictQuit := NewAction("menu.owned", Mutate)
		conflictCopy := NewAction("menu.owned", Interact)

		plat := &menuTestPlatform{}
		app := newApp(plat, nil)
		app.RegisterActions(ownerAct)

		var errs []error
		app.OnError(func(err error) { errs = append(errs, err) })
		err := app.SetMenus(Menu{Title: "File", Items: []MenuItem{
			{ID: "quit", Title: "Quit", Keys: "mod-q", Role: MenuItemRoleQuit, Action: conflictQuit},
			{ID: "copy", Title: "Copy", Role: MenuItemRoleCopy, Action: conflictCopy},
		}})
		if err == nil || !strings.Contains(err.Error(), "conflicting definitions") {
			t.Fatalf("SetMenus conflict err = %v", err)
		}
		for i, it := range app.menus[0].Items {
			if it.Action != nil || !it.Disabled {
				t.Fatalf("item %d after conflict = %+v, want Action=nil and Disabled=true", i, it)
			}
		}
		var gotQuit, gotCopy *platform.MenuItem
		var scan func([]platform.MenuItem)
		scan = func(items []platform.MenuItem) {
			for i := range items {
				if items[i].Role == platform.MenuItemRoleQuit && items[i].Title == "Quit" {
					gotQuit = &items[i]
				}
				if items[i].Role == platform.MenuItemRoleCopy && items[i].Title == "Copy" {
					gotCopy = &items[i]
				}
				scan(items[i].Items)
			}
		}
		for _, m := range plat.menus {
			scan(m.Items)
		}
		if gotQuit == nil || !gotQuit.Disabled {
			t.Fatalf("platform Quit item = %+v, want Disabled=true", gotQuit)
		}
		if gotCopy == nil || !gotCopy.Disabled {
			t.Fatalf("platform Copy item = %+v, want Disabled=true", gotCopy)
		}
		if len(app.menuBindings) != 0 {
			t.Fatalf("rejected menu item installed bindings: %+v", app.menuBindings)
		}
	})

	t.Run("commit callbacks Cx.Focus(B) not clobbered by stale pending Ref.Focus(A)", func(t *testing.T) {
		for _, removeA := range []bool{false, true} {
			name := "A_mounted"
			if removeA {
				name = "A_removed"
			}
			t.Run(name, func(t *testing.T) {
				var refA Ref
				showA := true
				triggerCallback := false
				var focusInCallback bool
				var errMsgs []string

				v := newView(func(cx *Cx) Element {
					root := Div().ID("root").Column().
						Child(Button("btnB", "B"))
					if showA {
						root.Child(Button("btnA", "A").Ref(&refA))
					}
					if triggerCallback {
						a1 := NewAction("cb.dup", Read)
						a2 := NewAction("cb.dup", Mutate)
						root.Child(Button("d1", "D1").Action(a1)).Child(Button("d2", "D2").Action(a2))
					}
					return root
				})

				h := NewHeadless(v, HeadlessOptions{Hidden: true})
				defer h.Close()
				h.Run(func(a *App) {
					a.OnError(func(err error) {
						errMsgs = append(errMsgs, err.Error())
						if !focusInCallback {
							focusInCallback = true
							triggerCallback = false
							a.eachRuntime(func(w *windowRuntime) {
								if n := w.presented.byID.get("root/btnB"); n != nil {
									cx := &Cx{w: w, view: v}
									cx.Notify()
									cx.Focus("root/btnB")
								}
							})
						}
					})
				})
				h.Settle()

				h.do(func() {
					w := h.w
					cx := &Cx{w: w, view: v}
					refA.Focus(cx)
					if removeA {
						showA = false
					}
					triggerCallback = true
					w.invalidate(v)
				})
				h.Settle()

				if got := h.Focused(); got != "root/btnB" {
					t.Fatalf("%s: focused = %q, want root/btnB (callback Cx.Focus must win over stale Ref.Focus)", name, got)
				}
				if !removeA {
					for _, msg := range errMsgs {
						if strings.Contains(msg, "not attached") {
							t.Fatalf("%s: unexpected refA missing error: %v", name, errMsgs)
						}
					}
				} else {
					if len(errMsgs) != 2 ||
						!strings.Contains(errMsgs[0], "conflicting definitions") ||
						!strings.Contains(errMsgs[1], `last attached to "root/btnA"`) {
						t.Fatalf("%s: expected conflicting definitions + refA last attached error, got %v", name, errMsgs)
					}
				}
			})
		}
	})

	t.Run("commit OnError Activate OnActiveChange Ref.Focus for next-frame B does not fail prematurely", func(t *testing.T) {
		for _, withPendingStaleRef := range []bool{false, true} {
			name := "fresh_callback_Ref_Focus"
			if withPendingStaleRef {
				name = "stale_pending_Ref_overridden_by_callback_Ref_Focus"
			}
			t.Run(name, func(t *testing.T) {
				var refA, refB Ref
				showA, showB, triggerConflict, activated := true, false, false, false
				var errMsgs []string

				var v View
				v = newView(func(cx *Cx) Element {
					root := Div().ID("root").Column()
					if showA {
						root.Child(Button("btnA", "A").Ref(&refA))
					}
					if showB {
						root.Child(Button("btnB", "B").Ref(&refB))
					}
					if triggerConflict {
						a1 := NewAction("act.commit.err", Read)
						a2 := NewAction("act.commit.err", Mutate)
						root.Child(Button("c1", "C1").Action(a1)).Child(Button("c2", "C2").Action(a2))
					}
					return root
				})

				h := NewHeadless(v, HeadlessOptions{
					Hidden: true,
					OnActiveChange: func(cx *Cx) {
						if cx.Window().Active() && !showB {
							showB = true
							refB.Focus(cx)
							cx.w.invalidate(v)
						}
					},
				})
				defer h.Close()

				h.Run(func(a *App) {
					a.OnError(func(err error) {
						errMsgs = append(errMsgs, err.Error())
						if !activated && strings.Contains(err.Error(), "conflicting definitions") {
							activated = true
							triggerConflict = false
							h.w.handle.Activate()
						}
					})
				})
				h.Settle()

				h.do(func() {
					if withPendingStaleRef {
						refA.Focus(&Cx{w: h.w, view: v})
						showA = false
					}
					triggerConflict = true
					h.w.invalidate(v)
				})
				h.Settle()

				if !withPendingStaleRef {
					if len(errMsgs) != 1 || !strings.Contains(errMsgs[0], "conflicting definitions") {
						t.Fatalf("%s: expected only action conflict error, got %v", name, errMsgs)
					}
				} else {
					if len(errMsgs) != 2 ||
						!strings.Contains(errMsgs[0], "conflicting definitions") ||
						!strings.Contains(errMsgs[1], `last attached to "root/btnA"`) {
						t.Fatalf("%s: expected conflicting definitions + refA last attached error, got %v", name, errMsgs)
					}
					for _, msg := range errMsgs {
						if strings.Contains(msg, "not rendered") {
							t.Fatalf("%s: unexpected premature refB error: %v", name, errMsgs)
						}
					}
				}
				if got := h.Focused(); got != "root/btnB" {
					t.Fatalf("%s: focused = %q, want root/btnB", name, got)
				}
			})
		}
	})

	t.Run(`commit callbacks Cx.Focus("") clears focus without stale pending Ref.Focus(A) error`, func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			initialShowA bool
		}{
			{name: "A_removed", initialShowA: true},
			{name: "A_never_mounted", initialShowA: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var refA Ref
				showA := tc.initialShowA
				triggerCallback := false
				cleared := false
				var errMsgs []string

				v := newView(func(cx *Cx) Element {
					root := Div().ID("root").Column().Child(Button("btnB", "B"))
					if showA {
						root.Child(Button("btnA", "A").Ref(&refA))
					}
					if triggerCallback {
						a1 := NewAction("cb.clear.dup", Read)
						a2 := NewAction("cb.clear.dup", Mutate)
						root.Child(Button("d1", "D1").Action(a1)).Child(Button("d2", "D2").Action(a2))
					}
					return root
				})

				h := NewHeadless(v, HeadlessOptions{Hidden: true})
				defer h.Close()
				h.Run(func(a *App) {
					a.OnError(func(err error) {
						errMsgs = append(errMsgs, err.Error())
						if !cleared && strings.Contains(err.Error(), "conflicting definitions") {
							cleared = true
							triggerCallback = false
							cx := &Cx{w: h.w, view: v}
							cx.Notify()
							cx.Focus("")
						}
					})
				})
				h.Settle()

				h.do(func() {
					refA.Focus(&Cx{w: h.w, view: v})
					showA = false
					triggerCallback = true
					h.w.invalidate(v)
				})
				h.Settle()

				if got := h.Focused(); got != "" {
					t.Fatalf("%s: focused = %q, want empty after Cx.Focus(\"\")", tc.name, got)
				}
				wantRef := "not rendered"
				if tc.initialShowA {
					wantRef = `last attached to "root/btnA"`
				}
				if len(errMsgs) != 2 ||
					!strings.Contains(errMsgs[0], "conflicting definitions") ||
					!strings.Contains(errMsgs[1], wantRef) {
					t.Fatalf("%s: expected conflicting definitions + %q, got %v", tc.name, wantRef, errMsgs)
				}
			})
		}
	})
}
