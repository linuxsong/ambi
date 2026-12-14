package ui

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestADR104Stage2SemAttrsLayoutAndZeroAlloc(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(semAttrs{}); got != 192 {
			t.Fatalf("semAttrs size = %d, want 192", got)
		}
		if off := unsafe.Offsetof(semAttrs{}.live); off != 84 {
			t.Fatalf("semAttrs.live offset = %d, want 84", off)
		}
		if off := unsafe.Offsetof(semAttrs{}.sortDir); off != 91 {
			t.Fatalf("semAttrs.sortDir offset = %d, want 91", off)
		}
		if off := unsafe.Offsetof(semAttrs{}.headingLevel); off != 92 {
			t.Fatalf("semAttrs.headingLevel offset = %d, want 92", off)
		}
		if off := unsafe.Offsetof(semAttrs{}.liveAtomic); off != 93 {
			t.Fatalf("semAttrs.liveAtomic offset = %d, want 93", off)
		}
	}

	d := Div().ID("clean")
	for _, mode := range []LiveRegion{0, LiveRegion(99)} {
		allocs := testing.AllocsPerRun(100, func() {
			d.Live(mode)
		})
		if allocs != 0 {
			t.Fatalf("Div().Live(%d) allocs = %v, want 0", mode, allocs)
		}
		if d.sem != nil {
			t.Fatalf("Div().Live(%d) unexpectedly allocated semAttrs", mode)
		}
	}
	allocs := testing.AllocsPerRun(100, func() {
		d.LiveAtomic(false)
	})
	if allocs != 0 {
		t.Fatalf("Div().LiveAtomic(false) allocs = %v, want 0", allocs)
	}
	if d.sem != nil {
		t.Fatal("Div().LiveAtomic(false) unexpectedly allocated semAttrs")
	}

	d.Live(LivePolite).LiveAtomic(true)
	if d.sem.live != semanticLivePolite || !d.sem.liveAtomic {
		t.Fatalf("Live/LiveAtomic did not record values: %+v", d.sem)
	}
	d.Live(0).LiveAtomic(false)
	if d.sem.live != semanticLiveUnset || d.sem.liveAtomic || hasNonTextBindSem(d.sem) {
		t.Fatalf("clearing Live/LiveAtomic did not restore zero semAttrs: %+v", d.sem)
	}
}

