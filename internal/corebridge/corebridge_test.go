package corebridge

import (
	"context"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type dummyApp struct {
	name string
}

type dummyHook struct{}

func (*dummyHook) OnWindowAdded(any)    {}
func (*dummyHook) OnWindowRemoved(any)  {}
func (*dummyHook) OnResolveWaiters(any) {}
func (*dummyHook) OnAppClosing()        {}

type dummyAppHandle struct {
	app  *dummyApp
	hook AgentHook
}

func (h *dummyAppHandle) Post(fn func()) bool {
	if fn == nil {
		return false
	}
	fn()
	return true
}

func (h *dummyAppHandle) RunSync(ctx context.Context, fn func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if fn != nil {
		fn()
	}
	return nil
}

func (h *dummyAppHandle) Alive() bool { return h.app != nil }

func (h *dummyAppHandle) AttachAgentHook(hook AgentHook) (detach func(), err error) {
	h.hook = hook
	return func() { h.hook = nil }, nil
}

type dummyHeadless struct {
	cfg          HeadlessConfig
	closed       bool
	pointers     []PointerInput
	keys         []KeyInput
	active       []bool
	order        []uint64
	advanced     []time.Duration
	animating    bool
	clip         ClipboardDataDTO
	clipErr      error
	asyncClip    bool
	settleNext   bool
	sysPrefs     []SystemPreferencesDTO
	sysLocales   []LocaleDTO
	actions      []AgentActionInfo
	performCalls int
	performOK    bool
}

func (h *dummyHeadless) Close()                                  { h.closed = true }
func (h *dummyHeadless) App() any                                { return h.cfg.App }
func (h *dummyHeadless) Window() any                             { return h.cfg.Root }
func (h *dummyHeadless) Run(fn func(app any))                    { fn(h.cfg.App) }
func (h *dummyHeadless) Frame()                                  {}
func (h *dummyHeadless) Resize(float32, float32, float32)        {}
func (h *dummyHeadless) Errors() []error                         { return nil }
func (h *dummyHeadless) EnableManualClock()                      { h.cfg.ManualClock = true }
func (h *dummyHeadless) Inspect(string) (InspectInfo, error)     { return InspectInfo{}, nil }
func (h *dummyHeadless) InspectPath(string) (InspectInfo, error) { return InspectInfo{}, nil }
func (h *dummyHeadless) HitTest(float32, float32) (uint64, bool) { return 0, false }
func (h *dummyHeadless) SendPointer(ev PointerInput)             { h.pointers = append(h.pointers, ev) }
func (h *dummyHeadless) SendKey(ev KeyInput)                     { h.keys = append(h.keys, ev) }
func (h *dummyHeadless) SendText(string)                         {}
func (h *dummyHeadless) TypeText(string)                         {}
func (h *dummyHeadless) FieldText(string) (string, int, int, bool) {
	return "", 0, 0, false
}
func (h *dummyHeadless) FieldTextPath(string) (string, int, int, bool) {
	return "", 0, 0, false
}
func (h *dummyHeadless) SendWheel(WheelInput)                  {}
func (h *dummyHeadless) SetWindowActive(active bool)           { h.active = append(h.active, active) }
func (h *dummyHeadless) FocusedNode() uint64                   { return 0 }
func (h *dummyHeadless) FocusVisible() bool                    { return false }
func (h *dummyHeadless) FocusOrder() []uint64                  { return h.order }
func (h *dummyHeadless) ModalActive() bool                     { return false }
func (h *dummyHeadless) Blocked() bool                         { return false }
func (h *dummyHeadless) Focus(uint64)                          {}
func (h *dummyHeadless) Blur()                                 {}
func (h *dummyHeadless) Settle()                               {}
func (h *dummyHeadless) SettleSync()                           {}
func (h *dummyHeadless) Advance(d time.Duration)               { h.advanced = append(h.advanced, d) }
func (h *dummyHeadless) Animating() bool                       { return h.animating }
func (h *dummyHeadless) Counters() FrameCounters               { return FrameCounters{} }
func (h *dummyHeadless) VerifyIncremental() error              { return nil }
func (h *dummyHeadless) SemanticTree() any                     { return nil }
func (h *dummyHeadless) AccessibilityTree() *AccessibilityNode { return nil }
func (h *dummyHeadless) Announcements() []Announcement         { return nil }
func (h *dummyHeadless) ClearAnnouncements()                   {}
func (h *dummyHeadless) Cursor() uint8                         { return 0 }
func (h *dummyHeadless) Title() string                         { return h.cfg.Title }
func (h *dummyHeadless) SetTitle(title string)                 { h.cfg.Title = title }
func (h *dummyHeadless) Size() (width, height float32)         { return h.cfg.Width, h.cfg.Height }
func (h *dummyHeadless) MinSize() (width, height float32)      { return h.cfg.MinWidth, h.cfg.MinHeight }
func (h *dummyHeadless) MaxSize() (width, height float32)      { return h.cfg.MaxWidth, h.cfg.MaxHeight }
func (h *dummyHeadless) SetSizeLimits(minW, minH, maxW, maxH float32) {
	h.cfg.MinWidth, h.cfg.MinHeight, h.cfg.MaxWidth, h.cfg.MaxHeight = minW, minH, maxW, maxH
}
func (h *dummyHeadless) WindowInsets() WindowInsets      { return h.cfg.Insets }
func (h *dummyHeadless) SetWindowInsets(in WindowInsets) { h.cfg.Insets = in }
func (h *dummyHeadless) SetWindowState(state uint8)      { h.cfg.State = state }
func (h *dummyHeadless) SetClipboardData(d ClipboardDataDTO) error {
	h.clip = d
	return h.clipErr
}
func (h *dummyHeadless) ClipboardData() ClipboardDataDTO      { return h.clip }
func (h *dummyHeadless) ClearClipboardExternal()              { h.clip = ClipboardDataDTO{} }
func (h *dummyHeadless) SetClipboardWriteError(err error)     { h.clipErr = err }
func (h *dummyHeadless) EnableAsyncClipboardMode(on bool)     { h.asyncClip = on }
func (h *dummyHeadless) SettleAsyncClipboardWrite(error) bool { return h.settleNext }
func (h *dummyHeadless) Actions() []AgentActionInfo           { return h.actions }
func (h *dummyHeadless) PerformAction(string, string, string) bool {
	h.performCalls++
	return h.performOK
}
func (h *dummyHeadless) SetShareSupport(uint8)            {}
func (h *dummyHeadless) OpenedTargets() []OpenedTargetDTO { return nil }
func (h *dummyHeadless) ClearOpenedTargets()              {}
func (h *dummyHeadless) Activate(ActivationEventDTO) bool { return false }
func (h *dummyHeadless) Notifications() []NotificationDTO { return nil }
func (h *dummyHeadless) ClearNotifications()              {}
func (h *dummyHeadless) SendPreedit(string, int)          {}
func (h *dummyHeadless) SendPreeditWithClauses(string, int, int, []IMEClauseDTO) {
}
func (h *dummyHeadless) SendIMECommit(IMECommitDTO)                             {}
func (h *dummyHeadless) ReplaceText(int, int, string)                           {}
func (h *dummyHeadless) SelectText(int, int)                                    {}
func (h *dummyHeadless) SetCommitCompositionOnBlur(bool)                        {}
func (h *dummyHeadless) SetIMECaptureHook(func(*IMETextInputDTO), func(uint64)) {}
func (h *dummyHeadless) IMEState() (IMEStateDTO, bool) {
	return IMEStateDTO{MarkStart: -1, MarkEnd: -1}, false
}
func (h *dummyHeadless) QueryTextInputFocused(string) bool         { return false }
func (h *dummyHeadless) QueryTextRect(int, int) (IMERectDTO, bool) { return IMERectDTO{}, false }
func (h *dummyHeadless) QueryTextRectRange(int, int) (IMERectDTO, int, int, bool) {
	return IMERectDTO{}, 0, 0, false
}
func (h *dummyHeadless) QueryTextIndexAt(float32, float32) int            { return -1 }
func (h *dummyHeadless) IMEAnchorRect() (IMERectDTO, bool)                { return IMERectDTO{}, false }
func (h *dummyHeadless) ClickNotification(string)                         {}
func (h *dummyHeadless) TriggerNotificationAction(string, string, string) {}
func (h *dummyHeadless) DismissNotificationEvent(string)                  {}
func (h *dummyHeadless) SetPermissionStatus(uint8, uint8)                 {}
func (h *dummyHeadless) SetPermissionRequestResult(uint8, uint8)          {}
func (h *dummyHeadless) PermissionSettingsOpened() []uint8                { return nil }
func (h *dummyHeadless) SetSystemPreferences(p SystemPreferencesDTO) {
	h.sysPrefs = append(h.sysPrefs, p)
}
func (h *dummyHeadless) SetSystemLocale(l LocaleDTO) { h.sysLocales = append(h.sysLocales, l) }

func dummyExtractor() Extractor {
	return Extractor{
		AppBridge: func(app any) AppHandle {
			a, ok := app.(*dummyApp)
			if !ok {
				return nil
			}
			return &dummyAppHandle{app: a}
		},
		NewHeadless: func(cfg HeadlessConfig) HeadlessHandle {
			return &dummyHeadless{cfg: cfg}
		},
		EncodeLocale: func(locale any) LocaleDTO {
			if dto, ok := locale.(LocaleDTO); ok {
				return dto
			}
			return LocaleDTO{}
		},
	}
}

func assertPanicsWith(t *testing.T, want string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic %q, got none", want)
		}
		got, ok := r.(string)
		if !ok || got != want {
			t.Fatalf("expected panic %q, got %T (%v)", want, r, r)
		}
	}()
	fn()
}

