package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/singleinstance"
)

type fakeActivationPlatform struct {
	platform.Platform
	tokens []string
	posted []func()
}

func (f *fakeActivationPlatform) Post(fn func()) {
	f.posted = append(f.posted, fn)
}

func (f *fakeActivationPlatform) OfferActivationToken(token string) {
	f.tokens = append(f.tokens, token)
}

func TestAppIdentityAndErrorSentinels(t *testing.T) {
	want := AppIdentity{ID: "com.example.test", Name: "Example Test", Version: "1.2.3"}
	h := NewHeadless(emptyView(), HeadlessOptions{Identity: want})
	t.Cleanup(h.Close)

	var got AppIdentity
	var name string
	h.Run(func(a *App) {
		got = a.Identity()
		name = a.name
	})
	if got != want {
		t.Fatalf("Identity = %+v, want %+v", got, want)
	}
	if name != want.Name {
		t.Fatalf("app.name = %q, want %q", name, want.Name)
	}
	if !errors.Is(ErrTrayUnsupported, ErrUnsupported) {
		t.Fatalf("ErrTrayUnsupported does not wrap ErrUnsupported")
	}
	if err := Run(AppOptions{SingleInstance: SingleInstanceOptions{Enabled: true}}, nil); err == nil {
		t.Fatal("expected SingleInstance with empty Identity.ID to fail")
	}
}

