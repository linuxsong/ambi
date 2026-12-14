package linuxdesktop

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"slices"
	"strings"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

const maxFDOIconPixels = 4096 * 4096

const fdoButtonPrefix = "ambi.button."

// PortalNotificationButton represents an action button dictionary inside an
// org.freedesktop.portal.Notification.AddNotification v1/v2 payload.
type PortalNotificationButton struct {
	Label   string
	Action  string
	Target  string
	Purpose string
}

// PortalSerializedIcon mirrors GLib's g_icon_serialize() wire tuple (sv)
// expected by org.freedesktop.portal.Notification ("bytes", ay).
type PortalSerializedIcon struct {
	Kind  string
	Value dbus.Variant
}

// FDOImageData encodes the org.freedesktop.Notifications "image-data" hint
// wire struct with D-Bus signature (iiibiiay).
type FDOImageData struct {
	Width         int32
	Height        int32
	Rowstride     int32
	HasAlpha      bool
	BitsPerSample int32
	Channels      int32
	Data          []byte
}

type desktopSettingsCandidate struct {
	desktops []string
	bin      string
	args     []string
}

var desktopSettingsCandidates = []desktopSettingsCandidate{
	{desktops: []string{"gnome", "ubuntu", "unity", "budgie", "pantheon", "pop", "zorin"}, bin: "gnome-control-center", args: []string{"notifications"}},
	{desktops: []string{"kde", "plasma"}, bin: "systemsettings", args: []string{"kcm_notifications"}},
	{desktops: []string{"kde", "plasma"}, bin: "systemsettings5", args: []string{"kcm_notifications"}},
	{desktops: []string{"kde", "plasma"}, bin: "kcmshell6", args: []string{"kcm_notifications"}},
	{desktops: []string{"kde", "plasma"}, bin: "kcmshell5", args: []string{"kcm_notifications"}},
	{desktops: []string{"xfce"}, bin: "xfce4-notifyd-config", args: nil},
	{desktops: []string{"cinnamon", "x-cinnamon"}, bin: "cinnamon-settings", args: []string{"notifications"}},
	{desktops: []string{"mate"}, bin: "mate-notification-properties", args: nil},
	{desktops: []string{"lxqt"}, bin: "lxqt-config-notificationd", args: nil},
}

// portalPriority converts NotificationUrgency to the XDG Portal Notification
// priority string ("low", "normal", "urgent").
func portalPriority(u platform.NotificationUrgency) string {
	switch u {
	case platform.NotificationUrgencyLow:
		return "low"
	case platform.NotificationUrgencyCritical:
		return "urgent"
	default:
		return "normal"
	}
}

// portalBytesIcon wraps raw PNG bytes into a (sv) serialized GBytesIcon.
func portalBytesIcon(pngBytes []byte) PortalSerializedIcon {
	return PortalSerializedIcon{
		Kind:  "bytes",
		Value: dbus.MakeVariant(bytes.Clone(pngBytes)),
	}
}

// buildPortalNotificationButtons encodes action buttons for XDG Notification Portal.
func buildPortalNotificationButtons(actions []platform.NotificationAction) []PortalNotificationButton {
	if len(actions) == 0 {
		return nil
	}
	out := make([]PortalNotificationButton, 0, len(actions))
	for _, a := range actions {
		id := strings.TrimSpace(a.ID)
		label := strings.TrimSpace(a.Label)
		if id == "" || label == "" {
			continue
		}
		btn := PortalNotificationButton{
			Label:  label,
			Action: "app.notify-action",
			Target: id,
		}
		if a.Destructive {
			btn.Purpose = "im.delete"
		}
		out = append(out, btn)
	}
	return out
}

func isSilentNotification(spec platform.NotificationSpec) bool {
	return spec.Silent || spec.Presentation == platform.NotificationPresentationSilent
}

// buildPortalNotificationPayload constructs the a{sv} dictionary passed to
// org.freedesktop.portal.Notification.AddNotification according to portalVersion.
func buildPortalNotificationPayload(spec platform.NotificationSpec, portalVersion uint32) map[string]dbus.Variant {
	payload := map[string]dbus.Variant{
		"title":          dbus.MakeVariant(spec.Title),
		"body":           dbus.MakeVariant(spec.Body),
		"priority":       dbus.MakeVariant(portalPriority(spec.Urgency)),
		"default-action": dbus.MakeVariant("app.notify-click"),
	}
	if btns := buildPortalNotificationButtons(spec.Actions); len(btns) > 0 {
		mapped := make([]map[string]dbus.Variant, len(btns))
		for i, b := range btns {
			m := map[string]dbus.Variant{
				"label":  dbus.MakeVariant(b.Label),
				"action": dbus.MakeVariant(b.Action),
				"target": dbus.MakeVariant(b.Target),
			}
			if b.Purpose != "" && portalVersion >= 2 {
				m["purpose"] = dbus.MakeVariant(b.Purpose)
			}
			mapped[i] = m
		}
		payload["buttons"] = dbus.MakeVariant(mapped)
	}
	if portalVersion >= 2 {
		if spec.Group != "" {
			payload["category"] = dbus.MakeVariant(spec.Group)
		}
		if len(spec.IconPNG) > 0 {
			payload["icon"] = dbus.MakeVariant(portalBytesIcon(spec.IconPNG))
		}
		if isSilentNotification(spec) {
			payload["sound"] = dbus.MakeVariant("silent")
		} else if spec.Sound == "default" {
			payload["sound"] = dbus.MakeVariant("default")
		}
		if spec.Presentation == platform.NotificationPresentationBanner {
			payload["display-hint"] = dbus.MakeVariant([]string{"show-as-new"})
		}
	}
	return payload
}

