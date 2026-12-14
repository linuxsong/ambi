//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	portalNotificationInterface = "org.freedesktop.portal.Notification"
	fdoNotifyName               = "org.freedesktop.Notifications"
	fdoNotifyPath               = dbus.ObjectPath("/org/freedesktop/Notifications")
	fdoNotifyInterface          = "org.freedesktop.Notifications"
)

// Closing done publishes one shared handshake result to all its waiters.
type notificationOpen struct {
	done chan struct{}
	conn *dbus.Conn
	err  error
}

// Each successful send gets a distinct identity even when the server reuses
// the same numeric ID. A zero fdoID denotes a portal notification.
type notificationDelivery struct {
	id    string
	fdoID uint32
}

type notificationServicesState struct {
	connMu     sync.Mutex
	closed     bool
	lifeCtx    context.Context
	lifeCancel context.CancelFunc

	opening   *notificationOpen
	conn      *dbus.Conn
	sigCh     chan *dbus.Signal
	watchDone chan struct{}
	openConn  func(context.Context) (*dbus.Conn, error)

	mu                sync.Mutex
	identity          platform.AppIdentity
	activationHandler func(platform.ActivationPayload)
	pending           map[string]*notificationOperation
	delivered         map[string]*notificationDelivery
	idByFDO           map[uint32]string
}

type notificationOperation struct {
	id         string
	prev, done chan struct{}
	canceled   bool // Only sends can be superseded. A queued close must still run.
	target     *notificationDelivery
}

// Queue before launching a worker. The next call for this ID waits for any
// compensating close as well as the send, without holding mu across D-Bus.
func (s *notificationServicesState) queueLocked(id string) *notificationOperation {
	if s.pending == nil {
		s.pending = make(map[string]*notificationOperation)
	}
	op := &notificationOperation{id: id, done: make(chan struct{}), target: s.delivered[id]}
	if prev := s.pending[id]; prev != nil {
		prev.canceled = true
		op.prev = prev.done
	}
	s.pending[id] = op
	return op
}

func (s *notificationServicesState) finish(op *notificationOperation) {
	s.mu.Lock()
	if s.pending[op.id] == op {
		delete(s.pending, op.id)
	}
	close(op.done)
	s.mu.Unlock()
}

func (s *notificationServicesState) sendCanceled(op *notificationOperation) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return op.canceled
}

func (s *notificationServicesState) forgetLocked(id string, target *notificationDelivery) {
	if target != nil && s.delivered[id] == target {
		delete(s.delivered, id)
		if target.fdoID != 0 && s.idByFDO[target.fdoID] == id {
			delete(s.idByFDO, target.fdoID)
		}
	}
}

// SetIdentity stores the application identity on Services for notification metadata.
func (p *Services) SetIdentity(id platform.AppIdentity) {
	p.notify.mu.Lock()
	p.notify.identity = id
	p.notify.mu.Unlock()
}

// SetActivationHandler installs the inbound activation callback invoked when
// desktop notification actions arrive from D-Bus.
func (p *Services) SetActivationHandler(fn func(platform.ActivationPayload)) {
	p.notify.mu.Lock()
	p.notify.activationHandler = fn
	p.notify.mu.Unlock()
}

// NotificationCapabilities implements platform.NotificationPlatform.
func (p *Services) NotificationCapabilities() platform.NotificationCapabilities {
	return platform.NotificationCapabilities{
		Supported:  true,
		Actions:    true,
		TextInput:  false,
		Sound:      true,
		Urgency:    true,
		MaxActions: 4,
	}
}

