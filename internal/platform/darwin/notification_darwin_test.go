//go:build darwin && !ios && arm64

package darwin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestNotificationDelegateAtLaunch(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	onAnyMain(t, func() {
		first := installNotificationDelegateAtLaunch()
		delegate := unDelegate
		second := installNotificationDelegateAtLaunch()
		if !HasBundleIdentity() {
			if first || second || unLoaded || unDelegate != 0 {
				t.Error("unpackaged launch touched the notification center")
			}
			return
		}
		if !first || !second || delegate == 0 || unDelegate != delegate {
			t.Error("packaged launch did not retain a single notification delegate")
		}
	})
}

func TestUnpackagedNotificationSafelyUnavailable(t *testing.T) {
	if HasBundleIdentity() {
		t.Skip("test process unexpectedly has a macOS bundle identifier")
	}
	if loadUserNotifications() {
		t.Fatal("loadUserNotifications must return false without a bundle identifier")
	}

	caps := notificationCapabilities()
	if caps.Supported || !caps.RequiresPackage {
		t.Fatalf("unpackaged notificationCapabilities = %+v, want RequiresPackage=true Supported=false", caps)
	}
	if err := dismissNotification("any"); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("dismissNotification err = %v, want ErrUnavailable", err)
	}
	if err := dismissAllNotifications(); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("dismissAllNotifications err = %v, want ErrUnavailable", err)
	}
	if err := openPermissionSettings(platform.PermissionKind(255)); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("openPermissionSettings unknown kind err = %v, want ErrUnsupported", err)
	}

	var posted []func()
	post := func(fn func()) { posted = append(posted, fn) }
	drain := func() {
		for _, fn := range posted {
			fn()
		}
		posted = nil
	}

	var sendErr error
	sendNotificationWithPost(context.Background(), platform.NotificationSpec{ID: "n1", Title: "Hello"}, post, func(err error) {
		sendErr = err
	})
	if sendErr != nil {
		t.Fatal("sendNotificationWithPost invoked callback synchronously")
	}
	drain()
	if !errors.Is(sendErr, platform.ErrUnavailable) {
		t.Fatalf("SendNotification err = %v, want ErrUnavailable", sendErr)
	}

	var st1, st2, st3 platform.PermissionStatus
	var err1, err2, err3 error
	permissionStatusWithPost(context.Background(), platform.PermissionNotifications, post, func(st platform.PermissionStatus, err error) {
		st1, err1 = st, err
	})
	requestPermissionWithPost(context.Background(), platform.PermissionNotifications, post, func(st platform.PermissionStatus, err error) {
		st2, err2 = st, err
	})
	permissionStatusWithPost(context.Background(), platform.PermissionKind(255), post, func(st platform.PermissionStatus, err error) {
		st3, err3 = st, err
	})
	drain()
	if st1 != platform.PermissionUnsupported || !errors.Is(err1, platform.ErrUnavailable) {
		t.Fatalf("unpackaged PermissionStatus = (%v, %v)", st1, err1)
	}
	if st2 != platform.PermissionUnsupported || !errors.Is(err2, platform.ErrUnavailable) {
		t.Fatalf("unpackaged RequestPermission = (%v, %v)", st2, err2)
	}
	if st3 != platform.PermissionUnsupported || !errors.Is(err3, platform.ErrUnsupported) {
		t.Fatalf("unknown PermissionStatus = (%v, %v)", st3, err3)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var cancelSendErr, cancelPermErr error
	var cancelPermSt platform.PermissionStatus
	sendNotificationWithPost(ctx, platform.NotificationSpec{ID: "n2", Title: "Canceled"}, post, func(err error) {
		cancelSendErr = err
	})
	permissionStatusWithPost(ctx, platform.PermissionNotifications, post, func(st platform.PermissionStatus, err error) {
		cancelPermSt, cancelPermErr = st, err
	})
	drain()
	if !errors.Is(cancelSendErr, platform.ErrCanceled) || !errors.Is(cancelPermErr, platform.ErrCanceled) || cancelPermSt != platform.PermissionUnknown {
		t.Fatalf("canceled results: send=%v perm=(%v, %v)", cancelSendErr, cancelPermSt, cancelPermErr)
	}
}

