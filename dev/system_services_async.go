package dev

import (
	"slices"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

// OpenedTarget records an outbound shell or share request made in Headless mode
// (ADR-083). File, Data.Files, and Data.Image carry fresh independent handles
// and copies on every OpenedTargets call.
type OpenedTarget struct {
	Kind string // "url", "open", "reveal", "trash", "share"
	URL  string
	Path string
	File core.FileHandle
	Data core.DataPackage
}

func toBridgeCapabilitySupport(s core.CapabilitySupport) uint8 {
	switch s {
	case core.CapabilityUnsupported:
		return 1
	case core.CapabilityRequiresPackage:
		return 2
	default:
		return 0
	}
}

func toBridgeActivationKind(k core.ActivationKind) uint8 {
	switch k {
	case core.ActivationLaunch:
		return 0
	case core.ActivationReopen:
		return 1
	case core.ActivationFiles:
		return 2
	case core.ActivationURL:
		return 3
	case core.ActivationNotification:
		return 4
	case core.ActivationShortcut:
		return 5
	case core.ActivationSecondInstance:
		return 6
	default:
		return uint8(k)
	}
}

func fromBridgeNotificationUrgency(u uint8) core.NotificationUrgency {
	switch u {
	case 1:
		return core.NotificationUrgencyNormal
	case 2:
		return core.NotificationUrgencyCritical
	default:
		return core.NotificationUrgencyLow
	}
}

func fromBridgeNotificationPresentation(p uint8) core.NotificationPresentation {
	switch p {
	case 1:
		return core.NotificationPresentationBanner
	case 2:
		return core.NotificationPresentationSilent
	default:
		return core.NotificationPresentationDefault
	}
}

func toBridgePermissionKind(k core.PermissionKind) uint8 {
	switch k {
	case core.PermissionNotifications:
		return 0
	default:
		return uint8(k)
	}
}

func toBridgePermissionStatus(s core.PermissionStatus) uint8 {
	switch s {
	case core.PermissionNotDetermined:
		return 1
	case core.PermissionGranted:
		return 2
	case core.PermissionDenied:
		return 3
	case core.PermissionUnsupported:
		return 4
	default:
		return 0
	}
}

func toBridgeActivationEventDTO(ev core.ActivationEvent) corebridge.ActivationEventDTO {
	dto := corebridge.ActivationEventDTO{
		Kind:              toBridgeActivationKind(ev.Kind),
		HasVisibleWindows: ev.HasVisibleWindows,
		URL:               ev.URL,
		ShortcutID:        ev.ShortcutID,
		Arguments:         slices.Clone(ev.Arguments),
		WorkingDirectory:  ev.WorkingDirectory,
		ActivationToken:   ev.ActivationToken,
	}
	if len(ev.Files) > 0 {
		dto.Files = make([]any, len(ev.Files))
		for i, f := range ev.Files {
			dto.Files[i] = f
		}
	}
	if ev.Notification != nil {
		dto.Notification = &corebridge.NotificationResponseDTO{
			ID:        ev.Notification.ID,
			ActionID:  ev.Notification.ActionID,
			InputText: ev.Notification.InputText,
			Dismissed: ev.Notification.Dismissed,
		}
	}
	return dto
}

// SetShareSupport configures the CapabilitySupport reported by App.ShareSupport
// and enforced by Window.Share in headless mode.
func (h *Headless) SetShareSupport(support core.CapabilitySupport) {
	if h.isNil() {
		return
	}
	h.handle.SetShareSupport(toBridgeCapabilitySupport(support))
}

// OpenedTargets returns a snapshot of recorded outbound shell and share targets
// in headless mode. Callers own any returned FileHandle in File or Data.Files
// and should call Close when finished.
func (h *Headless) OpenedTargets() []OpenedTarget {
	if h.isNil() {
		return nil
	}
	dtos := h.handle.OpenedTargets()
	if len(dtos) == 0 {
		return nil
	}
	out := make([]OpenedTarget, len(dtos))
	for i := range dtos {
		dto := &dtos[i]
		rec := OpenedTarget{
			Kind: dto.Kind,
			URL:  dto.URL,
			Path: dto.Path,
		}
		if dto.Path != "" {
			rec.File = core.LocalFile(dto.Path)
		}
		if dto.Kind == "share" {
			rec.Data = fromBridgeClipboardDTO(dto.Data)
		}
		out[i] = rec
	}
	return out
}

// ClearOpenedTargets clears recorded outbound shell and share targets in
// headless mode.
func (h *Headless) ClearOpenedTargets() {
	if h.isNil() {
		return
	}
	h.handle.ClearOpenedTargets()
}

// Activate delivers an inbound activation event through the application's
// unified activation FIFO and settles asynchronous handlers before returning.
func (h *Headless) Activate(ev core.ActivationEvent) bool {
	if h.isNil() {
		return false
	}
	handled := h.handle.Activate(toBridgeActivationEventDTO(ev))
	h.Settle()
	return handled
}

// Notifications returns a deep-copied snapshot of active headless notifications.
func (h *Headless) Notifications() []core.Notification {
	if h.isNil() {
		return nil
	}
	dtos := h.handle.Notifications()
	if len(dtos) == 0 {
		return nil
	}
	out := make([]core.Notification, len(dtos))
	for i := range dtos {
		dto := &dtos[i]
		var acts []core.NotificationAction
		if len(dto.Actions) > 0 {
			acts = make([]core.NotificationAction, len(dto.Actions))
			for j, a := range dto.Actions {
				acts[j] = core.NotificationAction{
					ID:                   a.ID,
					Label:                a.Label,
					TextInputPlaceholder: a.TextInputPlaceholder,
					Destructive:          a.Destructive,
				}
			}
		}
		out[i] = core.Notification{
			ID:           dto.ID,
			Title:        dto.Title,
			Body:         dto.Body,
			Subtitle:     dto.Subtitle,
			Group:        dto.Group,
			Urgency:      fromBridgeNotificationUrgency(dto.Urgency),
			Presentation: fromBridgeNotificationPresentation(dto.Presentation),
			Silent:       dto.Silent,
			Sound:        dto.Sound,
			Icon:         dto.Icon,
			Actions:      acts,
		}
	}
	return out
}

// ClearNotifications clears active headless notifications.
func (h *Headless) ClearNotifications() {
	if h.isNil() {
		return
	}
	h.handle.ClearNotifications()
}

// ClickNotification simulates clicking a headless notification body and settles
// asynchronous activation handlers before returning.
func (h *Headless) ClickNotification(id string) {
	if h.isNil() {
		return
	}
	h.handle.ClickNotification(id)
	h.Settle()
}

// TriggerNotificationAction simulates triggering an action (or clicking the
// notification body when actionID is empty) on a headless notification and
// settles asynchronous activation handlers before returning.
func (h *Headless) TriggerNotificationAction(id, actionID, inputText string) {
	if h.isNil() {
		return
	}
	h.handle.TriggerNotificationAction(id, actionID, inputText)
	h.Settle()
}

// DismissNotificationEvent simulates the user dismissing a headless
// notification and settles asynchronous activation handlers before returning.
func (h *Headless) DismissNotificationEvent(id string) {
	if h.isNil() {
		return
	}
	h.handle.DismissNotificationEvent(id)
	h.Settle()
}

// SetPermissionStatus configures the current permission status returned by
// App.PermissionStatus in headless mode.
func (h *Headless) SetPermissionStatus(kind core.PermissionKind, status core.PermissionStatus) {
	if h.isNil() {
		return
	}
	h.handle.SetPermissionStatus(toBridgePermissionKind(kind), toBridgePermissionStatus(status))
}

// SetPermissionRequestResult configures the status returned and stored when
// App.RequestPermission runs in headless mode.
func (h *Headless) SetPermissionRequestResult(kind core.PermissionKind, status core.PermissionStatus) {
	if h.isNil() {
		return
	}
	h.handle.SetPermissionRequestResult(toBridgePermissionKind(kind), toBridgePermissionStatus(status))
}

// PermissionSettingsOpened returns a snapshot of PermissionKinds passed to
// App.OpenPermissionSettings in headless mode.
func (h *Headless) PermissionSettingsOpened() []core.PermissionKind {
	if h.isNil() {
		return nil
	}
	raw := h.handle.PermissionSettingsOpened()
	if len(raw) == 0 {
		return nil
	}
	// OpenPermissionSettings records only valid PermissionKind values
	// (currently PermissionNotifications == 0); emit the typed constant explicitly.
	out := make([]core.PermissionKind, len(raw))
	for i := range raw {
		out[i] = core.PermissionNotifications
	}
	return out
}
