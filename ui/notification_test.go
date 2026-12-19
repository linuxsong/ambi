package ui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type fakeNotificationPlatform struct {
	platform.Platform
	mu        sync.Mutex
	wake      chan struct{}
	posted    []func()
	caps      platform.NotificationCapabilities
	sent      []platform.NotificationSpec
	dismissed []string
	allGone   int
	status    platform.PermissionStatus
	reqResult platform.PermissionStatus
	settings  []platform.PermissionKind
}

func (f *fakeNotificationPlatform) Post(fn func()) {
	f.mu.Lock()
	f.posted = append(f.posted, fn)
	f.mu.Unlock()
	if f.wake != nil {
		select {
		case f.wake <- struct{}{}:
		default:
		}
	}
}

func (f *fakeNotificationPlatform) drain() {
	for {
		f.mu.Lock()
		q := f.posted
		f.posted = nil
		f.mu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, fn := range q {
			fn()
		}
	}
}

func (f *fakeNotificationPlatform) waitForPost(t *testing.T) {
	t.Helper()
	select {
	case <-f.wake:
		f.drain()
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for notification callback")
	}
}

func (f *fakeNotificationPlatform) NotificationCapabilities() platform.NotificationCapabilities {
	return f.caps
}

func (f *fakeNotificationPlatform) SendNotification(ctx context.Context, spec platform.NotificationSpec, done func(error)) {
	if ctx != nil && ctx.Err() != nil {
		f.Post(func() {
			if done != nil {
				done(platform.ErrCanceled)
			}
		})
		return
	}
	f.sent = append(f.sent, spec)
	f.Post(func() {
		if done != nil {
			done(nil)
		}
	})
}

func (f *fakeNotificationPlatform) DismissNotification(id string) error {
	f.dismissed = append(f.dismissed, id)
	return nil
}

func (f *fakeNotificationPlatform) DismissAllNotifications() error {
	f.allGone++
	return nil
}

func (f *fakeNotificationPlatform) PermissionStatus(ctx context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	if ctx != nil && ctx.Err() != nil {
		f.Post(func() { done(platform.PermissionUnknown, platform.ErrCanceled) })
		return
	}
	f.Post(func() { done(f.status, nil) })
}

func (f *fakeNotificationPlatform) RequestPermission(ctx context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	if ctx != nil && ctx.Err() != nil {
		f.Post(func() { done(platform.PermissionUnknown, platform.ErrCanceled) })
		return
	}
	f.status = f.reqResult
	f.Post(func() { done(f.reqResult, nil) })
}

func (f *fakeNotificationPlatform) OpenPermissionSettings(kind platform.PermissionKind) error {
	f.settings = append(f.settings, kind)
	return nil
}

func TestHeadlessNotificationsAndActivations(t *testing.T) {
	h := headless(t, emptyView())
	var events []ActivationEvent
	h.Run(func(a *App) {
		caps := a.NotificationCapabilities()
		if !caps.Supported || !caps.Actions || !caps.TextInput || caps.MaxActions == 0 {
			t.Fatalf("unexpected headless caps: %+v", caps)
		}
		a.OnActivation(func(ev ActivationEvent) {
			events = append(events, ev)
		})
	})

	var sendErrs []error
	var syncRan bool
	h.Run(func(a *App) {
		inCall := true
		a.SendNotification(context.Background(), Notification{}, func(err error) {
			if inCall {
				syncRan = true
			}
			sendErrs = append(sendErrs, err)
		})
		a.SendNotification(context.Background(), Notification{Title: "First", Body: "One"}, func(err error) {
			sendErrs = append(sendErrs, err)
		})
		a.SendNotification(context.Background(), Notification{
			ID:    "msg-42",
			Title: "New Message",
			Body:  "Hello!",
			Actions: []NotificationAction{
				{ID: "reply", Label: "Reply", TextInputPlaceholder: "Write..."},
			},
		}, func(err error) {
			sendErrs = append(sendErrs, err)
		})
		inCall = false
	})
	h.Settle()
	if syncRan {
		t.Fatal("SendNotification ran callback synchronously")
	}
	if len(sendErrs) != 3 || sendErrs[0] == nil || sendErrs[1] != nil || sendErrs[2] != nil {
		t.Fatalf("sendErrs = %v", sendErrs)
	}

	active := h.Notifications()
	if len(active) != 2 || active[0].ID != "notif-1" || active[1].ID != "msg-42" {
		t.Fatalf("active notifications = %+v", active)
	}

	h.TriggerNotificationAction("msg-42", "reply", "On my way")
	h.ClickNotification("notif-1")
	h.Run(func(a *App) {
		a.SendNotification(context.Background(), Notification{ID: "gone", Title: "Bye"}, nil)
	})
	h.DismissNotificationEvent("gone")

	if len(h.Notifications()) != 0 {
		t.Fatalf("expected all notifications removed after activations, left %+v", h.Notifications())
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 activation events, got %d", len(events))
	}
	want0 := NotificationResponse{ID: "msg-42", ActionID: "reply", InputText: "On my way"}
	want1 := NotificationResponse{ID: "notif-1"}
	want2 := NotificationResponse{ID: "gone", Dismissed: true}
	if *events[0].Notification != want0 || *events[1].Notification != want1 || *events[2].Notification != want2 {
		t.Fatalf("responses = %+v, %+v, %+v", events[0].Notification, events[1].Notification, events[2].Notification)
	}

	h.Run(func(a *App) {
		a.SendNotification(context.Background(), Notification{ID: "d1", Title: "One"}, nil)
		a.SendNotification(context.Background(), Notification{ID: "d2", Title: "Two"}, nil)
		if err := a.DismissNotification("d1"); err != nil {
			t.Fatalf("DismissNotification: %v", err)
		}
		if err := a.DismissAllNotifications(); err != nil {
			t.Fatalf("DismissAllNotifications: %v", err)
		}
	})
	if len(h.Notifications()) != 0 {
		t.Fatal("expected notifications dismissed")
	}
}