func (p *Services) ensureNotificationConn(callCtx context.Context) (*dbus.Conn, error) {
	if callCtx == nil {
		callCtx = context.Background()
	}
	p.notify.connMu.Lock()
	if p.notify.closed || callCtx.Err() != nil {
		p.notify.connMu.Unlock()
		return nil, platform.ErrCanceled
	}
	if conn := p.notify.conn; conn != nil {
		p.notify.connMu.Unlock()
		return conn, nil
	}
	if p.notify.lifeCtx == nil {
		p.notify.lifeCtx, p.notify.lifeCancel = context.WithCancel(context.Background())
	}
	lifeCtx := p.notify.lifeCtx
	open := p.notify.opening
	if open == nil {
		open = &notificationOpen{done: make(chan struct{})}
		p.notify.opening = open
		go p.openNotificationConn(lifeCtx, open)
	}
	p.notify.connMu.Unlock()

	// Each caller can stop waiting without canceling other callers' handshake.
	select {
	case <-callCtx.Done():
	case <-lifeCtx.Done():
	case <-open.done:
		if callCtx.Err() == nil && lifeCtx.Err() == nil {
			return open.conn, open.err
		}
	}
	return nil, platform.ErrCanceled
}

func (p *Services) openNotificationConn(lifeCtx context.Context, open *notificationOpen) {
	// The bus may retain this context for the connection's whole lifetime.
	// Disarm the handshake timeout before publishing a live connection.
	ctx, cancel := context.WithCancel(lifeCtx)
	defer cancel()
	timer := time.AfterFunc(5*time.Second, cancel)
	openFn := p.notify.openConn
	if openFn == nil {
		openFn = openPortalSession
	}
	conn, err := openFn(ctx)
	sigCh := make(chan *dbus.Signal, 32)
	if err == nil && ctx.Err() == nil {
		err = subscribeNotificationSignals(ctx, conn, sigCh)
	}
	if !timer.Stop() {
		err = context.DeadlineExceeded
	}

	p.notify.connMu.Lock()
	if p.notify.closed {
		err = platform.ErrCanceled
	}
	p.notify.opening = nil
	open.err = err
	if err != nil {
		p.notify.connMu.Unlock()
		if conn != nil {
			_ = conn.Close()
		}
		close(open.done)
		return
	}

	done := make(chan struct{})
	open.conn = conn
	p.notify.conn = conn
	p.notify.sigCh = sigCh
	p.notify.watchDone = done
	p.notify.connMu.Unlock()
	close(open.done)
	p.watchNotificationSignals(lifeCtx, conn, sigCh, done)
}

func subscribeNotificationSignals(ctx context.Context, conn *dbus.Conn, sigCh chan *dbus.Signal) error {
	conn.Signal(sigCh)
	matchRules := [][]dbus.MatchOption{
		{
			dbus.WithMatchSender(portalName),
			dbus.WithMatchInterface(portalNotificationInterface),
			dbus.WithMatchObjectPath(portalPath),
			dbus.WithMatchMember("ActionInvoked"),
		},
		{
			dbus.WithMatchInterface(fdoNotifyInterface),
			dbus.WithMatchObjectPath(fdoNotifyPath),
			dbus.WithMatchMember("ActionInvoked"),
		},
		{
			dbus.WithMatchInterface(fdoNotifyInterface),
			dbus.WithMatchObjectPath(fdoNotifyPath),
			dbus.WithMatchMember("NotificationClosed"),
		},
	}
	for _, opts := range matchRules {
		if err := conn.AddMatchSignalContext(ctx, opts...); err != nil {
			conn.RemoveSignal(sigCh)
			return err
		}
	}
	return nil
}

func (p *Services) resetBrokenNotificationConn(conn *dbus.Conn, err error) {
	if !errors.Is(err, dbus.ErrClosed) {
		return
	}
	p.notify.connMu.Lock()
	if p.notify.conn == conn {
		p.notify.conn = nil
		p.notify.sigCh = nil
		p.notify.watchDone = nil
	}
	p.notify.connMu.Unlock()
	_ = conn.Close()
}

func (p *Services) closeNotifications() {
	p.notify.connMu.Lock()
	p.notify.closed = true
	cancel := p.notify.lifeCancel
	conn := p.notify.conn
	done := p.notify.watchDone
	p.notify.conn = nil
	p.notify.sigCh = nil
	p.notify.watchDone = nil
	p.notify.connMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if conn != nil {
		_ = conn.Close()
	}
	if done != nil {
		<-done
	}
}

