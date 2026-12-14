package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"reflect"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// NotificationUrgency controls notification prominence where supported by the OS.
type NotificationUrgency uint8

const (
	NotificationUrgencyLow      NotificationUrgency = NotificationUrgency(platform.NotificationUrgencyLow)
	NotificationUrgencyNormal   NotificationUrgency = NotificationUrgency(platform.NotificationUrgencyNormal)
	NotificationUrgencyCritical NotificationUrgency = NotificationUrgency(platform.NotificationUrgencyCritical)
)

// NotificationPresentation configures foreground alert presentation behavior.
type NotificationPresentation uint8

const (
	NotificationPresentationDefault NotificationPresentation = NotificationPresentation(platform.NotificationPresentationDefault)
	NotificationPresentationBanner  NotificationPresentation = NotificationPresentation(platform.NotificationPresentationBanner)
	NotificationPresentationSilent  NotificationPresentation = NotificationPresentation(platform.NotificationPresentationSilent)
)

// NotificationAction defines an action button or inline text reply box shown on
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
// are supported in the current runtime environment.
type NotificationCapabilities struct {
	Supported       bool
	RequiresPackage bool
	Actions         bool
	TextInput       bool
	Sound           bool
	Urgency         bool
	MaxActions      int
}

type headlessNotificationState struct {
	// The per-App notification state also tracks native sends awaiting PNG
	// encoding. Only the UI thread reads or changes these generations.
	generation   uint64
	pendingIcons map[string]uint64

	active       []Notification
	permStatus   map[PermissionKind]PermissionStatus
	permRequest  map[PermissionKind]PermissionStatus
	settingsOpen []PermissionKind
}

func (a *App) notificationState() *headlessNotificationState {
	if a.headlessNotifs == nil {
		a.headlessNotifs = &headlessNotificationState{}
	}
	return a.headlessNotifs
}

func (a *App) headlessNotifications() *headlessNotificationState {
	st := a.notificationState()
	if st.permStatus == nil {
		st.permStatus = map[PermissionKind]PermissionStatus{PermissionNotifications: PermissionGranted}
		st.permRequest = map[PermissionKind]PermissionStatus{PermissionNotifications: PermissionGranted}
	}
	return st
}

// NotificationCapabilities reports the notification capabilities supported by
// the current platform or headless runtime.
func (a *App) NotificationCapabilities() NotificationCapabilities {
	if a.plat == nil {
		return NotificationCapabilities{
			Supported:  true,
			Actions:    true,
			TextInput:  true,
			Sound:      true,
			Urgency:    true,
			MaxActions: 4,
		}
	}
	np, ok := a.plat.(platform.NotificationPlatform)
	if !ok {
		return NotificationCapabilities{}
	}
	c := np.NotificationCapabilities()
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

func validateNotificationIcon(img image.Image) (err error) {
	v := reflect.ValueOf(img)
	switch v.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		if v.IsNil() {
			return errors.New("ui: notification icon: nil image")
		}
	}
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("ui: notification icon: Bounds panic: %v", failure)
		}
	}()
	if img.Bounds().Empty() {
		return errors.New("ui: notification icon: empty image")
	}
	return nil
}

func encodeNotificationIcon(img image.Image) (data []byte, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("PNG encoding panic: %v", failure)
		}
	}()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// SendNotification dispatches a system notification and reports completion
