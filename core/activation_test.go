package core

import (
	"fmt"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type actTestPlatform struct {
	platform.Platform
	mu              sync.Mutex
	handler         func(platform.ActivationPayload)
	setNilCalls     int
	reenterOnUnbind bool
	identities      []platform.AppIdentity
	tokens          []string
	onOfferToken    func(token string)
}

func (p *actTestPlatform) SetIdentity(id platform.AppIdentity) {
	p.mu.Lock()
	p.identities = append(p.identities, id)
	p.mu.Unlock()
}

func (p *actTestPlatform) SetActivationHandler(fn func(platform.ActivationPayload)) {
	p.mu.Lock()
	prev := p.handler
	p.handler = fn
	if fn == nil {
		p.setNilCalls++
	}
	reenter := fn == nil && p.reenterOnUnbind && prev != nil
	p.mu.Unlock()
	if reenter {
		prev(platform.ActivationPayload{Kind: platform.ActivationURL, URL: "stale://reenter"})
	}
}

func (p *actTestPlatform) OfferActivationToken(token string) {
	p.mu.Lock()
	p.tokens = append(p.tokens, token)
	fn := p.onOfferToken
	p.mu.Unlock()
	if fn != nil {
		fn(token)
	}
}

type spyActivationFile struct {
	name       string
	closeCalls atomic.Int32
	panicClose string
}

func (f *spyActivationFile) Name() string                       { return f.name }
func (f *spyActivationFile) MIMEType() string                   { return "text/plain" }
func (f *spyActivationFile) Size() int64                        { return 0 }
func (f *spyActivationFile) Path() string                       { return "" }
func (f *spyActivationFile) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (f *spyActivationFile) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (f *spyActivationFile) Close() error {
	f.closeCalls.Add(1)
	if f.panicClose != "" {
		panic(f.panicClose)
	}
	return nil
}

func TestActivationUnifiedFIFO1024CapBridgeUnwindAndTwoPhaseFiles(t *testing.T) {
	t.Run("nil_closed_guards_and_platform_projection", func(t *testing.T) {
		var nilApp *App
		nilApp.OnActivation(func(ActivationEvent) { t.Fatal("nil") })
		var nilHC *headlessCore
		if nilHC.checkHeadlessAsyncWriteAllowed("nil") || nilHC.checkHeadlessAsyncReadAllowed("nil") {
			t.Fatal("nil headlessCore guards must return false")
		}
		closedApp := NewApp()
		closedApp.closeApp()
		closedApp.OnActivation(func(ActivationEvent) { t.Fatal("closed") })

		// Full 7-kind platform.ActivationKind mapping + unknown default.
		for _, tc := range []struct {
			in   platform.ActivationKind
			want ActivationKind
		}{
			{platform.ActivationLaunch, ActivationLaunch},
			{platform.ActivationReopen, ActivationReopen},
			{platform.ActivationFiles, ActivationFiles},
			{platform.ActivationURL, ActivationURL},
			{platform.ActivationNotification, ActivationNotification},
			{platform.ActivationShortcut, ActivationShortcut},
			{platform.ActivationSecondInstance, ActivationSecondInstance},
			{platform.ActivationKind(99), ActivationLaunch},
		} {
			if got := fromPlatformActivationKind(tc.in); got != tc.want {
				t.Fatalf("fromPlatformActivationKind(%v) = %v, want %v", tc.in, got, tc.want)
			}
		}

		// Full fromPlatformActivationPayload projection: Paths skips empty, Notification 4 fields,
		// Arguments cloned, HasVisibleWindows preserved.
		args := []string{"--flag", "val"}
		evFiles := fromPlatformActivationPayload(platform.ActivationPayload{
			Kind:              platform.ActivationFiles,
			HasVisibleWindows: true,
			Paths:             []string{"", "/tmp/a.txt", "/tmp/b.txt"},
			Arguments:         args,
			WorkingDirectory:  "/work",
			ActivationToken:   "tok-f",
		})
		args[0] = "MUTATED"
		if evFiles.Kind != ActivationFiles || !evFiles.HasVisibleWindows || len(evFiles.Files) != 2 ||
			evFiles.Files[0].Path() != "/tmp/a.txt" || evFiles.Files[1].Path() != "/tmp/b.txt" ||
			evFiles.Arguments[0] != "--flag" || evFiles.WorkingDirectory != "/work" || evFiles.ActivationToken != "tok-f" {
			t.Fatalf("ActivationFiles projection mismatch: %+v", evFiles)
		}
		closeFilesIgnoredErr(evFiles.Files)

		evNotif := fromPlatformActivationPayload(platform.ActivationPayload{
			Kind:              platform.ActivationNotification,
			HasVisibleWindows: false,
			NotificationID:    "n-1",
			ActionID:          "reply",
			InputText:         "hello",
			Dismissed:         true,
		})
		if evNotif.Kind != ActivationNotification || evNotif.HasVisibleWindows || evNotif.Notification == nil ||
			evNotif.Notification.ID != "n-1" || evNotif.Notification.ActionID != "reply" ||
			evNotif.Notification.InputText != "hello" || !evNotif.Notification.Dismissed {
			t.Fatalf("ActivationNotification projection mismatch: %+v", evNotif)
		}
	})

	t.Run("cold_nil_preserves_queue_and_deliver_second_instance_url_verbatim", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div().ID("act-cold"), nil)
		// Cold OnActivation(nil) before any non-nil registration MUST NOT set seen or drop queue.
		hc.app.OnActivation(nil)

		rawURL := "myapp://open?q=hello world\x00tail"
		ok := corebridge.DeliverSecondInstance(hc.app, corebridge.SecondInstancePayload{
			Arguments:        []string{"arg1"},
			WorkingDirectory: "/cwd",
			URL:              rawURL,
			ActivationToken:  "tok-si",
		})
		if !ok {
			t.Fatal("DeliverSecondInstance returned false before handler registration")
		}
		// Another cold OnActivation(nil) still preserves queued events.
		hc.app.OnActivation(nil)

		var got []ActivationEvent
		hc.app.OnActivation(func(ev ActivationEvent) { got = append(got, ev) })
		hc.Settle()
		if len(got) != 1 || got[0].Kind != ActivationSecondInstance || got[0].URL != rawURL ||
			!slices.Equal(got[0].Arguments, []string{"arg1"}) || got[0].WorkingDirectory != "/cwd" || got[0].ActivationToken != "tok-si" {
			t.Fatalf("DeliverSecondInstance delivered = %+v", got)
		}
	})

	t.Run("attach_platform_identity_and_act_bind_gen_rebind_and_cold_close", func(t *testing.T) {
		wantID := corebridge.AppIdentityDTO{ID: "com.ambi.act", Name: "Act", Version: "2.0"}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:     Div().ID("act-plat"),
			Identity: wantID,
		})
		t.Cleanup(hc.Close)

		oldPlat := &actTestPlatform{reenterOnUnbind: true}
		hc.app.attachPlatform(oldPlat)
		oldHandler := oldPlat.handler

		newPlat := &actTestPlatform{}
		hc.app.attachPlatform(newPlat)
		if oldPlat.setNilCalls != 1 {
			t.Fatalf("old ActivationPlatform SetActivationHandler(nil) calls = %d, want 1", oldPlat.setNilCalls)
		}
		if len(newPlat.identities) != 1 || newPlat.identities[0] != (platform.AppIdentity{ID: "com.ambi.act", Name: "Act", Version: "2.0"}) {
			t.Fatalf("new IdentityPlatform SetIdentity = %+v", newPlat.identities)
		}

		// Late callback from oldPlat (including files) is blocked by actBindGen.
		oldHandler(platform.ActivationPayload{Kind: platform.ActivationFiles, Paths: []string{"/tmp/stale.txt"}})
		// Live callback from newPlat is admitted and delivered with HasVisibleWindows preserved.
		newPlat.handler(platform.ActivationPayload{Kind: platform.ActivationURL, URL: "myapp://live", HasVisibleWindows: true})
		var got []ActivationEvent
		hc.app.OnActivation(func(ev ActivationEvent) { got = append(got, ev) })
		hc.Settle()
		if len(got) != 1 || got[0].URL != "myapp://live" || !got[0].HasVisibleWindows {
			t.Fatalf("rebind activation events = %+v", got)
		}
		// Unregister handler, then trigger live platform callback with Paths to hit
		// !enqueueActivation -> closeFilesIgnoredErr(files) with matching actBindGen.
		hc.app.OnActivation(nil)
		newPlat.handler(platform.ActivationPayload{Kind: platform.ActivationFiles, Paths: []string{"/tmp/rejected.txt"}})

		// Cold close with attached ActivationPlatform unbinds handler WITHOUT allocating sysOps.
		coldApp := NewApp()
		coldPlat := &actTestPlatform{}
		coldApp.attachPlatform(coldPlat)
		if coldApp.sysOps.Load() != nil {
			t.Fatal("attachPlatform on cold App must not allocate sysOps")
		}
		coldApp.closeApp()
		if coldPlat.setNilCalls != 1 || coldApp.sysOps.Load() != nil {
			t.Fatalf("cold close = (setNilCalls=%d sysOps=%v)", coldPlat.setNilCalls, coldApp.sysOps.Load())
		}
	})

	t.Run("offer_activation_token_reentrancy_and_panic_merge_and_unwind", func(t *testing.T) {
		// Path 1: OfferActivationToken calls OnActivation(nil) -> suppresses delivery and closes files.
		hc1 := newAsyncTestHeadless(t, Div().ID("tok1"), nil)
		f1 := &spyActivationFile{name: "f1"}
		p1 := &actTestPlatform{
			onOfferToken: func(string) { hc1.app.OnActivation(nil) },
		}
		hc1.app.attachPlatform(p1)
		called1 := 0
		hc1.app.OnActivation(func(ActivationEvent) { called1++ })
		hc1.Activate(corebridge.ActivationEventDTO{
			Kind:            uint8(ActivationFiles),
			Files:           []any{f1},
			ActivationToken: "t1",
		})
		hc1.Settle()
		if called1 != 0 || f1.closeCalls.Load() != 1 {
			t.Fatalf("token unregister path = (called=%d close=%d)", called1, f1.closeCalls.Load())
		}

		// Path 2: OfferActivationToken swaps handler to fn2 -> delivers to latest fn2.
		hc2 := newAsyncTestHeadless(t, Div().ID("tok2"), nil)
		var fn1Calls, fn2Calls int
		p2 := &actTestPlatform{
			onOfferToken: func(string) {
				hc2.app.OnActivation(func(ActivationEvent) { fn2Calls++ })
			},
		}
		hc2.app.attachPlatform(p2)
		hc2.app.OnActivation(func(ActivationEvent) { fn1Calls++ })
		hc2.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationReopen), ActivationToken: "t2"})
		hc2.Settle()
		if fn1Calls != 0 || fn2Calls != 1 {
			t.Fatalf("token swap handler = (fn1=%d fn2=%d)", fn1Calls, fn2Calls)
		}

		// Path 3: OfferActivationToken closes App -> stops delivery and closes files.
		app3 := NewApp()
		hc3 := newHeadlessCore(corebridge.HeadlessConfig{App: app3, Root: Div().ID("tok3")})
		f3 := &spyActivationFile{name: "f3"}
		p3 := &actTestPlatform{
			onOfferToken: func(string) { app3.closeApp() },
		}
		app3.attachPlatform(p3)
		called3 := 0
		app3.OnActivation(func(ActivationEvent) { called3++ })
		hc3.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationFiles), Files: []any{f3}, ActivationToken: "t3"})
		app3.drainExternalPosts()
		if called3 != 0 || f3.closeCalls.Load() != 1 {
			t.Fatalf("token closeApp path = (called=%d close=%d)", called3, f3.closeCalls.Load())
		}

		// Path 4: Two queued events, first callback calls closeApp() -> second gated by drainActivations.
		app4 := NewApp()
		hc4 := newHeadlessCore(corebridge.HeadlessConfig{App: app4, Root: Div().ID("tok4")})
		var seq []string
		hc4.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationURL), URL: "first"})
		hc4.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationURL), URL: "second"})
		app4.OnActivation(func(ev ActivationEvent) {
			seq = append(seq, ev.URL)
			app4.closeApp()
		})
		app4.drainExternalPosts()
		if !slices.Equal(seq, []string{"first"}) {
			t.Fatalf("closeApp inside activation delivered = %v, want [first]", seq)
		}

		// Path 5: OfferActivationToken panic + file Close panic mergePanic propagates first panic,
		// and onActivationPumpUnwind reschedules pump for remaining event.
		hc5 := newAsyncTestHeadless(t, Div().ID("tok5"), nil)
		fPanic := &spyActivationFile{name: "fp", panicClose: "close-panic"}
		first := true
		p5 := &actTestPlatform{
			onOfferToken: func(string) {
				if first {
					first = false
					panic("token-panic")
				}
			},
		}
		hc5.app.attachPlatform(p5)
		var afterPanic []string
		hc5.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationFiles), Files: []any{fPanic}, ActivationToken: "boom"})
		hc5.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationURL), URL: "survivor", HasVisibleWindows: false})
		hc5.app.OnActivation(func(ev ActivationEvent) { afterPanic = append(afterPanic, ev.URL) })
		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			hc5.app.drainExternalPosts()
		}()
		if gotPanic != "token-panic" || fPanic.closeCalls.Load() != 1 {
			t.Fatalf("mergePanic = (%v, close=%d)", gotPanic, fPanic.closeCalls.Load())
		}
		hc5.Settle()
		if !slices.Equal(afterPanic, []string{"survivor"}) {
			t.Fatalf("after panic unwind delivered = %v, want [survivor]", afterPanic)
		}
		// Single-event panic unwind with empty remaining queue resets pumpScheduled = false.
		hc5.app.OnActivation(func(ActivationEvent) { panic("last-panic") })
		hc5.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationReopen)})
		var lastPanic any
		func() {
			defer func() { lastPanic = recover() }()
			hc5.app.drainExternalPosts()
		}()
		if lastPanic != "last-panic" {
			t.Fatalf("single-event panic = %v, want last-panic", lastPanic)
		}

		// Unregister after seen drops queued events and propagates cleanup panic.
		hcUnreg := newAsyncTestHeadless(t, Div().ID("unreg"), nil)
		hcUnreg.app.OnActivation(func(ActivationEvent) {})
		fDrop := &spyActivationFile{name: "fdrop", panicClose: "unreg-close-panic"}
		hcUnreg.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationFiles), Files: []any{fDrop}})
		var unregPanic any
		func() {
			defer func() { unregPanic = recover() }()
			hcUnreg.app.OnActivation(nil)
		}()
		if unregPanic != "unreg-close-panic" || fDrop.closeCalls.Load() != 1 {
			t.Fatalf("OnActivation(nil) cleanup panic = (%v, close=%d)", unregPanic, fDrop.closeCalls.Load())
		}
		// Subsequent activation after explicit unregister is rejected.
		if hcUnreg.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationReopen)}) {
			t.Fatal("Activate must return false after seen && onActivation == nil")
		}
	})

	t.Run("capacity_1024_two_phase_ownership_coalesced_overflow_and_race", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div().ID("act-cap"), nil)
		var errs []error
		hc.app.OnError(func(err error) { errs = append(errs, err) })

		// Invalid kind, non-FileHandle, and nil FileHandle rejected without closing valid siblings.
		validSibling := &spyActivationFile{name: "sib"}
		if hc.Activate(corebridge.ActivationEventDTO{Kind: 99, Files: []any{validSibling}}) {
			t.Fatal("invalid Kind must return false")
		}
		if hc.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationFiles), Files: []any{validSibling, "not-a-file"}}) {
			t.Fatal("non-FileHandle must return false")
		}
		if hc.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationFiles), Files: []any{validSibling, (*spyActivationFile)(nil)}}) {
			t.Fatal("typed-nil FileHandle must return false")
		}
		if validSibling.closeCalls.Load() != 0 {
			t.Fatalf("rejected Activate closed caller file %d times, want 0", validSibling.closeCalls.Load())
		}

		// Fill 1024 slots.
		for i := range maxPendingActivations {
			if !hc.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationURL), URL: fmt.Sprintf("u://%d", i)}) {
				t.Fatalf("slot %d rejected prematurely", i)
			}
		}
		// 1025th headless Activate rejects and leaves caller file UNCLOSED.
		callerOverflowFile := &spyActivationFile{name: "overflow"}
		if hc.Activate(corebridge.ActivationEventDTO{Kind: uint8(ActivationFiles), Files: []any{callerOverflowFile}}) {
			t.Fatal("1025th Activate must return false")
		}
		if callerOverflowFile.closeCalls.Load() != 0 {
			t.Fatal("1025th rejected Activate must not close caller file")
		}
		// Remaining 975 overflow events coalesce into 1 error.
		for range 975 {
			if corebridge.DeliverSecondInstance(hc.app, corebridge.SecondInstancePayload{URL: "overflow"}) {
				t.Fatal("overflow DeliverSecondInstance must return false")
			}
		}
		hc.Settle()
		if len(errs) != 1 {
			t.Fatalf("overflow coalesced error count = %d (%v), want 1", len(errs), errs)
		}

		// Whitebox !posted branches after appClosed for scheduleActivationPump & notifyActivationOverflow.
		deadApp := NewApp()
		sDead := deadApp.ensureSysOps()
		deadApp.closeApp()
		sDead.act.mu.Lock()
		sDead.act.pumpScheduled = true
		sDead.act.overflowNotified = true
		sDead.act.mu.Unlock()
		deadApp.scheduleActivationPump()
		deadApp.notifyActivationOverflow(sDead)
		sDead.act.mu.Lock()
		if sDead.act.pumpScheduled || sDead.act.overflowNotified {
			sDead.act.mu.Unlock()
			t.Fatal("!posted callbacks failed to reset pumpScheduled/overflowNotified")
		}
		sDead.act.mu.Unlock()

		// Concurrent multi-goroutine DeliverSecondInstance + drain race stress.
		hcRace := newAsyncTestHeadless(t, Div().ID("act-race"), nil)
		var delivered atomic.Int64
		hcRace.app.OnActivation(func(ActivationEvent) { delivered.Add(1) })
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 32 {
					corebridge.DeliverSecondInstance(hcRace.app, corebridge.SecondInstancePayload{URL: "race://ok"})
				}
			})
		}
		wg.Wait()
		hcRace.Settle()
		if delivered.Load() != 8*32 {
			t.Fatalf("concurrent DeliverSecondInstance delivered = %d, want %d", delivered.Load(), 8*32)
		}
	})
}