// SendNotification implements platform.NotificationPlatform, preferring
// org.freedesktop.portal.Notification and falling back to org.freedesktop.Notifications.
func (p *Services) SendNotification(ctx context.Context, spec platform.NotificationSpec, done func(error)) {
	if ctx != nil && ctx.Err() != nil {
		if done != nil {
			p.postUI(func() { done(platform.ErrCanceled) })
		}
		return
	}
	p.notify.mu.Lock()
	op := p.notify.queueLocked(spec.ID)
	p.notify.mu.Unlock()
	go func() {
		if op.prev != nil {
			<-op.prev
		}
		err := p.sendLinuxNotification(ctx, spec, op)
		p.notify.finish(op)
		if ctx != nil && ctx.Err() != nil && err == nil {
			err = platform.ErrCanceled
		}
		if done != nil {
			p.postUI(func() { done(err) })
		}
	}()
}

func (p *Services) appDisplayName() string {
	p.notify.mu.Lock()
	appName := p.notify.identity.Name
	if appName == "" {
		appName = p.notify.identity.ID
	}
	p.notify.mu.Unlock()
	if appName == "" {
		return "ambi"
	}
	return appName
}

func (p *Services) completeNotification(conn *dbus.Conn, op *notificationOperation, assigned uint32) error {
	s := &p.notify
	s.mu.Lock()
	if op.canceled {
		s.mu.Unlock()
		// A replacement may reuse this same portal or FDO ID. Close the
		// stale result before allowing the next send to reach the server.
		if err := p.closeNotification(context.Background(), conn, op.id, assigned); err != nil {
			return err
		}
		if op.target != nil && op.target.fdoID == assigned {
			s.mu.Lock()
			s.forgetLocked(op.id, op.target)
			s.mu.Unlock()
		}
		return platform.ErrCanceled
	}
	s.recordLocked(op.id, assigned)
	s.mu.Unlock()
	return nil
}

func (s *notificationServicesState) recordLocked(id string, assigned uint32) {
	if s.delivered == nil {
		s.delivered = make(map[string]*notificationDelivery)
		s.idByFDO = make(map[uint32]string)
	}
	s.forgetLocked(id, s.delivered[id])
	s.delivered[id] = &notificationDelivery{id: id, fdoID: assigned}
	if assigned != 0 {
		s.idByFDO[assigned] = id
	}
}

func (p *Services) recordPortalNotification(id string) {
	p.notify.mu.Lock()
	p.notify.recordLocked(id, 0)
	p.notify.mu.Unlock()
}

func (p *Services) recordFDONotification(id string, assigned uint32) {
	if assigned == 0 {
		return
	}
	p.notify.mu.Lock()
	p.notify.recordLocked(id, assigned)
	p.notify.mu.Unlock()
}

func (p *Services) sendLinuxNotification(ctx context.Context, spec platform.NotificationSpec, op *notificationOperation) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil || p.notify.sendCanceled(op) {
		return platform.ErrCanceled
	}
	conn, err := p.ensureNotificationConn(ctx)
	if err != nil {
		if errors.Is(err, platform.ErrCanceled) {
			return platform.ErrCanceled
		}
		return platform.ErrUnavailable
	}

	// Try XDG Desktop Portal Notification first on the shared session connection.
	if ver, ok := portalInterfaceVersion(ctx, conn, portalNotificationInterface); ok && ver >= 1 {
		payload := buildPortalNotificationPayload(spec, ver)
		if p.notify.sendCanceled(op) {
			return platform.ErrCanceled
		}
		call := conn.Object(portalName, portalPath).CallWithContext(ctx, portalNotificationInterface+".AddNotification", 0, spec.ID, payload)
		if call.Err == nil {
			return p.completeNotification(conn, op, 0)
		}
		p.resetBrokenNotificationConn(conn, call.Err)
		if ctx.Err() != nil {
			return platform.ErrCanceled
		}
		if !isPortalUnavailable(call.Err) {
			return call.Err
		}
	}

	// Fallback to org.freedesktop.Notifications on the same connection.
	p.notify.mu.Lock()
	var replacesID uint32
	if current := p.notify.delivered[spec.ID]; current != nil {
		replacesID = current.fdoID
	}
	canceled := op.canceled
	p.notify.mu.Unlock()
	if canceled {
		return platform.ErrCanceled
	}

	var assigned uint32
	call := conn.Object(fdoNotifyName, fdoNotifyPath).CallWithContext(
		ctx,
		fdoNotifyInterface+".Notify",
		0,
		p.appDisplayName(),
		replacesID,
		"",
		spec.Title,
		spec.Body,
		buildFDONotifyActions(spec.Actions),
		buildFDONotifyHints(spec),
		int32(-1),
	)
	if call.Err != nil {
		p.resetBrokenNotificationConn(conn, call.Err)
		if ctx.Err() != nil {
			return platform.ErrCanceled
		}
		if isPortalUnavailable(call.Err) {
			return platform.ErrUnavailable
		}
		return call.Err
	}
	if err := call.Store(&assigned); err != nil {
		return err
	}
	if assigned == 0 {
		return errors.New("linuxdesktop: Notify returned a zero notification ID")
	}
	return p.completeNotification(conn, op, assigned)
}