type brokenNotificationIcon struct {
	image.Image
	panicBounds bool
}

func (i brokenNotificationIcon) Bounds() image.Rectangle {
	if i.panicBounds {
		panic("broken bounds")
	}
	return i.Image.Bounds()
}

func (i brokenNotificationIcon) At(int, int) color.Color { panic("broken pixel") }

func TestNotificationIconValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		icon image.Image
		want string
	}{
		{"typed nil", (*image.RGBA)(nil), "nil image"},
		{"bounds panic", brokenNotificationIcon{panicBounds: true}, "broken bounds"},
		{"empty", &image.RGBA{}, "empty image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := Notification{Title: "Invalid", Icon: tc.icon}
			var results []error
			send := func(a *App) {
				a.SendNotification(t.Context(), n, func(err error) { results = append(results, err) })
				if len(results) != 0 {
					t.Fatal("synchronous validation callback")
				}
			}
			check := func() {
				if len(results) != 1 || results[0] == nil || !strings.Contains(results[0].Error(), tc.want) {
					t.Fatalf("results = %v, want one error containing %q", results, tc.want)
				}
				results = nil
			}
			h := headless(t, emptyView())
			h.Run(send)
			h.Settle()
			check()
			if len(h.Notifications()) != 0 {
				t.Fatal("headless recorded an invalid icon")
			}
			p := &fakeNotificationPlatform{wake: make(chan struct{}, 1)}
			send(newApp(p, nil))
			p.waitForPost(t)
			check()
			if len(p.sent) != 0 {
				t.Fatal("invalid icon reached platform")
			}
		})
	}
}

func TestNotificationIconEncodingPanic(t *testing.T) {
	n := Notification{Title: "Pixels", Icon: brokenNotificationIcon{Image: testImage(2, 2)}}
	h := headless(t, emptyView())
	h.Run(func(a *App) { a.SendNotification(t.Context(), n, nil) })
	if got := h.Notifications(); len(got) != 1 || got[0].Icon != n.Icon {
		t.Fatal("headless should keep the original icon without reading pixels")
	}

	p := &fakeNotificationPlatform{wake: make(chan struct{}, 1)}
	var results []error
	newApp(p, nil).SendNotification(t.Context(), n, func(err error) { results = append(results, err) })
	p.waitForPost(t)
	if len(results) != 1 || results[0] == nil || !strings.Contains(results[0].Error(), "broken pixel") || len(p.sent) != 0 {
		t.Fatalf("encoding panic: results = %v, sent = %v", results, p.sent)
	}
}