// buildFDONotifyActions encodes alternating [actionKey, label, ...] pairs for
// org.freedesktop.Notifications.Notify, prepending a "default" click action.
func buildFDONotifyActions(actions []platform.NotificationAction) []string {
	out := []string{"default", "Open"}
	for _, a := range actions {
		id := strings.TrimSpace(a.ID)
		label := strings.TrimSpace(a.Label)
		if id == "" || label == "" {
			continue
		}
		out = append(out, fdoButtonPrefix+id, label)
	}
	return out
}

// buildFDOImageData decodes PNG bytes into unpremultiplied RGBA pixels for the
// org.freedesktop.Notifications "image-data" (iiibiiay) hint.
func buildFDOImageData(pngBytes []byte) (FDOImageData, bool) {
	if len(pngBytes) == 0 {
		return FDOImageData{}, false
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return FDOImageData{}, false
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxFDOIconPixels {
		return FDOImageData{}, false
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return FDOImageData{}, false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || int64(w)*int64(h) > maxFDOIconPixels {
		return FDOImageData{}, false
	}
	nrgba, ok := img.(*image.NRGBA)
	if !ok || b.Min.X != 0 || b.Min.Y != 0 || nrgba.Stride != w*4 {
		dst := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
		nrgba = dst
	}
	return FDOImageData{
		Width:         int32(w),
		Height:        int32(h),
		Rowstride:     int32(nrgba.Stride),
		HasAlpha:      true,
		BitsPerSample: 8,
		Channels:      4,
		Data:          bytes.Clone(nrgba.Pix),
	}, true
}

// buildFDONotifyHints constructs the hints dictionary for
// org.freedesktop.Notifications.Notify.
func buildFDONotifyHints(spec platform.NotificationSpec) map[string]dbus.Variant {
	hints := map[string]dbus.Variant{
		"urgency": dbus.MakeVariant(fdoUrgency(spec.Urgency)),
	}
	if isSilentNotification(spec) {
		hints["suppress-sound"] = dbus.MakeVariant(true)
	} else if spec.Sound != "" {
		if spec.Sound == "default" {
			hints["sound-name"] = dbus.MakeVariant("message-new-instant")
		} else if strings.ContainsRune(spec.Sound, '/') {
			hints["sound-file"] = dbus.MakeVariant(spec.Sound)
		} else {
			hints["sound-name"] = dbus.MakeVariant(spec.Sound)
		}
	}
	if spec.Group != "" {
		hints["category"] = dbus.MakeVariant(spec.Group)
	}
	if img, ok := buildFDOImageData(spec.IconPNG); ok {
		hints["image-data"] = dbus.MakeVariant(img)
	}
	return hints
}

// fdoUrgency returns the org.freedesktop.Notifications "urgency" hint byte:
// 0 = low, 1 = normal, 2 = critical.
func fdoUrgency(u platform.NotificationUrgency) byte {
	switch u {
	case platform.NotificationUrgencyLow:
		return 0
	case platform.NotificationUrgencyCritical:
		return 2
	default:
		return 1
	}
}

// parseFDOAction converts an org.freedesktop.Notifications action key to the
// ActionID stored in platform.ActivationPayload ("" for body click "default").
func parseFDOAction(actionKey string) string {
	if actionKey == "" || actionKey == "default" {
		return ""
	}
	return strings.TrimPrefix(actionKey, fdoButtonPrefix)
}

// shouldEmitFDODismissed reports whether org.freedesktop.Notifications
// NotificationClosed reason indicates explicit dismissal by the user (reason 2).
// Reason 1 is expiration and reason 3 is programmatic CloseNotification.
func shouldEmitFDODismissed(reason uint32) bool {
	return reason == 2
}

// settingsCommandsForDesktop returns notification settings commands ordered by
// XDG_CURRENT_DESKTOP preference first, followed by remaining desktop fallbacks.
func settingsCommandsForDesktop(xdgCurrentDesktop string) []desktopSettingsCandidate {
	tokens := strings.Split(strings.ToLower(xdgCurrentDesktop), ":")
	var preferred, fallback []desktopSettingsCandidate
	for _, cand := range desktopSettingsCandidates {
		matched := false
		for _, tok := range tokens {
			tok = strings.TrimSpace(tok)
			if tok != "" && slices.Contains(cand.desktops, tok) {
				matched = true
				break
			}
		}
		if matched {
			preferred = append(preferred, cand)
		} else {
			fallback = append(fallback, cand)
		}
	}
	return append(preferred, fallback...)
}

func findPermissionSettingsCommand(xdgCurrentDesktop string, lookPath func(string) (string, error)) (string, []string, bool) {
	if lookPath == nil {
		return "", nil, false
	}
	for _, cand := range settingsCommandsForDesktop(xdgCurrentDesktop) {
		if _, err := lookPath(cand.bin); err == nil {
			return cand.bin, cand.args, true
		}
	}
	return "", nil, false
}
