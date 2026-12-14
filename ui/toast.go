package ui

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/internal/layout"
)

// Roles of toasts: RoleAlert for ToastError, RoleStatus otherwise.
const (
	RoleStatus Role = "status"
	RoleAlert  Role = "alert"
)

// ToastKind selects a toast's look and role.
type ToastKind uint8

// Toast kinds.
const (
	ToastInfo  ToastKind = iota // neutral message (role "status")
	ToastError                  // failure (role "alert", danger color)
)

// Toast is a transient message shown with Cx.Toast.
type Toast struct {
	Text string
	Kind ToastKind
	// Duration is how long the toast stays (default 5s); while the pointer
	// rests on it, it stays longer. Negative: until dismissed.
	Duration time.Duration
	// Action, if set, is the label of a button on the toast; OnAction runs
	// (for the view that showed the toast) when it is clicked, and the
	// toast closes.
	Action   string
	OnAction func(cx *Cx)
}

const (
	toastScope   = "toasts"
	toastDefault = 5 * time.Second
	toastRecheck = time.Second // while hovered
	toastMax     = 5
	toastMargin  = 16
	toastGap     = 8
)

type toastEntry struct {
	key    string // ID within toastScope
	t      Toast
	owner  View
	cancel func()
}

func (e *toastEntry) stopTimer() {
	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}
}

func (w *windowRuntime) clearToasts() {
	for _, e := range w.toasts {
		e.stopTimer()
	}
	w.toasts = nil
}

// Toast stacks a message in the window's bottom end corner (right in
// LTR, left in RTL), newest at the bottom, at most five. It returns the
// full ID for DismissToast. Toasts never take focus and stay usable while a modal
// dialog is shown: they are drawn above it. Each has a close button (ID
// "close" inside the toast) that Agents can activate with the Interact
// capability; the toast is a "status" (ToastError: "alert") node labeled
// with the text. From another goroutine call it inside Handle.Update.
//
// The ID scope "toasts" at the window root is reserved for toasts.
func (cx *Cx) Toast(t Toast) string {
	w := cx.w
	if w.rechecking || w.closed {
		return ""
	}
	w.verifyMutation()
	w.toastSeq++
	e := &toastEntry{key: "t" + strconv.Itoa(w.toastSeq), t: t, owner: cx.view}
	if len(w.toasts) == toastMax {
		w.toasts[0].stopTimer()
		w.toasts = slices.Delete(w.toasts, 0, 1)
	}
	w.toasts = append(w.toasts, e)
	d := t.Duration
	if d == 0 {
		d = toastDefault
	}
	if d > 0 {
		e.cancel = w.app.after(d, func() { w.expireToast(e) })
	}
	w.markDirty()
	return joinID(toastScope, e.key)
}

// DismissToast hides the toast with the full ID returned by Toast (nothing
// happens if it is already gone).
func (cx *Cx) DismissToast(id string) {
	if cx.w.rechecking {
		return
	}
	cx.w.verifyMutation()
	key, ok := strings.CutPrefix(id, toastScope+"/")
	if !ok {
		return
	}
	w := cx.w
	for _, e := range w.toasts {
		if e.key == key {
			w.removeToast(e)
			return
		}
	}
}

func (w *windowRuntime) removeToast(e *toastEntry) bool {
	if i := slices.Index(w.toasts, e); i >= 0 {
		e.stopTimer()
		w.toasts = slices.Delete(w.toasts, i, i+1)
		w.markDirty()
		return true
	}
	return false
}

// expireToast hides e when its time is up, unless the pointer rests on it.
func (w *windowRuntime) expireToast(e *toastEntry) {
	e.cancel = nil // App.after removed this timer before calling us.
	if w.closed || !slices.Contains(w.toasts, e) {
		return
	}
	if w.isHovered(joinID(toastScope, e.key)) {
		e.cancel = w.app.after(toastRecheck, func() { w.expireToast(e) })
		return
	}
	w.removeToast(e)
}