func TestMapUNAuthorizationStatusAndInterruptionLevel(t *testing.T) {
	if mapUNAuthStatus(0) != platform.PermissionNotDetermined {
		t.Fatal("0 should map to PermissionNotDetermined")
	}
	if mapUNAuthStatus(1) != platform.PermissionDenied {
		t.Fatal("1 should map to PermissionDenied")
	}
	for _, v := range []int64{2, 3, 4} {
		if mapUNAuthStatus(v) != platform.PermissionGranted {
			t.Fatalf("%d should map to PermissionGranted", v)
		}
	}
	if mapUNAuthStatus(99) != platform.PermissionUnknown {
		t.Fatal("99 should map to PermissionUnknown")
	}
	if mapUNInterruptionLevel(platform.NotificationUrgencyLow) != unInterruptionLevelPassive {
		t.Fatal("low urgency mismatch")
	}
	if mapUNInterruptionLevel(platform.NotificationUrgencyNormal) != unInterruptionLevelActive {
		t.Fatal("normal urgency mismatch")
	}
	if mapUNInterruptionLevel(platform.NotificationUrgencyCritical) != unInterruptionLevelTimeSensitive {
		t.Fatal("critical urgency mismatch")
	}
}

func TestPrepareUNActionsFingerprintAndNoHardcodedSend(t *testing.T) {
	actions := []platform.NotificationAction{
		{ID: "", Label: "Ignored"},
		{ID: "reply", Label: "回复", TextInputPlaceholder: "输入回复..."},
		{ID: "delete", Label: "删除", Destructive: true},
		{ID: "placeholderOnly", Label: "  ", TextInputPlaceholder: "Write note"},
		{ID: "emptyBoth", Label: "  "},
	}
	prep := prepareUNActions(actions)
	if len(prep) != 3 {
		t.Fatalf("len(prepared) = %d, want 3: %+v", len(prep), prep)
	}
	if prep[0].InputButton != "回复" || !prep[0].HasInput || prep[0].Placeholder != "输入回复..." {
		t.Fatalf("inline action = %+v, want InputButton=\"回复\" (no hardcoded Send)", prep[0])
	}
	if !prep[1].Destructive || prep[1].HasInput {
		t.Fatalf("destructive action = %+v", prep[1])
	}
	if prep[2].InputButton != "Write note" || prep[2].Title != "Write note" {
		t.Fatalf("placeholder fallback action = %+v", prep[2])
	}

	fp1 := actionSetFingerprint(prep)
	fp2 := actionSetFingerprint(prepareUNActions(actions))
	if fp1 != fp2 {
		t.Fatalf("fingerprints differ: %q vs %q", fp1, fp2)
	}
	fpDiff := actionSetFingerprint(prep[:2])
	if fp1 == fpDiff {
		t.Fatal("different action sets produced identical fingerprint")
	}
}

func TestUNCategoryRegistryLRUAndCleanup(t *testing.T) {
	var released []objc.ID
	reg := newUNCategoryRegistry(maxUNCategoryCache)
	reg.release = func(id objc.ID) { released = append(released, id) }

	// Fill up to exact cap = 64.
	for i := 1; i <= maxUNCategoryCache; i++ {
		catID := fmt.Sprintf("ambi.cat.%02d", i)
		snap, changed := reg.store(catID, objc.ID(i))
		if !changed || len(snap) != i {
			t.Fatalf("i=%d: changed=%v len(snap)=%d", i, changed, len(snap))
		}
	}
	if len(released) != 0 {
		t.Fatalf("unexpected release before overflow: %v", released)
	}

	// Touch cat 01 so cat 02 becomes the LRU victim.
	if id, ok := reg.touch("ambi.cat.01"); !ok || id != objc.ID(1) {
		t.Fatalf("touch(01) = (%d, %v)", id, ok)
	}

	// Insert cap+1 = 65th category: evicts cat 02 and calls release(2).
	snap, changed := reg.store("ambi.cat.65", objc.ID(65))
	if !changed || len(snap) != maxUNCategoryCache {
		t.Fatalf("cap+1 insert: changed=%v len=%d", changed, len(snap))
	}
	if len(released) != 1 || released[0] != objc.ID(2) {
		t.Fatalf("released on cap+1 = %v, want [2]", released)
	}
	if _, ok := reg.touch("ambi.cat.02"); ok {
		t.Fatal("evicted category ambi.cat.02 should not still exist")
	}

	// Updating existing key swaps and releases old ObjC handle cleanly.
	_, changed = reg.store("ambi.cat.01", objc.ID(101))
	if !changed || len(released) != 2 || released[1] != objc.ID(1) {
		t.Fatalf("released after update = %v, want [2 1]", released)
	}

	reg.clear()
	if len(released) != 2+maxUNCategoryCache {
		t.Fatalf("released after clear = %d, want %d", len(released), 2+maxUNCategoryCache)
	}
}

