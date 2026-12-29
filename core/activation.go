package core

import (
	"fmt"
	"slices"
	"sync"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

// AppIdentity identifies the application to the host operating system (ADR-077).
type AppIdentity struct {
	ID      string
	Name    string
	Version string
}

// ActivationKind identifies why the application was launched or reactivated (ADR-011, ADR-077).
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

// ActivationEvent carries an inbound activation event delivered on the UI
// thread via App.OnActivation.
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

const maxPendingActivations = 1024

type queuedActivation struct {
	ev       ActivationEvent
	filesTok *inboundOwnership[[]FileHandle]
}

type appActivationState struct {
	mu               sync.Mutex
	closed           bool
	seen             bool
	pumpScheduled    bool
	overflowNotified bool
	overflowDropped  int
	queue            []queuedActivation
	onActivation     func(ActivationEvent)
}

// Identity returns the immutable application identity configured when the App
// was created, or a zero AppIdentity if unset.
func (a *App) Identity() AppIdentity {
	if a == nil {
		return AppIdentity{}
	}
	checkNotDisposing(a, "App.Identity")
	if s := a.sysOps.Load(); s != nil {
		return s.identity
	}
	return AppIdentity{}
}

func fromPlatformActivationKind(k platform.ActivationKind) ActivationKind {
	switch k {
	case platform.ActivationReopen:
		return ActivationReopen
	case platform.ActivationFiles:
		return ActivationFiles
	case platform.ActivationURL:
		return ActivationURL
	case platform.ActivationNotification:
		return ActivationNotification
	case platform.ActivationShortcut:
		return ActivationShortcut
	case platform.ActivationSecondInstance:
		return ActivationSecondInstance
	default:
		return ActivationLaunch
	}
}

func fromPlatformActivationPayload(p platform.ActivationPayload) ActivationEvent {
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
		Kind:              fromPlatformActivationKind(p.Kind),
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
	return ev
}

func closeQueuedActivationsCollectPanic(items []queuedActivation) any {
	var merged any
	for i := range items {
		tok := items[i].filesTok
		items[i] = queuedActivation{}
		if tok != nil {
			merged = mergePanic(merged, callRecover(func() {
				tok.releaseWith(closeFilesIgnoredErr)
			}))
		}
	}
	return merged
}

func (a *App) notifyActivationOverflow(s *appSystemOps) {
	resetOverflow := func() {
		s.act.mu.Lock()
		s.act.overflowNotified = false
		s.act.mu.Unlock()
	}
	if !a.postExternalIfAliveWithDrop(func() {
		a.flushActivationOverflowError(s)
	}, resetOverflow) {
		resetOverflow()
	}
}

func (a *App) flushActivationOverflowError(s *appSystemOps) {
	s.act.mu.Lock()
	dropped := s.act.overflowDropped
	s.act.overflowDropped = 0
	s.act.overflowNotified = false
	s.act.mu.Unlock()
	if dropped > 0 {
		a.recordAsyncServiceError(fmt.Errorf("core: activation queue (%d) full; %d event(s) dropped", maxPendingActivations, dropped))
	}
}

// enqueueActivationLocked assumes lock order: ensureSysOps -> canAcceptWindow -> act.mu.
// Ownership of files is transferred into inboundOwnership ONLY when admission succeeds.
func (a *App) enqueueActivation(ev ActivationEvent, files []FileHandle, expectedGen *uint64) bool {
	s := a.ensureSysOps()
	alive := a.canAcceptWindow()
	schedule := false
	notifyOverflow := false

	s.act.mu.Lock()
	if (expectedGen != nil && a.actBindGen.Load() != *expectedGen) ||
		!alive || s.act.closed || (s.act.seen && s.act.onActivation == nil) {
		s.act.mu.Unlock()
		return false
	}
	if len(s.act.queue) >= maxPendingActivations {
		s.act.overflowDropped++
		if !s.act.overflowNotified {
			s.act.overflowNotified = true
			notifyOverflow = true
		}
		s.act.mu.Unlock()
		if notifyOverflow {
			a.notifyActivationOverflow(s)
		}
		return false
	}
	ev.Files = nil
	var tok *inboundOwnership[[]FileHandle]
	if len(files) > 0 {
		tok = newInboundOwnership(files)
	}
	s.act.queue = append(s.act.queue, queuedActivation{ev: ev, filesTok: tok})
	if s.act.onActivation != nil && !s.act.pumpScheduled {
		s.act.pumpScheduled = true
		schedule = true
	}
	s.act.mu.Unlock()

	if schedule {
		a.scheduleActivationPump()
	}
	return true
}

func (a *App) enqueuePlatformActivation(gen uint64, payload platform.ActivationPayload) {
	if a.actBindGen.Load() != gen {
		return
	}
	ev := fromPlatformActivationPayload(payload)
	files := ev.Files
	ev.Files = nil
	if !a.enqueueActivation(ev, files, &gen) {
		closeFilesIgnoredErr(files)
	}
}

func (a *App) deliverSecondInstance(payload corebridge.SecondInstancePayload) bool {
	ev := ActivationEvent{
		Kind:             ActivationSecondInstance,
		URL:              payload.URL,
		Arguments:        slices.Clone(payload.Arguments),
		WorkingDirectory: payload.WorkingDirectory,
		ActivationToken:  payload.ActivationToken,
	}
	return a.enqueueActivation(ev, nil, nil)
}

func (a *App) onActivationPumpDropped() {
	s := a.sysOps.Load()
	s.act.mu.Lock()
	s.act.pumpScheduled = false
	s.act.mu.Unlock()
}

func (a *App) scheduleActivationPump() {
	if !a.postExternalIfAliveWithDrop(a.drainActivations, a.onActivationPumpDropped) {
		a.onActivationPumpDropped()
	}
}

func (s *appSystemOps) closeActivationsCollectPanic() any {
	s.act.mu.Lock()
	s.act.closed = true
	s.act.pumpScheduled = false
	s.act.onActivation = nil
	s.act.overflowNotified = false
	s.act.overflowDropped = 0
	items := s.act.queue
	s.act.queue = nil
	s.act.mu.Unlock()
	return closeQueuedActivationsCollectPanic(items)
}

func (a *App) popNextActivation(s *appSystemOps) (queuedActivation, bool) {
	s.act.mu.Lock()
	if s.act.closed || s.act.onActivation == nil || len(s.act.queue) == 0 {
		s.act.pumpScheduled = false
		s.act.mu.Unlock()
		return queuedActivation{}, false
	}
	item := s.act.queue[0]
	copy(s.act.queue, s.act.queue[1:])
	s.act.queue[len(s.act.queue)-1] = queuedActivation{}
	s.act.queue = s.act.queue[:len(s.act.queue)-1]
	s.act.mu.Unlock()
	return item, true
}

func (a *App) drainActivations() {
	s := a.sysOps.Load()
	completed := false
	defer func() {
		if completed {
			return
		}
		activePanic := recover()
		a.onActivationPumpUnwind(s)
		if activePanic != nil {
			panic(activePanic)
		}
	}()
	for {
		if !a.canAcceptWindow() {
			a.onActivationPumpDropped()
			completed = true
			return
		}
		item, ok := a.popNextActivation(s)
		if !ok {
			completed = true
			return
		}
		a.deliverOneActivation(s, item)
	}
}

func (a *App) onActivationPumpUnwind(s *appSystemOps) {
	alive := a.canAcceptWindow()
	s.act.mu.Lock()
	if alive && !s.act.closed && s.act.onActivation != nil && len(s.act.queue) > 0 {
		s.act.pumpScheduled = true
		s.act.mu.Unlock()
		a.scheduleActivationPump()
		return
	}
	s.act.pumpScheduled = false
	s.act.mu.Unlock()
}

func (a *App) deliverOneActivation(s *appSystemOps, item queuedActivation) {
	var firstPanic any
	defer func() {
		firstPanic = mergePanic(firstPanic, recover())
		firstPanic = mergePanic(firstPanic, callRecover(func() {
			item.filesTok.releaseWith(closeFilesIgnoredErr)
		}))
		if firstPanic != nil {
			panic(firstPanic)
		}
	}()
	if !a.admitUserCallback() {
		return
	}
	if item.ev.ActivationToken != "" {
		if plat, permit := a.acquirePlatformOutbound(); permit == outboundNative {
			if tc, ok := plat.(platform.ActivationTokenConsumer); ok {
				tc.OfferActivationToken(item.ev.ActivationToken)
			}
		}
		if !a.admitUserCallback() {
			return
		}
	}
	alive := a.canAcceptWindow() && a.admitUserCallback()
	s.act.mu.Lock()
	var fn func(ActivationEvent)
	if alive && !s.act.closed {
		fn = s.act.onActivation
	}
	s.act.mu.Unlock()
	if fn == nil {
		return
	}
	ev := item.ev
	ev.Files, _ = item.filesTok.handOff(cloneFileSliceShallow)
	fn(ev)
}

// OnActivation registers fn to receive inbound activation events on the UI
// thread (ADR-011, ADR-077). Passing nil before any handler has been registered
// leaves buffered launch events intact; passing nil after registration clears
// the handler and drops buffered events.
func (a *App) OnActivation(fn func(ActivationEvent)) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.OnActivation")
	if !a.canAcceptWindow() {
		return
	}
	s := a.ensureSysOps()
	var items []queuedActivation
	schedule := false
	s.act.mu.Lock()
	switch {
	case fn == nil && !s.act.seen:
		s.act.onActivation = nil
	case fn == nil:
		s.act.onActivation = nil
		s.act.pumpScheduled = false
		items = s.act.queue
		s.act.queue = nil
	default:
		s.act.seen = true
		s.act.onActivation = fn
		if len(s.act.queue) > 0 && !s.act.pumpScheduled {
			s.act.pumpScheduled = true
			schedule = true
		}
	}
	s.act.mu.Unlock()
	if len(items) > 0 {
		if p := closeQueuedActivationsCollectPanic(items); p != nil {
			panic(p)
		}
		return
	}
	if schedule {
		a.scheduleActivationPump()
	}
}