func (e *toastEntry) element(th *Theme, str *Strings, maxW float32) *DivElement {
	role, mark := RoleStatus, th.Accent
	if e.t.Kind == ToastError {
		role, mark = RoleAlert, th.Danger
	}
	dismiss := func(cx *Cx) { cx.w.removeToast(e) }
	card := Div().ID(e.key).Role(role).Label(e.t.Text).Row().AlignItems(Center).Gap(10).
		PaddingY(6).PaddingStart(14).PaddingEnd(6).MinHeight(44).MinWidth(min(240, maxW)).MaxWidth(maxW).
		Background(th.Surface).Border(1, th.Border).Radius(th.RadiusLarge).Shadow(shadowMdPreset).TextColor(th.Text).TextRole(TextRoleBody).
		Enter(Motion{Y: 12}).Exit(Fade).AnimateLayout().
		Child(Div().Size(8).Radius(pillRadius).Shrink(0).Background(mark)).
		Child(Text(e.t.Text).Grow(1).Shrink(1))
	if e.t.Action != "" {
		onAction := e.t.OnAction
		card.Child(Div().ID("action").Role(RoleButton).Label(e.t.Action).Row().AlignItems(Center).MinHeight(28).
			PaddingX(8).Radius(th.RadiusSmall).Shrink(0).TextColor(th.Accent).TextRole(TextRoleBodyStrong).Cursor(CursorPointer).
			HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			OnClick(func(cx *Cx) {
				if cx.w.removeToast(e) && onAction != nil {
					onAction(cx)
				}
			}).
			Child(Text(e.t.Action)))
	}
	closeBtn := Div().ID("close").Role(RoleButton).Label(str.DismissToast).Size(28).Shrink(0).Radius(th.RadiusSmall).
		AlignItems(Center).JustifyContent(Center).Cursor(CursorPointer).
		HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
		OnClick(dismiss).
		Child(Icon(IconClose).FontSize(14).TextColor(th.TextMuted))
	closeBtn.selectRow = true // dismissing changes no data: Agents need Interact only
	return card.Child(closeBtn)
}

// buildToasts lays out the toasts after the anchored layers, so they paint
// and hit-test above everything, modals included.
func (b *builder) buildToasts(win *node) error {
	w := b.w
	if len(w.toasts) == 0 {
		return nil
	}
	if w.layerTree == nil {
		w.layerTree = layout.NewTree()
	}
	main := b.tree
	defer func() { b.tree = main }()
	b.tree = w.layerTree
	full := Rect{0, 0, w.width, w.height}
	maxW := max(0, min(400, w.width-2*toastMargin))
	y := w.height - toastMargin
	var cards []*node
	for i := len(w.toasts) - 1; i >= 0; i-- { // newest at the bottom
		e := w.toasts[i]
		if w.verifying() {
			b.tree.Reset()
		}
		n := b.build(e.element(b.th, b.appStrings(), maxW), win, e.owner, toastScope, win.ts, false)
		if len(b.errs) > 0 {
			return b.errs[0]
		}
		if n == nil {
			continue
		}
		markLabelText(n) // the text is the toast's label
		avail := layout.Size[layout.AvailableSpace]{Width: layout.Definite(maxW), Height: layout.MaxContent()}
		if frameMetricsEnabled {
			b.w.metricCount(metricComputes, 1)
		}
		if err := b.computeLayout(n.lid, avail); err != nil {
			return err
		}
		l := b.tree.Layout(n.lid)
		y -= l.Size.Height
		x := w.width - toastMargin - l.Size.Width
		if win.ts.layoutDirection == LayoutDirectionRightToLeft {
			x = toastMargin
		}
		b.place(n, Point{x - l.Location.X, y - l.Location.Y}, 1, full)
		y -= toastGap
		cards = append(cards, n)
	}
	slices.Reverse(cards) // oldest first, top to bottom
	win.children = append(win.children, cards...)
	b.f.toasts = cards
	return nil
}

// inToast reports whether n is part of a toast.
func (f *frame) inToast(n *node) bool {
	for _, t := range f.toasts {
		if f.contains(t, n) {
			return true
		}
	}
	return false
}

// appTimer is a timer on the manual clock of headless tests.
type appTimer struct {
	at time.Time
	fn func()
}