func TestADR104Stage2DeclarativeLiveAndAtomic(t *testing.T) {
	statusMode := LiveOff
	parentMode := LiveAssertive
	childMode := LiveOff
	atomicOn := true

	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(4).Child(
			Div().ID("unset").Role(RoleGroup).Child(Text("Normal")),
			Div().ID("polite").Role(RoleGroup).Live(LivePolite).Child(Text("Polite")),
			Div().ID("assertive").Role(RoleGroup).Live(LiveAssertive).LiveAtomic(atomicOn).Child(Text("Assertive")),
			Div().ID("status-default").Role(RoleStatus).Child(Text("Status default")),
			Div().ID("status-off").Role(RoleStatus).Live(statusMode).Child(Text("Status off")),
			Div().ID("alert-off").Role(RoleAlert).Live(LiveOff).LiveAtomic(true).Child(Text("Alert off")),
			Div().ID("parent-live").Role(RoleRegion).Label("Alerts").Live(parentMode).LiveAtomic(atomicOn).Child(
				Div().ID("child-off").Role(RoleGroup).Live(childMode).Child(Text("Muted child")),
				Div().ID("child-unset").Role(RoleGroup).Child(Text("Inherits consumer")),
			),
			Div().Live(LivePolite).LiveAtomic(true).Child(
				Text("Anonymous div child").ID("anon-child"),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 420, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	ax := presentAX(t, h)
	cases := []struct {
		id         string
		wantLive   string
		wantAtomic bool
	}{
		{"root/unset", "", false},
		{"root/polite", "polite", false},
		{"root/assertive", "assertive", true},
		{"root/status-default", "polite", false},
		{"root/status-off", "off", false},
		{"root/alert-off", "off", true},
		{"root/parent-live", "assertive", true},
		{"root/parent-live/child-off", "off", false},
		{"root/parent-live/child-unset", "", false},
		{"root/anon-child", "", false},
	}
	for _, tc := range cases {
		sn := h.Find(tc.id)
		an := findAX(ax, tc.id)
		if sn == nil || an == nil {
			t.Fatalf("%s missing: sem=%v ax=%v", tc.id, sn, an)
		}
		if sn.Live != tc.wantLive || an.Live != tc.wantLive {
			t.Errorf("%s Live = (sem:%q, ax:%q), want %q", tc.id, sn.Live, an.Live, tc.wantLive)
		}
		if sn.LiveAtomic != tc.wantAtomic || an.LiveAtomic != tc.wantAtomic {
			t.Errorf("%s LiveAtomic = (sem:%v, ax:%v), want %v", tc.id, sn.LiveAtomic, an.LiveAtomic, tc.wantAtomic)
		}
	}

	raw, err := json.Marshal(h.Find("root/alert-off"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"live":"off"`) || !strings.Contains(string(raw), `"live_atomic":true`) {
		t.Fatalf("unexpected Agent JSON for alert-off: %s", raw)
	}
	rawUnset, err := json.Marshal(h.Find("root/unset"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawUnset), "live_atomic") || strings.Contains(string(rawUnset), `"live"`) {
		t.Fatalf("unexpected Agent JSON live fields on unset node: %s", rawUnset)
	}

	// Clearing LiveOff back to 0 restores RoleStatus's default "polite", and
	// toggling LiveAtomic updates semRev and AXNode.
	revBefore := h.Rev()
	update(h, v, func() {
		statusMode = 0
		atomicOn = false
	})
	noErrors(t, h)
	if h.Rev() <= revBefore {
		t.Fatalf("clearing LiveOff/LiveAtomic did not advance semRev (%d -> %d)", revBefore, h.Rev())
	}
	ax = presentAX(t, h)
	if sn := h.Find("root/status-off"); sn.Live != "polite" || findAX(ax, "root/status-off").Live != "polite" {
		t.Fatalf("restored status Live = %+v / %+v, want polite", sn, findAX(ax, "root/status-off"))
	}
	if sn := h.Find("root/assertive"); sn.LiveAtomic || findAX(ax, "root/assertive").LiveAtomic {
		t.Fatalf("cleared LiveAtomic remained true: %+v", sn)
	}
}

func TestADR104Stage2MemoAndListSectionHeaderLive(t *testing.T) {
	if !sameElement(Div().ID("l").Live(LiveOff).LiveAtomic(true), Div().ID("l").Live(LiveOff).LiveAtomic(true)) {
		t.Fatal("equal Live/LiveAtomic Divs did not match in sameElement")
	}
	if sameElement(Div().ID("l").Live(LiveOff), Div().ID("l")) {
		t.Fatal("Live(LiveOff) compared equal to unset Div in sameElement")
	}
	if sameElement(Div().ID("l").LiveAtomic(true), Div().ID("l")) {
		t.Fatal("LiveAtomic(true) compared equal to unset Div in sameElement")
	}

	mode := LivePolite
	atomicFlag := true
	header := "v0"
	reusableSH := SectionHeader("Live Header").HeadingLevel(2).Live(LiveAssertive).LiveAtomic(true)
	rows := []string{"h", "r0"}
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Text(header).ID("hdr"),
			Div().ID("static-live").Role(RoleStatus).Live(LiveOff).LiveAtomic(true).Child(Text("Static")),
			Div().ID("m").Role(RoleGroup).Live(mode).LiveAtomic(atomicFlag).Child(Text("M")),
			List("list", Slice(rows, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
				if s == "h" {
					return reusableSH
				}
				return Text(s)
			}).SectionHeaders(func(i int) bool { return i == 0 }).RowHeight(24).Height(60),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	beforeStatic := presentedNode(h, "root/static-live")
	var reusedBefore int
	h.do(func() { reusedBefore = h.w.reusedElems })
	update(h, v, func() { header = "v1" })
	noErrors(t, h)
	h.do(func() {
		if h.w.reusedElems <= reusedBefore {
			t.Fatalf("expected live element to be memo-reused (before=%d, after=%d)", reusedBefore, h.w.reusedElems)
		}
	})
	if presentedNode(h, "root/static-live") != beforeStatic {
		t.Fatal("static live element was not memo-reused across sibling update")
	}

	if sn := h.Find("root/m"); sn == nil || sn.Live != "polite" || !sn.LiveAtomic {
		t.Fatalf("memo live node = %+v", sn)
	}
	if sh := h.Find("root/list/h"); sh == nil || sh.Role != string(RoleHeading) || sh.Level != 2 || sh.Live != "assertive" || !sh.LiveAtomic {
		t.Fatalf("section header hoisted live props = %+v", sh)
	}
	if reusableSH.sem == nil || reusableSH.sem.live != semanticLiveAssertive || !reusableSH.sem.liveAtomic || reusableSH.role != RoleHeading {
		t.Fatalf("reusable SectionHeader mutated in place: role=%q sem=%+v", reusableSH.role, reusableSH.sem)
	}

	update(h, v, func() {
		mode = LiveOff
		atomicFlag = false
	})
	noErrors(t, h)
	if sn := h.Find("root/m"); sn == nil || sn.Live != "off" || sn.LiveAtomic {
		t.Fatalf("memo live node after update = %+v", sn)
	}
}

type mockAnnouncerWindow struct {
	fakeWindow
	mu        sync.Mutex
	skips     int
	announced []struct {
		message   string
		assertive bool
	}
	result platform.AnnounceResult
}

func (m *mockAnnouncerWindow) Announce(message string, assertive bool) platform.AnnounceResult {
	m.mu.Lock()
	res := m.result
	if res == platform.AnnounceNoListener {
		m.skips++
	} else {
		m.announced = append(m.announced, struct {
			message   string
			assertive bool
		}{message: message, assertive: assertive})
	}
	m.mu.Unlock()
	return res
}

type badAnnounceComp struct {
	ComponentBase
	viaWindow bool
}

func (b *badAnnounceComp) Build(cx *Cx) Element {
	if b.viaWindow {
		cx.Window().Announce("build-time window", LiveAssertive)
	} else {
		cx.Announce("build-time comp", LivePolite)
	}
	return Div().ID("comp").Child(Text("Comp"))
}

func TestADR104Stage2AnnounceLifecycleAndGuards(t *testing.T) {
	t.Run("handlers-post-headless-and-no-semrev", func(t *testing.T) {
		var (
			nilWin *Window
			nilCx  *Cx
		)
		nilWin.Announce("ignored", LivePolite)
		nilCx.Announce("ignored", LiveAssertive)
		(&Cx{}).Announce("ignored", LivePolite)

		obs := &announceObservedView{}
		h := NewHeadless(obs, HeadlessOptions{Width: 400, Height: 240, verifyIncremental: true, verifyNotify: true})
		defer h.Close()
		noErrors(t, h)

		must(t, h.Click("root/btn-polite"))
		must(t, h.Click("root/btn-assertive"))
		// Now click the already-focused button again (no focus change) and
		// trigger App.Post; neither must advance semRev, dirty the window or
		// trigger a rebuild.
		rev0 := h.Rev()
		var renders0 int
		h.do(func() { renders0 = h.w.renders })

		must(t, h.Click("root/btn-assertive")) // same-text repeat on already-focused button
		if h.Rev() != rev0 {
			t.Fatalf("repeat Announce changed semRev: %d -> %d", rev0, h.Rev())
		}
		must(t, h.Click("root/btn-noop"))

		revBeforePost := h.Rev()
		h.App().Post(func() {
			h.Window().Announce("From App.Post", LivePolite)
		})
		h.Settle()
		noErrors(t, h)

		if h.Rev() != revBeforePost {
			t.Fatalf("App.Post Announce changed semRev: %d -> %d", revBeforePost, h.Rev())
		}
		var renders1 int
		var dirtyAfter bool
		h.do(func() {
			renders1 = h.w.renders
			dirtyAfter = h.w.needsFrame
		})
		if renders1 != renders0 || dirtyAfter {
			t.Fatalf("Announce triggered rebuild: renders %d->%d needsFrame=%v", renders0, renders1, dirtyAfter)
		}

		got := h.Announcements()
		want := []Announcement{
			{Message: "Saved", Politeness: LivePolite},
			{Message: "Failed!", Politeness: LiveAssertive},
			{Message: "Failed!", Politeness: LiveAssertive},
			{Message: "From App.Post", Politeness: LivePolite},
		}
		if !slices.Equal(got, want) {
			t.Fatalf("Announcements = %+v, want %+v", got, want)
		}
		// Mutating returned slice must not mutate internal slice.
		got[0].Message = "Mutated"
		if h.Announcements()[0].Message != "Saved" {
			t.Fatal("Announcements returned non-cloned slice")
		}

		h.ClearAnnouncements()
		if len(h.Announcements()) != 0 {
			t.Fatalf("ClearAnnouncements left %+v", h.Announcements())
		}
	})

	t.Run("build-time-error-and-fallback", func(t *testing.T) {
		mode := 0 // 0=ok, 1=Render Cx.Announce, 2=Render Window.Announce, 3=Build Cx.Announce
		label := "OK"
		v := newView(func(cx *Cx) Element {
			switch mode {
			case 1:
				cx.Announce("during render", LivePolite)
			case 2:
				cx.Window().Announce("during render window", LiveAssertive)
			case 3:
				return Div().ID("root").Child(&badAnnounceComp{}, Text(label))
			}
			return Div().ID("root").Child(Text(label))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 200, verifyIncremental: true, verifyNotify: true})
		defer h.Close()
		noErrors(t, h)

		for i, tc := range []struct {
			m    int
			lbl  string
			name string
		}{
			{1, "Bad1", "render-cx"},
			{2, "Bad2", "render-window"},
			{3, "Bad3", "component-build"},
		} {
			update(h, v, func() {
				mode = tc.m
				label = tc.lbl
			})
			errs := h.Errors()
			if len(errs) != i+1 || !strings.Contains(errs[i].Error(), "Announce") {
				t.Fatalf("%s: expected build error #%d mentioning Announce, got %v", tc.name, i+1, errs)
			}
			if got := h.Announcements(); len(got) != 0 {
				t.Fatalf("%s: build-time Announce leaked into Announcements: %+v", tc.name, got)
			}
			// Previous valid frame remains presented.
			if n := h.Find("root"); n == nil || len(n.Children) == 0 || n.Children[0].Label != "OK" {
				t.Fatalf("%s: previous frame not preserved after build error: %+v", tc.name, n)
			}
		}
		// Recover cleanly on subsequent valid frame.
		update(h, v, func() {
			mode = 0
			label = "Recovered"
		})
		if n := h.Find("root"); n == nil || len(n.Children) == 0 || n.Children[0].Label != "Recovered" {
			t.Fatalf("did not recover after build error: %+v", n)
		}
	})

	t.Run("verification-replay-and-twin-mute-order", func(t *testing.T) {
		renders := 0
		triggerAnnounce := false
		v := newView(func(cx *Cx) Element {
			renders++
			if triggerAnnounce && cx.w.rechecking {
				// Must mute before building/error check during twin rerun even if w.building is true.
				cx.Announce("twin-muted", LivePolite)
			}
			return Div().ID("root").Child(
				Button("btn", "Go").OnClick(func(cx *Cx) {
					triggerAnnounce = true
					cx.Announce("from-click", LivePolite)
				}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true, verifyNotify: true})
		defer h.Close()
		noErrors(t, h)

		must(t, h.Click("root/btn"))
		noErrors(t, h)
		if renders < 2 {
			t.Fatalf("expected verifyNotify twin renders, got %d", renders)
		}
		if got := h.Announcements(); !slices.Equal(got, []Announcement{{Message: "from-click", Politeness: LivePolite}}) {
			t.Fatalf("twin rerun leaked announcement: %+v", got)
		}

		// Direct verificationClone mute check (even when clone.building == true and plat is shared).
		mock := &mockAnnouncerWindow{result: platform.AnnounceDelivered}
		h.do(func() {
			clone := h.w.verificationClone()
			clone.verify = newVerifyPass().replay()
			clone.plat = mock
			clone.building = true
			clone.announce("must-not-reach-plat-or-error", LiveAssertive)
			if len(mock.announced) != 0 {
				t.Fatalf("verifying clone reached platform Announce: %+v", mock.announced)
			}
		})
		noErrors(t, h)
		if len(h.Announcements()) != 1 {
			t.Fatalf("verifying clone wrote to headless announcements: %+v", h.Announcements())
		}
	})

	t.Run("detached-hidden-closed-and-platform-zero-alloc", func(t *testing.T) {
		h := NewHeadless(newView(func(cx *Cx) Element {
			return Div().ID("root").Child(
				Button("b", "B").OnClick(func(cx *Cx) {
					cx.Announce("Visible", LivePolite)
				}),
			)
		}), HeadlessOptions{Width: 320, Height: 200, Hidden: true})
		defer h.Close()
		noErrors(t, h)

		// Initially Hidden: discarded.
		h.do(func() { h.Window().Announce("While hidden initially", LivePolite) })
		if len(h.Announcements()) != 0 {
			t.Fatalf("hidden window recorded announcement: %+v", h.Announcements())
		}

		// Activate -> visible -> recorded.
		h.Window().Activate()
		h.do(func() { h.Window().Announce("After activate", LivePolite) })
		if got := h.Announcements(); len(got) != 1 || got[0].Message != "After activate" {
			t.Fatalf("visible window announcements = %+v", got)
		}

		// Hide -> discarded.
		h.Window().Hide()
		h.do(func() { h.Window().Announce("After hide", LiveAssertive) })
		if len(h.Announcements()) != 1 {
			t.Fatalf("hidden window recorded announcement after Hide: %+v", h.Announcements())
		}

		// Detached App.On context -> discarded.
		h.do(func() {
			detached := &Cx{w: h.app.appContext()}
			detached.Announce("Detached", LivePolite)
			detached.Window().Announce("Detached nil window", LiveAssertive)
		})
		if len(h.Announcements()) != 1 {
			t.Fatalf("detached context recorded announcement: %+v", h.Announcements())
		}

		// Platform Announcer routing + 0 allocs on AnnounceNoListener.
		h.Window().Activate()
		mock := &mockAnnouncerWindow{result: platform.AnnounceNoListener}
		h.do(func() {
			h.w.plat = mock
			defer func() { h.w.plat = nil }()
			allocs := testing.AllocsPerRun(100, func() {
				h.Window().Announce("Quiet skip", LivePolite)
			})
			if allocs != 0 {
				t.Fatalf("no-listener Announce allocs = %v, want 0", allocs)
			}
			mock.result = platform.AnnounceDelivered
			h.Window().Announce("Delivered", LiveAssertive)
		})
		if mock.skips == 0 || len(mock.announced) != 1 || mock.announced[0].message != "Delivered" || !mock.announced[0].assertive {
			t.Fatalf("mock platform announcer skips=%d calls=%+v", mock.skips, mock.announced)
		}
		// Real platform calls must not pollute Headless.Announcements.
		if len(h.Announcements()) != 1 {
			t.Fatalf("platform-routed calls polluted Headless.Announcements: %+v", h.Announcements())
		}

		// Closed window -> discarded (keep headless pump alive to verify slice).
		h.do(func() { h.App().SetQuitOnLastWindowClosed(false) })
		h.Window().Close()
		h.do(func() { h.Window().Announce("After close", LivePolite) })
		if got := h.Announcements(); len(got) != 1 || got[0].Message != "After activate" {
			t.Fatalf("closed window modified announcements: %+v", got)
		}
	})

	t.Run("hidden-window-build-error", func(t *testing.T) {
		h := NewHeadless(newView(func(cx *Cx) Element {
			cx.Announce("hidden render announce", LivePolite)
			return Div().ID("root").Child(Text("Hidden"))
		}), HeadlessOptions{Width: 320, Height: 200, Hidden: true, verifyIncremental: true, verifyNotify: true})
		defer h.Close()

		errs := h.Errors()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "Announce") {
			t.Fatalf("hidden window build-time Announce errors = %v, want 1 error mentioning Announce", errs)
		}
		if got := h.Announcements(); len(got) != 0 {
			t.Fatalf("hidden window build-time Announce leaked into Announcements: %+v", got)
		}
	})

	t.Run("cross-window-build-and-recheck-guards", func(t *testing.T) {
		var (
			winB    *Window
			rtB     *windowRuntime
			mockB   = &mockAnnouncerWindow{result: platform.AnnounceDelivered}
			mode    = 0 // 0=ok, 1=A Render calls B.Announce, 2=A recheck calls B.Announce
			checkFn func(cx *Cx)
		)
		vA := newView(func(cx *Cx) Element {
			if checkFn != nil {
				checkFn(cx)
			}
			switch mode {
			case 1:
				if winB != nil {
					winB.Announce("cross-window during render", LiveAssertive)
				}
			case 2:
				if cx.w.rechecking && winB != nil {
					winB.Announce("cross-window during recheck", LiveAssertive)
				}
			}
			return Div().ID("rootA").Child(Text("A"))
		})
		h := NewHeadless(vA, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true, verifyNotify: true})
		defer h.Close()
		noErrors(t, h)

		vB := newView(func(cx *Cx) Element {
			return Div().ID("rootB").Child(Text("B"))
		})
		h.do(func() {
			rtB = h.app.openHeadless(WindowOptions{Width: 260, Height: 160}, vB)
			rtB.plat = mockB
			winB = &Window{rt: rtB}
		})
		h.Settle()
		noErrors(t, h)
		var revB0 uint64
		h.do(func() { revB0 = rtB.semRev })

		// Case 1: window A Render calls B.Announce -> build error recorded on A, B gets 0 announcements.
		update(h, vA, func() { mode = 1 })
		errs := h.Errors()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "Announce") {
			t.Fatalf("cross-window build errors = %v, want 1 error mentioning Announce", errs)
		}
		h.do(func() {
			if len(h.app.headlessAnnouncements[rtB]) != 0 || len(mockB.announced) != 0 || rtB.semRev != revB0 {
				t.Fatalf("window B affected by cross-window Render Announce: headless=%+v plat=%+v rev=%d->%d",
					h.app.headlessAnnouncements[rtB], mockB.announced, revB0, rtB.semRev)
			}
		})

		// Case 2: VerifyNotify recheck pass calls B.Announce -> muted silently (0 errors, B gets 0).
		update(h, vA, func() { mode = 2 })
		if len(h.Errors()) != 1 {
			t.Fatalf("cross-window recheck reported unexpected error: %v", h.Errors())
		}
		h.do(func() {
			// Also test direct Notify rerun on window A while window B is eligible.
			h.w.rerun(func() Element {
				winB.Announce("direct rerun cross-window", LivePolite)
				return Div().ID("rootA").Child(Text("A"))
			})
			if len(h.app.headlessAnnouncements[rtB]) != 0 || len(mockB.announced) != 0 {
				t.Fatalf("window B received recheck announcement: headless=%+v plat=%+v",
					h.app.headlessAnnouncements[rtB], mockB.announced)
			}
			// Restore winB headless storage verification too.
			rtB.plat = nil
		})
		if len(h.Errors()) != 1 {
			t.Fatalf("direct rerun added unexpected error: %v", h.Errors())
		}
		_ = checkFn
	})

	t.Run("concurrent-announcements-and-close-no-race", func(t *testing.T) {
		for range 25 {
			h := NewHeadless(newView(func(cx *Cx) Element {
				return Div().ID("root").Child(Button("b", "Go").OnClick(func(cx *Cx) {
					cx.Announce("Ping", LivePolite)
				}))
			}), HeadlessOptions{Width: 240, Height: 160})
			must(t, h.Click("root/b"))
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				for range 8 {
					_ = h.Announcements()
				}
			}()
			go func() {
				defer wg.Done()
				h.Close()
			}()
			wg.Wait()
		}
	})

	t.Run("tray-panel-cross-window-build-and-recheck-guards", func(t *testing.T) {
		var panelMode Value[int]
		panelView := newView(func(cx *Cx) Element {
			m := panelMode.Get(cx)
			switch m {
			case 1:
				if !cx.w.rechecking {
					// Tray panel Render calling main window's Announce must report
					// a build error and drop the announcement.
					if w := cx.App().Windows(); len(w) > 0 {
						w[0].Announce("from tray panel render", LiveAssertive)
					}
				}
			case 2:
				if cx.w.rechecking {
					if w := cx.App().Windows(); len(w) > 0 {
						w[0].Announce("from tray panel recheck", LiveAssertive)
					}
				}
			}
			return Div().ID("panelRoot").Child(Text("Panel"))
		})
		h := NewHeadless(newView(func(*Cx) Element {
			return Div().ID("mainRoot").Child(Text("Main"))
		}), HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true, verifyNotify: true})
		defer h.Close()
		noErrors(t, h)

		h.Run(func(a *App) {
			if _, err := a.NewTray(TrayOptions{
				Icon:  trayIcon(),
				Panel: &TrayPanelOptions{Root: panelView},
			}); err != nil {
				t.Fatalf("NewTray: %v", err)
			}
		})
		if err := h.OpenTrayPanel(0); err != nil {
			t.Fatalf("OpenTrayPanel: %v", err)
		}
		noErrors(t, h)

		rev0 := h.Rev()
		h.do(func() { panelMode.Set(1) })
		h.Settle()

		errs := h.Errors()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "Announce") {
			t.Fatalf("tray panel cross-window build errors = %v, want 1 error mentioning Announce", errs)
		}
		if got := h.Announcements(); len(got) != 0 || h.Rev() != rev0 {
			t.Fatalf("main window affected by tray panel Render Announce: announcements=%+v rev=%d->%d",
				got, rev0, h.Rev())
		}

		// Notify recheck run in tray panel must mute cleanly without extra error.
		h.do(func() { panelMode.Set(2) })
		h.Settle()
		if len(h.Errors()) != 1 || len(h.Announcements()) != 0 {
			t.Fatalf("tray panel recheck leaked error/announcement: errs=%v announcements=%+v",
				h.Errors(), h.Announcements())
		}
	})
}

type announceObservedView struct {
	Observed
}

func (v *announceObservedView) Render(*Cx) Element {
	return Div().ID("root").Column().Child(
		Button("btn-polite", "Polite").OnClick(func(cx *Cx) {
			cx.Announce("Saved", LivePolite)
		}),
		Button("btn-assertive", "Assertive").OnClick(func(cx *Cx) {
			cx.Window().Announce("Failed!", LiveAssertive)
		}),
		Button("btn-noop", "Noop").OnClick(func(cx *Cx) {
			cx.Announce("", LivePolite)
			cx.Announce("Silent", LiveOff)
			cx.Announce("Zero", 0)
			cx.Announce("Unknown", LiveRegion(99))
		}),
	)
}