func TestUnregisteredPanics(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	app := &dummyApp{name: "unregistered"}
	assertPanicsWith(t, "corebridge: core runtime not registered", func() {
		_ = AppBridge(app)
	})
	assertPanicsWith(t, "corebridge: core runtime not registered", func() {
		_ = NewHeadless(HeadlessConfig{Width: 640, Height: 480})
	})
	assertPanicsWith(t, "corebridge: core runtime not registered", func() {
		_ = EncodeLocale(nil)
	})
}

func TestNilAndTypedNilReturnNil(t *testing.T) {
	var (
		nilPtr      *dummyApp
		nilSlice    []int
		nilMap      map[string]int
		nilFunc     func()
		nilChan     chan int
		nilIface    AgentHook
		wrappedHook AgentHook = (*dummyHook)(nil)
	)
	cases := []struct {
		name string
		val  any
	}{
		{name: "untyped_nil", val: nil},
		{name: "typed_nil_pointer", val: nilPtr},
		{name: "typed_nil_interface", val: nilIface},
		{name: "interface_wrapping_typed_nil_pointer", val: wrappedHook},
		{name: "typed_nil_slice", val: nilSlice},
		{name: "typed_nil_map", val: nilMap},
		{name: "typed_nil_func", val: nilFunc},
		{name: "typed_nil_chan", val: nilChan},
	}

	t.Run("before_register", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := AppBridge(tc.val); got != nil {
					t.Fatalf("AppBridge(%s) = %v, want nil", tc.name, got)
				}
			})
		}
	})

	t.Run("after_register", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		called := false
		Register(Extractor{
			AppBridge: func(app any) AppHandle {
				called = true
				return nil
			},
			NewHeadless: func(cfg HeadlessConfig) HeadlessHandle {
				return &dummyHeadless{cfg: cfg}
			},
			EncodeLocale: func(any) LocaleDTO { return LocaleDTO{} },
		})
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := AppBridge(tc.val); got != nil {
					t.Fatalf("AppBridge(%s) = %v, want nil", tc.name, got)
				}
			})
		}
		if called {
			t.Fatal("extractor AppBridge must not be invoked for nil or typed-nil inputs")
		}
	})
}