// asynchronously on the UI thread via done. Canceling ctx reports ErrCanceled.
func (a *App) SendNotification(ctx context.Context, n Notification, done func(error)) {
	postErr := func(err error) {
		if done != nil {
			a.post(func() { done(err) })
		}
	}
	if ctx != nil && ctx.Err() != nil {
		postErr(ErrCanceled)
		return
	}
	if strings.TrimSpace(n.Title) == "" {
		postErr(errors.New("ui: SendNotification requires a non-empty Title"))
		return
	}
	if n.Icon != nil {
		if err := validateNotificationIcon(n.Icon); err != nil {
			postErr(err)
			return
		}
	}
	if strings.TrimSpace(n.ID) == "" {
		a.nextNotif++
		n.ID = fmt.Sprintf("notif-%d", a.nextNotif)
	}
	if a.plat == nil {
		st := a.headlessNotifications()
		replaced := false
		for i, cur := range st.active {
			if cur.ID == n.ID {
				st.active[i] = n
				replaced = true
				break
			}
		}
		if !replaced {
			st.active = append(st.active, n)
		}
		postErr(nil)
		return
	}
	np, ok := a.plat.(platform.NotificationPlatform)
	if !ok {
		postErr(ErrUnsupported)
		return
	}
	st := a.notificationState()
	st.generation++
	generation := st.generation
	if n.Icon == nil {
		delete(st.pendingIcons, n.ID)
	} else {
		if st.pendingIcons == nil {
			st.pendingIcons = make(map[string]uint64)
		}
		st.pendingIcons[n.ID] = generation
	}
	spec := platform.NotificationSpec{
		ID:           n.ID,
		Title:        n.Title,
		Body:         n.Body,
		Subtitle:     n.Subtitle,
		Group:        n.Group,
		Urgency:      platform.NotificationUrgency(n.Urgency),
		Presentation: platform.NotificationPresentation(n.Presentation),
		Silent:       n.Silent || n.Presentation == NotificationPresentationSilent,
		Sound:        n.Sound,
	}
	if len(n.Actions) > 0 {
		spec.Actions = make([]platform.NotificationAction, len(n.Actions))
		for i, act := range n.Actions {
			spec.Actions[i] = platform.NotificationAction{
				ID:                   act.ID,
				Label:                act.Label,
				TextInputPlaceholder: act.TextInputPlaceholder,
				Destructive:          act.Destructive,
			}
		}
	}
	if n.Icon == nil {
		np.SendNotification(ctx, spec, done)
		return
	}
	img := n.Icon
	go func() {
		data, err := encodeNotificationIcon(img)
		a.post(func() {
			// A dismissal or replacement invalidates only our generation.
			// Never consume a newer send's entry on late completion.
			current := st.pendingIcons[spec.ID] == generation
			if current {
				delete(st.pendingIcons, spec.ID)
			}
			if !current || (ctx != nil && ctx.Err() != nil) {
				if done != nil {
					done(ErrCanceled)
				}
				return
			}
			if err != nil {
				if done != nil {
					done(fmt.Errorf("ui: notification icon: %w", err))
				}
				return
			}
			spec.IconPNG = data
			np.SendNotification(ctx, spec, done)
		})
	}()
}

// DismissNotification removes a delivered or pending notification by ID.
func (a *App) DismissNotification(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("ui: DismissNotification requires a non-empty id")
	}
	if a.plat == nil {
		st := a.headlessNotifications()
		st.active = slices.DeleteFunc(st.active, func(n Notification) bool { return n.ID == id })
		return nil
	}
	np, ok := a.plat.(platform.NotificationPlatform)
	if !ok {
		return ErrUnsupported
	}
	if st := a.headlessNotifs; st != nil {
		delete(st.pendingIcons, id)
	}
	return np.DismissNotification(id)
}

// DismissAllNotifications removes all delivered and pending notifications owned
// by the application.
func (a *App) DismissAllNotifications() error {
	if a.plat == nil {
		st := a.headlessNotifications()
		st.active = nil
		return nil
	}
	np, ok := a.plat.(platform.NotificationPlatform)
	if !ok {
		return ErrUnsupported
	}
	if st := a.headlessNotifs; st != nil {
		clear(st.pendingIcons)
	}
	return np.DismissAllNotifications()
}

// Cx forwarding helpers for system notifications.
func (cx *Cx) NotificationCapabilities() NotificationCapabilities {
	return cx.App().NotificationCapabilities()
}
func (cx *Cx) SendNotification(ctx context.Context, n Notification, done func(error)) {
	cx.App().SendNotification(ctx, n, done)
}
func (cx *Cx) DismissNotification(id string) error { return cx.App().DismissNotification(id) }
func (cx *Cx) DismissAllNotifications() error      { return cx.App().DismissAllNotifications() }