// afterTimer tracks an active wall-clock App.after callback under App.mu so
// explicit cancellation and App shutdown can stop timers and clear fn eagerly.
type afterTimer struct {
	timer     *time.Timer
	fn        func()
	cancelled bool
}

// after runs fn on the UI thread after d on the frame clock: a wall-clock
// timer, or with a manual clock when Headless.Advance passes it. Cancelling a
// manual-clock timer must run on the UI thread; wall-clock cancellation is
// safe from any goroutine and safe to call more than once.
func (a *App) after(d time.Duration, fn func()) func() {
	if fn == nil {
		return func() {}
	}
	if a.clock != nil {
		if a.afterTimersClosed() {
			return func() {}
		}
		t := &appTimer{at: a.clock.Add(d), fn: fn}
		a.timers = append(a.timers, t)
		return func() {
			t.fn = nil
			if i := slices.Index(a.timers, t); i >= 0 {
				a.timers = slices.Delete(a.timers, i, i+1)
			}
		}
	}
	entry := &afterTimer{fn: fn}
	a.mu.Lock()
	if a.afterClosed {
		a.mu.Unlock()
		entry.fn = nil
		return func() {}
	}
	if a.afterTimers == nil {
		a.afterTimers = make(map[*afterTimer]struct{})
	}
	a.afterTimers[entry] = struct{}{}
	entry.timer = time.AfterFunc(d, func() {
		a.mu.Lock()
		_, active := a.afterTimers[entry]
		drop := !active || a.afterClosed || entry.cancelled || entry.fn == nil
		a.mu.Unlock()
		if drop {
			return
		}
		if idleProbeEnabled {
			idleProbeRecordTimerWakeup()
		}
		a.post(func() {
			a.mu.Lock()
			var cb func()
			if !a.afterClosed && !entry.cancelled {
				cb = entry.fn
			}
			entry.fn = nil
			delete(a.afterTimers, entry)
			a.mu.Unlock()
			if cb != nil {
				cb()
			}
		})
	})
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		entry.cancelled = true
		entry.fn = nil
		delete(a.afterTimers, entry)
		t := entry.timer
		a.mu.Unlock()
		if t != nil {
			t.Stop()
		}
	}
}

// stopAfterTimers stops and clears all pending App.after timers and marks the
// application closed to new timers so shutdown never retains timer closures.
func (a *App) stopAfterTimers() {
	var timers []*time.Timer
	a.mu.Lock()
	a.afterClosed = true
	if len(a.afterTimers) > 0 {
		timers = make([]*time.Timer, 0, len(a.afterTimers))
		for entry := range a.afterTimers {
			entry.cancelled = true
			entry.fn = nil
			if entry.timer != nil {
				timers = append(timers, entry.timer)
			}
		}
		clear(a.afterTimers)
	}
	a.afterTimers = nil
	a.mu.Unlock()
	for _, t := range timers {
		t.Stop()
	}
	for _, t := range a.timers {
		t.fn = nil
	}
	clear(a.timers)
	a.timers = nil
}

// pendingAfterTimerCount returns the number of active wall-clock timers (and
// manual-clock timers when called on the UI thread or after teardown).
func (a *App) pendingAfterTimerCount() int {
	a.mu.Lock()
	n := len(a.afterTimers)
	a.mu.Unlock()
	if a.clock != nil {
		n += len(a.timers)
	}
	return n
}

func (a *App) afterTimersClosed() bool {
	a.mu.Lock()
	closed := a.afterClosed
	a.mu.Unlock()
	return closed
}

// runTimers runs the manual-clock timers that are due, earliest first.
func (a *App) runTimers() {
	for {
		i := -1
		for j, t := range a.timers {
			if !t.at.After(*a.clock) && (i < 0 || t.at.Before(a.timers[i].at)) {
				i = j
			}
		}
		if i < 0 {
			return
		}
		fn := a.timers[i].fn
		a.timers[i].fn = nil
		a.timers = slices.Delete(a.timers, i, i+1)
		if idleProbeEnabled {
			idleProbeRecordTimerWakeup()
		}
		fn()
	}
}
