package core

import (
	"context"
	"fmt"
	"image"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// NotificationUrgency controls notification prominence on platforms that
// distinguish priority (ADR-079).
type NotificationUrgency uint8

const (
	NotificationUrgencyLow NotificationUrgency = iota
	NotificationUrgencyNormal
	NotificationUrgencyCritical
)

// NotificationPresentation controls foreground alert presentation behavior (ADR-079).
type NotificationPresentation uint8

const (
	NotificationPresentationDefault NotificationPresentation = iota
	NotificationPresentationBanner
	NotificationPresentationSilent
)

// NotificationAction describes an interactive button or inline reply field on
// a system notification.
type NotificationAction struct {
	ID                   string
	Label                string
	TextInputPlaceholder string
	Destructive          bool
}

// Notification describes a system notification sent through App.SendNotification.
type Notification struct {
	ID           string
	Title        string
	Body         string
	Subtitle     string
	Group        string
	Urgency      NotificationUrgency
	Presentation NotificationPresentation
	Silent       bool
	Sound        string
	Icon         image.Image
	Actions      []NotificationAction
}

// NotificationResponse describes how the user interacted with a system
// notification, delivered via ActivationEvent.Notification.
type NotificationResponse struct {
	ID        string
	ActionID  string // empty when the notification body itself was clicked
	InputText string
	Dismissed bool
}

// NotificationCapabilities describes what native system notification features
// are available in the current runtime environment.
type NotificationCapabilities struct {
	Supported       bool
	RequiresPackage bool
	Actions         bool
	TextInput       bool
	Sound           bool
	Urgency         bool
	MaxActions      int
}

var maxNotificationIconPNGBytes = platform.MaxClipboardImageBytes

type appNotificationState struct {
	nextID  uint64
	pending map[string]*notifRequest
}

type notificationRecord struct {
	id           string
	title        string
	body         string
	subtitle     string
	group        string
	urgency      NotificationUrgency
	presentation NotificationPresentation
	silent       bool
	sound        string
	icon         image.Image
	actions      []NotificationAction
}

type notifRequest struct {
	id           string
	op           *sysAsyncOp
	title        string
	body         string
	subtitle     string
	group        string
	urgency      NotificationUrgency
	presentation NotificationPresentation
	silent       bool
	sound        string
	icon         image.Image
	actions      []NotificationAction
}

func (r *notifRequest) headlessRecord() notificationRecord {
	return notificationRecord{
		id:           r.id,
		title:        r.title,
		body:         r.body,
		subtitle:     r.subtitle,
		group:        r.group,
		urgency:      r.urgency,
		presentation: r.presentation,
		silent:       r.silent,
		sound:        r.sound,
		icon:         r.icon,
		actions:      r.actions,
	}
}

func (r *notifRequest) toPlatformSpec(iconPNG []byte) platform.NotificationSpec {
	return platform.NotificationSpec{
		ID:           r.id,
		Title:        r.title,
		Body:         r.body,
		Subtitle:     r.subtitle,
		Group:        r.group,
		Urgency:      toPlatformNotificationUrgency(r.urgency),
		Presentation: toPlatformNotificationPresentation(r.presentation),
		Silent:       r.silent || r.presentation == NotificationPresentationSilent,
		Sound:        r.sound,
		Actions:      toPlatformNotificationActions(r.actions),
		IconPNG:      iconPNG,
	}
}

func fromPlatformNotificationCapabilities(c platform.NotificationCapabilities) NotificationCapabilities {
	return NotificationCapabilities{
		Supported:       c.Supported,
		RequiresPackage: c.RequiresPackage,
		Actions:         c.Actions,
		TextInput:       c.TextInput,
		Sound:           c.Sound,
		Urgency:         c.Urgency,
		MaxActions:      c.MaxActions,
	}
}

func toPlatformNotificationUrgency(u NotificationUrgency) platform.NotificationUrgency {
	switch u {
	case NotificationUrgencyNormal:
		return platform.NotificationUrgencyNormal
	case NotificationUrgencyCritical:
		return platform.NotificationUrgencyCritical
	default:
		return platform.NotificationUrgencyLow
	}
}

func toPlatformNotificationPresentation(p NotificationPresentation) platform.NotificationPresentation {
	switch p {
	case NotificationPresentationBanner:
		return platform.NotificationPresentationBanner
	case NotificationPresentationSilent:
		return platform.NotificationPresentationSilent
	default:
		return platform.NotificationPresentationDefault
	}
}

func toPlatformNotificationActions(src []NotificationAction) []platform.NotificationAction {
	if len(src) == 0 {
		return nil
	}
	out := make([]platform.NotificationAction, len(src))
	for i, a := range src {
		out[i] = platform.NotificationAction{
			ID:                   a.ID,
			Label:                a.Label,
			TextInputPlaceholder: a.TextInputPlaceholder,
			Destructive:          a.Destructive,
		}
	}
	return out
}

func checkNativeNotificationCapabilities(a *App, np platform.NotificationPlatform) error {
	caps := np.NotificationCapabilities()
	if caps.RequiresPackage && (!caps.Supported || a.Identity().ID == "") {
		return ErrUnavailable
	}
	if !caps.Supported {
		return ErrUnsupported
	}
	return nil
}

func containsNUL(fields ...string) bool {
	for _, s := range fields {
		if strings.IndexByte(s, 0) >= 0 {
			return true
		}
	}
	return false
}

func validateNotificationInput(n Notification) ([]NotificationAction, image.Image, error) {
	if strings.TrimSpace(n.Title) == "" {
		return nil, nil, fmt.Errorf("%w: SendNotification requires a non-empty Title", ErrInvalidInput)
	}
	if containsNUL(n.ID, n.Title, n.Body, n.Subtitle, n.Group, n.Sound) {
		return nil, nil, fmt.Errorf("%w: SendNotification string field contains a NUL byte", ErrInvalidInput)
	}
	actions := slices.Clone(n.Actions)
	for _, act := range actions {
		if strings.TrimSpace(act.ID) == "" || strings.TrimSpace(act.Label) == "" {
			return nil, nil, fmt.Errorf("%w: notification action requires non-empty ID and Label", ErrInvalidInput)
		}
		if containsNUL(act.ID, act.Label, act.TextInputPlaceholder) {
			return nil, nil, fmt.Errorf("%w: notification action contains a NUL byte", ErrInvalidInput)
		}
	}
	var frozenIcon image.Image
	if n.Icon != nil {
		var err error
		frozenIcon, err = validateAndClonePackageImage(n.Icon)
		if err != nil {
			return nil, nil, err
		}
	}
	return actions, frozenIcon, nil
}

func (s *appSystemOps) notifIDInUse(id string) bool {
	if _, ok := s.notif.pending[id]; ok {
		return true
	}
	return s.headlessAsync != nil && s.headlessAsync.hasNotification(id)
}

func (s *appSystemOps) allocateNotifID() string {
	for {
		s.notif.nextID++
		candidate := fmt.Sprintf("notif-%d", s.notif.nextID)
		if !s.notifIDInUse(candidate) {
			return candidate
		}
	}
}

func (s *appSystemOps) reserveExplicitNotifID(id string) {
	suffix, ok := strings.CutPrefix(id, "notif-")
	if !ok || suffix == "" || suffix[0] < '1' || suffix[0] > '9' {
		return
	}
	n, err := strconv.ParseUint(suffix, 10, 64)
	if err != nil || n == math.MaxUint64 || n <= s.notif.nextID {
		return
	}
	s.notif.nextID = n
}

func (a *App) cancelPendingNotification(s *appSystemOps, id string) {
	old, ok := s.notif.pending[id]
	if !ok {
		return
	}
	delete(s.notif.pending, id)
	old.op.requestCancelOnUI(sysCancelReasonNotificationDismissed)
}

func (a *App) cancelAllPendingNotifications(s *appSystemOps) {
	if len(s.notif.pending) == 0 {
		return
	}
	ids := make([]string, 0, len(s.notif.pending))
	for id := range s.notif.pending {
		ids = append(ids, id)
	}
	for _, id := range ids {
		a.cancelPendingNotification(s, id)
	}
}

// NotificationCapabilities reports the notification capabilities supported by
// the current platform or headless runtime (ADR-079).
func (a *App) NotificationCapabilities() NotificationCapabilities {
	if a == nil {
		return NotificationCapabilities{}
	}
	checkPeekAllowed(a, "App.NotificationCapabilities")
	if a.isVerifyReadOnly() || !a.canAcceptWindow() {
		return NotificationCapabilities{}
	}
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		return NotificationCapabilities{}
	case outboundHeadless:
		return NotificationCapabilities{
			Supported:  true,
			Actions:    true,
			TextInput:  true,
			Sound:      true,
			Urgency:    true,
			MaxActions: 4,
		}
	case outboundNative:
	}
	np, ok := plat.(platform.NotificationPlatform)
	if !ok {
		return NotificationCapabilities{}
	}
	caps := fromPlatformNotificationCapabilities(np.NotificationCapabilities())
	if !ffiOutboundAllowed() {
		return NotificationCapabilities{}
	}
	return caps
}

