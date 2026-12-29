//go:build darwin && !ios && arm64

package darwin

import (
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDarwinAnnounceSymbolsLoaded(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	if nsAccessibilityPostNotificationWithUserInfo == nil {
		t.Fatal("NSAccessibilityPostNotificationWithUserInfo was not bound")
	}
	for name, id := range map[string]objc.ID{
		"NSAccessibilityAnnouncementRequestedNotification": nsAccessibilityAnnouncementRequestedNotification,
		"NSAccessibilityAnnouncementKey":                   nsAccessibilityAnnouncementKey,
		"NSAccessibilityPriorityKey":                       nsAccessibilityPriorityKey,
	} {
		if id == 0 {
			t.Fatalf("%s resolved to 0", name)
		}
		if goString(id) == "" {
			t.Fatalf("%s resolved to empty NSString", name)
		}
	}

	// Off-main-thread call must trip assertMain.
	w := &window{app: &app{voiceOverEnabled: true}, ready: true}
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		w.Announce("off-main", false)
	}()
	if panicked == nil {
		t.Fatal("expected Announce off main thread to panic via assertMain")
	}
}

func TestGUIAnnounceHiddenAndKVO(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi announce hidden", Width: 240, Height: 160, Hidden: true}, &recorder{})

	onMain(t, func() {
		workspace := send(class("NSWorkspace"), "sharedWorkspace")
		actualVO := sendBool(workspace, "isVoiceOverEnabled")
		if gui.voiceOverEnabled != actualVO {
			mainFatalf("cached voiceOverEnabled = %v, NSWorkspace.isVoiceOverEnabled = %v", gui.voiceOverEnabled, actualVO)
		}
		if !gui.observingVoiceOver {
			mainFail("VoiceOver KVO observer not registered on app startup")
		}

		// Invert cached state before triggering KVO notifications to prove the
		// observer actually runs refreshVoiceOverEnabled.
		gui.voiceOverEnabled = !actualVO
		send(workspace, "willChangeValueForKey:", nsString(voiceOverKeyPath))
		send(workspace, "didChangeValueForKey:", nsString(voiceOverKeyPath))
		if gui.voiceOverEnabled != actualVO {
			mainFatalf("post-KVO voiceOverEnabled = %v, want %v", gui.voiceOverEnabled, actualVO)
		}

		// Hidden window discards even if voiceOverEnabled is true.
		origVO := gui.voiceOverEnabled
		gui.voiceOverEnabled = true
		defer func() { gui.voiceOverEnabled = origVO }()

		if res := w.Announce("Hidden", false); res != platform.AnnounceNoListener {
			mainFatalf("hidden window Announce = %v, want AnnounceNoListener", res)
		}
	})
}