func TestRegisterValidationAndDuplicatePanic(t *testing.T) {
	t.Run("empty_extractor", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		assertPanicsWith(t, "corebridge: incomplete extractor registration", func() {
			Register(Extractor{})
		})
	})

	t.Run("missing_app_bridge", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		assertPanicsWith(t, "corebridge: incomplete extractor registration", func() {
			Register(Extractor{
				NewHeadless: func(cfg HeadlessConfig) HeadlessHandle {
					return &dummyHeadless{cfg: cfg}
				},
				EncodeLocale: func(any) LocaleDTO { return LocaleDTO{} },
			})
		})
	})

	t.Run("missing_new_headless", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		assertPanicsWith(t, "corebridge: incomplete extractor registration", func() {
			Register(Extractor{
				AppBridge:    func(app any) AppHandle { return nil },
				EncodeLocale: func(any) LocaleDTO { return LocaleDTO{} },
			})
		})
	})

	t.Run("missing_encode_locale", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		assertPanicsWith(t, "corebridge: incomplete extractor registration", func() {
			Register(Extractor{
				AppBridge: func(app any) AppHandle { return nil },
				NewHeadless: func(cfg HeadlessConfig) HeadlessHandle {
					return &dummyHeadless{cfg: cfg}
				},
			})
		})
	})

	t.Run("incomplete_register_does_not_poison_slot", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)

		assertPanicsWith(t, "corebridge: incomplete extractor registration", func() {
			Register(Extractor{})
		})
		ext := dummyExtractor()
		Register(ext)

		app := &dummyApp{name: "intact"}
		if ah := AppBridge(app); ah == nil || !ah.Alive() {
			t.Fatalf("AppBridge after valid Register = %v, want alive handle for %p", ah, app)
		}

		assertPanicsWith(t, "corebridge: incomplete extractor registration", func() {
			Register(Extractor{AppBridge: ext.AppBridge})
		})
		if ah := AppBridge(app); ah == nil || !ah.Alive() {
			t.Fatalf("AppBridge after failed incomplete Register = %v, want intact handle for %p", ah, app)
		}
		if hh := NewHeadless(HeadlessConfig{App: app}); hh == nil || hh.App() != app {
			t.Fatalf("NewHeadless after failed incomplete Register = %v, want intact handle for %p", hh, app)
		}
	})

	t.Run("mutating_caller_copy_after_register_has_no_effect", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)

		origCalled := false
		mutatedCalled := false
		ext := Extractor{
			AppBridge: func(app any) AppHandle {
				origCalled = true
				return &dummyAppHandle{app: app.(*dummyApp)}
			},
			NewHeadless: func(cfg HeadlessConfig) HeadlessHandle {
				return &dummyHeadless{cfg: cfg}
			},
			EncodeLocale: func(any) LocaleDTO { return LocaleDTO{RegionalFormat: "orig"} },
		}
		Register(ext)
		ext.AppBridge = func(any) AppHandle {
			mutatedCalled = true
			return nil
		}
		ext.NewHeadless = nil
		ext.EncodeLocale = nil

		app := &dummyApp{name: "copied"}
		if ah := AppBridge(app); ah == nil {
			t.Fatal("AppBridge returned nil after mutating caller extractor copy")
		}
		if !origCalled || mutatedCalled {
			t.Fatalf("origCalled=%v mutatedCalled=%v, want true/false", origCalled, mutatedCalled)
		}
		if hh := NewHeadless(HeadlessConfig{App: app}); hh == nil {
			t.Fatal("NewHeadless returned nil after clearing caller extractor copy")
		}
		if got := EncodeLocale(nil); got.RegionalFormat != "orig" {
			t.Fatalf("EncodeLocale after clearing caller copy = %+v, want RegionalFormat=orig", got)
		}
	})

	t.Run("duplicate_register_panics", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		ext := dummyExtractor()
		Register(ext)
		assertPanicsWith(t, "corebridge: extractor already registered", func() {
			Register(ext)
		})
	})

	t.Run("concurrent_register_exactly_one_wins", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)

		const workers = 32
		start := make(chan struct{})
		var (
			wg         sync.WaitGroup
			succeeded  atomic.Int32
			panicked   atomic.Int32
			wrongPanic atomic.Int32
		)

		ext := dummyExtractor()
		for range workers {
			wg.Go(func() {
				<-start
				defer func() {
					if r := recover(); r != nil {
						if msg, ok := r.(string); ok && msg == "corebridge: extractor already registered" {
							panicked.Add(1)
						} else {
							wrongPanic.Add(1)
						}
					}
				}()
				Register(ext)
				succeeded.Add(1)
			})
		}

		close(start)
		wg.Wait()

		if got := succeeded.Load(); got != 1 {
			t.Fatalf("succeeded = %d, want 1", got)
		}
		if got := panicked.Load(); got != workers-1 {
			t.Fatalf("panicked = %d, want %d", got, workers-1)
		}
		if got := wrongPanic.Load(); got != 0 {
			t.Fatalf("wrongPanic = %d, want 0", got)
		}
	})
}