func TestNotificationPendingIconCancellation(t *testing.T) {
	for _, op := range []string{"cancel", "dismiss", "dismiss all", "replace"} {
		t.Run(op, func(t *testing.T) {
			p := &fakeNotificationPlatform{wake: make(chan struct{}, 1)}
			a := newApp(p, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var results []error
			a.SendNotification(ctx, Notification{ID: "id", Title: "Old", Icon: testImage(2, 2)}, func(err error) {
				results = append(results, err)
			})
			// Wait until encoding is complete, but keep its UI post queued.
			select {
			case <-p.wake:
			case <-time.After(5 * time.Second):
				t.Fatal("timeout waiting for icon encoding")
			}
			switch op {
			case "cancel":
				cancel()
			case "dismiss":
				must(t, a.DismissNotification("id"))
			case "dismiss all":
				must(t, a.DismissAllNotifications())
			case "replace":
				a.SendNotification(ctx, Notification{ID: "id", Title: "New"}, nil)
			}
			p.drain()
			if len(results) != 1 || !errors.Is(results[0], ErrCanceled) {
				t.Fatalf("results = %v, want one cancellation", results)
			}
			if op == "replace" {
				if len(p.sent) != 1 || p.sent[0].Title != "New" {
					t.Fatalf("sent = %v, want only replacement", p.sent)
				}
			} else if len(p.sent) != 0 {
				t.Fatalf("sent canceled notification: %v", p.sent)
			}
		})
	}
}

func TestHeadlessPermissionsAndContextCancellation(t *testing.T) {
	var cxStatus, cxReq StatusCheckResult
	h := headless(t, newView(func(cx *Cx) Element {
		return Button("ask", "Ask").OnClick(func(cx *Cx) {
			cx.PermissionStatus(cx.WindowContext(), PermissionNotifications, func(st PermissionStatus, err error) {
				cxStatus = StatusCheckResult{st, err}
			})
			cx.RequestPermission(cx.WindowContext(), PermissionNotifications, func(st PermissionStatus, err error) {
				cxReq = StatusCheckResult{st, err}
			})
			_ = cx.OpenPermissionSettings(PermissionNotifications)
		})
	}))

	h.SetPermissionStatus(PermissionNotifications, PermissionNotDetermined)
	h.SetPermissionRequestResult(PermissionNotifications, PermissionGranted)
	must(t, h.Click("ask"))
	h.Settle()

	if cxStatus.status != PermissionNotDetermined || cxStatus.err != nil {
		t.Fatalf("cx.PermissionStatus = %+v", cxStatus)
	}
	if cxReq.status != PermissionGranted || cxReq.err != nil {
		t.Fatalf("cx.RequestPermission = %+v", cxReq)
	}
	if !reflect.DeepEqual(h.PermissionSettingsOpened(), []PermissionKind{PermissionNotifications}) {
		t.Fatalf("opened settings = %v", h.PermissionSettingsOpened())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var sendErr, permErr error
	h.Run(func(a *App) {
		a.SendNotification(ctx, Notification{Title: "Canceled"}, func(err error) { sendErr = err })
		a.RequestPermission(ctx, PermissionNotifications, func(_ PermissionStatus, err error) { permErr = err })
	})
	h.Settle()
	if !errors.Is(sendErr, ErrCanceled) || !errors.Is(permErr, ErrCanceled) {
		t.Fatalf("canceled errors: send=%v perm=%v", sendErr, permErr)
	}
}

type StatusCheckResult struct {
	status PermissionStatus
	err    error
}

func TestNotificationPendingIconDismissal(t *testing.T) {
	for _, all := range []bool{false, true} {
		name := "byID"
		if all {
			name = "all"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &fakeNotificationPlatform{}
				a := newApp(p, nil)
				gate := gatedImage{testImage(2, 2), make(chan struct{})}
				results := map[string][]error{}
				for _, id := range []string{"one", "two"} {
					a.SendNotification(t.Context(), Notification{ID: id, Title: id, Icon: gate}, func(err error) {
						results[id] = append(results[id], err)
					})
				}
				if all {
					must(t, a.DismissAllNotifications())
				} else {
					must(t, a.DismissNotification("one"))
				}
				if len(results) != 0 {
					t.Error("dismissal ran a synchronous callback")
				}
				close(gate.open)
				synctest.Wait()
				p.drain()
				want := map[string][]error{"one": {ErrCanceled}, "two": {nil}}
				if all {
					want["two"][0] = ErrCanceled
				}
				if !maps.EqualFunc(results, want, func(a, b []error) bool { return slices.EqualFunc(a, b, errors.Is) }) || (all && len(p.sent) != 0) ||
					(!all && (len(p.sent) != 1 || p.sent[0].ID != "two")) {
					t.Fatalf("callbacks=%v sent=%v", results, p.sent)
				}
			})
		})
	}
}

func TestNotificationIconReplacement(t *testing.T) {
	for _, order := range []string{"newFirst", "oldFirst", "newWithoutIcon"} {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &fakeNotificationPlatform{}
				a := newApp(p, nil)
				old := gatedImage{testImage(2, 2), make(chan struct{})}
				newer := gatedImage{testImage(3, 3), make(chan struct{})}
				var oldResults, newResults []error
				a.SendNotification(t.Context(), Notification{ID: "id", Title: "old", Icon: old}, func(err error) {
					oldResults = append(oldResults, err)
				})
				n := Notification{ID: "id", Title: "new"}
				if order != "newWithoutIcon" {
					n.Icon = newer
				}
				a.SendNotification(t.Context(), n, func(err error) { newResults = append(newResults, err) })
				first, second := newer.open, old.open
				if order == "oldFirst" {
					first, second = second, first
				}
				for _, gate := range []chan struct{}{first, second} {
					close(gate)
					synctest.Wait()
					p.drain()
				}
				if len(p.sent) != 1 || p.sent[0].Title != "new" || len(oldResults) != 1 ||
					!errors.Is(oldResults[0], ErrCanceled) || len(newResults) != 1 || newResults[0] != nil {
					t.Fatalf("sent=%v old=%v new=%v", p.sent, oldResults, newResults)
				}
			})
		})
	}
}