// DismissNotification implements platform.NotificationPlatform.
func (p *Services) DismissNotification(id string) error {
	if id == "" {
		return nil
	}
	return p.dismissNotifications(id)
}

// DismissAllNotifications implements platform.NotificationPlatform.
func (p *Services) DismissAllNotifications() error {
	return p.dismissNotifications("")
}

// The API reports errors synchronously. Give the whole operation, including
// connection setup, one short budget regardless of the number of deliveries.
const notificationDismissTimeout = 50 * time.Millisecond

const notificationDismissWorkers = 8

func (p *Services) dismissNotifications(id string) error {
	s := &p.notify
	s.mu.Lock()
	var ops []*notificationOperation
	if id == "" {
		for _, op := range s.pending {
			op.canceled = true
		}
		for key := range s.delivered {
			ops = append(ops, s.queueLocked(key))
		}
	} else if op := s.pending[id]; op != nil && s.delivered[id] == nil {
		// No confirmed delivery yet. Its worker owns any late reply.
		op.canceled = true
	} else {
		ops = append(ops, s.queueLocked(id))
	}
	s.mu.Unlock()
	if len(ops) == 0 {
		return nil
	}

	slices.SortFunc(ops, func(a, b *notificationOperation) int { return cmp.Compare(a.id, b.id) })
	ctx, cancel := context.WithTimeout(context.Background(), notificationDismissTimeout)
	defer cancel()
	conn, err := p.ensureNotificationConn(ctx)
	if err != nil {
		for _, op := range ops {
			s.finish(op)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, platform.ErrCanceled) {
			return err
		}
		return errors.Join(platform.ErrUnavailable, err)
	}

	// Even a context-aware D-Bus call can block in the transport write.
	// Buffer replies so workers can finish after the caller's deadline.
	replies := make(chan error, len(ops))
	var next atomic.Int64
	for range min(notificationDismissWorkers, len(ops)) {
		go func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= len(ops) {
					return
				}
				op := ops[i]
				if ctx.Err() != nil {
					s.finish(op)
					continue
				}
				err := p.dismissNotification(ctx, conn, op)
				s.finish(op)
				if err != nil {
					err = fmt.Errorf("dismiss notification %q: %w", op.id, err)
				}
				replies <- err
			}
		}()
	}

	var errs []error
	for range ops {
		select {
		case err := <-replies:
			if err != nil {
				errs = append(errs, err)
			}
		case <-ctx.Done():
			// Include failures already reported when the deadline fired.
			for range len(replies) {
				if err := <-replies; err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(append(errs, ctx.Err())...)
		}
	}
	return errors.Join(errs...)
}