func TestMultiInstanceIsolationAndTypeMismatch(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)
	Register(dummyExtractor())

	// Non-nil values of unrelated types (including uncomparable types and
	// mismatched pointers) return nil without panicking.
	mismatchedCases := []struct {
		name string
		val  any
	}{
		{name: "string", val: "not-an-app"},
		{name: "int", val: 42},
		{name: "mismatched_pointer", val: new(int)},
		{name: "non_nil_slice", val: []int{1}},
		{name: "non_nil_map", val: map[string]int{"a": 1}},
		{name: "non_nil_func", val: func() {}},
		{name: "uncomparable_struct", val: struct{ s []int }{s: []int{1}}},
	}
	for _, tc := range mismatchedCases {
		t.Run("mismatch_"+tc.name, func(t *testing.T) {
			if got := AppBridge(tc.val); got != nil {
				t.Fatalf("AppBridge(%s) = %v, want nil", tc.name, got)
			}
		})
	}

	const instances = 16
	t.Run("parallel_instances", func(t *testing.T) {
		for i := range instances {
			t.Run("instance_"+strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				name := "app-" + strconv.Itoa(i)
				app := &dummyApp{name: name}
				ah := AppBridge(app)
				if ah == nil || !ah.Alive() {
					t.Fatalf("AppBridge(%s) = %v, want alive handle", name, ah)
				}
				posted := false
				if !ah.Post(func() { posted = true }) || !posted {
					t.Fatalf("Post did not run callback for %s", name)
				}
				synced := false
				if err := ah.RunSync(t.Context(), func() { synced = true }); err != nil || !synced {
					t.Fatalf("RunSync failed for %s: synced=%v err=%v", name, synced, err)
				}
				detach, err := ah.AttachAgentHook(&dummyHook{})
				if err != nil || detach == nil {
					t.Fatalf("AttachAgentHook failed for %s: detachNil=%t err=%v", name, detach == nil, err)
				}
				detach()

				hh := NewHeadless(HeadlessConfig{
					App:       app,
					Root:      name,
					Width:     800,
					Height:    600,
					Scale:     2,
					Direction: LayoutDirectionLeftToRight,
				})
				if hh == nil {
					t.Fatal("NewHeadless returned nil")
				}
				if got, ok := hh.App().(*dummyApp); !ok || got != app {
					t.Fatalf("headless.App() = %v, want %p", got, app)
				}
				if got, ok := hh.Window().(string); !ok || got != name {
					t.Fatalf("headless.Window() = %v, want %q", got, name)
				}
				hh.Close()
			})
		}
	})
}