func TestGUIAnnounceVisibleAndSecondWindow(t *testing.T) {
	requireVisibleGUI(t)
	w1 := openWindow(t, platform.WindowOptions{Title: "ambi announce 1", Width: 260, Height: 180}, &recorder{})
	w2 := openWindow(t, platform.WindowOptions{Title: "ambi announce 2", Width: 260, Height: 180}, &recorder{})

	type postedCall struct {
		element  objc.ID
		name     objc.ID
		message  string
		priority int64
	}
	onMain(t, func() {
		origVO := gui.voiceOverEnabled
		origPost := nsAccessibilityPostNotificationWithUserInfo
		defer func() {
			gui.voiceOverEnabled = origVO
			nsAccessibilityPostNotificationWithUserInfo = origPost
		}()

		var calls []postedCall
		hook := func(element, name, userInfo objc.ID) {
			msg := goString(send(userInfo, "objectForKey:", nsAccessibilityAnnouncementKey))
			prioObj := send(userInfo, "objectForKey:", nsAccessibilityPriorityKey)
			prio := int64(send(prioObj, "integerValue"))
			calls = append(calls, postedCall{element: element, name: name, message: msg, priority: prio})
		}
		nsAccessibilityPostNotificationWithUserInfo = hook

		// Explicitly query accessibilityChildren so PublishesAccessibility() is
		// active even under lazy AccessKit activation, then verify
		// VoiceOver-off still skips with 0 allocs.
		withPool(func() {
			_ = send(w1.view, "accessibilityChildren")
		})
		if !w1.PublishesAccessibility() {
			mainFail("w1.PublishesAccessibility() = false after accessibilityChildren")
		}
		gui.voiceOverEnabled = false
		allocs := testing.AllocsPerRun(100, func() {
			if res := w1.Announce("Muted", false); res != platform.AnnounceNoListener {
				mainFatalf("VoiceOver-off Announce = %v, want AnnounceNoListener", res)
			}
		})
		if allocs != 0 || len(calls) != 0 {
			mainFatalf("VoiceOver-off allocs=%v calls=%d, want 0/0", allocs, len(calls))
		}

		// VoiceOver on: verify real AppKit FFI symbol call succeeds without crashing,
		// then verify exact arguments via hook on both first and second windows.
		nsAccessibilityPostNotificationWithUserInfo = origPost
		gui.voiceOverEnabled = true
		if res := w1.Announce("AppKit smoke", false); res != platform.AnnounceDelivered {
			mainFatalf("real w1 Announce = %v, want AnnounceDelivered", res)
		}

		nsAccessibilityPostNotificationWithUserInfo = hook

		if res := w1.Announce("First polite", false); res != platform.AnnounceDelivered {
			mainFatalf("w1 Announce = %v, want AnnounceDelivered", res)
		}
		if res := w2.Announce("Second urgent", true); res != platform.AnnounceDelivered {
			mainFatalf("w2 Announce = %v, want AnnounceDelivered", res)
		}
		if len(calls) != 2 {
			mainFatalf("posted calls = %d, want 2", len(calls))
		}
		if calls[0].element != gui.nsApp || calls[0].name != nsAccessibilityAnnouncementRequestedNotification ||
			calls[0].message != "First polite" || calls[0].priority != nsAccessibilityPriorityMedium {
			mainFatalf("first call = %+v", calls[0])
		}
		if calls[1].element != gui.nsApp || calls[1].name != nsAccessibilityAnnouncementRequestedNotification ||
			calls[1].message != "Second urgent" || calls[1].priority != nsAccessibilityPriorityHigh {
			mainFatalf("second call = %+v", calls[1])
		}

		// Hide second window -> skipped.
		w2.Hide()
		if res := w2.Announce("Hidden w2", false); res != platform.AnnounceNoListener {
			mainFatalf("hidden w2 Announce = %v, want AnnounceNoListener", res)
		}
		if len(calls) != 2 {
			mainFatalf("hidden window posted unexpected call: %+v", calls)
		}
	})

	t.Run("AccessKitOnDemandGate", func(t *testing.T) {
		requireVisibleGUIAccessKit(t)
		akHandler := &lazyAXHandler{
			tree: &platform.AXNode{
				ID: "root", Role: "window", Label: "AK", Checked: -1, W: 260, H: 180,
				Children: []*platform.AXNode{{
					ID: "btn", Role: "button", Label: "OK", Checked: -1,
					X: 20, Y: 24, W: 80, H: 30, Actions: []string{"focus", "press"},
				}},
			},
		}
		var akWin *window
		onMain(t, func() {
			pw, err := gui.NewWindow(platform.WindowOptions{Title: "ambi announce ak", Width: 260, Height: 180}, akHandler)
			if err != nil {
				panic(err)
			}
			akWin = pw.(*window)
			akHandler.win = akWin
		})
		t.Cleanup(func() { onMain(t, akWin.Close) })

		onMain(t, func() {
			if akWin.accessKit == nil {
				mainFail("expected AccessKit window under requireVisibleGUIAccessKit")
			}
			if akWin.PublishesAccessibility() {
				mainFail("expected PublishesAccessibility() == false before accessibilityChildren query")
			}
			withPool(func() {
				_ = send(akWin.view, "accessibilityChildren")
			})
			if !akWin.PublishesAccessibility() {
				mainFail("AccessKit window failed to activate on accessibilityChildren")
			}
			origVO := gui.voiceOverEnabled
			gui.voiceOverEnabled = false
			defer func() { gui.voiceOverEnabled = origVO }()

			allocs := testing.AllocsPerRun(100, func() {
				if res := akWin.Announce("MutedAK", false); res != platform.AnnounceNoListener {
					mainFatalf("AccessKit VoiceOver-off Announce = %v, want AnnounceNoListener", res)
				}
			})
			if allocs != 0 {
				mainFatalf("AccessKit VoiceOver-off allocs = %v, want 0", allocs)
			}
		})
	})
}
