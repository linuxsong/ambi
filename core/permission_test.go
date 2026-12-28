package core

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type permTestPlatform struct {
	platform.Platform
	onStatus   func(ctx context.Context, kind platform.PermissionKind, done func(platform.PermissionStatus, error))
	onRequest  func(ctx context.Context, kind platform.PermissionKind, done func(platform.PermissionStatus, error))
	onSettings func(kind platform.PermissionKind) error
	statusCall int
	reqCall    int
	setCall    int
	mu         sync.Mutex
}

func (p *permTestPlatform) PermissionStatus(ctx context.Context, kind platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	p.mu.Lock()
	p.statusCall++
	fn := p.onStatus
	p.mu.Unlock()
	if fn != nil {
		fn(ctx, kind, done)
		return
	}
	done(platform.PermissionGranted, nil)
}

func (p *permTestPlatform) RequestPermission(ctx context.Context, kind platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	p.mu.Lock()
	p.reqCall++
	fn := p.onRequest
	p.mu.Unlock()
	if fn != nil {
		fn(ctx, kind, done)
		return
	}
	done(platform.PermissionGranted, nil)
}

func (p *permTestPlatform) OpenPermissionSettings(kind platform.PermissionKind) error {
	p.mu.Lock()
	p.setCall++
	fn := p.onSettings
	p.mu.Unlock()
	if fn != nil {
		return fn(kind)
	}
	return nil
}