func TestM12DTOAndEncodingConstants(t *testing.T) {
	t.Parallel()
	if OverflowVisible != 0 || OverflowHidden != 1 || OverflowScroll != 2 {
		t.Fatalf("unexpected Overflow constants: %d %d %d", OverflowVisible, OverflowHidden, OverflowScroll)
	}
	if DirectionRow != 0 || DirectionColumn != 1 || DirectionRowReverse != 2 || DirectionColumnReverse != 3 || DirectionGrid != 4 {
		t.Fatalf("unexpected Direction constants: %d %d %d %d %d",
			DirectionRow, DirectionColumn, DirectionRowReverse, DirectionColumnReverse, DirectionGrid)
	}
	if LayoutDirectionAutomatic != 0 || LayoutDirectionLeftToRight != 1 || LayoutDirectionRightToLeft != 2 {
		t.Fatalf("unexpected LayoutDirection constants: %d %d %d",
			LayoutDirectionAutomatic, LayoutDirectionLeftToRight, LayoutDirectionRightToLeft)
	}

	var _ = InspectInfo{
		NodeID: 1,
		Role:   "button",
		Bounds: Rect{X: 1, Y: 2, Width: 30, Height: 40},
		Style: InspectStyle{
			Background:   ColorRGBA{R: 1, G: 0.5, B: 0.25, A: 1},
			BorderWidths: [4]float32{1, 2, 3, 4},
			CornerRadii:  [4]float32{2, 4, 6, 8},
			OverflowX:    OverflowHidden,
			OverflowY:    OverflowScroll,
			Direction:    DirectionColumn,
			GapX:         4,
			GapY:         8,
			FlexGrow:     1,
			FlexShrink:   0,
			Elevation:    2,
			Cursor:       1,
		},
		Text: &InspectText{Redacted: true},
	}
	var _ = FrameCounters{Renders: 1, Layouts: 2, Paints: 3, PathRasterizations: 4}
	var _ = HeadlessConfig{
		Direction:            LayoutDirectionRightToLeft,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
		Title:                "Test",
		MinWidth:             100,
		MinHeight:            80,
		MaxWidth:             800,
		MaxHeight:            600,
		Insets: WindowInsets{
			SafeArea: EdgeInsets{Top: 20},
			Keyboard: EdgeInsets{Bottom: 150},
		},
		State: WindowStateMaximized,
	}
	if WindowStateNormal != 0 || WindowStateMaximized != 1 || WindowStateFullScreen != 2 || WindowStateMinimized != 3 {
		t.Fatalf("unexpected WindowState constants")
	}
	if PointerPhaseMove != 1 || PointerPhaseDown != 2 || PointerPhaseUp != 3 || PointerPhaseEnter != 4 || PointerPhaseLeave != 5 || PointerPhaseCancel != 6 {
		t.Fatalf("unexpected PointerPhase constants")
	}
	if PointerTypeMouse != 1 || PointerTypeTouch != 2 || PointerTypePen != 3 {
		t.Fatalf("unexpected PointerType constants: %d %d %d", PointerTypeMouse, PointerTypeTouch, PointerTypePen)
	}
	if PointerButtonNone != 0 || PointerButtonPrimary != 1 || PointerButtonSecondary != 2 || PointerButtonMiddle != 3 || PointerButtonBack != 4 || PointerButtonForward != 5 {
		t.Fatalf("unexpected PointerButton constants")
	}
	if PointerButtonsNone != 0 || PointerButtonsPrimary != 1 || PointerButtonsSecondary != 2 || PointerButtonsMiddle != 4 || PointerButtonsBack != 8 || PointerButtonsForward != 16 {
		t.Fatalf("unexpected PointerButtons constants")
	}
	if ModifierNone != 0 || ModifierShift != 1 || ModifierControl != 2 || ModifierAlt != 4 || ModifierCommand != 8 {
		t.Fatalf("unexpected Modifier constants")
	}
	if TriStateUnset != 0 || TriStateFalse != 1 || TriStateTrue != 2 || TriStateMixed != 3 {
		t.Fatalf("unexpected TriState constants")
	}
	if PopupNone != 0 || PopupMenu != 1 || PopupListbox != 2 || PopupDialog != 3 {
		t.Fatalf("unexpected PopupKind constants")
	}
	if SortNone != 0 || SortAscending != 1 || SortDescending != 2 {
		t.Fatalf("unexpected SortDirection constants")
	}
	if LiveUnset != 0 || LiveOff != 1 || LivePolite != 2 || LiveAssertive != 3 {
		t.Fatalf("unexpected LivePoliteness constants")
	}
	if OrientationUnset != 0 || OrientationHorizontal != 1 || OrientationVertical != 2 {
		t.Fatalf("unexpected Orientation constants")
	}
	var dh dummyHeadless
	dh.order = []uint64{10, 20}
	dh.SendPointer(PointerInput{Phase: PointerPhaseMove, Type: PointerTypeMouse, PositionX: 12, PositionY: 34})
	dh.SendKey(KeyInput{Key: "a", Text: "a", Modifiers: ModifierShift, Repeat: true})
	dh.SetWindowActive(false)
	dh.Advance(16 * time.Millisecond)
	dh.animating = true
	if dh.SemanticTree() != nil || dh.AccessibilityTree() != nil || dh.Announcements() != nil {
		t.Fatalf("unexpected dummyHeadless accessibility getters")
	}
	dh.ClearAnnouncements()
	dh.SetTitle("BridgeTitle")
	dh.SetSizeLimits(120, 90, 900, 700)
	dh.SetWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 12}, Keyboard: EdgeInsets{Bottom: 200}})
	dh.SetWindowState(WindowStateFullScreen)
	minW, minH := dh.MinSize()
	maxW, maxH := dh.MaxSize()
	szW, szH := dh.Size()
	if dh.Cursor() != 0 || dh.Title() != "BridgeTitle" || szW != 0 || szH != 0 ||
		minW != 120 || minH != 90 || maxW != 900 || maxH != 700 ||
		dh.WindowInsets().SafeArea.Top != 12 || dh.WindowInsets().Keyboard.Bottom != 200 ||
		dh.cfg.State != WindowStateFullScreen {
		t.Fatalf("unexpected dummyHeadless window meta/insets state: %+v", dh.cfg)
	}
	if err := dh.SetClipboardData(ClipboardDataDTO{
		Text:    "clip",
		HasText: true,
		Files:   []ClipboardFileDTO{{Path: "/tmp/a.txt", Name: "a.txt", MIMEType: "text/plain", Data: []byte("x")}},
	}); err != nil {
		t.Fatalf("SetClipboardData: %v", err)
	}
	if got := dh.ClipboardData(); got.Text != "clip" || !got.HasText || len(got.Files) != 1 {
		t.Fatalf("ClipboardData = %+v", got)
	}
	dh.ClearClipboardExternal()
	if got := dh.ClipboardData(); got.HasText || got.Text != "" {
		t.Fatalf("ClearClipboardExternal did not clear: %+v", got)
	}
	dh.SetClipboardWriteError(nil)
	dh.EnableAsyncClipboardMode(true)
	dh.settleNext = true
	if !dh.asyncClip || !dh.SettleAsyncClipboardWrite(nil) {
		t.Fatal("unexpected dummyHeadless async clipboard state")
	}
	dh.actions = []AgentActionInfo{{Name: "save", Capability: AgentCapMutate, HasArg: true}}
	dh.performOK = true
	if got := dh.Actions(); len(got) != 1 || got[0].Name != "save" || got[0].Capability != AgentCapMutate || !got[0].HasArg {
		t.Fatalf("unexpected dummyHeadless.Actions(): %+v", got)
	}
	if !dh.PerformAction("btn", "activate", "") || dh.performCalls != 1 {
		t.Fatalf("unexpected dummyHeadless.PerformAction state: calls=%d", dh.performCalls)
	}
	if len(dh.pointers) != 1 || dh.pointers[0].Type != PointerTypeMouse || len(dh.keys) != 1 || dh.keys[0].Key != "a" || len(dh.FocusOrder()) != 2 || len(dh.active) != 1 || dh.active[0] || len(dh.advanced) != 1 || dh.advanced[0] != 16*time.Millisecond || !dh.Animating() {
		t.Fatalf("unexpected dummyHeadless state: %+v %+v %+v %+v %+v %v", dh.pointers, dh.keys, dh.FocusOrder(), dh.active, dh.advanced, dh.Animating())
	}
	var _ = (AgentActionCatalog)(nil)
}