func (p *Services) dismissNotification(ctx context.Context, conn *dbus.Conn, op *notificationOperation) error {
	if op.prev != nil {
		select {
		case <-op.prev:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s := &p.notify
	s.mu.Lock()
	current := s.delivered[op.id] == op.target
	s.mu.Unlock()
	if !current {
		return nil
	}
	var fdoID uint32
	if op.target != nil {
		fdoID = op.target.fdoID
	}
	if err := p.closeNotification(ctx, conn, op.id, fdoID); err != nil {
		if isPortalUnavailable(err) {
			return errors.Join(platform.ErrUnavailable, err)
		}
		return err
	}
	if op.target != nil {
		s.mu.Lock()
		s.forgetLocked(op.id, op.target)
		s.mu.Unlock()
	}
	return nil
}

func (p *Services) dismissBatch(ctx context.Context, batch []*notificationDelivery, remove func(*notificationDelivery) error) error {
	// Even a context-aware D-Bus call can block in the transport write.
	// Buffer replies so workers can finish after the caller's deadline.
	replies := make(chan error, len(batch))
	var next atomic.Int64
	for range min(notificationDismissWorkers, len(batch)) {
		go func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= len(batch) {
					return
				}
				d := batch[i]
				err := remove(d)
				if err == nil {
					p.forgetNotification(d)
				} else {
					err = fmt.Errorf("dismiss notification %q: %w", d.id, err)
				}
				replies <- err
			}
		}()
	}

	var errs []error
	for range batch {
		select {
		case err := <-replies:
			if err != nil {
				errs = append(errs, err)
			}
		case <-ctx.Done():
			// Include failures already reported when the deadline fired.
			for range len(replies) {
				if err := <-replies; err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(append(errs, ctx.Err())...)
		}
	}
	return errors.Join(errs...)
}

func (p *Services) closeNotification(ctx context.Context, conn *dbus.Conn, id string, fdoID uint32) error {
	var err error
	if fdoID == 0 {
		err = conn.Object(portalName, portalPath).CallWithContext(ctx, portalNotificationInterface+".RemoveNotification", 0, id).Err
	} else {
		err = conn.Object(fdoNotifyName, fdoNotifyPath).CallWithContext(ctx, fdoNotifyInterface+".CloseNotification", 0, fdoID).Err
	}
	if err != nil {
		p.resetBrokenNotificationConn(conn, err)
	}
	return err
}

func (p *Services) forgetNotification(d *notificationDelivery) {
	p.notify.mu.Lock()
	defer p.notify.mu.Unlock()
	p.notify.forgetLocked(d.id, d)
}

func (p *Services) watchNotificationSignals(lifeCtx context.Context, conn *dbus.Conn, sigCh chan *dbus.Signal, done chan struct{}) {
	defer func() {
		conn.RemoveSignal(sigCh)
		p.notify.connMu.Lock()
		if p.notify.conn == conn {
			p.notify.conn = nil
			p.notify.sigCh = nil
			p.notify.watchDone = nil
		}
		p.notify.connMu.Unlock()
		close(done)
	}()

	emit := func(payload platform.ActivationPayload) {
		if lifeCtx.Err() != nil {
			return
		}
		p.notify.mu.Lock()
		h := p.notify.activationHandler
		p.notify.mu.Unlock()
		if h == nil {
			return
		}
		p.postUI(func() {
			if lifeCtx.Err() == nil {
				h(payload)
			}
		})
	}

	for {
		select {
		case <-lifeCtx.Done():
			return
		case sig, ok := <-sigCh:
			if !ok {
				return
			}
			if sig == nil {
				continue
			}
			p.handleNotificationSignal(sig, emit)
		}
	}
}

func extractPortalActionTarget(v dbus.Variant) string {
	val := v.Value()
	if nested, ok := val.(dbus.Variant); ok {
		val = nested.Value()
	}
	s, _ := val.(string)
	return s
}

func (p *Services) handleNotificationSignal(sig *dbus.Signal, emit func(platform.ActivationPayload)) {
	switch sig.Name {
	case portalNotificationInterface + ".ActionInvoked":
		var id, action string
		var params []dbus.Variant
		if dbus.Store(sig.Body, &id, &action, &params) == nil {
			actID := ""
			if action == "app.notify-action" && len(params) > 0 {
				actID = extractPortalActionTarget(params[0])
			}
			p.notify.mu.Lock()
			if delivery := p.notify.delivered[id]; delivery != nil && delivery.fdoID == 0 {
				p.notify.forgetLocked(id, delivery)
			}
			p.notify.mu.Unlock()
			emit(platform.ActivationPayload{
				Kind:           platform.ActivationNotification,
				NotificationID: id,
				ActionID:       actID,
			})
		}
	case fdoNotifyInterface + ".ActionInvoked":
		var fdoID uint32
		var actionKey string
		if dbus.Store(sig.Body, &fdoID, &actionKey) == nil {
			p.notify.mu.Lock()
			id := p.notify.idByFDO[fdoID]
			p.notify.mu.Unlock()
			if id != "" {
				emit(platform.ActivationPayload{
					Kind:           platform.ActivationNotification,
					NotificationID: id,
					ActionID:       parseFDOAction(actionKey),
				})
			}
		}
	case fdoNotifyInterface + ".NotificationClosed":
		var fdoID, reason uint32
		if dbus.Store(sig.Body, &fdoID, &reason) == nil {
			p.notify.mu.Lock()
			id := p.notify.idByFDO[fdoID]
			if delivery := p.notify.delivered[id]; delivery != nil && delivery.fdoID == fdoID {
				p.notify.forgetLocked(id, delivery)
			}
			p.notify.mu.Unlock()
			if id != "" && shouldEmitFDODismissed(reason) {
				emit(platform.ActivationPayload{
					Kind:           platform.ActivationNotification,
					NotificationID: id,
					Dismissed:      true,
				})
			}
		}
	}
}

func hasNotificationBackend(ctx context.Context, conn *dbus.Conn) bool {
	if ver, ok := portalInterfaceVersion(ctx, conn, portalNotificationInterface); ok && ver >= 1 {
		return true
	}
	var owned bool
	if conn.BusObject().CallWithContext(ctx, busInterface+".NameHasOwner", 0, fdoNotifyName).Store(&owned) == nil && owned {
		return true
	}
	var activatable []string
	if conn.BusObject().CallWithContext(ctx, busInterface+".ListActivatableNames", 0).Store(&activatable) == nil {
		if slices.Contains(activatable, fdoNotifyName) || slices.Contains(activatable, portalName) {
			return true
		}
	}
	return false
}

// PermissionStatus implements platform.PermissionPlatform.
func (p *Services) PermissionStatus(ctx context.Context, kind platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	if done == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		p.postUI(func() { done(platform.PermissionUnknown, platform.ErrCanceled) })
		return
	}
	if kind != platform.PermissionNotifications {
		p.postUI(func() { done(platform.PermissionUnsupported, platform.ErrUnsupported) })
		return
	}
	go func() {
		callCtx := ctx
		if callCtx == nil {
			callCtx = context.Background()
		}
		conn, err := p.ensureNotificationConn(callCtx)
		if err != nil {
			if errors.Is(err, platform.ErrCanceled) {
				p.postUI(func() { done(platform.PermissionUnknown, platform.ErrCanceled) })
				return
			}
			p.postUI(func() { done(platform.PermissionUnsupported, platform.ErrUnavailable) })
			return
		}
		if hasNotificationBackend(callCtx, conn) {
			p.postUI(func() { done(platform.PermissionGranted, nil) })
			return
		}
		p.postUI(func() { done(platform.PermissionUnsupported, platform.ErrUnavailable) })
	}()
}

// RequestPermission implements platform.PermissionPlatform. Desktop Linux does
// not require an interactive runtime prompt when the desktop bus is reachable.
func (p *Services) RequestPermission(ctx context.Context, kind platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	p.PermissionStatus(ctx, kind, done)
}

// OpenPermissionSettings implements platform.PermissionPlatform.
func (p *Services) OpenPermissionSettings(kind platform.PermissionKind) error {
	if kind != platform.PermissionNotifications {
		return platform.ErrUnsupported
	}
	bin, args, ok := findPermissionSettingsCommand(os.Getenv("XDG_CURRENT_DESKTOP"), exec.LookPath)
	if !ok {
		return platform.ErrUnsupported
	}
	cmd := exec.Command(bin, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