// SendNotification dispatches a system notification and reports completion
// asynchronously on the UI thread via done (ADR-079). When done is nil,
// non-cancel errors route to App.OnError.
func (a *App) SendNotification(ctx context.Context, n Notification, done func(err error)) {
	if a == nil {
		return
	}
	checkWindowRunAllowed(a, nil, "App.SendNotification")
	if !a.canAcceptWindow() {
		return
	}
	a.sendNotification(nil, nil, 0, false, normalizeCallerCtx(ctx, context.Background()), n, wrapAppErrDone(done))
}

// SendNotification dispatches a system notification scoped to cx's owning
// component/window.
func (cx *Cx) SendNotification(ctx context.Context, n Notification, done func(cx *Cx, err error)) {
	sc, ok := resolveLiveAsyncCx(cx, ctx, "Cx.SendNotification")
	if !ok {
		return
	}
	sc.app.sendNotification(sc.win, sc.slot, sc.ownerNodeID, true, sc.ctx, n, done)
}

func (a *App) sendNotification(
	win *Window,
	slot *componentSlot,
	ownerNodeID NodeID,
	isCx bool,
	ctx context.Context,
	n Notification,
	deliverUI func(*Cx, error),
) {
	s := a.ensureSysOps()
	fail := func(err error) {
		a.failValidationAsync(s, failValidationSpec{
			win: win, slot: slot, ownerNodeID: ownerNodeID, isCx: isCx, err: err, deliverUI: deliverUI,
		})
	}
	if ctx.Err() != nil {
		fail(ErrCanceled)
		return
	}
	frozenActions, frozenIcon, err := validateNotificationInput(n)
	if err != nil {
		fail(err)
		return
	}
	plat, permit := a.acquirePlatformOutbound()
	if permit == outboundAborted {
		return
	}
	var nativeNP platform.NotificationPlatform
	if permit == outboundNative {
		var ok bool
		nativeNP, ok = plat.(platform.NotificationPlatform)
		if !ok {
			fail(ErrUnsupported)
			return
		}
		if capErr := checkNativeNotificationCapabilities(a, nativeNP); capErr != nil {
			if !ffiOutboundAllowed() {
				return
			}
			fail(capErr)
			return
		}
		if !ffiOutboundAllowed() {
			return
		}
	}

	id := n.ID
	if strings.TrimSpace(id) == "" {
		id = s.allocateNotifID()
	} else {
		s.reserveExplicitNotifID(id)
	}
	a.cancelPendingNotification(s, id)

	req := &notifRequest{
		id:           id,
		title:        n.Title,
		body:         n.Body,
		subtitle:     n.Subtitle,
		group:        n.Group,
		urgency:      n.Urgency,
		presentation: n.Presentation,
		silent:       n.Silent,
		sound:        n.Sound,
		icon:         frozenIcon,
		actions:      frozenActions,
	}
	op := newSysAsyncOp(s, sysAsyncOpSpec{
		app:              a,
		win:              win,
		slot:             slot,
		ownerNodeID:      ownerNodeID,
		isCx:             isCx,
		allowEarlyCancel: true,
		callerCtx:        ctx,
		onSettledUI: func() {
			if s.notif.pending[id] == req {
				delete(s.notif.pending, id)
			}
		},
		deliverUI: deliverUI,
	})
	req.op = op

	// Native without icon hands off directly without pending registration.
	if permit == outboundNative && frozenIcon == nil {
		if !ffiOutboundAllowed() {
			op.abortLifecycle()
			return
		}
		nativeNP.SendNotification(op.ctx, req.toPlatformSpec(nil), op.wrapPlatformDone(s))
		return
	}
	if s.notif.pending == nil {
		s.notif.pending = make(map[string]*notifRequest)
	}
	s.notif.pending[id] = req

	if frozenIcon == nil {
		a.postOpCompletionWithLease(s, op, func() {
			a.commitPendingNotificationOnUI(s, req, nil, nil)
		})
		return
	}
	wl := s.acquireLease(a)
	go func() {
		transferred := false
		defer func() {
			if !transferred {
				wl.release()
			}
		}()
		pngBytes, encErr := encodeFrozenPNGContext(op.ctx, frozenIcon, maxNotificationIconPNGBytes)
		if op.isSettled() {
			return
		}
		transferred = true
		a.postOpCompletionWithExistingLease(wl, op, func() {
			a.commitPendingNotificationOnUI(s, req, pngBytes, encErr)
		})
	}()
}