func TestStdlibOnlyImports(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	forbidden := []string{"encoding/json", "net/http", "regexp", "flag", "net"}
	fset := token.NewFileSet()
	parsed := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		parsed++
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("unquote import %s in %s: %v", imp.Path.Value, name, err)
			}
			if path == "C" || strings.Contains(path, ".") {
				t.Fatalf("non-stdlib import %q in %s violates stdlib-only contract", path, name)
			}
			for _, ban := range forbidden {
				if path == ban || strings.HasPrefix(path, ban+"/") {
					t.Fatalf("forbidden import %q in %s violates lightweight bridge contract", path, name)
				}
			}
		}
	}
	if parsed == 0 {
		t.Fatal("expected at least one Go file")
	}
}

type dummyActivationApp struct {
	result bool
	got    SecondInstancePayload
}

type dummyActivationHandle struct {
	dummyAppHandle
	owner *dummyActivationApp
}

func (h *dummyActivationHandle) DeliverSecondInstance(payload SecondInstancePayload) bool {
	h.owner.got = payload
	return h.owner.result
}

func TestDeliverSecondInstance(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	type typedNilApp struct{}
	var nilTypedHandle *dummyActivationHandle

	Register(Extractor{
		AppBridge: func(app any) AppHandle {
			switch v := app.(type) {
			case *dummyApp:
				return &dummyAppHandle{app: v}
			case *dummyActivationApp:
				return &dummyActivationHandle{owner: v}
			case *typedNilApp:
				return nilTypedHandle
			default:
				return nil
			}
		},
		NewHeadless: func(cfg HeadlessConfig) HeadlessHandle {
			return &dummyHeadless{cfg: cfg}
		},
		EncodeLocale: func(any) LocaleDTO { return LocaleDTO{} },
	})

	payload := SecondInstancePayload{
		Arguments:        []string{"--open", "doc.md"},
		WorkingDirectory: "/work/dir",
		URL:              "myapp://open?a=1 b\x00c",
		ActivationToken:  "tok-123",
	}

	// 1. untyped nil returns false.
	if DeliverSecondInstance(nil, payload) {
		t.Fatal("DeliverSecondInstance(nil) = true, want false")
	}

	// 2. typed-nil ActivationBridge returned by AppBridge returns false without panic.
	if DeliverSecondInstance(&typedNilApp{}, payload) {
		t.Fatal("DeliverSecondInstance(typed-nil ActivationBridge) = true, want false")
	}

	// 3. AppHandle not implementing ActivationBridge returns false.
	if DeliverSecondInstance(&dummyApp{name: "plain"}, payload) {
		t.Fatal("DeliverSecondInstance(plain AppHandle) = true, want false")
	}

	// 4. Implementing ActivationBridge returning true receives exact 4 fields verbatim.
	actOK := &dummyActivationApp{result: true}
	if !DeliverSecondInstance(actOK, payload) {
		t.Fatal("DeliverSecondInstance(actOK) = false, want true")
	}
	if len(actOK.got.Arguments) != 2 || actOK.got.Arguments[0] != "--open" || actOK.got.Arguments[1] != "doc.md" ||
		actOK.got.WorkingDirectory != payload.WorkingDirectory ||
		actOK.got.URL != payload.URL ||
		actOK.got.ActivationToken != payload.ActivationToken {
		t.Fatalf("DeliverSecondInstance payload mismatch: got %+v, want %+v", actOK.got, payload)
	}

	// 5. Implementing ActivationBridge returning false propagates false.
	actReject := &dummyActivationApp{result: false}
	if DeliverSecondInstance(actReject, payload) {
		t.Fatal("DeliverSecondInstance(actReject) = true, want false")
	}
}

