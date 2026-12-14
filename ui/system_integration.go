package ui

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/singleinstance"
)

var (
	// ErrUnsupported reports that the host platform does not support the
	// requested capability.
	ErrUnsupported = platform.ErrUnsupported
	// ErrPermissionDenied reports that the OS or user denied permission.
	ErrPermissionDenied = errors.New("ui: permission denied")
	// ErrUnavailable reports that the capability is unavailable in the
	// current runtime environment (for example an unpackaged binary lacking a
	// required app bundle or AUMID).
	ErrUnavailable = platform.ErrUnavailable
	// ErrCanceled reports that an operation was canceled by its context or
	// dismissed before completion.
	ErrCanceled = platform.ErrCanceled
)

// CapabilitySupport describes how a system capability behaves on the host.
type CapabilitySupport uint8

const (
	// CapabilitySupported indicates the capability is supported natively.
	CapabilitySupported CapabilitySupport = iota
	// CapabilityUnsupported indicates the capability is not supported on this platform.
	CapabilityUnsupported
	// CapabilityRequiresPackage indicates the capability requires a packaged
	// application identity (such as a macOS .app bundle or Windows AUMID).
	CapabilityRequiresPackage
)

// PermissionKind identifies a host OS permission requested on behalf of the app.
type PermissionKind uint8

const (
	// PermissionNotifications governs system toast / banner notifications.
	PermissionNotifications PermissionKind = iota
)

// PermissionStatus describes the current state of a PermissionKind.
type PermissionStatus uint8

const (
	PermissionUnknown PermissionStatus = iota
	PermissionNotDetermined
	PermissionGranted
	PermissionDenied
	PermissionUnsupported
)

// AppIdentity declares the application's identity registered with the host OS
// before windows or services are created.
type AppIdentity struct {
	// ID is the reverse-DNS or AppUserModelID identifier (for example
	// "com.example.myapp").
	ID string
	// Name is the human-readable application name shown by host integrations.
	Name string
	// Version is the display version string (for example "1.2.3").
	Version string
}

// SingleInstanceOptions configures single-instance locking and payload
// forwarding to an already-running primary instance.
type SingleInstanceOptions struct {
	// Enabled enforces a single running primary instance per AppIdentity.ID.
	// Requires a non-empty AppIdentity.ID.
	Enabled bool
}

// AppOptions configure Run.
type AppOptions struct {
	Identity       AppIdentity
	SingleInstance SingleInstanceOptions
}

// ActivationKind identifies why the application was launched or reactivated.
type ActivationKind uint8

const (
	ActivationLaunch ActivationKind = iota
	ActivationReopen
	ActivationFiles
	ActivationURL
	ActivationNotification
	ActivationShortcut
	ActivationSecondInstance
)

// ActivationEvent carries an inbound activation request delivered to
// App.OnActivation on the UI thread.
type ActivationEvent struct {
	Kind              ActivationKind
	HasVisibleWindows bool
	Files             []FileHandle
	URL               string
	Notification      *NotificationResponse
	ShortcutID        string
	Arguments         []string
	WorkingDirectory  string
	ActivationToken   string
}

var canceledContext = func() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}()

const maxPendingActivations = 64

type activationRing struct {
	// Serialize IPC and UI arrivals with the first registration and its Post.
	mu    sync.Mutex
	seen  bool
	buf   []ActivationEvent
	head  int
	count int
}

func closeActivationHandles(ev ActivationEvent) {
	for _, f := range ev.Files {
		if f != nil {
			_ = f.Close()
		}
	}
}

func (r *activationRing) push(ev ActivationEvent) (evicted ActivationEvent) {
	if r.buf == nil {
		r.buf = make([]ActivationEvent, maxPendingActivations)
	}
	if r.count == maxPendingActivations {
		evicted = r.buf[r.head]
		r.head = (r.head + 1) % maxPendingActivations
		r.count--
	}
	tail := (r.head + r.count) % maxPendingActivations
	r.buf[tail] = ev
	r.count++
	return evicted
}

