package linuxdesktop

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"reflect"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

func makeTestPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestPortalPriorityAndButtons(t *testing.T) {
	if got := portalPriority(platform.NotificationUrgencyLow); got != "low" {
		t.Fatalf("low urgency = %q", got)
	}
	if got := portalPriority(platform.NotificationUrgencyNormal); got != "normal" {
		t.Fatalf("normal urgency = %q", got)
	}
	if got := portalPriority(platform.NotificationUrgencyCritical); got != "urgent" {
		t.Fatalf("critical urgency = %q", got)
	}

	btns := buildPortalNotificationButtons([]platform.NotificationAction{
		{ID: "reply", Label: "Reply"},
		{ID: "", Label: "Ignored"},
		{ID: "delete", Label: "Delete", Destructive: true},
	})
	want := []PortalNotificationButton{
		{Label: "Reply", Action: "app.notify-action", Target: "reply"},
		{Label: "Delete", Action: "app.notify-action", Target: "delete", Purpose: "im.delete"},
	}
	if !reflect.DeepEqual(btns, want) {
		t.Fatalf("buttons = %+v, want %+v", btns, want)
	}
}

func TestPortalPayloadAndIconDBusSignature(t *testing.T) {
	pngBytes := makeTestPNG(t, 2, 2, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	icon := portalBytesIcon(pngBytes)
	if sig := dbus.SignatureOf(icon).String(); sig != "(sv)" {
		t.Fatalf("PortalSerializedIcon signature = %q, want (sv)", sig)
	}
	if sig := icon.Value.Signature().String(); sig != "ay" {
		t.Fatalf("PortalSerializedIcon Value signature = %q, want ay", sig)
	}

	spec := platform.NotificationSpec{
		ID:           "n1",
		Title:        "Build Finished",
		Body:         "All checks passed",
		Group:        "builds",
		Urgency:      platform.NotificationUrgencyCritical,
		Silent:       true,
		Presentation: platform.NotificationPresentationBanner,
		IconPNG:      pngBytes,
		Actions: []platform.NotificationAction{
			{ID: "view", Label: "View Log", Destructive: true},
		},
	}

	v2 := buildPortalNotificationPayload(spec, 2)
	gotIcon, ok := v2["icon"].Value().(PortalSerializedIcon)
	if !ok {
		t.Fatalf("v2[icon] value type = %T, want PortalSerializedIcon", v2["icon"].Value())
	}
	if gotIcon.Kind != "bytes" || !bytes.Equal(gotIcon.Value.Value().([]byte), pngBytes) {
		t.Fatalf("unexpected v2 icon payload: %+v", gotIcon)
	}
	if v2["sound"].Value() != "silent" {
		t.Fatalf("v2[sound] = %v, want silent", v2["sound"].Value())
	}
	if hints, ok := v2["display-hint"].Value().([]string); !ok || !reflect.DeepEqual(hints, []string{"show-as-new"}) {
		t.Fatalf("v2[display-hint] = %#v, want [show-as-new]", v2["display-hint"].Value())
	}
	if v2["category"].Value() != "builds" {
		t.Fatalf("v2[category] = %v, want builds", v2["category"].Value())
	}
	if sig := v2["buttons"].Signature().String(); sig != "aa{sv}" {
		t.Fatalf("v2[buttons] signature = %q, want aa{sv}", sig)
	}
	buttons, ok := v2["buttons"].Value().([]map[string]dbus.Variant)
	if !ok || len(buttons) != 1 {
		t.Fatalf("v2[buttons] = %#v, want 1 button dict", v2["buttons"].Value())
	}
	btn := buttons[0]
	for key, wantVal := range map[string]string{
		"label":   "View Log",
		"action":  "app.notify-action",
		"target":  "view",
		"purpose": "im.delete",
	} {
		v, exists := btn[key]
		if !exists {
			t.Fatalf("v2[buttons][0] missing %q", key)
		}
		if sig := v.Signature().String(); sig != "s" {
			t.Fatalf("v2[buttons][0][%q] signature = %q, want s (single-layer variant)", key, sig)
		}
		if v.Value() != wantVal {
			t.Fatalf("v2[buttons][0][%q] = %#v, want %q", key, v.Value(), wantVal)
		}
	}

	// Non-silent default sound on v2
	v2Default := buildPortalNotificationPayload(platform.NotificationSpec{
		Title: "Ping",
		Sound: "default",
	}, 2)
	if v2Default["sound"].Value() != "default" {
		t.Fatalf("v2Default[sound] = %v, want default", v2Default["sound"].Value())
	}

	// v1 omits v2-only fields
	v1 := buildPortalNotificationPayload(spec, 1)
	for _, k := range []string{"icon", "sound", "display-hint", "category"} {
		if _, exists := v1[k]; exists {
			t.Fatalf("portal v1 payload unexpectedly included v2 key %q", k)
		}
	}
}

func TestFDONotifyActionsImageDataHintsAndReason(t *testing.T) {
	actions := buildFDONotifyActions([]platform.NotificationAction{
		{ID: "accept", Label: "Accept"},
		{ID: "empty", Label: "   "},
		{ID: "decline", Label: "Decline"},
		{ID: "default", Label: "Default"},
		{ID: "ambi.button.default", Label: "Nested"},
	})
	want := []string{"default", "Open", "ambi.button.accept", "Accept", "ambi.button.decline", "Decline",
		"ambi.button.default", "Default", "ambi.button.ambi.button.default", "Nested"}
	if !reflect.DeepEqual(actions, want) {
		t.Fatalf("fdo actions = %v, want %v", actions, want)
	}
	if fdoUrgency(platform.NotificationUrgencyLow) != 0 || fdoUrgency(platform.NotificationUrgencyNormal) != 1 || fdoUrgency(platform.NotificationUrgencyCritical) != 2 {
		t.Fatal("fdoUrgency mismatch")
	}
	for i, id := range []string{"", "accept", "decline", "default", "ambi.button.default"} {
		if got := parseFDOAction(actions[i*2]); got != id {
			t.Fatalf("parseFDOAction(%q) = %q, want %q", actions[i*2], got, id)
		}
	}
	if parseFDOAction("accept") != "accept" {
		t.Fatal("legacy action key was lost")
	}
	if shouldEmitFDODismissed(1) || !shouldEmitFDODismissed(2) || shouldEmitFDODismissed(3) || shouldEmitFDODismissed(4) {
		t.Fatal("shouldEmitFDODismissed should only emit on reason == 2 (user dismissed)")
	}

	// Verify unpremultiplied RGBA pixel conversion and (iiibiiay) D-Bus signature.
	c := color.NRGBA{R: 100, G: 150, B: 200, A: 128}
	pngBytes := makeTestPNG(t, 2, 2, c)
	imgData, ok := buildFDOImageData(pngBytes)
	if !ok {
		t.Fatal("buildFDOImageData failed for valid PNG")
	}
	if sig := dbus.SignatureOf(imgData).String(); sig != "(iiibiiay)" {
		t.Fatalf("FDOImageData signature = %q, want (iiibiiay)", sig)
	}
	if imgData.Width != 2 || imgData.Height != 2 || imgData.Rowstride != 8 || !imgData.HasAlpha || imgData.BitsPerSample != 8 || imgData.Channels != 4 {
		t.Fatalf("unexpected image metadata: %+v", imgData)
	}
	if got := imgData.Data[:4]; !bytes.Equal(got, []byte{100, 150, 200, 128}) {
		t.Fatalf("pixel[0] = %v, want [100 150 200 128]", got)
	}

	// Non-NRGBA image (Gray) exercises draw.Draw conversion path.
	gray := image.NewGray(image.Rect(0, 0, 2, 2))
	gray.SetGray(0, 0, color.Gray{Y: 77})
	var grayBuf bytes.Buffer
	if err := png.Encode(&grayBuf, gray); err != nil {
		t.Fatal(err)
	}
	grayImg, ok := buildFDOImageData(grayBuf.Bytes())
	if !ok || grayImg.Width != 2 || !bytes.Equal(grayImg.Data[:4], []byte{77, 77, 77, 255}) {
		t.Fatalf("gray buildFDOImageData = (%v, %+v)", ok, grayImg)
	}

	// Oversized PNG header (5000x5000 > maxFDOIconPixels) is rejected safely.
	oversized := makeOversizedPNGHeader(5000, 5000)
	if _, ok := buildFDOImageData(oversized); ok {
		t.Fatal("expected oversized PNG header to be rejected")
	}
	if _, ok := buildFDOImageData(nil); ok {
		t.Fatal("expected nil icon bytes to fail")
	}
	if _, ok := buildFDOImageData([]byte("not-a-png")); ok {
		t.Fatal("expected corrupt icon bytes to fail")
	}

	hints := buildFDONotifyHints(platform.NotificationSpec{
		Urgency:      platform.NotificationUrgencyCritical,
		Presentation: platform.NotificationPresentationSilent,
		Group:        "alerts",
		IconPNG:      pngBytes,
	})
	if hints["urgency"].Value() != byte(2) {
		t.Fatalf("urgency = %v, want 2", hints["urgency"].Value())
	}
	if hints["suppress-sound"].Value() != true {
		t.Fatalf("suppress-sound = %v, want true", hints["suppress-sound"].Value())
	}
	if hints["category"].Value() != "alerts" {
		t.Fatalf("category = %v, want alerts", hints["category"].Value())
	}
	if _, ok := hints["image-data"].Value().(FDOImageData); !ok {
		t.Fatalf("image-data type = %T, want FDOImageData", hints["image-data"].Value())
	}

	soundHints := buildFDONotifyHints(platform.NotificationSpec{Sound: "default"})
	if soundHints["sound-name"].Value() != "message-new-instant" {
		t.Fatalf("sound-name = %v, want message-new-instant", soundHints["sound-name"].Value())
	}
	namedHints := buildFDONotifyHints(platform.NotificationSpec{Sound: "dialog-information"})
	if namedHints["sound-name"].Value() != "dialog-information" {
		t.Fatalf("named sound-name = %v, want dialog-information", namedHints["sound-name"].Value())
	}
	fileHints := buildFDONotifyHints(platform.NotificationSpec{Sound: "/usr/share/sounds/bell.oga"})
	if fileHints["sound-file"].Value() != "/usr/share/sounds/bell.oga" {
		t.Fatalf("sound-file = %v", fileHints["sound-file"].Value())
	}
}

func makeOversizedPNGHeader(w, h uint32) []byte {
	// Valid PNG signature + IHDR chunk header enough for png.DecodeConfig.
	hdr := []byte{
		137, 80, 78, 71, 13, 10, 26, 10,
		0, 0, 0, 13, 'I', 'H', 'D', 'R',
		byte(w >> 24), byte(w >> 16), byte(w >> 8), byte(w),
		byte(h >> 24), byte(h >> 16), byte(h >> 8), byte(h),
		8, 6, 0, 0, 0,
		0, 0, 0, 0,
	}
	return hdr
}

func TestSettingsCommandsForDesktop(t *testing.T) {
	has := func(avail ...string) func(string) (string, error) {
		set := make(map[string]bool, len(avail))
		for _, a := range avail {
			set[a] = true
		}
		return func(bin string) (string, error) {
			if set[bin] {
				return "/usr/bin/" + bin, nil
			}
			return "", errors.New("not found")
		}
	}

	cases := []struct {
		desktop string
		avail   []string
		wantBin string
		wantArg []string
		wantOK  bool
	}{
		{"ubuntu:GNOME", []string{"gnome-control-center", "systemsettings"}, "gnome-control-center", []string{"notifications"}, true},
		{"KDE", []string{"gnome-control-center", "systemsettings"}, "systemsettings", []string{"kcm_notifications"}, true},
		{"KDE", []string{"kcmshell6"}, "kcmshell6", []string{"kcm_notifications"}, true},
		{"XFCE", []string{"xfce4-notifyd-config", "gnome-control-center"}, "xfce4-notifyd-config", nil, true},
		{"X-Cinnamon", []string{"cinnamon-settings", "gnome-control-center"}, "cinnamon-settings", []string{"notifications"}, true},
		{"MATE", []string{"mate-notification-properties"}, "mate-notification-properties", nil, true},
		{"LXQt", []string{"lxqt-config-notificationd"}, "lxqt-config-notificationd", nil, true},
		// Unknown desktop or missing primary falls back cleanly.
		{"sway", []string{"xfce4-notifyd-config"}, "xfce4-notifyd-config", nil, true},
		{"KDE", []string{"cinnamon-settings"}, "cinnamon-settings", []string{"notifications"}, true},
		{"GNOME", nil, "", nil, false},
	}

	for _, tc := range cases {
		bin, args, ok := findPermissionSettingsCommand(tc.desktop, has(tc.avail...))
		if ok != tc.wantOK || bin != tc.wantBin || !reflect.DeepEqual(args, tc.wantArg) {
			t.Fatalf("desktop=%q avail=%v -> (%q, %v, %v), want (%q, %v, %v)",
				tc.desktop, tc.avail, bin, args, ok, tc.wantBin, tc.wantArg, tc.wantOK)
		}
	}
}