func TestEncodeLocaleBridge(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	// 1. Missing EncodeLocale must fail Register without poisoning the slot.
	assertPanicsWith(t, "corebridge: incomplete extractor registration", func() {
		Register(Extractor{
			AppBridge:   func(any) AppHandle { return nil },
			NewHeadless: func(cfg HeadlessConfig) HeadlessHandle { return &dummyHeadless{cfg: cfg} },
		})
	})
	assertPanicsWith(t, "corebridge: core runtime not registered", func() {
		_ = EncodeLocale(LocaleDTO{RegionalFormat: "en-US"})
	})

	// 2. Valid registration wires EncodeLocale and HeadlessSystemEnvBridge.
	var encodedInputs []any
	Register(Extractor{
		AppBridge:   dummyExtractor().AppBridge,
		NewHeadless: dummyExtractor().NewHeadless,
		EncodeLocale: func(v any) LocaleDTO {
			encodedInputs = append(encodedInputs, v)
			if dto, ok := v.(LocaleDTO); ok {
				return dto
			}
			return LocaleDTO{}
		},
	})

	wed := time.Wednesday
	validLocale := LocaleDTO{
		Languages:            []string{"de-DE", "en-US"},
		RegionalFormat:       "de-DE",
		FirstWeekday:         &wed,
		HourCycle:            HourCycle24,
		DecimalSeparator:     ",",
		GroupingSeparator:    ".",
		SourceRegionalFormat: "de-DE",
		NumberFormatRegion:   "C",
		HasNumberSource:      true,
		NumberGrouping: NumberGroupingDTO{
			Kind:       NumberGroupingPattern,
			Sizes:      [8]uint8{3, 2, 1, 2, 3, 2, 1, 9},
			Count:      8,
			RepeatLast: true,
		},
	}
	if got := EncodeLocale(validLocale); got.RegionalFormat != "de-DE" ||
		got.HourCycle != HourCycle24 ||
		got.NumberFormatRegion != "C" ||
		!got.HasNumberSource ||
		got.FirstWeekday == nil || *got.FirstWeekday != time.Wednesday ||
		got.NumberGrouping != validLocale.NumberGrouping {
		t.Fatalf("EncodeLocale(validLocale) = %+v", got)
	}
	if got := EncodeLocale("unsupported"); got.RegionalFormat != "" || got.HasNumberSource {
		t.Fatalf("EncodeLocale(unsupported) = %+v, want zero DTO", got)
	}
	if len(encodedInputs) != 2 {
		t.Fatalf("EncodeLocale invocation count = %d, want 2", len(encodedInputs))
	}

	// 3. HeadlessHandle embeds HeadlessSystemEnvBridge and forwards valid & invalid enum DTOs.
	hh := NewHeadless(HeadlessConfig{Width: 320, Height: 240})
	var _ HeadlessSystemEnvBridge = hh
	dh := hh.(*dummyHeadless)

	validPrefs := SystemPreferencesDTO{
		Appearance:          AppearanceDark,
		AccentRGBA:          [4]float32{0.1, 0.4, 0.9, 1.0},
		HasAccentColor:      true,
		ReducedMotion:       true,
		ReducedTransparency: true,
		HighContrast:        true,
		ForcedColors:        true,
		BoldText:            true,
		TextScale:           1.5,
		DoubleClickInterval: 400 * time.Millisecond,
		DragThreshold:       6,
		CaretBlinkInterval:  600 * time.Millisecond,
		FullKeyboardAccess:  false,
		ScreenReaderActive:  true,
	}
	invalidPrefs := SystemPreferencesDTO{
		Appearance: 99,
	}
	hh.SetSystemPreferences(validPrefs)
	hh.SetSystemPreferences(invalidPrefs)

	invalidLocales := []LocaleDTO{
		{HourCycle: 99, NumberGrouping: NumberGroupingDTO{Kind: 99}},
		{HourCycle: HourCycle12, NumberGrouping: NumberGroupingDTO{Kind: NumberGroupingDisabled}},
		{NumberGrouping: NumberGroupingDTO{Kind: NumberGroupingPattern, Count: 8, Sizes: [8]uint8{3, 2, 1, 2, 3, 2, 1, 9}}},
		{NumberGrouping: NumberGroupingDTO{Kind: NumberGroupingPattern, Count: 9, Sizes: [8]uint8{3, 3, 3, 3, 3, 3, 3, 3}}},
		{NumberGrouping: NumberGroupingDTO{Kind: NumberGroupingPattern, Count: 2, Sizes: [8]uint8{3, 0}}},
		{NumberGrouping: NumberGroupingDTO{Kind: NumberGroupingPattern, Count: 2, Sizes: [8]uint8{9, 10}}},
	}
	hh.SetSystemLocale(validLocale)
	for _, loc := range invalidLocales {
		hh.SetSystemLocale(loc)
	}

	if len(dh.sysPrefs) != 2 || dh.sysPrefs[0] != validPrefs || dh.sysPrefs[1].Appearance != 99 {
		t.Fatalf("dummyHeadless sysPrefs = %+v", dh.sysPrefs)
	}
	if len(dh.sysLocales) != 1+len(invalidLocales) ||
		dh.sysLocales[1].HourCycle != 99 ||
		dh.sysLocales[1].NumberGrouping.Kind != 99 ||
		dh.sysLocales[3].NumberGrouping.Count != 8 ||
		dh.sysLocales[4].NumberGrouping.Count != 9 ||
		dh.sysLocales[5].NumberGrouping.Sizes[1] != 0 ||
		dh.sysLocales[6].NumberGrouping.Sizes[0] != 9 ||
		dh.sysLocales[6].NumberGrouping.Sizes[1] != 10 {
		t.Fatalf("dummyHeadless sysLocales = %+v", dh.sysLocales)
	}
}