func TestUNNotifMetaRegistryPresentationOptionsAndEviction(t *testing.T) {
	if got := presentationOptions(platform.NotificationPresentationDefault, false); got != unNotificationPresentationBanner|unNotificationPresentationList|unNotificationPresentationSound {
		t.Fatalf("Default+Sound = %d", got)
	}
	if got := presentationOptions(platform.NotificationPresentationDefault, true); got != unNotificationPresentationBanner|unNotificationPresentationList {
		t.Fatalf("Default+Silent = %d", got)
	}
	if got := presentationOptions(platform.NotificationPresentationBanner, false); got != unNotificationPresentationBanner|unNotificationPresentationList|unNotificationPresentationSound {
		t.Fatalf("Banner+Sound = %d", got)
	}
	if got := presentationOptions(platform.NotificationPresentationBanner, true); got != unNotificationPresentationBanner|unNotificationPresentationList {
		t.Fatalf("Banner+Silent = %d", got)
	}
	if got := presentationOptions(platform.NotificationPresentationSilent, false); got != unNotificationPresentationList {
		t.Fatalf("Silent presentation = %d, want List(%d)", got, unNotificationPresentationList)
	}

	reg := newUNNotifMetaRegistry(maxUNNotifMeta)
	// Fill up to cap = 256.
	for i := 1; i <= maxUNNotifMeta; i++ {
		reg.set(fmt.Sprintf("n-%d", i), platform.NotificationPresentationBanner, i%2 == 0)
	}
	// Touch n-1 via update so n-2 becomes oldest and n-1 gets refreshed values.
	reg.set("n-1", platform.NotificationPresentationDefault, false)
	if pres, silent, ok := reg.get("n-1"); !ok || pres != platform.NotificationPresentationDefault || silent {
		t.Fatalf("get(n-1) = (%v, %v, %v)", pres, silent, ok)
	}
	// Insert cap+1 = 257th: n-2 evicted, n-1 retained.
	reg.set("n-257", platform.NotificationPresentationSilent, true)
	if _, _, ok := reg.get("n-2"); ok {
		t.Fatal("expected n-2 to be evicted on cap+1")
	}
	if _, _, ok := reg.get("n-1"); !ok {
		t.Fatal("expected touched n-1 to remain after cap+1")
	}
	if pres, silent, ok := reg.get("n-257"); !ok || pres != platform.NotificationPresentationSilent || !silent {
		t.Fatalf("get(n-257) = (%v, %v, %v)", pres, silent, ok)
	}
	reg.remove("n-1")
	if _, _, ok := reg.get("n-1"); ok {
		t.Fatal("n-1 should be removed")
	}
	reg.clear()
	if _, _, ok := reg.get("n-257"); ok {
		t.Fatal("clear should empty meta registry")
	}
}

func TestWriteTempNotificationIconPNGAndWithBgPool(t *testing.T) {
	if _, err := writeTempNotificationIconPNG(nil); err == nil {
		t.Fatal("expected empty icon PNG to fail")
	}
	if _, err := writeTempNotificationIconPNG([]byte("not-png")); err == nil {
		t.Fatal("expected non-PNG bytes to fail")
	}
	validPNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	path, err := writeTempNotificationIconPNG(validPNG)
	if err != nil {
		t.Fatalf("writeTempNotificationIconPNG: %v", err)
	}
	defer os.Remove(path)
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(validPNG) {
		t.Fatalf("temp icon read = (%x, %v)", got, err)
	}

	ran := false
	withBgPool(func() { ran = true })
	if !ran {
		t.Fatal("withBgPool did not execute fn")
	}
}

func TestUNDelegateClassConformsToProtocol(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/UserNotifications.framework/UserNotifications", purego.RTLD_LAZY|purego.RTLD_LOCAL); err != nil {
		t.Fatalf("dlopen UserNotifications: %v", err)
	}
	proto := objc.GetProtocol("UNUserNotificationCenterDelegate")
	if proto == nil {
		t.Fatal("UNUserNotificationCenterDelegate protocol not found")
	}
	var err error
	onAnyMain(t, func() {
		registerUNDelegateClass()
		cls := objc.GetClass("AmbiUNCenterDelegate")
		if cls == 0 {
			err = fmt.Errorf("AmbiUNCenterDelegate class not registered")
			return
		}
		if !sendBool(objc.ID(cls), "conformsToProtocol:", uintptr(unsafe.Pointer(proto))) {
			err = fmt.Errorf("AmbiUNCenterDelegate does not conform to UNUserNotificationCenterDelegate")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}