func TestPlatformNotificationAndPermissionBridge(t *testing.T) {
	plat := &fakeNotificationPlatform{
		wake: make(chan struct{}, 8),
		caps: platform.NotificationCapabilities{
			Supported: true, Actions: true, TextInput: true, Sound: true, Urgency: true, MaxActions: 3,
		},
		status:    platform.PermissionNotDetermined,
		reqResult: platform.PermissionGranted,
	}
	app := newApp(plat, nil)

	if caps := app.NotificationCapabilities(); !caps.Supported || caps.MaxActions != 3 {
		t.Fatalf("caps = %+v", caps)
	}

	doneCh := make(chan error, 1)
	app.SendNotification(context.Background(), Notification{
		ID:           "build-done",
		Title:        "Build Finished",
		Body:         "0 errors",
		Urgency:      NotificationUrgencyCritical,
		Presentation: NotificationPresentationBanner,
		Icon:         testImage(4, 4),
		Actions:      []NotificationAction{{ID: "open", Label: "Open"}},
		Sound:        "default",
		Subtitle:     "ambi",
		Group:        "builds",
	}, func(err error) {
		doneCh <- err
	})

	deadline := time.After(5 * time.Second)
	for {
		plat.drain()
		select {
		case err := <-doneCh:
			if err != nil {
				t.Fatalf("SendNotification: %v", err)
			}
			goto sentOK
		case <-plat.wake:
		case <-deadline:
			t.Fatal("timed out waiting for SendNotification")
		}
	}
sentOK:
	if len(plat.sent) != 1 || len(plat.sent[0].IconPNG) == 0 || plat.sent[0].ID != "build-done" ||
		plat.sent[0].Urgency != platform.NotificationUrgencyCritical ||
		plat.sent[0].Presentation != platform.NotificationPresentationBanner || plat.sent[0].Silent {
		t.Fatalf("sent spec = %+v", plat.sent)
	}

	silentDone := make(chan error, 1)
	app.SendNotification(context.Background(), Notification{
		ID:           "quiet",
		Title:        "Quiet",
		Presentation: NotificationPresentationSilent,
	}, func(err error) { silentDone <- err })
	for {
		plat.drain()
		select {
		case err := <-silentDone:
			if err != nil {
				t.Fatalf("SendNotification silent: %v", err)
			}
			goto silentOK
		case <-plat.wake:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for silent SendNotification")
		}
	}
silentOK:
	if len(plat.sent) != 2 || plat.sent[1].Presentation != platform.NotificationPresentationSilent || !plat.sent[1].Silent {
		t.Fatalf("silent spec = %+v", plat.sent[1])
	}

	_ = app.DismissNotification("build-done")
	_ = app.DismissAllNotifications()
	_ = app.OpenPermissionSettings(PermissionNotifications)
	if !reflect.DeepEqual(plat.dismissed, []string{"build-done"}) || plat.allGone != 1 || len(plat.settings) != 1 {
		t.Fatalf("platform calls mismatch: dismissed=%v all=%d settings=%v", plat.dismissed, plat.allGone, plat.settings)
	}

	// Unsupported platform returns ErrUnsupported.
	bare := newApp(&textOnlyPlatform{}, nil)
	if bare.NotificationCapabilities().Supported {
		t.Fatal("unsupported platform should report Supported=false")
	}
	var bareSendErr error
	var barePermSt PermissionStatus
	var barePermErr error
	bare.SendNotification(context.Background(), Notification{Title: "Hi"}, func(err error) { bareSendErr = err })
	bare.PermissionStatus(context.Background(), PermissionNotifications, func(st PermissionStatus, err error) {
		barePermSt, barePermErr = st, err
	})
	barePlat := bare.plat.(*textOnlyPlatform)
	for len(barePlat.posted) > 0 {
		fn := barePlat.posted[0]
		barePlat.posted = barePlat.posted[1:]
		fn()
	}
	if !errors.Is(bareSendErr, ErrUnsupported) || !errors.Is(barePermErr, ErrUnsupported) || barePermSt != PermissionUnsupported {
		t.Fatalf("bare responses: send=%v perm=%v (%v)", bareSendErr, barePermSt, barePermErr)
	}

	var _ image.Image = testImage(1, 1)
}
