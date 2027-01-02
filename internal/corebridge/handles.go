package corebridge

import (
	"context"
	"time"
)

// HeadlessConfig carries pure configuration values passed to NewHeadless.
// Direction uses LayoutDirectionAutomatic (0), LayoutDirectionLeftToRight (1),
// or LayoutDirectionRightToLeft (2). VerifyIncrementalSet distinguishes an
// omitted option (inherit AMBI_VERIFY_INCREMENTAL) from an explicit false
// override without mutating process-global environment state.
// AllowDuplicateIDs defaults to false so headless tests enforce strict
// same-scope explicit ID uniqueness.
type HeadlessConfig struct {
	Root                 any
	App                  any
	Width                float32
	Height               float32
	Scale                float32
	ManualClock          bool
	Locale               string
	Direction            uint8
	VerifyIncremental    bool
	VerifyIncrementalSet bool
	AllowDuplicateIDs    bool
	Title                string
	MinWidth             float32
	MinHeight            float32
	MaxWidth             float32
	MaxHeight            float32
	Insets               WindowInsets
	State                uint8
	Identity             AppIdentityDTO
	OnGeometryChange     any
	Parent               any
	Kind                 uint8
	Modal                uint8
}

// HeadlessHandle is the core M1.2 headless window bridge contract backed by
// core's unexported headlessCore.
type HeadlessHandle interface {
	Close()
	App() any
	Window() any
	Run(fn func(app any))
	Frame()
	Resize(width, height, scale float32)
	Errors() []error
	EnableManualClock()
	Inspect(id string) (InspectInfo, error)
	InspectPath(path string) (InspectInfo, error)
	HitTest(x, y float32) (uint64, bool)
	SendPointer(ev PointerInput)
	SendKey(ev KeyInput)
	SendText(text string)
	TypeText(text string)
	FieldText(id string) (text string, caret, anchor int, ok bool)
	FieldTextPath(path string) (text string, caret, anchor int, ok bool)
	SendWheel(ev WheelInput)
	SetWindowActive(active bool)
	FocusedNode() uint64
	FocusVisible() bool
	FocusOrder() []uint64
	ModalActive() bool
	Blocked() bool
	Focus(id uint64)
	Blur()
	Settle()
	SettleSync()
	Advance(d time.Duration)
	Animating() bool
	Counters() FrameCounters
	VerifyIncremental() error
	SemanticTree() any
	AccessibilityTree() *AccessibilityNode
	Announcements() []Announcement
	ClearAnnouncements()
	Cursor() uint8
	Title() string
	SetTitle(title string)
	Size() (width, height float32)
	MinSize() (width, height float32)
	MaxSize() (width, height float32)
	SetSizeLimits(minW, minH, maxW, maxH float32)
	WindowInsets() WindowInsets
	SetWindowInsets(in WindowInsets)
	SetWindowState(state uint8)
	SetClipboardData(data ClipboardDataDTO) error
	ClipboardData() ClipboardDataDTO
	ClearClipboardExternal()
	SetClipboardWriteError(err error)
	EnableAsyncClipboardMode(enabled bool)
	SettleAsyncClipboardWrite(err error) bool
	Actions() []AgentActionInfo
	PerformAction(id, action, value string) bool
	HeadlessAsyncBridge
	HeadlessIMEBridge
	HeadlessSystemEnvBridge
}

// HeadlessAsyncBridge exposes the 12 approved headless stubs for outbound shell,
// sharing, activation, notifications, and permissions.
type HeadlessAsyncBridge interface {
	SetShareSupport(support uint8)
	OpenedTargets() []OpenedTargetDTO
	ClearOpenedTargets()
	Activate(ev ActivationEventDTO) bool
	Notifications() []NotificationDTO
	ClearNotifications()
	ClickNotification(id string)
	TriggerNotificationAction(id, actionID, inputText string)
	DismissNotificationEvent(id string)
	SetPermissionStatus(kind, status uint8)
	SetPermissionRequestResult(kind, status uint8)
	PermissionSettingsOpened() []uint8
}

// HeadlessSystemEnvBridge exposes the headless stubs for synchronous system
// preferences and locale injection.
type HeadlessSystemEnvBridge interface {
	SetSystemPreferences(prefs SystemPreferencesDTO)
	SetSystemLocale(locale LocaleDTO)
}

// ActivationBridge is an optional narrow interface implemented by core's
// AppHandle to accept secondary-instance handoffs without mutating AppHandle.
type ActivationBridge interface {
	DeliverSecondInstance(payload SecondInstancePayload) bool
}

// AppHandle exposes narrow instance-scoped runtime operations for
// internal/agentserver and sibling packages without package-level global
// registries or window_modality primitives (which remain in ambi/core).
type AppHandle interface {
	Post(fn func()) bool
	RunSync(ctx context.Context, fn func()) error
	Alive() bool
	AttachAgentHook(hook AgentHook) (detach func(), err error)
}

// AgentHook receives instance-scoped lifecycle and waiter notifications from a
// core app so internal/agentserver can track windows and tear down sessions
// without importing ambi/core or maintaining global registries.
//
// The window argument carries an AgentWindow; hooks must tolerate and ignore
// values that do not implement AgentWindow. OnWindowRemoved drains waiters with
// onClose=true semantics. While core calls OnResolveWaiters(window) from the
// post_commit exit, window.WaitState() reports WaitersReady and Stable with
// allowProducing=true (permitting framePostCommit).
type AgentHook interface {
	OnWindowAdded(window any)
	OnWindowRemoved(window any)
	OnResolveWaiters(window any)
	OnAppClosing()
}

// HeadlessAgentExt exposes narrow cooperative-pumping and close-ordering hooks
// for dev.Headless.Agent without exporting internal runtime state.
type HeadlessAgentExt interface {
	IsUIThread() bool
	AppCanAttach() bool
	CanPumpInline() bool
	PumpAppOnce() (progressed bool)
	ExtWakeCh() <-chan struct{}
	AfterCloseFinalize(fn func())
}