func (r *activationRing) drain() []ActivationEvent {
	if r.count == 0 {
		return nil
	}
	out := make([]ActivationEvent, r.count)
	for i := range r.count {
		idx := (r.head + i) % maxPendingActivations
		out[i] = r.buf[idx]
		r.buf[idx] = ActivationEvent{}
	}
	r.head = 0
	r.count = 0
	return out
}

func (r *activationRing) clear() {
	r.mu.Lock()
	r.seen = true
	queued := r.drain()
	r.mu.Unlock()
	for _, ev := range queued {
		closeActivationHandles(ev)
	}
}

// Identity returns the identity configured when starting the application.
func (a *App) Identity() AppIdentity { return a.identity }

// OnActivation registers fn to receive inbound activation events (reopen,
// custom URLs, secondary-instance handoffs, notification responses) on the UI
// thread. Any events buffered before the first registration are drained
// asynchronously in FIFO order after OnActivation returns.
func (a *App) OnActivation(fn func(ActivationEvent)) {
	r := &a.pendingActivations
	r.mu.Lock()
	defer r.mu.Unlock()
	a.onActivation = fn
	if fn == nil {
		return
	}
	r.seen = true
	queued := r.drain()
	if len(queued) == 0 {
		return
	}
	a.post(func() {
		for _, ev := range queued {
			a.dispatchActivation(ev)
		}
	})
}

func (a *App) dispatchActivation(ev ActivationEvent) {
	if ev.ActivationToken != "" {
		if consumer, ok := a.plat.(platform.ActivationTokenConsumer); ok {
			consumer.OfferActivationToken(ev.ActivationToken)
		}
	}
	if a.onActivation != nil {
		a.onActivation(ev)
		a.invalidateRoots()
	}
}

// deliverActivation enqueues ev for UI-thread delivery. Until the first
// non-nil OnActivation handler is registered (including after setup completes),
// it retains up to maxPendingActivations events in a bounded FIFO ring buffer.
func (a *App) deliverActivation(ev ActivationEvent) bool {
	r := &a.pendingActivations
	r.mu.Lock()
	if !r.seen {
		evicted := r.push(ev)
		r.mu.Unlock()
		closeActivationHandles(evicted)
		return true
	}
	registered := a.onActivation != nil
	r.mu.Unlock()
	if registered {
		a.post(func() { a.dispatchActivation(ev) })
	}
	return registered
}

func (a *App) handlePlatformActivation(p platform.ActivationPayload) {
	defer a.leaveUIThread(a.enterUIThread())
	var files []FileHandle
	if len(p.Paths) > 0 {
		files = make([]FileHandle, 0, len(p.Paths))
		for _, path := range p.Paths {
			if path != "" {
				files = append(files, LocalFile(path))
			}
		}
	}
	ev := ActivationEvent{
		Kind:              ActivationKind(p.Kind),
		HasVisibleWindows: p.HasVisibleWindows,
		Files:             files,
		URL:               p.URL,
		ShortcutID:        p.ShortcutID,
		Arguments:         slices.Clone(p.Arguments),
		WorkingDirectory:  p.WorkingDirectory,
		ActivationToken:   p.ActivationToken,
	}
	if p.Kind == platform.ActivationNotification {
		ev.Notification = &NotificationResponse{
			ID:        p.NotificationID,
			ActionID:  p.ActionID,
			InputText: p.InputText,
			Dismissed: p.Dismissed,
		}
	}
	a.deliverActivation(ev)
}

func (a *App) handleSecondInstance(p singleinstance.ForwardPayload) {
	ev := ActivationEvent{
		Kind:             ActivationSecondInstance,
		URL:              p.URL,
		Arguments:        slices.Clone(p.Arguments),
		WorkingDirectory: p.WorkingDirectory,
		ActivationToken:  p.ActivationToken,
	}
	a.deliverActivation(ev)
}