func TestColdStartActivationFIFOBufferingAndTokenForwarding(t *testing.T) {
	plat := &fakeActivationPlatform{}
	app := newApp(plat, nil)

	app.handlePlatformActivation(platform.ActivationPayload{
		Kind: platform.ActivationURL,
		URL:  "myapp://first",
	})
	app.handlePlatformActivation(platform.ActivationPayload{
		Kind:            platform.ActivationSecondInstance,
		Arguments:       []string{"--file", "a.txt"},
		ActivationToken: "xdg-token-42",
	})
	app.handlePlatformActivation(platform.ActivationPayload{
		Kind:              platform.ActivationReopen,
		HasVisibleWindows: true,
	})

	var got []ActivationEvent
	app.OnActivation(func(ev ActivationEvent) {
		got = append(got, ev)
	})
	if len(got) != 0 {
		t.Fatalf("OnActivation fired synchronously (%d events); must post asynchronously", len(got))
	}

	for len(plat.posted) > 0 {
		q := plat.posted
		plat.posted = nil
		for _, fn := range q {
			fn()
		}
	}

	want := []ActivationEvent{
		{Kind: ActivationURL, URL: "myapp://first"},
		{Kind: ActivationSecondInstance, Arguments: []string{"--file", "a.txt"}, ActivationToken: "xdg-token-42"},
		{Kind: ActivationReopen, HasVisibleWindows: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("activations = %+v, want %+v", got, want)
	}
	if !reflect.DeepEqual(plat.tokens, []string{"xdg-token-42"}) {
		t.Fatalf("forwarded tokens = %v, want [xdg-token-42]", plat.tokens)
	}
}

type startupActivationPlatform struct{ *scriptedPlatform }

func (p *startupActivationPlatform) SetActivationHandler(fn func(platform.ActivationPayload)) {
	fn(platform.ActivationPayload{Kind: platform.ActivationURL, URL: "myapp://second"})
}

func TestSingleInstanceColdStartActivationOrder(t *testing.T) {
	plat := &startupActivationPlatform{newScriptedPlatform()}
	var appPtr atomic.Pointer[App]
	var mu sync.Mutex
	early := []singleinstance.ForwardPayload{{URL: "myapp://first"}}
	var got []string
	err := runWithPlatform(AppOptions{}, plat, testFonts(t), newFakeScriptedBackend(), false, &appPtr, &mu, &early, func(a *App) {
		var ipc sync.WaitGroup
		ipc.Go(func() {
			appPtr.Load().handleSecondInstance(singleinstance.ForwardPayload{URL: "myapp://third"})
		})
		ipc.Wait()
		a.handlePlatformActivation(platform.ActivationPayload{Kind: platform.ActivationURL, URL: "myapp://fourth"})
		a.OnActivation(func(ev ActivationEvent) { got = append(got, ev.URL) })
		if len(got) != 0 {
			t.Error("synchronous activation during registration")
		}
		a.handleSecondInstance(singleinstance.ForwardPayload{URL: "myapp://fifth"})
		a.Post(plat.Quit)
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"myapp://first", "myapp://second", "myapp://third", "myapp://fourth", "myapp://fifth"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("activation order = %v, want %v", got, want)
	}
}

func TestWindowContextCanceledOnCloseAndDetached(t *testing.T) {
	var renderCtx context.Context
	h := NewHeadless(newView(func(cx *Cx) Element {
		renderCtx = cx.WindowContext() //nolint:fatcontext // captures window context from render callback for post-Run assertions
		return Div()
	}), HeadlessOptions{})
	t.Cleanup(h.Close)

	var winCtx context.Context
	var detachedErr error
	h.Run(func(a *App) {
		winCtx = h.Window().Context() //nolint:fatcontext // captures window context from Run callback for post-Run assertions
		detachedErr = (&Cx{w: a.appContext()}).WindowContext().Err()
	})
	if winCtx == nil || renderCtx != winCtx {
		t.Fatalf("WindowContext = %v, Window.Context = %v", renderCtx, winCtx)
	}
	if winCtx.Err() != nil {
		t.Fatalf("open window context err = %v, want nil", winCtx.Err())
	}
	if !errors.Is(detachedErr, context.Canceled) {
		t.Fatalf("detached context err = %v, want Canceled", detachedErr)
	}

	if !h.RequestClose() {
		t.Fatal("window did not close")
	}
	if !errors.Is(winCtx.Err(), context.Canceled) {
		t.Fatalf("closed window context err = %v, want Canceled", winCtx.Err())
	}
	if !errors.Is(h.Window().Context().Err(), context.Canceled) {
		t.Fatalf("closed Window.Context() err = %v, want Canceled", h.Window().Context().Err())
	}
}

type trackingFileHandle struct {
	name   string
	closed int
}

func (f *trackingFileHandle) Name() string                       { return f.name }
func (f *trackingFileHandle) MIMEType() string                   { return "text/plain" }
func (f *trackingFileHandle) Size() int64                        { return 0 }
func (f *trackingFileHandle) Path() string                       { return "" }
func (f *trackingFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (f *trackingFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (f *trackingFileHandle) Close() error {
	f.closed++
	return nil
}

func drainActivationPlatform(p *fakeActivationPlatform) {
	for len(p.posted) > 0 {
		q := p.posted
		p.posted = nil
		for _, fn := range q {
			fn()
		}
	}
}

func TestPostSetupActivationBufferingAndRingBounds(t *testing.T) {
	// Events delivered after setupDone=true and before first OnActivation must still buffer.
	plat := &fakeActivationPlatform{}
	app := newApp(plat, nil)
	app.setupDone = true

	if !app.deliverActivation(ActivationEvent{Kind: ActivationURL, URL: "myapp://after-setup"}) {
		t.Fatal("deliverActivation after setupDone before OnActivation returned false")
	}
	if !app.deliverActivation(ActivationEvent{Kind: ActivationNotification, Notification: &NotificationResponse{ID: "n1"}}) {
		t.Fatal("deliverActivation notification after setupDone returned false")
	}

	var got []ActivationEvent
	app.OnActivation(func(ev ActivationEvent) {
		got = append(got, ev)
	})
	if len(got) != 0 {
		t.Fatal("OnActivation dispatched synchronously")
	}
	drainActivationPlatform(plat)
	if len(got) != 2 || got[0].URL != "myapp://after-setup" || got[1].Notification == nil || got[1].Notification.ID != "n1" {
		t.Fatalf("post-setup buffered activations = %+v", got)
	}

	// Clearing OnActivation after first registration stops buffering future events.
	app.OnActivation(nil)
	if app.deliverActivation(ActivationEvent{Kind: ActivationURL, URL: "myapp://dropped"}) {
		t.Fatal("deliverActivation buffered after OnActivation was cleared")
	}

	// Exact cap (64) retains all events; cap+1 (65) evicts oldest and closes its file handles.
	t.Run("cap_and_overflow", func(t *testing.T) {
		p2 := &fakeActivationPlatform{}
		a2 := newApp(p2, nil)
		a2.setupDone = true

		firstHandle := &trackingFileHandle{name: "first"}
		if !a2.deliverActivation(ActivationEvent{
			Kind:  ActivationFiles,
			URL:   "ev-0",
			Files: []FileHandle{firstHandle},
		}) {
			t.Fatal("failed to buffer event 0")
		}
		for i := 1; i < maxPendingActivations; i++ {
			if !a2.deliverActivation(ActivationEvent{Kind: ActivationURL, URL: fmt.Sprintf("ev-%d", i)}) {
				t.Fatalf("failed to buffer event %d", i)
			}
		}
		if firstHandle.closed != 0 || a2.pendingActivations.count != maxPendingActivations {
			t.Fatalf("at cap: closed=%d count=%d", firstHandle.closed, a2.pendingActivations.count)
		}

		// Overflow at cap+1 evicts ev-0 and closes firstHandle.
		if !a2.deliverActivation(ActivationEvent{Kind: ActivationURL, URL: fmt.Sprintf("ev-%d", maxPendingActivations)}) {
			t.Fatal("failed to buffer cap+1 event")
		}
		// Add one more to wrap around ring buffer head twice.
		if !a2.deliverActivation(ActivationEvent{Kind: ActivationURL, URL: fmt.Sprintf("ev-%d", maxPendingActivations+1)}) {
			t.Fatal("failed to buffer cap+2 event")
		}
		if firstHandle.closed != 1 || a2.pendingActivations.count != maxPendingActivations {
			t.Fatalf("after cap+1: closed=%d count=%d", firstHandle.closed, a2.pendingActivations.count)
		}

		var received []string
		a2.OnActivation(func(ev ActivationEvent) {
			received = append(received, ev.URL)
		})
		drainActivationPlatform(p2)
		if len(received) != maxPendingActivations {
			t.Fatalf("drained len = %d, want %d", len(received), maxPendingActivations)
		}
		if received[0] != "ev-2" || received[len(received)-1] != fmt.Sprintf("ev-%d", maxPendingActivations+1) {
			t.Fatalf("FIFO range = [%q .. %q], want [ev-2 .. ev-%d]", received[0], received[len(received)-1], maxPendingActivations+1)
		}
	})

	// Headless setupDone=true startup still buffers until OnActivation is called.
	h := NewHeadless(emptyView(), HeadlessOptions{})
	t.Cleanup(h.Close)
	h.TriggerNotificationAction("n-headless", "act", "hi")
	var headlessEvents []ActivationEvent
	h.Run(func(a *App) {
		a.OnActivation(func(ev ActivationEvent) {
			headlessEvents = append(headlessEvents, ev)
		})
	})
	h.Settle()
	if len(headlessEvents) != 1 || headlessEvents[0].Notification == nil || headlessEvents[0].Notification.ID != "n-headless" {
		t.Fatalf("headless post-setup buffered = %+v", headlessEvents)
	}

	// App.shutdown closes any undrained file handles.
	p3 := &fakeActivationPlatform{}
	a3 := newApp(p3, nil)
	undrained := &trackingFileHandle{name: "undrained"}
	a3.deliverActivation(ActivationEvent{Kind: ActivationFiles, Files: []FileHandle{undrained}})
	a3.shutdown()
	if undrained.closed != 1 {
		t.Fatalf("shutdown did not close undrained handle: closed=%d", undrained.closed)
	}
}
