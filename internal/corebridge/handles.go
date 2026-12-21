package corebridge

import (
	"context"
	"image"
	"time"
)

// HeadlessConfig carries pure configuration values passed to NewHeadless.
// VerifyIncrementalSet distinguishes an omitted option (inherit
// AMBI_VERIFY_INCREMENTAL) from an explicit false override without mutating
// process-global environment state. AllowDuplicateIDs defaults to false so
// headless tests enforce strict same-scope explicit ID uniqueness.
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
	WebViewMock          any
}

// HeadlessHandle is the core M1.2 headless window bridge contract backed by
// core's unexported headlessCore. Later milestones add capabilities through
// optional extension interfaces below so M1.2 requires no stub methods.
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
	Counters() FrameCounters
	VerifyIncremental() error
}

// HeadlessInput is the optional M1.3 extension interface for pointer, keyboard,
// focus, hit-testing, and modal state queries.
type HeadlessInput interface {
	SendPointer(ev PointerEvent)
	Click(id string) error
	ClickPath(path string) error
	DoubleClick(id string) error
	RightClick(id string) error
	ClickAt(x, y float32)
	Drag(from, to Point, steps int)
	Hover(id string) error
	HoverPath(path string) error
	Focus(id string) error
	FocusPath(path string) error
	Press(key string, mods uint8)
	HitTest(pt Point) (uint64, bool)
	Focused() (uint64, string)
	FocusOrder() []uint64
	ModalActive() bool
}

// HeadlessMotion is the optional M1.4 extension interface for scrolling,
// virtual-clock advancement, and animation queries.
type HeadlessMotion interface {
	Scroll(x, y, dx, dy float32)
	Advance(d time.Duration)
	Animating() bool
}

// HeadlessSemantics is the optional M1.5 extension interface for text entry,
// semantic tree queries, accessibility snapshots, and announcements.
type HeadlessSemantics interface {
	Type(text string)
	FieldText(id string) (text string, caret, anchor int, ok bool)
	SemanticTree() any
	Find(id string) (any, bool)
	AccessibilityTree() *AXNodeSnapshot
	Announcements() []Announcement
	ClearAnnouncements()
}

// HeadlessAsync is the optional M1.6 extension interface for async settling and
// clipboard access.
type HeadlessAsync interface {
	Settle() error
	SetClipboard(data any) error
	Clipboard() (any, error)
}

// HeadlessWindowing is the optional M1.7 extension interface for offscreen
// screenshots, multi-window enumeration, activation, and close requests.
type HeadlessWindowing interface {
	Screenshot() (*image.RGBA, error)
	Windows() []HeadlessHandle
	SetWindowActive(active bool)
	RequestClose() bool
}

// AppHandle exposes narrow instance-scoped runtime operations for ambi/desktop
// and internal/agentserver without package-level global registries or
// window_modality primitives (which remain in ambi/core).
type AppHandle interface {
	Post(fn func()) bool
	RunSync(ctx context.Context, fn func()) error
	Alive() bool
	PlatformApp() any
	// RegisterDesktopExtension stores an instance-scoped desktop extension under
	// key. Implementations should reject nil extensions (including typed-nil
	// values) and return an error if key is already registered.
	RegisterDesktopExtension(key string, ext any) error
	DesktopExtension(key string) (any, bool)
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