type dummyPendingFileDialog struct {
	req      FileDialogRequestDTO
	canceled bool
	settled  bool
	closed   bool
}

func (d *dummyPendingFileDialog) Request() FileDialogRequestDTO { return d.req }
func (d *dummyPendingFileDialog) Canceled() bool                { return d.canceled }
func (d *dummyPendingFileDialog) ResolveOpen([]any, error) bool {
	if d.settled {
		return false
	}
	d.settled = true
	return true
}
func (d *dummyPendingFileDialog) ResolveSave(any, error) bool {
	if d.settled {
		return false
	}
	d.settled = true
	return true
}
func (d *dummyPendingFileDialog) CompleteNativeClose() { d.closed = true }

type dummyFileDialogAndCloseBridge struct {
	hold     bool
	pending  []PendingFileDialogHandle
	requests []FileDialogRequestDTO
	closed   bool
}

func (b *dummyFileDialogAndCloseBridge) StubOpenFiles([]any, error) {}
func (b *dummyFileDialogAndCloseBridge) StubSaveFile(any, error)    {}
func (b *dummyFileDialogAndCloseBridge) HoldFileDialogs(hold bool)  { b.hold = hold }
func (b *dummyFileDialogAndCloseBridge) PendingFileDialogs() []PendingFileDialogHandle {
	return b.pending
}
func (b *dummyFileDialogAndCloseBridge) FileDialogRequests() []FileDialogRequestDTO {
	return b.requests
}
func (b *dummyFileDialogAndCloseBridge) ClearFileDialogRequests() { b.requests = nil }
func (b *dummyFileDialogAndCloseBridge) RequestClose()            { b.closed = true }

func TestFileDialogAndWindowCloseBridgeContracts(t *testing.T) {
	t.Parallel()
	req := FileDialogRequestDTO{
		Kind:            "open",
		Title:           "Pick",
		Multiple:        true,
		Directories:     false,
		AllowedSuffixes: []string{".txt"},
		ParentWindowID:  7,
	}
	pend := &dummyPendingFileDialog{req: req, canceled: true}
	bridge := &dummyFileDialogAndCloseBridge{
		pending:  []PendingFileDialogHandle{pend},
		requests: []FileDialogRequestDTO{req},
	}
	var fd FileDialogBridge = bridge
	var wc WindowCloseBridge = bridge
	fd.HoldFileDialogs(true)
	fd.StubOpenFiles(nil, nil)
	fd.StubSaveFile(nil, nil)
	if len(fd.PendingFileDialogs()) != 1 || !fd.PendingFileDialogs()[0].Canceled() || fd.PendingFileDialogs()[0].Request().ParentWindowID != 7 {
		t.Fatalf("unexpected PendingFileDialogs state")
	}
	if !pend.ResolveOpen(nil, nil) || pend.ResolveOpen(nil, nil) {
		t.Fatalf("ResolveOpen settled semantics mismatch")
	}
	pend.CompleteNativeClose()
	if !pend.closed || len(fd.FileDialogRequests()) != 1 {
		t.Fatalf("unexpected pending/requests state")
	}
	fd.ClearFileDialogRequests()
	if len(fd.FileDialogRequests()) != 0 {
		t.Fatalf("ClearFileDialogRequests did not clear")
	}
	wc.RequestClose()
	if !bridge.closed {
		t.Fatalf("RequestClose did not invoke close")
	}
}

type dummyExternalDnDBridge struct {
	lastDragOp  uint8
	lastDropOp  uint8
	leftCount   int
	triggerNode uint64
}

func (d *dummyExternalDnDBridge) DragExternalAt(_, _ float32, _ uint16, allowed uint8, _ bool) uint8 {
	d.lastDragOp = allowed
	return allowed
}

func (d *dummyExternalDnDBridge) DropExternalAt(_, _ float32, _ any, allowed uint8, _ bool) uint8 {
	d.lastDropOp = allowed
	return allowed
}

func (d *dummyExternalDnDBridge) LeaveExternalDrag() {
	d.leftCount++
}

func (d *dummyExternalDnDBridge) TriggerExternalDragNode(nodeID uint64, chosen uint8) (any, uint8, error) {
	d.triggerNode = nodeID
	return "payload", chosen, nil
}

func TestExternalDnDBridgeContract(t *testing.T) {
	t.Parallel()
	impl := &dummyExternalDnDBridge{}
	var b ExternalDnDBridge = impl
	if got := b.DragExternalAt(10, 20, 1, 2, true); got != 2 {
		t.Fatalf("DragExternalAt = %d, want 2", got)
	}
	if got := b.DropExternalAt(10, 20, "x", 2, true); got != 2 {
		t.Fatalf("DropExternalAt = %d, want 2", got)
	}
	b.LeaveExternalDrag()
	pkg, allowed, err := b.TriggerExternalDragNode(42, 2)
	if err != nil || pkg != "payload" || allowed != 2 || impl.triggerNode != 42 || impl.leftCount != 1 {
		t.Fatalf("unexpected TriggerExternalDragNode/Leave result: pkg=%v allowed=%d err=%v node=%d left=%d",
			pkg, allowed, err, impl.triggerNode, impl.leftCount)
	}
}