func (a *App) commitPendingNotificationOnUI(s *appSystemOps, req *notifRequest, pngBytes []byte, encodeErr error) {
	op := req.op
	if op.isSettled() || !a.canAcceptWindow() {
		return
	}
	if s.notif.pending[req.id] != req || op.ctx.Err() != nil {
		op.finishOnUI(ErrCanceled)
		return
	}
	if encodeErr != nil {
		delete(s.notif.pending, req.id)
		op.finishOnUI(encodeErr)
		return
	}
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		delete(s.notif.pending, req.id)
		op.abortLifecycle()
		return
	case outboundHeadless:
		delete(s.notif.pending, req.id)
		op.commitOnSuccessUI = func() {
			s.ensureHeadlessAsync().upsertNotification(req.headlessRecord())
		}
		op.finishOnUI(nil)
		return
	case outboundNative:
	}
	np, ok := plat.(platform.NotificationPlatform)
	if !ok {
		delete(s.notif.pending, req.id)
		op.finishOnUI(ErrUnsupported)
		return
	}
	if capErr := checkNativeNotificationCapabilities(a, np); capErr != nil {
		delete(s.notif.pending, req.id)
		if !ffiOutboundAllowed() {
			op.abortLifecycle()
			return
		}
		op.finishOnUI(capErr)
		return
	}
	delete(s.notif.pending, req.id)
	if !ffiOutboundAllowed() {
		op.abortLifecycle()
		return
	}
	np.SendNotification(op.ctx, req.toPlatformSpec(pngBytes), op.wrapPlatformDone(s))
}

