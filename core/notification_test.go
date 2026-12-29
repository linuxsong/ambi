package core

import (
	"context"
	"errors"
	"image"
	"image/color"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type notifTestPlatform struct {
	stubPlainPlatform
	caps         platform.NotificationCapabilities
	onSend       func(ctx context.Context, spec platform.NotificationSpec, done func(error))
	onDismiss    func(id string) error
	onDismissAll func() error
	sentSpecs    []platform.NotificationSpec
	dismissedIDs []string
	dismissAlls  int
	mu           sync.Mutex
}

func (p *notifTestPlatform) NotificationCapabilities() platform.NotificationCapabilities {
	return p.caps
}

func (p *notifTestPlatform) SendNotification(ctx context.Context, spec platform.NotificationSpec, done func(error)) {
	p.mu.Lock()
	p.sentSpecs = append(p.sentSpecs, spec)
	onSend := p.onSend
	p.mu.Unlock()
	if onSend != nil {
		onSend(ctx, spec, done)
		return
	}
	done(nil)
}

func (p *notifTestPlatform) DismissNotification(id string) error {
	p.mu.Lock()
	p.dismissedIDs = append(p.dismissedIDs, id)
	fn := p.onDismiss
	p.mu.Unlock()
	if fn != nil {
		return fn(id)
	}
	return nil
}

func (p *notifTestPlatform) DismissAllNotifications() error {
	p.mu.Lock()
	p.dismissAlls++
	fn := p.onDismissAll
	p.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}

func TestNotificationTwoPhaseF03IconRecheckAsyncDismissAndIdentity(t *testing.T) {
	t.Run("nil_closed_cold_capabilities_and_identity", func(t *testing.T) {
		var nilApp *App
		if nilApp.NotificationCapabilities() != (NotificationCapabilities{}) {
			t.Fatal("nil NotificationCapabilities must be zero")
		}
		if nilApp.Identity() != (AppIdentity{}) {
			t.Fatal("nil Identity must be zero")
		}
		nilApp.SendNotification(t.Context(), Notification{Title: "hi"}, func(error) { t.Fatal("nil Send") })
		if !errors.Is(nilApp.DismissNotification("n1"), ErrUnavailable) {
			t.Fatal("nil DismissNotification must return ErrUnavailable")
		}
		if !errors.Is(nilApp.DismissAllNotifications(), ErrUnavailable) {
			t.Fatal("nil DismissAllNotifications must return ErrUnavailable")
		}

		// Cold headless app: NotificationCapabilities and Identity do NOT allocate sysOps.
		coldApp := NewApp()
		t.Cleanup(coldApp.closeApp)
		caps := coldApp.NotificationCapabilities()
		if !caps.Supported || !caps.Actions || !caps.TextInput || !caps.Sound || !caps.Urgency || caps.MaxActions != 4 {
			t.Fatalf("cold headless NotificationCapabilities = %+v", caps)
		}
		if coldApp.Identity() != (AppIdentity{}) || coldApp.sysOps.Load() != nil {
			t.Fatalf("cold Identity/NotificationCapabilities allocated sysOps: %v", coldApp.sysOps.Load())
		}
		coldApp.verifyCtx = &verifyReadContext{app: coldApp}
		if coldApp.NotificationCapabilities() != (NotificationCapabilities{}) {
			t.Fatal("VerifyReadOnly NotificationCapabilities must be zero")
		}
		coldApp.verifyCtx = nil

		// Native platform without NotificationPlatform returns zero capabilities.
		coldApp.attachPlatform(&bareNoCapPlatform{})
		if coldApp.NotificationCapabilities() != (NotificationCapabilities{}) {
			t.Fatal("platform without NotificationPlatform must report zero capabilities")
		}
		// Native platform with NotificationPlatform projects capabilities.
		coldApp.attachPlatform(&notifTestPlatform{
			caps: platform.NotificationCapabilities{Supported: true, RequiresPackage: true, Actions: true, MaxActions: 2},
		})
		gotCaps := coldApp.NotificationCapabilities()
		if !gotCaps.Supported || !gotCaps.RequiresPackage || !gotCaps.Actions || gotCaps.MaxActions != 2 {
			t.Fatalf("native NotificationCapabilities = %+v", gotCaps)
		}

		// Closed app guards.
		coldApp.closeApp()
		if coldApp.NotificationCapabilities() != (NotificationCapabilities{}) {
			t.Fatal("closed NotificationCapabilities must be zero")
		}
		coldApp.SendNotification(t.Context(), Notification{Title: "hi"}, func(error) { t.Fatal("closed Send") })
		if !errors.Is(coldApp.DismissNotification("n1"), ErrUnavailable) ||
			!errors.Is(coldApp.DismissAllNotifications(), ErrUnavailable) {
			t.Fatal("closed Dismiss must return ErrUnavailable")
		}

		// Internal HeadlessConfig.Identity seam: honored when ownsApp==true, ignored when ownsApp==false.
		hcID := newHeadlessCore(corebridge.HeadlessConfig{
			Root:     Div().ID("id-owned"),
			Identity: corebridge.AppIdentityDTO{ID: "com.ambi.demo", Name: "Demo", Version: "1.2.3"},
		})
		t.Cleanup(hcID.Close)
		wantID := AppIdentity{ID: "com.ambi.demo", Name: "Demo", Version: "1.2.3"}
		if hcID.app.Identity() != wantID {
			t.Fatalf("owned HeadlessConfig.Identity = %+v, want %+v", hcID.app.Identity(), wantID)
		}
		sharedApp := NewApp()
		t.Cleanup(sharedApp.closeApp)
		hcShared := newHeadlessCore(corebridge.HeadlessConfig{
			App:      sharedApp,
			Root:     Div().ID("id-shared"),
			Identity: corebridge.AppIdentityDTO{ID: "ignored", Name: "Ignored"},
		})
		t.Cleanup(hcShared.Close)
		if sharedApp.Identity() != (AppIdentity{}) {
			t.Fatalf("shared App must ignore HeadlessConfig.Identity, got %+v", sharedApp.Identity())
		}
	})

	t.Run("validation_auto_id_actions_freeze_and_enums", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div().ID("notif-val"), nil)

		// Validation failures: canceled ctx, blank title, NUL field, blank/NUL actions, invalid icon.
		canceledCtx, cancelFn := context.WithCancel(t.Context())
		cancelFn()
		var errCanceled error
		hc.app.SendNotification(canceledCtx, Notification{Title: "ok"}, func(err error) { errCanceled = err })
		badNotifs := []Notification{
			{Title: "   "},
			{ID: "bad\x00id", Title: "ok"},
			{Title: "ok", Body: "x\x00y"},
			{Title: "ok", Actions: []NotificationAction{{ID: " ", Label: "Reply"}}},
			{Title: "ok", Actions: []NotificationAction{{ID: "a1", Label: "  "}}},
			{Title: "ok", Actions: []NotificationAction{{ID: "a1", Label: "Go", TextInputPlaceholder: "x\x00"}}},
			{Title: "ok", Icon: (*image.RGBA)(nil)},
		}
		badErrs := make([]error, len(badNotifs))
		for i, n := range badNotifs {
			hc.app.SendNotification(t.Context(), n, func(err error) { badErrs[i] = err })
		}
		hc.Settle()
		if !errors.Is(errCanceled, ErrCanceled) {
			t.Fatalf("canceled SendNotification = %v", errCanceled)
		}
		for i, err := range badErrs {
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("badNotifs[%d] err = %v, want ErrInvalidInput", i, err)
			}
		}

		// Auto ID collision avoidance across BOTH settled activeNotifs (hasNotification)
		// and in-flight pending map: settle "notif-1", enqueue pending "notif-2",
		// then auto-allocate -> must skip both and pick "notif-3".
		var e1, e2, e3 error
		acts := []NotificationAction{{ID: "reply", Label: "Reply", TextInputPlaceholder: "Type...", Destructive: true}}
		hc.app.SendNotification(t.Context(), Notification{
			ID:           "notif-1",
			Title:        "Manual 1",
			Urgency:      NotificationUrgencyCritical,
			Presentation: NotificationPresentationBanner,
			Actions:      acts,
		}, func(err error) { e1 = err })
		// Mutate caller slice immediately after SendNotification to verify freeze.
		acts[0].Label = "MUTATED"
		hc.Settle()
		hc.app.SendNotification(t.Context(), Notification{
			ID:    "notif-2",
			Title: "Pending 2",
		}, func(err error) { e2 = err })
		hc.app.SendNotification(t.Context(), Notification{
			Title:        "Auto skips settled notif-1 and pending notif-2",
			Urgency:      NotificationUrgencyNormal,
			Presentation: NotificationPresentationSilent,
		}, func(err error) { e3 = err })
		hc.Settle()
		if e1 != nil || e2 != nil || e3 != nil {
			t.Fatalf("send errors = (%v, %v, %v)", e1, e2, e3)
		}
		got := hc.Notifications()
		if len(got) != 3 || got[0].ID != "notif-1" || got[0].Actions[0].Label != "Reply" || got[1].ID != "notif-2" || got[2].ID != "notif-3" {
			t.Fatalf("auto ID & freeze mismatch: %+v", got)
		}

		// Same ID replaces in place (unique IDs preserved).
		hc.app.SendNotification(t.Context(), Notification{
			ID:           "notif-1",
			Title:        "Replaced 1",
			Urgency:      NotificationUrgencyLow,
			Presentation: NotificationPresentationDefault,
		}, nil)
		hc.Settle()
		got = hc.Notifications()
		if len(got) != 3 || got[0].ID != "notif-1" || got[0].Title != "Replaced 1" {
			t.Fatalf("in-place replace mismatch: %+v", got)
		}

		// Verify all Urgency and Presentation enum switch cases against native platform.
		np := &notifTestPlatform{caps: platform.NotificationCapabilities{Supported: true}}
		hcNat := newAsyncTestHeadless(t, Div().ID("notif-enum"), nil)
		hcNat.app.attachPlatform(np)
		for _, tc := range []struct {
			u      NotificationUrgency
			p      NotificationPresentation
			wantU  platform.NotificationUrgency
			wantP  platform.NotificationPresentation
			wantSi bool
		}{
			{NotificationUrgencyLow, NotificationPresentationDefault, platform.NotificationUrgencyLow, platform.NotificationPresentationDefault, false},
			{NotificationUrgencyNormal, NotificationPresentationBanner, platform.NotificationUrgencyNormal, platform.NotificationPresentationBanner, false},
			{NotificationUrgencyCritical, NotificationPresentationSilent, platform.NotificationUrgencyCritical, platform.NotificationPresentationSilent, true},
			{NotificationUrgency(99), NotificationPresentation(99), platform.NotificationUrgencyLow, platform.NotificationPresentationDefault, false},
		} {
			hcNat.app.SendNotification(t.Context(), Notification{
				Title:        "enum",
				Urgency:      tc.u,
				Presentation: tc.p,
				Actions:      []NotificationAction{{ID: "k", Label: "L"}},
			}, nil)
		}
		hcNat.Settle()
		if len(np.sentSpecs) != 4 {
			t.Fatalf("native sentSpecs = %d, want 4", len(np.sentSpecs))
		}
		for i, want := range []struct {
			u  platform.NotificationUrgency
			p  platform.NotificationPresentation
			si bool
		}{
			{platform.NotificationUrgencyLow, platform.NotificationPresentationDefault, false},
			{platform.NotificationUrgencyNormal, platform.NotificationPresentationBanner, false},
			{platform.NotificationUrgencyCritical, platform.NotificationPresentationSilent, true},
			{platform.NotificationUrgencyLow, platform.NotificationPresentationDefault, false},
		} {
			sp := np.sentSpecs[i]
			if sp.Urgency != want.u || sp.Presentation != want.p || sp.Silent != want.si {
				t.Fatalf("spec[%d] = (u=%v p=%v silent=%v), want (%v %v %v)", i, sp.Urgency, sp.Presentation, sp.Silent, want.u, want.p, want.si)
			}
		}
	})

	t.Run("same_turn_dismiss_click_cancel_no_ghost_and_icon_limit_rebind", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div().ID("notif-ghost"), nil)

		// No-icon same-turn DismissNotification -> ErrCanceled and zero ghost notification.
		var eDis error
		hc.app.SendNotification(t.Context(), Notification{ID: "d1", Title: "Ghost1"}, func(err error) { eDis = err })
		// Invalid validation on same ID must NOT cancel pending "d1".
		var eBad error
		hc.app.SendNotification(t.Context(), Notification{ID: "d1", Title: "   "}, func(err error) { eBad = err })
		if err := hc.app.DismissNotification("d1"); err != nil {
			t.Fatalf("DismissNotification(d1) err = %v", err)
		}
		hc.Settle()
		if !errors.Is(eDis, ErrCanceled) || !errors.Is(eBad, ErrInvalidInput) || len(hc.Notifications()) != 0 {
			t.Fatalf("same-turn dismiss = (eDis=%v eBad=%v active=%+v)", eDis, eBad, hc.Notifications())
		}

		// Same-turn DismissAllNotifications and ClickNotification cancel pending without ghost.
		var eAll, eClick, eQueueCancel error
		hc.app.SendNotification(t.Context(), Notification{ID: "a1", Title: "A1"}, func(err error) { eAll = err })
		if err := hc.app.DismissAllNotifications(); err != nil {
			t.Fatalf("DismissAllNotifications err = %v", err)
		}
		hc.app.SendNotification(t.Context(), Notification{ID: "c1", Title: "C1"}, func(err error) { eClick = err })
		hc.ClickNotification("c1")
		ctxQ, cancelQ := context.WithCancel(t.Context())
		hc.app.SendNotification(ctxQ, Notification{ID: "q1", Title: "Q1"}, func(err error) { eQueueCancel = err })
		cancelQ()
		hc.Settle()
		if !errors.Is(eAll, ErrCanceled) || !errors.Is(eClick, ErrCanceled) || !errors.Is(eQueueCancel, ErrCanceled) || len(hc.Notifications()) != 0 {
			t.Fatalf("same-turn cancel/click/all = (%v %v %v active=%+v)", eAll, eClick, eQueueCancel, hc.Notifications())
		}

		// Invalid DismissNotification IDs.
		if !errors.Is(hc.app.DismissNotification("   "), ErrInvalidInput) ||
			!errors.Is(hc.app.DismissNotification("a\x00b"), ErrInvalidInput) {
			t.Fatal("DismissNotification must reject blank/NUL id")
		}

		// maxNotificationIconPNGBytes = 16 deterministically hits ErrDataTooLarge.
		origMax := maxNotificationIconPNGBytes
		maxNotificationIconPNGBytes = 16
		t.Cleanup(func() { maxNotificationIconPNGBytes = origMax })
		var eTooLarge error
		hc.app.SendNotification(t.Context(), Notification{
			ID:    "big-icon",
			Title: "TooLarge",
			Icon:  makeShareTestRGBA(),
		}, func(err error) { eTooLarge = err })
		hc.Settle()
		if !errors.Is(eTooLarge, ErrDataTooLarge) {
			t.Fatalf("small maxNotificationIconPNGBytes err = %v, want ErrDataTooLarge", eTooLarge)
		}
		maxNotificationIconPNGBytes = origMax

		makeNoisyIcon := func(w, h int) *image.RGBA {
			img := image.NewRGBA(image.Rect(0, 0, w, h))
			for y := range h {
				for x := range w {
					img.SetRGBA(x, y, color.RGBA{
						R: uint8((x*37 + y*17) ^ (x >> 1)),
						G: uint8((x*13 + y*53) ^ (y >> 1)),
						B: uint8((x*29 + y*41) ^ ((x + y) >> 2)),
						A: 255,
					})
				}
			}
			return img
		}
		noisyIcon := makeNoisyIcon(128, 128)

		// 1) In-flight icon send superseded by same-ID new send.
		var eOldIcon, eNewIcon error
		hc.app.SendNotification(t.Context(), Notification{ID: "rep", Title: "Old", Icon: noisyIcon}, func(err error) { eOldIcon = err })
		hc.app.SendNotification(t.Context(), Notification{ID: "rep", Title: "New", Icon: makeShareTestRGBA()}, func(err error) { eNewIcon = err })
		hc.Settle()
		if !errors.Is(eOldIcon, ErrCanceled) || eNewIcon != nil {
			t.Fatalf("icon supersede = (old=%v new=%v)", eOldIcon, eNewIcon)
		}
		if len(hc.app.sysOps.Load().notif.pending) != 0 || hc.app.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatal("pending/pendingOps leaked after icon supersede")
		}

		// 2) In-flight icon send canceled by DismissNotification.
		hc.ClearNotifications()
		var eIconDismiss error
		hc.app.SendNotification(t.Context(), Notification{ID: "icon-dismiss", Title: "DismissMe", Icon: noisyIcon}, func(err error) { eIconDismiss = err })
		if err := hc.app.DismissNotification("icon-dismiss"); err != nil {
			t.Fatalf("DismissNotification(icon-dismiss) err = %v", err)
		}
		hc.Settle()
		if !errors.Is(eIconDismiss, ErrCanceled) || len(hc.Notifications()) != 0 ||
			len(hc.app.sysOps.Load().notif.pending) != 0 || hc.app.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("in-flight icon DismissNotification = (err=%v active=%d pending=%d ops=%d)",
				eIconDismiss, len(hc.Notifications()), len(hc.app.sysOps.Load().notif.pending), hc.app.sysOps.Load().pendingOps.Load())
		}

		// 3) In-flight icon send canceled by DismissAllNotifications.
		var eIconDismissAll error
		hc.app.SendNotification(t.Context(), Notification{ID: "icon-dismiss-all", Title: "DismissAll", Icon: noisyIcon}, func(err error) { eIconDismissAll = err })
		if err := hc.app.DismissAllNotifications(); err != nil {
			t.Fatalf("DismissAllNotifications err = %v", err)
		}
		hc.Settle()
		if !errors.Is(eIconDismissAll, ErrCanceled) || len(hc.Notifications()) != 0 ||
			len(hc.app.sysOps.Load().notif.pending) != 0 || hc.app.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("in-flight icon DismissAllNotifications = (err=%v active=%d pending=%d ops=%d)",
				eIconDismissAll, len(hc.Notifications()), len(hc.app.sysOps.Load().notif.pending), hc.app.sysOps.Load().pendingOps.Load())
		}

		// 4) In-flight icon send silently aborted by Close (owned App).
		hcCloseIcon := newHeadlessCore(corebridge.HeadlessConfig{Root: Div().ID("icon-close")})
		var closeIconCalls atomic.Int32
		hcCloseIcon.app.SendNotification(t.Context(), Notification{ID: "icon-close", Title: "CloseMe", Icon: noisyIcon}, func(error) {
			closeIconCalls.Add(1)
		})
		sCloseIcon := hcCloseIcon.app.sysOps.Load()
		hcCloseIcon.Close()
		waitUntil(t, 2*time.Second, func() bool {
			return sCloseIcon.pendingOps.Load() == 0
		}, "in-flight icon send lease released after Close")
		if closeIconCalls.Load() != 0 || len(sCloseIcon.notif.pending) != 0 {
			t.Fatalf("in-flight icon Close = (calls=%d pending=%d)", closeIconCalls.Load(), len(sCloseIcon.notif.pending))
		}

		// Headless pending -> rebind 3 states on commitPendingNotificationOnUI:
		// 1. Rebind to platform without NotificationPlatform -> ErrUnsupported.
		hcR1 := newAsyncTestHeadless(t, Div().ID("r1"), nil)
		var r1Err error
		hcR1.app.SendNotification(t.Context(), Notification{Title: "R1"}, func(err error) { r1Err = err })
		hcR1.app.attachPlatform(&bareNoCapPlatform{})
		hcR1.Settle()
		if !errors.Is(r1Err, ErrUnsupported) {
			t.Fatalf("rebind no NotificationPlatform err = %v", r1Err)
		}
		// Also verify entry-level no-NotificationPlatform and RequiresPackage without Identity.ID.
		var eEntryNoNP error
		hcR1.app.SendNotification(t.Context(), Notification{Title: "E1"}, func(err error) { eEntryNoNP = err })
		hcR1.Settle()
		if !errors.Is(eEntryNoNP, ErrUnsupported) ||
			!errors.Is(hcR1.app.DismissNotification("x"), ErrUnsupported) ||
			!errors.Is(hcR1.app.DismissAllNotifications(), ErrUnsupported) {
			t.Fatalf("native no NotificationPlatform entry/dismiss failed: %v", eEntryNoNP)
		}

		// 2. Rebind to RequiresPackage platform without Identity.ID -> ErrUnavailable (and !Supported -> ErrUnsupported).
		hcR2 := newAsyncTestHeadless(t, Div().ID("r2"), nil)
		var r2Err error
		hcR2.app.SendNotification(t.Context(), Notification{Title: "R2"}, func(err error) { r2Err = err })
		reqPkgPlat := &notifTestPlatform{caps: platform.NotificationCapabilities{Supported: true, RequiresPackage: true}}
		hcR2.app.attachPlatform(reqPkgPlat)
		hcR2.Settle()
		if !errors.Is(r2Err, ErrUnavailable) {
			t.Fatalf("rebind RequiresPackage without Identity err = %v, want ErrUnavailable", r2Err)
		}
		var r2EntryErr error
		hcR2.app.SendNotification(t.Context(), Notification{Title: "R2b"}, func(err error) { r2EntryErr = err })
		hcR2.Settle()
		if !errors.Is(r2EntryErr, ErrUnavailable) ||
			!errors.Is(hcR2.app.DismissNotification("x"), ErrUnavailable) ||
			!errors.Is(hcR2.app.DismissAllNotifications(), ErrUnavailable) {
			t.Fatalf("entry RequiresPackage without Identity = %v", r2EntryErr)
		}
		// !Supported && !RequiresPackage -> ErrUnsupported.
		hcR2.app.attachPlatform(&notifTestPlatform{caps: platform.NotificationCapabilities{Supported: false}})
		var r2Unsup error
		hcR2.app.SendNotification(t.Context(), Notification{Title: "R2c"}, func(err error) { r2Unsup = err })
		hcR2.Settle()
		if !errors.Is(r2Unsup, ErrUnsupported) {
			t.Fatalf("Supported=false err = %v, want ErrUnsupported", r2Unsup)
		}

		// 3. Rebind with valid Identity + Icon -> full native commit with PNG bytes + native Dismiss*.
		hcR3 := newHeadlessCore(corebridge.HeadlessConfig{
			Root:     Div().ID("r3"),
			Identity: corebridge.AppIdentityDTO{ID: "com.ambi.app"},
		})
		t.Cleanup(hcR3.Close)
		var r3Err error
		hcR3.app.SendNotification(t.Context(), Notification{
			ID:    "icon-rebind",
			Title: "R3",
			Icon:  makeShareTestRGBA(),
		}, func(err error) { r3Err = err })
		okPlat := &notifTestPlatform{caps: platform.NotificationCapabilities{Supported: true, RequiresPackage: true}}
		hcR3.app.attachPlatform(okPlat)
		hcR3.Settle()
		if r3Err != nil || len(okPlat.sentSpecs) != 1 || len(okPlat.sentSpecs[0].IconPNG) == 0 {
			t.Fatalf("rebind full icon native commit = (err=%v specs=%d)", r3Err, len(okPlat.sentSpecs))
		}
		if err := hcR3.app.DismissNotification("icon-rebind"); err != nil {
			t.Fatalf("native DismissNotification err = %v", err)
		}
		if err := hcR3.app.DismissAllNotifications(); err != nil {
			t.Fatalf("native DismissAllNotifications err = %v", err)
		}
		if len(okPlat.dismissedIDs) != 1 || okPlat.dismissAlls != 1 {
			t.Fatalf("native dismiss counts = (%v, %d)", okPlat.dismissedIDs, okPlat.dismissAlls)
		}
	})

	t.Run("cx_send_notification_live_cancel_unmount_and_nil_offline", func(t *testing.T) {
		var nilCx *Cx
		nilCx.SendNotification(t.Context(), Notification{Title: "nil"}, func(*Cx, error) {
			t.Fatal("nil Cx.SendNotification must not call done")
		})
		hc := newAsyncTestHeadless(t, Div().ID("cx-notif"), nil)
		off := &Cx{app: hc.app, win: hc.win, offline: &offlineNodeCtx{}}
		off.SendNotification(t.Context(), Notification{Title: "off"}, func(*Cx, error) {
			t.Fatal("offline Cx.SendNotification must not call done")
		})

		var liveOK int
		var cancelErr error
		canceledCtx, cancelFn := context.WithCancel(t.Context())
		cancelFn()
		hc.win.Run(func(cx *Cx) {
			cx.SendNotification(t.Context(), Notification{ID: "cx-ok", Title: "Hello"}, func(cbCx *Cx, err error) {
				if cbCx != nil && err == nil {
					liveOK++
				}
			})
			cx.SendNotification(canceledCtx, Notification{ID: "cx-cancel", Title: "Bye"}, func(_ *Cx, err error) {
				cancelErr = err
			})
		})
		hc.Settle()
		if liveOK != 1 || !errors.Is(cancelErr, ErrCanceled) {
			t.Fatalf("Cx.SendNotification live/cancel = (%d, %v)", liveOK, cancelErr)
		}

		// Unmount while native SendNotification is in-flight -> silent drop.
		appU := NewApp()
		t.Cleanup(appU.closeApp)
		var holdDone atomic.Pointer[func(error)]
		appU.attachPlatform(&notifTestPlatform{
			caps: platform.NotificationCapabilities{Supported: true},
			onSend: func(_ context.Context, _ platform.NotificationSpec, done func(error)) {
				holdDone.Store(&done)
			},
		})
		show := NewState(true)
		var unmountCalls int
		hcU := newHeadlessCore(corebridge.HeadlessConfig{
			App: appU,
			Root: Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div().ID("gone")
				}
				return Mount(func(*InitContext) *asyncMountComp {
					return &asyncMountComp{onMount: func(cx *Cx) {
						cx.SendNotification(t.Context(), Notification{Title: "Unmount"}, func(*Cx, error) {
							unmountCalls++
						})
					}}
				})
			}),
		})
		t.Cleanup(hcU.Close)
		waitUntil(t, time.Second, func() bool { return holdDone.Load() != nil }, "Cx.SendNotification in-flight")
		hcU.Run(func(any) { show.Set(false) })
		(*holdDone.Load())(nil)
		hcU.Settle()
		if unmountCalls != 0 || appU.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("unmounted Cx.SendNotification = (calls=%d pending=%d)", unmountCalls, appU.sysOps.Load().pendingOps.Load())
		}
	})

	t.Run("native_explicit_notif_id_watermark_prevents_auto_id_collision", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div().ID("notif-wm"), nil)
		np := &notifTestPlatform{caps: platform.NotificationCapabilities{Supported: true}}
		hc.app.attachPlatform(np)

		// Send and complete explicit "notif-1" and "notif-5" on native platform.
		for _, id := range []string{"notif-1", "notif-5"} {
			var sendErr error
			hc.app.SendNotification(t.Context(), Notification{ID: id, Title: "Explicit " + id}, func(err error) { sendErr = err })
			hc.Settle()
			if sendErr != nil {
				t.Fatalf("explicit SendNotification(%q) err = %v", id, sendErr)
			}
		}
		// Lower explicit ID ("notif-2"), non-matching/malformed IDs, and MaxUint64
		// MUST NOT lower, corrupt, or wrap the monotonic watermark (still 5).
		for _, id := range []string{
			"notif-2",
			"custom",
			"notif-",
			"notif-0",
			"notif-01",
			"notif-abc",
			"notif-1a",
			"notif-18446744073709551615",
			"notif-99999999999999999999999999",
		} {
			var sendErr error
			hc.app.SendNotification(t.Context(), Notification{ID: id, Title: "NonAdvancing " + id}, func(err error) { sendErr = err })
			hc.Settle()
			if sendErr != nil {
				t.Fatalf("explicit SendNotification(%q) err = %v", id, sendErr)
			}
		}
		// Subsequent empty-ID send MUST allocate "notif-6", never colliding with "notif-1" or "notif-5".
		var autoErr error
		hc.app.SendNotification(t.Context(), Notification{Title: "AutoAfterExplicit"}, func(err error) { autoErr = err })
		hc.Settle()
		if autoErr != nil {
			t.Fatalf("auto-ID SendNotification err = %v", autoErr)
		}
		gotID := np.sentSpecs[len(np.sentSpecs)-1].ID
		if gotID != "notif-6" {
			t.Fatalf("native auto-allocated ID after notif-1/notif-5 = %q, want %q", gotID, "notif-6")
		}
	})
}