func TestPermissionMatrixSyncSettingsAndCxSyncForwarding(t *testing.T) {
	t.Run("nil_closed_zero_side_effect_done_nil_and_invalid_kind", func(t *testing.T) {
		var nilApp *App
		nilApp.PermissionStatus(t.Context(), PermissionNotifications, func(PermissionStatus, error) { t.Fatal("nil") })
		nilApp.RequestPermission(t.Context(), PermissionNotifications, func(PermissionStatus, error) { t.Fatal("nil") })
		if !errors.Is(nilApp.OpenPermissionSettings(PermissionNotifications), ErrUnavailable) {
			t.Fatal("nil OpenPermissionSettings must return ErrUnavailable")
		}

		// Cold App with done == nil must have zero side effects: sysOps stays nil,
		// zero platform calls, permStatus untouched.
		coldApp := NewApp()
		t.Cleanup(coldApp.closeApp)
		coldApp.PermissionStatus(t.Context(), PermissionNotifications, nil)
		coldApp.RequestPermission(t.Context(), PermissionNotifications, nil)
		if coldApp.sysOps.Load() != nil {
			t.Fatal("done == nil must not allocate sysOps")
		}
		pp := &permTestPlatform{}
		coldApp.attachPlatform(pp)
		coldApp.PermissionStatus(t.Context(), PermissionNotifications, nil)
		coldApp.RequestPermission(t.Context(), PermissionNotifications, nil)
		if pp.statusCall != 0 || pp.reqCall != 0 || coldApp.sysOps.Load() != nil {
			t.Fatalf("done == nil invoked platform or allocated sysOps: status=%d req=%d sysOps=%v",
				pp.statusCall, pp.reqCall, coldApp.sysOps.Load())
		}

		// Closed App guards.
		closedApp := NewApp()
		closedApp.closeApp()
		closedApp.PermissionStatus(t.Context(), PermissionNotifications, func(PermissionStatus, error) { t.Fatal("closed") })
		closedApp.RequestPermission(t.Context(), PermissionNotifications, func(PermissionStatus, error) { t.Fatal("closed") })
		if !errors.Is(closedApp.OpenPermissionSettings(PermissionNotifications), ErrUnavailable) {
			t.Fatal("closed OpenPermissionSettings must return ErrUnavailable")
		}

		// Invalid PermissionKind & canceled ctx validation.
		hc := newAsyncTestHeadless(t, Div().ID("perm-val"), nil)
		canceledCtx, cancelFn := context.WithCancel(t.Context())
		cancelFn()
		var stCancel, stBad PermissionStatus
		var errCancel, errBad error
		hc.app.PermissionStatus(canceledCtx, PermissionNotifications, func(st PermissionStatus, err error) {
			stCancel, errCancel = st, err
		})
		hc.app.RequestPermission(t.Context(), PermissionKind(99), func(st PermissionStatus, err error) {
			stBad, errBad = st, err
		})
		hc.Settle()
		if stCancel != PermissionUnknown || !errors.Is(errCancel, ErrCanceled) {
			t.Fatalf("canceled PermissionStatus = (%v, %v)", stCancel, errCancel)
		}
		if stBad != PermissionUnsupported || !errors.Is(errBad, ErrUnsupported) {
			t.Fatalf("invalid PermissionKind = (%v, %v)", stBad, errBad)
		}
		if !errors.Is(hc.app.OpenPermissionSettings(PermissionKind(99)), ErrUnsupported) {
			t.Fatal("invalid kind OpenPermissionSettings must return ErrUnsupported")
		}
	})

	t.Run("headless_dual_queue_cancel_and_request_commit", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div().ID("perm-hl"), nil)
		hc.SetPermissionStatus(uint8(PermissionNotifications), uint8(PermissionNotDetermined))
		hc.SetPermissionRequestResult(uint8(PermissionNotifications), uint8(PermissionGranted))

		// Canceled RequestPermission must deliver (PermissionUnknown, ErrCanceled)
		// and MUST NOT mutate permStatus from NotDetermined to Granted.
		ctxQ, cancelQ := context.WithCancel(t.Context())
		var stCancel PermissionStatus
		var errCancel error
		hc.app.RequestPermission(ctxQ, PermissionNotifications, func(st PermissionStatus, err error) {
			stCancel, errCancel = st, err
		})
		cancelQ()
		hc.Settle()
		if stCancel != PermissionUnknown || !errors.Is(errCancel, ErrCanceled) {
			t.Fatalf("queued cancel RequestPermission = (%v, %v)", stCancel, errCancel)
		}
		var stAfterCancel PermissionStatus
		hc.app.PermissionStatus(t.Context(), PermissionNotifications, func(st PermissionStatus, err error) {
			if err != nil {
				t.Errorf("PermissionStatus err = %v", err)
			}
			stAfterCancel = st
		})
		hc.Settle()
		if stAfterCancel != PermissionNotDetermined {
			t.Fatalf("canceled RequestPermission mutated permStatus to %v", stAfterCancel)
		}

		// Uncanceled RequestPermission commits permStatus = Granted via commitOnSuccessUI.
		var stReq, stPost PermissionStatus
		hc.app.RequestPermission(t.Context(), PermissionNotifications, func(st PermissionStatus, err error) {
			if err != nil {
				t.Errorf("RequestPermission err = %v", err)
			}
			stReq = st
		})
		hc.Settle()
		hc.app.PermissionStatus(t.Context(), PermissionNotifications, func(st PermissionStatus, _ error) { stPost = st })
		hc.Settle()
		if stReq != PermissionGranted || stPost != PermissionGranted {
			t.Fatalf("RequestPermission commit = (req=%v post=%v)", stReq, stPost)
		}

		// Missing map entry fallback returns PermissionUnsupported.
		ha := hc.app.ensureSysOps().ensureHeadlessAsync()
		delete(ha.permStatus, PermissionNotifications)
		delete(ha.permRequest, PermissionNotifications)
		var stMiss1, stMiss2 PermissionStatus
		hc.app.PermissionStatus(t.Context(), PermissionNotifications, func(st PermissionStatus, _ error) { stMiss1 = st })
		hc.app.RequestPermission(t.Context(), PermissionNotifications, func(st PermissionStatus, _ error) { stMiss2 = st })
		hc.Settle()
		if stMiss1 != PermissionUnsupported || stMiss2 != PermissionUnsupported {
			t.Fatalf("missing headless perm entries = (%v, %v)", stMiss1, stMiss2)
		}

		// OpenPermissionSettings is strictly synchronous (pendingOps == 0).
		if err := hc.app.OpenPermissionSettings(PermissionNotifications); err != nil {
			t.Fatalf("headless OpenPermissionSettings err = %v", err)
		}
		if hc.app.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatal("OpenPermissionSettings must not create pending async ops")
		}
		opened := hc.PermissionSettingsOpened()
		if len(opened) != 1 || opened[0] != uint8(PermissionNotifications) {
			t.Fatalf("PermissionSettingsOpened = %v", opened)
		}
	})

	t.Run("native_all_enum_statuses_rebind_and_wrap_platform_perm_done_orders_a_and_b", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div().ID("perm-nat"), nil)

		// Entry-level unsupported native platform.
		hc.app.attachPlatform(&bareNoCapPlatform{})
		var stNoPP PermissionStatus
		var errNoPP error
		hc.app.PermissionStatus(t.Context(), PermissionNotifications, func(st PermissionStatus, err error) {
			stNoPP, errNoPP = st, err
		})
		hc.Settle()
		if stNoPP != PermissionUnsupported || !errors.Is(errNoPP, ErrUnsupported) {
			t.Fatalf("no PermissionPlatform = (%v, %v)", stNoPP, errNoPP)
		}
		if !errors.Is(hc.app.OpenPermissionSettings(PermissionNotifications), ErrUnsupported) {
			t.Fatal("no PermissionPlatform OpenPermissionSettings must return ErrUnsupported")
		}

		// Native platform mapping all 5 PermissionStatus values + unknown default.
		for _, tc := range []struct {
			in   platform.PermissionStatus
			want PermissionStatus
		}{
			{platform.PermissionUnknown, PermissionUnknown},
			{platform.PermissionNotDetermined, PermissionNotDetermined},
			{platform.PermissionGranted, PermissionGranted},
			{platform.PermissionDenied, PermissionDenied},
			{platform.PermissionUnsupported, PermissionUnsupported},
			{platform.PermissionStatus(99), PermissionUnknown},
		} {
			hc.app.attachPlatform(&permTestPlatform{
				onStatus: func(_ context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
					done(tc.in, nil)
				},
			})
			var got PermissionStatus
			hc.app.PermissionStatus(t.Context(), PermissionNotifications, func(st PermissionStatus, err error) {
				if err != nil {
					t.Errorf("status(%v) err = %v", tc.in, err)
				}
				got = st
			})
			hc.Settle()
			if got != tc.want {
				t.Fatalf("fromPlatformPermissionStatus(%v) = %v, want %v", tc.in, got, tc.want)
			}
		}

		// Native OpenPermissionSettings forwarding.
		ppSet := &permTestPlatform{}
		hc.app.attachPlatform(ppSet)
		if err := hc.app.OpenPermissionSettings(PermissionNotifications); err != nil || ppSet.setCall != 1 {
			t.Fatalf("native OpenPermissionSettings = (err=%v calls=%d)", err, ppSet.setCall)
		}

		// Headless pending -> rebind to native supported (Denied) & native unsupported.
		hc.app.attachPlatform(nil)
		var stRebindOK PermissionStatus
		var errRebindOK error
		hc.app.RequestPermission(t.Context(), PermissionNotifications, func(st PermissionStatus, err error) {
			stRebindOK, errRebindOK = st, err
		})
		hc.app.attachPlatform(&permTestPlatform{
			onRequest: func(_ context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
				done(platform.PermissionDenied, nil)
			},
		})
		hc.Settle()
		if stRebindOK != PermissionDenied || errRebindOK != nil {
			t.Fatalf("rebind native RequestPermission = (%v, %v)", stRebindOK, errRebindOK)
		}

		hc.app.attachPlatform(nil)
		var stRebindUnsup PermissionStatus
		var errRebindUnsup error
		hc.app.PermissionStatus(t.Context(), PermissionNotifications, func(st PermissionStatus, err error) {
			stRebindUnsup, errRebindUnsup = st, err
		})
		hc.app.attachPlatform(&bareNoCapPlatform{})
		hc.Settle()
		if stRebindUnsup != PermissionUnsupported || !errors.Is(errRebindUnsup, ErrUnsupported) {
			t.Fatalf("rebind unsupported PermissionStatus = (%v, %v)", stRebindUnsup, errRebindUnsup)
		}

		// Deterministic Order A for wrapPlatformPermDone:
		// queue[0] runs op.abortLifecycle(); queue[1] is platform done posted while op was Active.
		// Draining deterministically hits `if op.isSettled() || !a.canAcceptWindow() { return }`.
		hcA := newAsyncTestHeadless(t, Div().ID("order-a"), nil)
		var capDoneA func(platform.PermissionStatus, error)
		hcA.app.attachPlatform(&permTestPlatform{
			onStatus: func(_ context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
				capDoneA = done
			},
		})
		var callsA int
		hcA.app.PermissionStatus(t.Context(), PermissionNotifications, func(PermissionStatus, error) {
			callsA++
		})
		sA := hcA.app.sysOps.Load()
		var opA *sysAsyncOp
		for op := range sA.inflight {
			opA = op
		}
		if opA == nil || capDoneA == nil {
			t.Fatal("Order A setup failed")
		}
		hcA.app.postExternalIfAliveWithDrop(func() { opA.abortLifecycle() }, nil)
		capDoneA(platform.PermissionGranted, nil)
		hcA.app.drainExternalPosts()
		if callsA != 0 || sA.pendingOps.Load() != 0 {
			t.Fatalf("Order A = (calls=%d pending=%d), want (0, 0)", callsA, sA.pendingOps.Load())
		}

		// Deterministic Order B for wrapPlatformPermDone:
		// queue[0] is platform done; then cancel() sets op.ctx.Err() != nil;
		// immediate synchronous drainExternalPosts() deterministically hits
		// `if op.ctx.Err() != nil { op.finishOnUI(ErrCanceled); return }`.
		hcB := newAsyncTestHeadless(t, Div().ID("order-b"), nil)
		var capDoneB func(platform.PermissionStatus, error)
		hcB.app.attachPlatform(&permTestPlatform{
			onRequest: func(_ context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
				capDoneB = done
			},
		})
		ctxB, cancelB := context.WithCancel(t.Context())
		var callsB int
		var stB PermissionStatus
		var errB error
		hcB.app.RequestPermission(ctxB, PermissionNotifications, func(st PermissionStatus, err error) {
			callsB++
			stB, errB = st, err
		})
		capDoneB(platform.PermissionGranted, nil)
		// Duplicate call hits outer once.CompareAndSwap fast return.
		capDoneB(platform.PermissionDenied, nil)
		cancelB()
		hcB.app.drainExternalPosts()
		hcB.Settle()
		if callsB != 1 || stB != PermissionUnknown || !errors.Is(errB, ErrCanceled) || hcB.app.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("Order B = (calls=%d st=%v err=%v pending=%d)", callsB, stB, errB, hcB.app.sysOps.Load().pendingOps.Load())
		}
	})

	t.Run("cx_permission_async_and_4_sync_forwarding_helpers", func(t *testing.T) {
		var nilCx *Cx
		nilCx.PermissionStatus(t.Context(), PermissionNotifications, nil)
		nilCx.RequestPermission(t.Context(), PermissionNotifications, nil)
		nilCx.PermissionStatus(t.Context(), PermissionNotifications, func(*Cx, PermissionStatus, error) { t.Fatal("nil") })
		nilCx.RequestPermission(t.Context(), PermissionNotifications, func(*Cx, PermissionStatus, error) { t.Fatal("nil") })
		if nilCx.NotificationCapabilities() != (NotificationCapabilities{}) ||
			!errors.Is(nilCx.DismissNotification("x"), ErrUnavailable) ||
			!errors.Is(nilCx.DismissAllNotifications(), ErrUnavailable) ||
			!errors.Is(nilCx.OpenPermissionSettings(PermissionNotifications), ErrUnavailable) {
			t.Fatal("nil Cx sync forwarding failed")
		}

		hc := newAsyncTestHeadless(t, Div().ID("cx-perm"), nil)
		off := &Cx{app: hc.app, win: hc.win, offline: &offlineNodeCtx{}}
		off.PermissionStatus(t.Context(), PermissionNotifications, func(*Cx, PermissionStatus, error) { t.Fatal("off") })
		off.RequestPermission(t.Context(), PermissionNotifications, func(*Cx, PermissionStatus, error) { t.Fatal("off") })
		if off.NotificationCapabilities() != (NotificationCapabilities{}) ||
			!errors.Is(off.DismissNotification("x"), ErrUnavailable) ||
			!errors.Is(off.DismissAllNotifications(), ErrUnavailable) ||
			!errors.Is(off.OpenPermissionSettings(PermissionNotifications), ErrUnavailable) {
			t.Fatal("offline Cx sync forwarding failed")
		}

		var st1, st2, stCancel PermissionStatus
		var e1, e2, eCancel error
		canceledCtx, cancelFn := context.WithCancel(t.Context())
		cancelFn()
		hc.win.Run(func(cx *Cx) {
			cx.PermissionStatus(t.Context(), PermissionNotifications, nil)
			cx.RequestPermission(t.Context(), PermissionNotifications, nil)
			cx.PermissionStatus(t.Context(), PermissionNotifications, func(cbCx *Cx, st PermissionStatus, err error) {
				if cbCx != nil {
					st1, e1 = st, err
				}
			})
			cx.RequestPermission(t.Context(), PermissionNotifications, func(cbCx *Cx, st PermissionStatus, err error) {
				if cbCx != nil {
					st2, e2 = st, err
				}
			})
			cx.RequestPermission(canceledCtx, PermissionNotifications, func(_ *Cx, st PermissionStatus, err error) {
				stCancel, eCancel = st, err
			})
			if !cx.NotificationCapabilities().Supported {
				t.Error("live Cx.NotificationCapabilities not supported")
			}
			if err := cx.DismissNotification("missing-ok"); err != nil {
				t.Errorf("live Cx.DismissNotification err = %v", err)
			}
			if err := cx.DismissAllNotifications(); err != nil {
				t.Errorf("live Cx.DismissAllNotifications err = %v", err)
			}
			if err := cx.OpenPermissionSettings(PermissionNotifications); err != nil {
				t.Errorf("live Cx.OpenPermissionSettings err = %v", err)
			}
		})
		hc.Settle()
		if st1 != PermissionGranted || e1 != nil || st2 != PermissionGranted || e2 != nil ||
			stCancel != PermissionUnknown || !errors.Is(eCancel, ErrCanceled) {
			t.Fatalf("live Cx permission = (%v/%v, %v/%v, %v/%v)", st1, e1, st2, e2, stCancel, eCancel)
		}

		// Unmount while Cx.PermissionStatus is in-flight -> silent drop.
		appU := NewApp()
		t.Cleanup(appU.closeApp)
		var holdDone func(platform.PermissionStatus, error)
		entered := make(chan struct{})
		appU.attachPlatform(&permTestPlatform{
			onStatus: func(_ context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
				holdDone = done
				close(entered)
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
						cx.PermissionStatus(t.Context(), PermissionNotifications, func(*Cx, PermissionStatus, error) {
							unmountCalls++
						})
					}}
				})
			}),
		})
		t.Cleanup(hcU.Close)
		waitUntil(t, time.Second, func() bool {
			select {
			case <-entered:
				return true
			default:
				return false
			}
		}, "Cx.PermissionStatus entered")
		hcU.Run(func(any) { show.Set(false) })
		holdDone(platform.PermissionGranted, nil)
		hcU.Settle()
		if unmountCalls != 0 || appU.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("unmounted Cx.PermissionStatus = (calls=%d pending=%d)", unmountCalls, appU.sysOps.Load().pendingOps.Load())
		}
	})
}