// DismissNotification removes a delivered or pending notification by ID.
func (a *App) DismissNotification(id string) error {
	if a == nil {
		return ErrUnavailable
	}
	checkWindowRunAllowed(a, nil, "App.DismissNotification")
	if !a.canAcceptWindow() {
		return ErrUnavailable
	}
	if strings.TrimSpace(id) == "" || strings.IndexByte(id, 0) >= 0 {
		return fmt.Errorf("%w: DismissNotification requires a valid non-empty id", ErrInvalidInput)
	}
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		return ErrUnavailable
	case outboundHeadless:
	case outboundNative:
		np, ok := plat.(platform.NotificationPlatform)
		if !ok {
			return ErrUnsupported
		}
		if capErr := checkNativeNotificationCapabilities(a, np); capErr != nil {
			if !ffiOutboundAllowed() {
				return ErrUnavailable
			}
			return capErr
		}
		if !ffiOutboundAllowed() {
			return ErrUnavailable
		}
		if s := a.sysOps.Load(); s != nil {
			a.cancelPendingNotification(s, id)
		}
		return np.DismissNotification(id)
	}
	if s := a.sysOps.Load(); s != nil {
		a.cancelPendingNotification(s, id)
		if s.headlessAsync != nil {
			s.headlessAsync.removeNotification(id)
		}
	}
	return nil
}

// DismissAllNotifications removes all delivered and pending notifications owned
// by the application.
func (a *App) DismissAllNotifications() error {
	if a == nil {
		return ErrUnavailable
	}
	checkWindowRunAllowed(a, nil, "App.DismissAllNotifications")
	if !a.canAcceptWindow() {
		return ErrUnavailable
	}
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		return ErrUnavailable
	case outboundHeadless:
	case outboundNative:
		np, ok := plat.(platform.NotificationPlatform)
		if !ok {
			return ErrUnsupported
		}
		if capErr := checkNativeNotificationCapabilities(a, np); capErr != nil {
			if !ffiOutboundAllowed() {
				return ErrUnavailable
			}
			return capErr
		}
		if !ffiOutboundAllowed() {
			return ErrUnavailable
		}
		if s := a.sysOps.Load(); s != nil {
			a.cancelAllPendingNotifications(s)
		}
		return np.DismissAllNotifications()
	}
	if s := a.sysOps.Load(); s != nil {
		a.cancelAllPendingNotifications(s)
		if s.headlessAsync != nil {
			s.headlessAsync.clearNotifications()
		}
	}
	return nil
}

// NotificationCapabilities reports notification capabilities from a live Cx.
func (cx *Cx) NotificationCapabilities() NotificationCapabilities {
	app, _ := resolveCxClipboardAppAndPipe(cx)
	checkPeekAllowed(app, "Cx.NotificationCapabilities")
	if !canPeekClipboardCx(cx, app) {
		return NotificationCapabilities{}
	}
	return app.NotificationCapabilities()
}

// DismissNotification removes a notification by ID from a live Cx.
func (cx *Cx) DismissNotification(id string) error {
	app, p := resolveCxClipboardAppAndPipe(cx)
	checkWindowRunAllowed(app, p, "Cx.DismissNotification")
	if !isLiveClipboardCx(cx, app) {
		return ErrUnavailable
	}
	return app.DismissNotification(id)
}

// DismissAllNotifications removes all notifications from a live Cx.
func (cx *Cx) DismissAllNotifications() error {
	app, p := resolveCxClipboardAppAndPipe(cx)
	checkWindowRunAllowed(app, p, "Cx.DismissAllNotifications")
	if !isLiveClipboardCx(cx, app) {
		return ErrUnavailable
	}
	return app.DismissAllNotifications()
}
