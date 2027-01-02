// Package platform defines the boundary between the ui runtime and native
// window systems. Implementations live in subpackages (darwin, x11). Every
// method of Platform and Window must be called on the UI (main) thread unless
// documented otherwise, and every Handler method is invoked on that thread.
package platform

import (
	"context"
	"errors"
	"image"
	"net/url"
	"strings"
	"time"
)

type unsupportedError struct{}

func (unsupportedError) Error() string { return "platform: unsupported" }
func (unsupportedError) Unwrap() error { return errors.ErrUnsupported }

// ErrUnsupported is returned for features a platform does not provide.
// It unwraps to errors.ErrUnsupported while preserving the "platform: unsupported" message.
var ErrUnsupported error = unsupportedError{}

// ErrUnavailable is returned when a feature requires runtime prerequisites
// that are absent in the current environment (for example an unpackaged binary
// or a missing desktop daemon).
var ErrUnavailable = errors.New("platform: unavailable")

// ErrCanceled is returned when an asynchronous operation is canceled via its
// context before completion.
var ErrCanceled = errors.New("platform: operation canceled")

// Image is a decoded image exchanged across the platform boundary.
type Image = image.Image

// Rect is a rectangle in logical pixels with a top-left origin.
type Rect struct {
	X, Y, W, H float32
}

// Empty reports whether the rectangle has no positive area.
func (r Rect) Empty() bool { return r.W <= 0 || r.H <= 0 }

// DefaultDoubleClickInterval is the fallback when native click timing is unavailable.
const DefaultDoubleClickInterval = 500 * time.Millisecond

// Platform is one native application instance.
type Platform interface {
	// Run starts the native event loop on the calling (main) thread, calls
	// ready once the platform can create windows, and returns after Quit.
	Run(ready func()) error
	// Quit asks the event loop to stop. Safe to call from any goroutine.
	Quit()
	// Post schedules fn on the UI thread and wakes the event loop. Safe to
	// call from any goroutine. Posted functions run in FIFO order.
	Post(fn func())
	// NewWindow creates and shows a window that reports to h.
	NewWindow(opts WindowOptions, h Handler) (Window, error)
	// DoubleClickInterval returns the maximum time between two presses in a
	// double click, falling back to DefaultDoubleClickInterval when native
	// click timing is unavailable or non-positive.
	DoubleClickInterval() time.Duration
	ReadClipboard() (string, bool)
	WriteClipboard(text string)
	// OpenFiles shows a native open panel; done runs on the UI thread with
	// nil paths when the user cancels. Canceling ctx closes the panel if
	// supported and reports ErrCanceled. Native backends must guard done
	// with a per-request sync.Once so duplicate native triggers are silently suppressed.
	OpenFiles(ctx context.Context, opts OpenOptions, done func(paths []string, err error))
	// SaveFile shows a native save panel, which confirms replacing an
	// existing file; done runs on the UI thread with the chosen path, ""
	// when the user cancels. It creates no file. Canceling ctx closes the
	// panel if supported and reports ErrCanceled. Native backends must guard done
	// with a per-request sync.Once so duplicate native triggers are silently suppressed.
	SaveFile(ctx context.Context, opts SaveOptions, done func(path string, err error))
	// SetMenus installs native menu bars on macOS and Windows and reports item
	// activation through onSelect. Platforms without a menu bar ignore it.
	SetMenus(menus []Menu, onSelect func(itemID string))
	// MotionMode reports the current system motion mode. With
	// forceReduction it returns the platform's reduced mode regardless of
	// the system setting.
	MotionMode(forceReduction bool) MotionMode
	// DarkAppearance reports whether the system prefers a dark appearance
	// (false when the platform cannot tell).
	DarkAppearance() bool
	// WatchAppearance makes the platform call changed on the UI thread
	// when DarkAppearance or the motion preference may have changed. Only
	// the last function given is called; calls may be spurious.
	WatchAppearance(changed func())
	// SetAppHandler sets the receiver of application events. Without one
	// the platform quits on a quit request and ignores the other events.
	SetAppHandler(h AppHandler)
}

// MotionMode is the animation policy selected by the platform.
type MotionMode uint8

const (
	MotionFull            MotionMode = iota // honor the declared animations
	MotionWithoutMovement                   // retain fades and color transitions
	MotionInstant                           // finish animations immediately
)

// ScrollbarPreference controls the visibility of self-drawn scrollbars.
type ScrollbarPreference uint8

const (
	ScrollbarAlways ScrollbarPreference = iota // also the fallback when unknown
	ScrollbarAutoHide
)

// ScrollbarPreferences is optional on platforms with a system preference
// for scrollbars. Both methods and the callback run on the UI thread.
type ScrollbarPreferences interface {
	ScrollbarPreference() ScrollbarPreference
	// WatchScrollbarPreference subscribes before the initial query. It
	// replaces the previous callback; nil stops watching.
	WatchScrollbarPreference(changed func())
}

// LocaleWatcher is optionally implemented by a Platform that reports
// changes of the user's preferred languages, regional format, or date
// preferences (ADR-025 and ADR-051).
type LocaleWatcher interface {
	// WatchLocale makes the platform call changed on the UI thread when
	// the language or regional settings may have changed. Only the last
	// function given is called; calls may be spurious.
	WatchLocale(changed func())
}

// DatePreferences holds platform date and time format settings.
type DatePreferences struct {
	FirstWeekday *time.Weekday // nil when unavailable
	HourCycle    uint8         // 12 or 24; 0 when unavailable
}

// LocaleDatePreferences is optional on platforms with date preferences.
// Like LocaleWatcher, it is used on the UI thread.
type LocaleDatePreferences interface {
	DatePreferences() DatePreferences
}

// NumberGroupingKind reports how a platform specified digit grouping.
type NumberGroupingKind uint8

const (
	// NumberGroupingUnset indicates no platform grouping pattern (use CLDR).
	NumberGroupingUnset NumberGroupingKind = iota
	// NumberGroupingDisabled indicates grouping is explicitly disabled.
	NumberGroupingDisabled
	// NumberGroupingPattern indicates Sizes holds right-to-left group sizes.
	NumberGroupingPattern
)

// NumberGrouping describes a platform's digit grouping rule. Sizes holds
// group widths from right to left (Sizes[0] is the rightmost group). When
// RepeatLast is true, Sizes[Count-1] repeats for higher digits; otherwise
// higher digits beyond Sizes[:Count] stay ungrouped in one leftmost group.
type NumberGrouping struct {
	Kind       NumberGroupingKind
	Sizes      [8]uint8
	Count      uint8
	RepeatLast bool
}

// NumberPreferences holds platform decimal and digit grouping settings.
type NumberPreferences struct {
	DecimalSeparator  string // "" when unavailable
	GroupingSeparator string // "" when unavailable
	Grouping          NumberGrouping
}

// LocaleNumberPreferences is optional on platforms with user number formatting
// settings (ADR-062). Used on the UI thread.
//
// Tier-1 platform contracts:
//   - macOS: AppleLocale -> CFLocale/CFNumberFormatter + AppleICUNumberSymbols["0"/"1"]
//   - Windows: GetLocaleInfoEx (LOCALE_SDECIMAL, LOCALE_STHOUSAND, LOCALE_SGROUPING)
//   - Linux (X11/Wayland): not implemented; ui resolves via LC_NUMERIC and CLDR
//   - Android: DecimalFormatSymbols (Locale.Category.FORMAT)
//   - iOS: CFLocale / CFNumberFormatter
//   - Web: Intl.NumberFormat.formatToParts(1234.5) decimal and group parts
type LocaleNumberPreferences interface {
	NumberPreferences() NumberPreferences
}

// ParseWindowsGrouping parses a Win32 LOCALE_SGROUPING string ("0", "3;0",
// "3;2;0", "3;2") into a NumberGrouping. Invalid, empty, or over-long
// specifications return NumberGroupingUnset so callers fall back to CLDR.
func ParseWindowsGrouping(s string) NumberGrouping {
	s = strings.TrimSpace(s)
	if s == "" {
		return NumberGrouping{}
	}
	if s == "0" {
		return NumberGrouping{Kind: NumberGroupingDisabled}
	}
	var out NumberGrouping
	out.Kind = NumberGroupingPattern
	parts := strings.Split(s, ";")
	for i, p := range parts {
		if len(p) != 1 || p[0] < '0' || p[0] > '9' {
			return NumberGrouping{}
		}
		if p[0] == '0' {
			if i == 0 || i != len(parts)-1 {
				return NumberGrouping{}
			}
			out.RepeatLast = true
			return out
		}
		if int(out.Count) >= len(out.Sizes) {
			return NumberGrouping{}
		}
		out.Sizes[out.Count] = p[0] - '0'
		out.Count++
	}
	return out
}

// HourCycleFromPattern identifies the hour field in a native time pattern.
// Quoted literals are ignored. The ICU h11/h24 forms map to 12/24 hours.
func HourCycleFromPattern(pattern string) uint8 {
	quoted := false
	for i := range len(pattern) {
		if pattern[i] == '\'' {
			quoted = !quoted
		} else if !quoted {
			switch pattern[i] {
			case 'h', 'K':
				return 12
			case 'H', 'k':
				return 24
			}
		}
	}
	return 0
}

// WebsiteData is optionally implemented by a Platform whose web views keep
// website data in a shared persistent store.
type WebsiteData interface {
	// ClearWebsiteData removes all website data (cookies, storage, caches)
	// from the default store and calls done on the UI thread.
	ClearWebsiteData(done func(error))
}

// ClipboardFormat is a set of clipboard representations. The values match
// ui.DataFormat.
type ClipboardFormat uint16

const (
	ClipboardText ClipboardFormat = 1 << iota
	ClipboardImage
	ClipboardHTML
	ClipboardURLs
	ClipboardFiles
	ClipboardCustom
)

// ClipboardData is clipboard content crossing the platform boundary (ADR-024, ADR-083).
// Empty fields are not offered when writing and were not present when
// reading, except when HasText explicitly marks empty text presence (D4470).
type ClipboardData struct {
	Text string
	// HasText reports explicit text presence, including empty text (D4470).
	HasText bool
	HTML    string
	// Image is written: a PNG the ui encodes off the UI thread.
	Image PendingImage
	// ImageBytes is read: the image as the clipboard holds it, encoded as
	// ImageType ("image/png", "image/tiff", "image/bmp" or "image/jpeg").
	// The ui decodes it.
	ImageBytes []byte
	ImageType  string
	URLs       []string
	Files      []string
	Custom     map[string][]byte
	// Sensitive is written: it asks clipboard history, cloud sync and
	// clipboard managers to skip the content.
	//
	// Honest platform tiering (D2927, D4471, D4473 #RICH-2):
	//   - Native desktop/mobile and Headless backends forward Sensitive to the OS/mem store.
	//   - Web treats Sensitive as a best-effort hint (W3C Async Clipboard API has no standard
	//     concealed-data flag) while preserving Sensitive: true in Go local clipboard state.
	//   - Plain-text fallback platforms that do not implement platform.Clipboard reject
	//     Sensitive payloads with ErrUnsupported without invoking WriteClipboard.
	Sensitive bool
}

// Clipboard is optionally implemented by a Platform that exchanges more
// than text. A write or clear rejected before replacing the selection keeps
// the previous selection and ownership.
//
// Platform protocol semantics vs. Go interface capabilities (D4471):
//   - macOS, Windows, X11, and Headless commit synchronously; ClearClipboard
//     leaves HasText == false.
//   - Linux Wayland's underlying wl_data_device.set_selection is arbitrated by
//     the compositor; in this stage Wayland still integrates through synchronous
//     Clipboard and does not implement AsyncClipboard.
//   - Web executes writes and clears asynchronously via navigator.clipboard
//     (ClearClipboard clears local ownership/formats and overwrites the system
//     clipboard with writeText("")); Web and Headless async test mode implement
//     AsyncClipboard.
//
// When the application quits, an image still encoding is waited for, at
// most ClipboardQuitWait: on macOS and Windows to put it on the clipboard,
// which outlives the process; on X11 and Wayland only to answer requests
// waiting for it.
type Clipboard interface {
	// ClipboardFormats reports which formats the clipboard holds without
	// reading the content.
	ClipboardFormats() ClipboardFormat
	// WriteClipboardText replaces the clipboard with one text representation,
	// even when text is empty.
	WriteClipboardText(text string) error
	// WriteClipboardData replaces the clipboard before it returns on synchronous
	// backends (or queues the write on AsyncClipboard backends): from then on
	// every paste gets d. Text is written at once. d.Image may still be encoding:
	// a request for it waits (macOS, Windows) or is answered when encoding ends
	// (X11). When encoding ends macOS puts the PNG on the clipboard; Windows
	// keeps it for later requests and quit, since setting it would notify
	// clipboard listeners again. Once d has been replaced, the image is only
	// given to the requests waiting for it, and canceled when none is. On Windows
	// it fails while another program keeps the clipboard open.
	WriteClipboardData(d ClipboardData) error
	// ReadClipboardData requests the representations in want during the call
	// and calls done on the UI thread after it returns. A backend may finish
	// reading in the background.
	ReadClipboardData(want ClipboardFormat, done func(ClipboardData, error))
	// ClearClipboard empties the clipboard, whoever wrote its content. On
	// Windows it fails while another program keeps the clipboard open.
	// On Wayland it requires keyboard focus and a fresh input serial.
	ClearClipboard() error
	// OwnsClipboard reports whether the clipboard still holds what this
	// application last wrote. It does not read the content.
	OwnsClipboard() bool
}

// ClipboardWriteKind identifies whether an asynchronous clipboard settlement
// came from a write or a clear operation.
type ClipboardWriteKind uint8

const (
	ClipboardWriteSet ClipboardWriteKind = iota
	ClipboardWriteClear
)

// ClipboardWriteResult reports the terminal outcome of an asynchronous
// clipboard write or clear after the backend has settled ownership/formats.
type ClipboardWriteResult struct {
	Kind    ClipboardWriteKind
	Formats ClipboardFormat
	Err     error
}

// AsyncClipboard is optionally implemented by platforms whose clipboard writes
// and clears complete asynchronously after WriteClipboard*/ClearClipboard
// return nil (first phase: Web; Headless async simulation in tests).
type AsyncClipboard interface {
	SetClipboardWriteHandler(fn func(ClipboardWriteResult))
}

// ClipboardWatcher is optionally implemented by platforms that can notify
// when external clipboard changes occur.
type ClipboardWatcher interface {
	WatchClipboard(changed func())
}

// ClipboardQuitWait is how long quitting waits for a clipboard image that
// is still encoding.
const ClipboardQuitWait = 10 * time.Second

// PendingImage is a clipboard image the ui encodes as PNG off the UI
// thread. Its methods are safe from any goroutine.
type PendingImage interface {
	// Done is closed when encoding ends or is canceled.
	Done() <-chan struct{}
	// PNG waits for Done and returns the encoded image, nil when encoding
	// was canceled.
	PNG() []byte
	// Image returns the image being encoded. Its pixels do not change, so
	// the platform may read them from any goroutine to build the bitmap
	// formats of its own clipboard (Windows CF_DIBV5).
	Image() image.Image
	// Cancel stops encoding unless it has ended. The platform calls it
	// when the image is replaced and no request is waiting for it.
	Cancel()
}

// AppHandler receives application events on the UI thread.
type AppHandler interface {
	// QuitRequested reports that the user asked the application to quit
	// (macOS: Cmd-Q, the Dock's Quit, a quit Apple event). The platform
	// does not quit by itself; the handler calls Quit to accept.
	QuitRequested()
	// Terminate reports that the system ends the application (macOS:
	// logout, restart or shutdown; Linux: SIGTERM). The handler finishes
	// its work and calls Quit before returning; on macOS the process
	// exits when Terminate returns.
	Terminate()
	// Reopen reports that the user opened the running application again
	// (macOS: clicked its Dock icon); hasVisibleWindows is the system's
	// view. It returns false to let the system apply its default behavior.
	Reopen(hasVisibleWindows bool) bool
	// TrayAvailableChanged reports that TraySupport.TrayAvailable changed
	// (a tray host appeared or went away).
	TrayAvailableChanged(available bool)
}

// WindowKind describes the semantic role of a native window (ADR-069).
// Platforms without multi-window role distinctions (Android, iOS, Web) treat
// all kinds as regular windows.
type WindowKind uint8

const (
	WindowKindRegular WindowKind = iota
	WindowKindDialog
	WindowKindUtility
)

// WindowModality describes which other windows are blocked while a window is
// visible (ADR-069).
type WindowModality uint8

const (
	WindowModalityNone WindowModality = iota
	WindowModalityWindow
	WindowModalityApplication
)

// WindowOptions are the initial window parameters in logical pixels.
type WindowOptions struct {
	Title               string
	Width, Height       float32
	MinWidth, MinHeight float32
	MaxWidth, MaxHeight float32
	Resizable           bool
	Hidden              bool // create the window without showing it; Activate shows it
	NoMenuBar           bool // omit the native menu bar on this Windows window
	State               WindowState
	Placement           string

	Parent Window         // optional owning window (nil for top-level windows)
	Kind   WindowKind     // semantic role (default WindowKindRegular)
	Modal  WindowModality // cross-window modality (default WindowModalityNone)

	TitleBar             TitleBarStyle
	TitleBarHeight       TitleBarHeightOption
	TitleBarCustomHeight float32
	PlaceWindowControls  bool
	Appearance           WindowAppearance
}

// OpenOptions configure OpenFiles.
type OpenOptions struct {
	Title           string
	Multiple        bool
	Directories     bool
	AllowedSuffixes []string // e.g. ".log"; empty allows all files
	Appearance      WindowAppearance
	Parent          Window // optional owning window for sheet/owner attachment
}

// SaveOptions configure SaveFile.
type SaveOptions struct {
	Title           string
	Name            string   // proposed file name
	Directory       string   // initial directory; empty: the platform's choice
	AllowedSuffixes []string // e.g. ".csv"; empty allows any name
	Appearance      WindowAppearance
	Parent          Window // optional owning window for sheet/owner attachment
}

// ApplicationMenuHost is optionally implemented by a Platform whose native
// menu bar uses a dedicated application menu and standard Edit/Window/Help menu
// roles assembled by ui (such as macOS).
type ApplicationMenuHost interface {
	HasApplicationMenu() bool
}

// MenuRole identifies a standard top-level menu in a native menu bar.
type MenuRole uint8

const (
	MenuRoleNone MenuRole = iota
	MenuRoleEdit
	MenuRoleWindow
	MenuRoleHelp
	MenuRoleApplication // macOS application menu (assembled by ui)
)

// Menu is one top-level menu.
type Menu struct {
	Title string
	Items []MenuItem
	Role  MenuRole
}

// MenuItemKind distinguishes ordinary, checkable and radio menu items.
type MenuItemKind uint8

const (
	MenuItemNormal MenuItemKind = iota
	MenuItemCheckbox
	MenuItemRadio
)

// MenuItemRole selects a standard command or application menu role for a menu
// bar item. On macOS, standard roles without custom IDs wire directly to the
// AppKit responder chain or standard menus.
type MenuItemRole uint8

const (
	MenuItemRoleNone MenuItemRole = iota
	MenuItemRoleAbout
	MenuItemRoleSettings
	MenuItemRoleServices
	MenuItemRoleHide
	MenuItemRoleHideOthers
	MenuItemRoleShowAll
	MenuItemRoleQuit
	MenuItemRoleUndo
	MenuItemRoleRedo
	MenuItemRoleCut
	MenuItemRoleCopy
	MenuItemRolePaste
	MenuItemRoleSelectAll
	MenuItemRoleMinimize
	MenuItemRoleZoom
	MenuItemRoleCloseWindow
	MenuItemRoleBringAllToFront
	MenuItemRoleFullScreen
)

// MenuItem is an entry of a Menu. Menu bars and tray menus use Key, KeyLabel,
// Kind, Disabled, Checked and Items. The UI limits menu bar submenus to one
// level.
type MenuItem struct {
	ID        string
	Title     string
	Key       string // native key equivalent in ui keymap syntax, e.g. "mod-n" (macOS, Linux dbusmenu)
	KeyLabel  string // shortcut text for display, e.g. "Ctrl+N" (Windows)
	Role      MenuItemRole
	Kind      MenuItemKind
	Separator bool
	Disabled  bool       // cannot be chosen or opened
	Checked   bool       // shows a check mark or radio mark
	Items     []MenuItem // a submenu instead of an action
}

// TraySupport is implemented by a Platform that can show status items
// (macOS menu bar extras, Windows notification area icons, Linux
// StatusNotifierItems).
type TraySupport interface {
	// NewTray adds a status item showing spec; h receives its events on
	// the UI thread. Where status items need a host (Linux), it succeeds
	// without one and shows the item once a host appears.
	NewTray(spec TraySpec, h TrayHandler) (Tray, error)
	// TrayAvailable reports whether a tray host shows status items now.
	// Changes are reported through AppHandler.TrayAvailableChanged.
	TrayAvailable() bool
}

// TraySpec describes a status item.
type TraySpec struct {
	Icon     Image
	Template bool   // a template image tinted to the menu bar (macOS) or taskbar (Windows)
	Title    string // macOS: text beside the icon
	Tooltip  string
	// Menu items report their ID through TrayHandler.MenuSelected; IDs are
	// unique across submenus.
	Menu []MenuItem
	// Activate makes the primary click call TrayHandler.Activated (best
	// effort, depending on the tray host) instead of opening Menu, which
	// the secondary click then opens.
	Activate bool
}

// Tray is a status item.
type Tray interface {
	// Update replaces what the status item shows.
	Update(spec TraySpec)
	// Close removes the status item; no handler method is called afterwards.
	Close()
}

// TrayHandler receives status item events on the UI thread.
type TrayHandler interface {
	// Activated reports the primary click (TraySpec.Activate).
	Activated()
	// MenuSelected reports the chosen menu item.
	MenuSelected(id string)
}

// SurfaceKind identifies the native object a GPU surface is created from.
type SurfaceKind uint8

const (
	SurfaceNone SurfaceKind = iota
	SurfaceMetalLayer
	SurfaceXlib
	SurfaceWin32
	SurfaceWayland
	SurfaceCanvas
)

// PresentationFrame registers per-commit presentation state immediately before
// the WSI present. Its BeforePresent method may be called on the render thread.
type PresentationFrame interface {
	BeforePresent()
}

// PresentationFeedback reports when the compositor showed a submitted frame
// (ADR-080). Platforms deliver it on the UI thread through
// PresentationHandler in default builds as well as ambi_metrics builds so the
// frame scheduler can track presentation latency and backlog recovery.
//
// Per platform (ADR-080 section 7):
//   - macOS: the AmbiMetalLayer drawable's addPresentedHandler:
//     presentedTime, converted to Go's monotonic clock; a presentedTime of 0
//     means the drawable was never shown and reports Discarded.
//   - Linux Wayland: wp_presentation_feedback presented (timestamp and
//     refresh) or discarded.
//   - Windows, Linux X11: no feedback; Binder is nil (wgpu exposes neither
//     DXGI frame statistics nor the X11 Present completion events).
//   - iOS: the macOS contract once the platform layer exists.
//   - Android: Choreographer FrameTimeline / surface transaction callbacks
//     once the platform layer exists.
//   - Web: unsupported; requestAnimationFrame and the WebGPU canvas report
//     no presentation time, so Binder is nil.
type PresentationFeedback struct {
	// FrameID matches the submission ID passed to
	// PresentationBinder.PrepareAcquire.
	FrameID uint64
	// PresentedAt is when the frame reached the screen, in Go's monotonic
	// time.Time domain. Zero when the frame was discarded or the platform
	// could not report or convert the time (unknown).
	PresentedAt time.Time
	// RefreshInterval is the display refresh period reported alongside this
	// feedback when available, or zero when unknown.
	RefreshInterval time.Duration
	// Discarded reports that the compositor dropped the frame instead of
	// showing it. An unknown time leaves Discarded false.
	Discarded bool
}

// PresentationBinder binds a monotonic UI submission ID immediately before GPU
// surface acquisition so the platform layer can correlate asynchronous hardware
// presentation callbacks back to the originating UI submission.
//
// Implementations must be safe to call from the GPU render thread when a
// threaded render executor is active, and when CompletePresent runs on the UI
// thread for a failed submission.
type PresentationBinder interface {
	// PrepareAcquire pre-binds submitID for the immediately following acquire
	// (e.g., nextDrawable / currentTexture) call on the render thread. Passing
	// submitID == 0 clears any unconsumed binding.
	PrepareAcquire(submitID uint64)
	// CancelAcquire releases any pending binding or unpresented hardware
	// callback slot associated with submitID (for example when acquisition
	// skips/fails, rendering aborts before Present, or CompletePresent(false)
	// finishes). It must only cancel state belonging to submitID and never clear
	// a binding installed by a newer submission.
	CancelAcquire(submitID uint64)
}

// PresentationHandler is optionally implemented by Handler values to receive
// asynchronous presentation feedback on the UI main thread.
type PresentationHandler interface {
	Presented(feedback PresentationFeedback)
}

// SurfaceTarget carries the native handles needed to create a GPU surface.
type SurfaceTarget struct {
	Kind                           SurfaceKind
	MetalLayer                     uintptr // CAMetalLayer*
	XDisplay                       uintptr // Display*
	XWindow                        uint64  // Window
	Win32Instance                  uintptr // HINSTANCE of the module that registered the window class
	Win32Window                    uintptr // HWND
	WaylandDisplay, WaylandSurface uintptr // wl_display* and wl_surface*
	// CanvasID identifies a browser OffscreenCanvas registered with the Web GPU
	// executor when Kind is SurfaceCanvas. Valid values are 1..(1<<53)-1; 0 is
	// invalid.
	CanvasID uint64
	// Presentation registers per-commit feedback immediately before the WSI present.
	Presentation PresentationFrame
	// Binder pre-binds the UI frame generation ID immediately before GPU surface
	// acquisition. Concrete implementations must be comparable pointer types so
	// SurfaceTarget remains comparable with ==.
	Binder PresentationBinder
}

// Window is one native window.
type Window interface {
	Target() SurfaceTarget
	// Size returns the content size in logical pixels and the scale factor
	// (physical pixels per logical pixel).
	Size() (width, height, scale float32)
	SetTitle(title string)
	// RequestFrame asks for one Handler.Frame call at the next display
	// refresh. Repeated calls before that frame are coalesced.
	RequestFrame()
	SetCursor(c Cursor)
	// SetTextInput declares the focused self-drawn text field (nil when none)
	// so the platform can position the IME candidate window, update secure
	// keyboard input and notify assistive technologies. Implementations must
	// copy all needed fields by value before returning and never retain ti.
	// Transitioning Session (including nil, Session == 0, or Secure) retires
	// or cancels any previous native composition silently without committing.
	SetTextInput(ti *TextInput)
	// SetKeyCapture asks for every key press to reach Handler.Key while on,
	// including those the platform would handle itself (macOS menu key
	// equivalents), for recording shortcuts. Keys the system keeps
	// (switching applications or input sources) still do not arrive.
	SetKeyCapture(on bool)
	// PublishesAccessibility reports whether SetAccessibility publishes to
	// an accessibility bridge; when false the ui runtime builds no
	// accessibility tree and does not call it.
	PublishesAccessibility() bool
	// SetAccessibility publishes the presented semantic tree. Published
	// trees are read-only, and a tree shares the nodes of the subtrees that
	// did not change with the previous one: a node published again (same
	// pointer) has the same content and descendants. Node IDs are unique
	// in a tree. Platforms without an accessibility bridge ignore it.
	SetAccessibility(root *AXNode)
	// SyncHosts synchronizes the native host views for the current frame.
	SyncHosts(specs []HostSpec)
	// HostCommand sends an imperative command (such as WebViewCommand) to
	// the native host with the given ID.
	HostCommand(id string, cmd any) error
	// HostSnapshot returns the latest snapshot for the native host.
	// A zero value means no snapshot is available.
	HostSnapshot(id string) HostImage
	// Activate shows the window if it is hidden, restores it if it is
	// minimized, brings it to the front and gives it keyboard focus
	// (window managers may only flash it). It cancels a Hide that has not
	// completed yet.
	Activate()
	// Hide hides the window without closing it; Activate shows it again.
	// Handler.VisibilityChanged(false) reports when the window is hidden,
	// which may be later (macOS leaves full screen first) or never (when
	// Activate comes first). Hide is also a visibility IME retirement barrier:
	// while hidden, active IME routing is stopped and any ongoing composition
	// is retired per backend visibility rules until the window becomes visible
	// and focused again (D4679).
	Hide()
	// Minimize asks the window system to minimize a visible window.
	Minimize()
	// ToggleMaximize asks the window system to maximize or restore a visible,
	// resizable window. On macOS this is zoom.
	ToggleMaximize()
	// Close destroys the window; Handler.Closed is called once.
	Close()
}

// AnnounceResult reports how an imperative accessibility announcement was handled.
type AnnounceResult uint8

const (
	// AnnounceNoListener reports that no active assistive technology is listening;
	// the call skipped allocation-free.
	AnnounceNoListener AnnounceResult = iota
	// AnnounceUnsupported reports that the platform backend lacks an announcement
	// transport (native API or AccessKit fallback slot).
	AnnounceUnsupported
	// AnnounceDelivered reports that the announcement was dispatched or queued for
	// delivery through the platform backend.
	AnnounceDelivered
)

// Announcer is optionally implemented by a Window that supports imperative
// accessibility announcements without mutating the semantic tree.
type Announcer interface {
	Announce(message string, assertive bool) AnnounceResult
}

// ModalWindow is optionally implemented by a Window that participates in
// native cross-window modality (for example Win32 EnableWindow on blocked
// ancestors and native attention feedback when a blocked window is clicked).
// Platforms without multi-window modality (Android, iOS, Web) omit it.
// Implementations MUST be idempotent and roll back their local dedup state if
// an outbound callback panics before side effects complete so core's retry
// reliably replays all unfinished effects.
type ModalWindow interface {
	// SetModalBlocked updates whether native input to this window is blocked
	// by an active modal child window or owned file panel.
	SetModalBlocked(blocked bool)
	// ModalAttention signals the user (such as a system beep or window flash)
	// when a primary click hits a modal-blocked window.
	ModalAttention()
}

// ModalBlockScope classifies why core has marked a window modal-blocked.
// Backends whose native sheet host participates in window-server key routing
// or sheet queuing (such as AppKit) consume this authoritative 4-state scope
// instead of guessing blocker causes from local state.
type ModalBlockScope uint8

const (
	// ModalBlockNone (00): window is not modal-blocked.
	ModalBlockNone ModalBlockScope = iota
	// ModalBlockDirectSheetHost (01): every active blocker of this window is
	// anchored exclusively at the window itself (its own file panel) or within
	// a contiguous direct native-sheet modal child chain attached to this window.
	// Native key routing may allow the host to forward key focus to an actively
	// attached direct native sheet; queued native sheets are NOT externally blocked.
	ModalBlockDirectSheetHost
	// ModalBlockDescendantNonSheet (10): no application-modal window or unowned
	// file panel blocks this window, and at least one blocker is a non-sheet
	// descendant modal or descendant file panel (for example A->P->M(Sheet) on A,
	// P->U(Utility, WindowModal) on P, or R->{M(Sheet), P->fp(P)} on R).
	// Native key routing MUST refuse key/main; queued native sheets on this
	// window are NOT blocked by app-level external modality.
	ModalBlockDescendantNonSheet
	// ModalBlockAppExternal (11): blocked by an active application-modal window
	// outside this window's subtree or an unowned file panel.
	// Native key routing MUST refuse key/main, queued native sheets MUST stay
	// queued until core leaves AppExternal, and floating utility panels MUST
	// temporarily demote window level to stay beneath the blocker.
	ModalBlockAppExternal
)

// ModalBlockScopeWindow is optionally implemented by a ModalWindow to receive
// core's authoritative 4-state blocker classification in a single outbound call.
// When implemented, core calls SetModalBlockScope in place of SetModalBlocked.
// Implementations (including ModalWindow.SetModalBlocked) MUST be idempotent and
// roll back their local dedup state if an outbound callback panics before side
// effects complete so core's retry reliably replays all unfinished effects.
type ModalBlockScopeWindow interface {
	SetModalBlockScope(scope ModalBlockScope)
}

// NonActivatingShowWindow is optionally implemented by a Window that can reveal
// a hidden window without taking keyboard focus (used when restoring a parent
// subtree so only the final focus target is activated once without flicker).
// Backends that omit this interface degrade to Activate() followed by final
// target Activate().
type NonActivatingShowWindow interface {
	ShowWithoutActivating()
}

// HostSupport is optionally implemented by a Window that reports whether a
// given native host kind is available at runtime.
type HostSupport interface {
	SupportsHost(kind HostKind) bool
}

// HostCompositing is optionally implemented by a Window whose hosts render
// offscreen and composite into ambi's scene as textures rather than native
// overlay child views.
//
// Composited hosts have no airspace: overlays, rounded clips, opacity, and
// motion compose naturally while the host remains in HostLive mode.
type HostCompositing interface {
	HostIsComposited(kind HostKind) bool
}

// HostIMEKind classifies an IME event forwarded from ui to a composited host.
type HostIMEKind uint8

const (
	// HostIMECommit delivers committed text (IME commit or plain text input).
	HostIMECommit HostIMEKind = iota + 1
	// HostIMEPreedit updates the active IME composition; empty Text ends it.
	HostIMEPreedit
)

// HostIMEEvent carries committed text or IME composition state forwarded from
// ui's text input pipeline into a composited host.
//
// Forwarding boundary (D4676): HostIMEEvent is outbound-only to an embedded
// host view and may only be dispatched synchronously inside a callback stack
// whose inbound IME Session has already been verified; it must never introduce
// sessionless inbound side effects across asynchronous or focus-change paths.
type HostIMEEvent struct {
	Kind  HostIMEKind
	Text  string
	Caret int // byte offset into Text for HostIMEPreedit
}

// HostInputForwarder is optionally implemented by a Window with composited
// hosts so ui can route hit-tested pointer, scroll, keyboard, and IME events
// (in host-local logical coordinates) into the host.
type HostInputForwarder interface {
	HostPointer(id string, ev PointerEvent) bool // local coordinates relative to host content box
	HostScroll(id string, ev ScrollEvent) bool   // local coordinates relative to host content box
	HostKey(id string, ev KeyEvent) bool
	HostIME(id string, ev HostIMEEvent) bool
}

// NativeMenuBarWindow is optionally implemented by windows that can
// present the menus from Platform.SetMenus in a native menu bar.
type NativeMenuBarWindow interface {
	// HasNativeMenuBar reports whether this window uses native presentation
	// for those menus, regardless of the current menu contents.
	HasNativeMenuBar() bool
}

// HostFrameSync lets a native platform update existing hosts before the GPU
// renders. The returned completion function, if non-nil, is called once
// with whether the frame was presented.
type HostFrameSync interface {
	BeginHostFrame([]HostSpec) func(presented bool)
}

// InlinePresentationRequirement is optionally implemented by a Platform or
// Window that requires synchronous UI-thread presentation (for example,
// macOS hostTransactions using presentsWithTransaction inside a main-thread
// CATransaction).
type InlinePresentationRequirement interface {
	RequiresInlinePresentation() bool
}

// PresentationController is an optional Window capability that separates
// UI-thread preparation and completion of per-frame presentation state from
// render-thread WSI presentation.
//
// PreparePresent and CompletePresent run on the UI thread; the returned
// PresentationFrame (if non-nil) is passed to the render thread so
// BeforePresent runs immediately before the WSI present. When a window
// implements PresentationController, its SurfaceTarget.Presentation is nil
// so presentation hooks are always driven per frame.
type PresentationController interface {
	PreparePresent() PresentationFrame
	CompletePresent(frame PresentationFrame, presented bool)
}

// DeferredDestroy is an optional Window capability that keeps native window
// handles (NSWindow/CAMetalLayer, HWND, X11 Window, wl_surface) alive past
// Handler.Closed until the GPU surface is released on the render thread.
//
// HoldDestroy must be called on the UI thread before final destruction
// (typically inside Handler.Closed). When native destruction cannot be
// deferred (e.g. external WM_DESTROY, DestroyNotify, or already destroyed),
// HoldDestroy returns nil and the caller must perform a bounded synchronous
// stop before returning. Otherwise the returned release function may be called
// from any goroutine once native handles are no longer referenced; repeated
// calls to release are no-ops.
type DeferredDestroy interface {
	HoldDestroy() (release func())
}

// ShutdownSafety is an optional Platform capability used to notify a platform
// that a render thread or GPU surface timed out during shutdown or fallback
// and was abandoned, so the platform must keep underlying shared native
// connections and helper owner windows alive across Platform.Run teardown.
type ShutdownSafety interface {
	MarkRenderThreadAbandoned()
}

// ShutdownCoordinator is an optional Platform capability that coordinates
// application shutdown with native teardown.
//
// SetShutdownHook registers a callback run once on the UI thread after the
// native event loop stops and before platform teardown discards the Post queue
// or releases native connections.
//
// FlushPendingDestroys synchronously finalizes closed windows whose
// DeferredDestroy holds have already been released, or schedules reclamation
// when called inside an active native event-loop callback.
type ShutdownCoordinator interface {
	SetShutdownHook(fn func())
	FlushPendingDestroys()
}

// FatalMessageBox is optionally implemented by a Platform that can show a
// native error dialog without using the GPU (for example when GPU
// initialization fails or the graphics device is unrecoverably lost). Desktop
// implementations block until dismissed; Web notifies the main thread to mount
// a static accessible DOM error page, returns immediately, and lets the worker
// exit cleanly.
//
// Tier-1 cross-platform contract (ADR-056 §4.3, §7; ADR-084 / D4320):
//   - macOS: NSAlert (critical style) via runModal on the main thread.
//   - Windows: MessageBoxW with MB_OK|MB_ICONERROR|MB_SETFOREGROUND.
//   - Linux (X11/Wayland): zenity --error or kdialog --error (KDE prefers
//     kdialog; other sessions prefer zenity) with a bounded subprocess timeout,
//     falling back to stderr when headless or unavailable.
//   - Android: native AlertDialog (interface contract).
//   - iOS: UIAlertController (interface contract).
//   - Web: notify the main thread to mount a static accessible DOM error page
//     replacing the canvas (never window.alert), return immediately, and let
//     the worker exit cleanly.
//
// Platforms not implementing FatalMessageBox degrade to OnError / stderr.
type FatalMessageBox interface {
	// ShowFatalMessage presents the fatal error without using the GPU. Desktop
	// implementations block until the user dismisses the box; Web posts the
	// static accessible DOM error page request to the main thread and returns
	// immediately so the worker can exit cleanly.
	ShowFatalMessage(title, message string)
}

// OffThreadSurfaceOwner is an optional Window capability notified when GPU
// presentation owns the drawable size from a dedicated render thread rather than
// the UI thread.
type OffThreadSurfaceOwner interface {
	SetOffThreadSurface(active bool)
}

// CompositionController is optionally implemented by platform.Window
// implementations whose native IME can synchronously flush and commit active
// composition for an explicit non-zero session (Darwin and Win32 only;
// Wayland, X11, and Web intentionally omit it). Calling with session == 0 or a
// session that does not match the current active IME session must be a no-op
// (D4676).
type CompositionController interface {
	CommitComposition(session uint64)
}

// NativeSignal is a cross-thread wakeup signal whose WaitOnUIThread method
// pumps only platform-required synchronous inter-thread messages (such as
// Win32 QS_SENDMESSAGE) without dispatching queued input, user events, or
// paint messages.
type NativeSignal interface {
	Signal()
	Reset()
	WaitOnUIThread(timeout time.Duration) bool
	Close()
}

// SignalFactory is an optional Platform capability that constructs a
// NativeSignal tied to the platform's UI-thread waiting rules.
type SignalFactory interface {
	NewSignal() (NativeSignal, error)
}

// VisibleArea is optionally implemented by a Window that knows which part
// of its content is on screen.
type VisibleArea interface {
	// VisibleRect returns the part of the content area inside the usable
	// area of the window's screen (without menu bar and Dock), in logical
	// pixels and content coordinates (origin at the top left). ok is false
	// when it is not known.
	VisibleRect() (x, y, w, h float32, ok bool)
}

// Occlusion is optionally implemented by a Window that knows whether its
// contents are being presented. It calls Handler.Frame unrequested when
// the window may have become visible again.
type Occlusion interface {
	Occluded() bool
}

// BufferSizer reports a protocol-defined drawable size in physical pixels.
// Wayland rounds logical sizes with the compositor's integer scale numerator.
type BufferSizer interface {
	BufferSize() (width, height int)
}

// FrameInfo describes the display refresh a Handler.Frame call is for.
type FrameInfo struct {
	// Target is when the frame is expected to reach the screen; zero when
	// not known. Platforms keep a window's targets from decreasing and as
	// close to the display time as they can (an estimate is fine).
	Target time.Time
	// Signal is when the platform refresh signal for this callback occurred;
	// zero when unknown.
	Signal time.Time
	// Interval is the refresh interval of the window's display; zero when
	// not known.
	Interval time.Duration
	// ResetPrediction discards the previous target before applying this
	// frame's Target. A zero Target then leaves the frame clock unpredicted.
	ResetPrediction bool
	// ContentLost reports that the platform may have discarded the window's
	// contents, as with an X11 Expose event.
	ContentLost bool
	// SyncResize reports that this frame is delivered inside a platform
	// modal live-resize loop (macOS inLiveResize, Windows inSizeMove) and
	// the threaded executor should prioritize it and wait up to one display
	// refresh interval. Wayland and X11 always leave this false.
	SyncResize bool
}

// PreeditClauseStyle classifies a styled segment inside an active IME composition.
type PreeditClauseStyle uint8

const (
	PreeditClauseRaw PreeditClauseStyle = iota
	PreeditClauseConverted
	PreeditClauseSelected
)

// PreeditClause describes one styled UTF-8 byte range [Start, End) relative to
// PreeditEvent.Text.
type PreeditClause struct {
	Start int // UTF-8 byte offset relative to PreeditEvent.Text
	End   int
	Style PreeditClauseStyle
}

// PreeditEvent updates or clears (when Text == "") the active IME composition
// for a non-zero Session (D4676). HasSelection == false hides the caret (e.g.
// Wayland cursor_begin=cursor_end=-1). HasReplaceRange marks an explicit
// reconversion replacement range on initial entry from non-composing state.
type PreeditEvent struct {
	Session         uint64
	Text            string
	SelStart        int
	SelEnd          int
	HasSelection    bool
	HasReplaceRange bool
	ReplaceStart    int
	ReplaceEnd      int
	Clauses         []PreeditClause // nil when platform provides no clause styling
}

// IMECommitEvent atomically finalizes any active composition for a non-zero
// Session, optionally deletes surrounding bytes or replaces an explicit
// committed range, inserts committed Text, and optionally starts an immediate
// follow-up composition (Wayland done, Windows WM_IME_COMPOSITION
// GCS_RESULTSTR|GCS_COMPSTR). When HasNextPreedit is true, Session must be
// non-zero and NextPreedit.Session must equal Session (D4676).
type IMECommitEvent struct {
	Session         uint64
	FromComposition bool
	DeleteBefore    int
	DeleteAfter     int
	HasReplaceRange bool
	ReplaceStart    int
	ReplaceEnd      int
	Text            string
	HasNextPreedit  bool
	NextPreedit     PreeditEvent
}

// IMESelectEvent requests selecting committed UTF-8 byte range [Start, End)
// within an explicit non-zero IME Session (D4676).
type IMESelectEvent struct {
	Session uint64
	Start   int
	End     int
}

// IMEBatchOpKind classifies one atomic step inside IMEBatchEditEvent.
type IMEBatchOpKind uint8

const (
	IMEBatchOpPreedit IMEBatchOpKind = iota + 1
	IMEBatchOpCommit
	IMEBatchOpSelect
)

// IMEBatchOp is one step of an atomic IMEBatchEditEvent.
type IMEBatchOp struct {
	Kind    IMEBatchOpKind
	Preedit PreeditEvent
	Commit  IMECommitEvent
	Select  IMESelectEvent
}

// IMEBatchEditEvent groups multiple IME edit operations that must be validated
// and applied atomically for one non-zero Session (D4676). Any step whose
// session is zero or mismatches Session, or any unknown Kind, rejects the
// entire batch with zero partial effects.
type IMEBatchEditEvent struct {
	Session uint64
	Ops     []IMEBatchOp
}

// IMESessionEditHandler is optionally implemented by Handler values to accept
// session-scoped selection and atomic batch edits (e.g. mobile IMEs, D4676).
type IMESessionEditHandler interface {
	IMESelect(ev IMESelectEvent)
	IMEBatchEdit(ev IMEBatchEditEvent)
}

// Handler receives window events on the UI thread.
type Handler interface {
	// Frame is called after RequestFrame at display refresh time. Platforms
	// may also call it unrequested when the window's contents may have been
	// lost (ContentLost) or, for an Occlusion window, when it may be visible
	// again. Handlers should re-present their current frame if needed.
	// Target and Interval can be zero when the platform cannot predict the
	// display time (for example for frames delivered inside a resize).
	Frame(info FrameInfo)
	// Resized reports a new logical size or scale factor.
	Resized(width, height, scale float32)
	// StateChanged reports that the window's presentation state may have changed.
	StateChanged()
	// Moved reports that the window moved to a different position or display.
	Moved()
	// TitleBarChanged reports that the title bar area, control placement,
	// drawn controls, control style, maximized state or decoration may have changed.
	TitleBarChanged()
	// WindowRegionAt hit-tests the presented frame for the platform (Win32
	// WM_NCHITTEST and Linux client decorations). Coordinates are logical
	// pixels from the drawable's top left. It is synchronous and may be
	// called reentrantly on the UI thread.
	// It returns WindowRegionClient before the first frame or without a drawn title bar band.
	WindowRegionAt(x, y float32) WindowRegion
	Pointer(e PointerEvent)
	Scroll(e ScrollEvent)
	// Key reports a key press or release; it returns true when consumed.
	Key(e KeyEvent) bool
	// Text reports plain non-composition text input.
	Text(text string)
	// Preedit updates or clears (when e.Text == "") the input method's
	// composition (on-the-spot preedit) in self-drawn fields.
	Preedit(e PreeditEvent)
	// IMECommit atomically finalizes any active composition, optionally deletes
	// surrounding bytes or replaces an explicit committed range, inserts
	// committed text with IMECommit origin, and optionally starts a follow-up
	// composition.
	IMECommit(e IMECommitEvent)
	// ReplaceText replaces the committed text [start, end) (byte offsets) of
	// the focused self-drawn field with text, as typed. Input methods use it
	// to rewrite text they committed before. It is only called without a
	// composition.
	ReplaceText(start, end int, text string)
	// SelectText selects the committed text [start, end) (byte offsets) of
	// the focused self-drawn field, with the caret at end, as an assistive
	// technology sets the selection. It is only called without a composition.
	SelectText(start, end int)
	// TextState returns the focused self-drawn field as an input method sees
	// it; ok is false when there is none.
	TextState() (st TextState, ok bool)
	// TextRect returns the box of the document range [start, end) of
	// TextState on the line where it starts, in logical window coordinates
	// with a top-left origin; with start == end, the caret box there. It is
	// clipped to nothing: the range may lie outside the visible part.
	TextRect(start, end int) (x, y, w, h float32, ok bool)
	// TextIndexAt returns the document offset of TextState nearest to a
	// point in logical window coordinates, or -1 when the point is outside
	// the focused self-drawn field.
	TextIndexAt(x, y float32) int
	FocusChanged(focused bool)
	// VisibilityChanged reports that Hide has hidden the window (false) or
	// that Activate has shown a hidden window again (true).
	VisibilityChanged(visible bool)
	// CloseRequested asks whether the user may close the window.
	CloseRequested() bool
	// Closed is called exactly once when the window goes away, before its
	// native drawable is destroyed, so GPU surfaces created from Target can
	// be released here. Windows implementing DeferredDestroy keep native handles
	// alive until all release functions returned by HoldDestroy are called.
	// No handler method is called afterwards.
	Closed()
	// AXAction reports an accessibility action on a semantic node.
	AXAction(id string, action string)
	// HostEvent reports an asynchronous event (such as WebViewEvent) from
	// the native host with the given ID on the UI thread.
	HostEvent(id string, ev any)
}

// Cursor is a pointer shape. The values match ui.Cursor.
type Cursor uint8

const (
	CursorDefault Cursor = iota
	CursorPointer
	CursorText
	CursorResizeEW
	CursorResizeNS
	CursorGrab
	CursorGrabbing
)

// Modifiers is a bit set of held modifier keys.
type Modifiers uint8

const (
	ModShift Modifiers = 1 << iota
	ModCtrl
	ModAlt
	ModCmd
)

// PointerPhase classifies platform pointer events. Values 1..5 preserve the
// established platform event wire order.
type PointerPhase uint8

const (
	PointerMove PointerPhase = iota + 1
	PointerDown
	PointerUp
	PointerLeave
	// PointerCancel releases active capture without committing a drag,
	// activating its target or delivering a click.
	PointerCancel
)

// PointerType identifies the physical input device kind of a pointer stream.
type PointerType uint8

const (
	PointerMouse PointerType = iota
	PointerTouch
	PointerPen
)

// PointerButton identifies the transitioning button for PointerDown, PointerUp,
// or a single-button PointerCancel, or PointerButtonNone when an event has no
// single transitioning button (such as PointerMove, PointerLeave, or a
// whole-stream PointerCancel).
type PointerButton uint8

const (
	PointerButtonNone PointerButton = iota
	PointerButtonPrimary
	PointerButtonSecondary
	PointerButtonMiddle
	PointerButtonBack
	PointerButtonForward
)

// PointerButtonCount is the number of concrete buttons in PointerButton.
const PointerButtonCount = int(PointerButtonForward)

// PointerButtons is the bitmask of currently held pointer buttons.
type PointerButtons uint8

const (
	PointerButtonsNone      PointerButtons = 0
	PointerButtonsPrimary   PointerButtons = 1 << (PointerButtonPrimary - 1)
	PointerButtonsSecondary PointerButtons = 1 << (PointerButtonSecondary - 1)
	PointerButtonsMiddle    PointerButtons = 1 << (PointerButtonMiddle - 1)
	PointerButtonsBack      PointerButtons = 1 << (PointerButtonBack - 1)
	PointerButtonsForward   PointerButtons = 1 << (PointerButtonForward - 1)
)

// Mask returns the single-button bit in PointerButtons for b and whether b is a
// concrete button (PointerButtonPrimary..PointerButtonForward).
func (b PointerButton) Mask() (PointerButtons, bool) {
	if b < PointerButtonPrimary || b > PointerButtonForward {
		return 0, false
	}
	return 1 << (b - PointerButtonPrimary), true
}

// Index returns the zero-based array index in [0, PointerButtonCount) for b and
// whether b is a concrete button.
func (b PointerButton) Index() (int, bool) {
	if b < PointerButtonPrimary || b > PointerButtonForward {
		return -1, false
	}
	return int(b - PointerButtonPrimary), true
}

// Has reports whether m contains the concrete button b.
func (m PointerButtons) Has(b PointerButton) bool {
	bit, ok := b.Mask()
	return ok && m&bit != 0
}

// PointerEvent is in logical pixels relative to the content's top-left.
type PointerEvent struct {
	Phase         PointerPhase
	Type          PointerType
	Primary       bool
	Button        PointerButton
	Buttons       PointerButtons
	Eraser        bool // true while a pen eraser/inverted tip is active
	PointerID     int
	X, Y          float32
	Clicks        int
	Mods          Modifiers
	Pressure      float32   // normalized [0, 1]; 0 when unavailable
	TiltX, TiltY  float32   // [-90, 90] degrees; 0 when unavailable
	Twist         float32   // [0, 360) degrees; 0 when unavailable
	ContactWidth  float32   // logical pixels; 0 when unavailable
	ContactHeight float32   // logical pixels; 0 when unavailable
	Time          time.Time // native event time; zero when unknown (see MeasureInputTime)
}

// ScrollEvent deltas are in logical pixels; positive DY scrolls content up
// (reveals content further down). A pinch (Pinch) carries no deltas and
// Magnify is its scale step (0.1 grows by 10%).
type ScrollEvent struct {
	X, Y    float32
	DX, DY  float32
	Precise bool // from a trackpad-like device, not merely smooth deltas (ui.WheelEvent.Precise)
	Mods    Modifiers
	Phase   ScrollPhase
	Pinch   bool
	Magnify float32
	Time    time.Time // native event time; zero when unknown (see MeasureInputTime)
}

// ScrollPhase places a scroll or pinch event within a trackpad gesture.
// Mouse wheels have no phases.
type ScrollPhase uint8

const (
	ScrollNoPhase     ScrollPhase = iota // not part of a gesture (mouse wheel)
	ScrollBegin                          // fingers started the gesture; may carry deltas
	ScrollUpdate                         // the gesture moved
	ScrollEnd                            // fingers lifted or the gesture was cancelled
	ScrollMomentum                       // inertial scrolling after the fingers lifted
	ScrollMomentumEnd                    // inertial scrolling stopped
)

// EditCommand identifies a platform text-editing command delivered alongside
// a key event (for example Cocoa doCommandBySelector: Emacs bindings) without
// overloading physical shortcut chords.
type EditCommand uint8

const (
	EditCommandNone EditCommand = iota
	EditCommandParagraphStart
	EditCommandParagraphStartSelect
	EditCommandParagraphEnd
	EditCommandParagraphEndSelect
	EditCommandKillToParagraphEnd
	EditCommandYank
	EditCommandTranspose
	EditCommandOpenLine
	EditCommandCenterSelection
	EditCommandPageUpMove
	EditCommandPageUpSelect
	EditCommandPageDownMove
	EditCommandPageDownSelect
)

// KeyEvent uses normalized key names: "a".."z", "0".."9", punctuation as the
// unshifted character, and "enter", "escape", "tab", "backspace", "delete",
// "insert", "space", "left", "right", "up", "down", "home", "end", "pageup",
// "pagedown", "menu", "f1".."f12" (ui.KeyName). macOS also reports modifier
// keys pressed alone ("shift", "ctrl", "alt", "cmd", "capslock", "fn").
// Windows reports an isolated Alt gesture in windows without a native menu
// bar as a non-repeat "alt" press with no modifiers.
// Text is the layout character string, even for shortcuts. TextInputCandidate
// reports whether an unhandled press can deliver that string via Handler.Text.
// Input methods may also commit text independently of key events.
type KeyEvent struct {
	Down               bool
	Key                string
	Text               string
	Mods               Modifiers
	Repeat             bool
	TextInputCandidate bool
	Time               time.Time // native event time; zero when unknown (see MeasureInputTime)
	Command            EditCommand
}

// TextInputFocusHandler checks the focused accessibility target by semantic ID.
// Retained strictly for existing D4640 accessibility bridges; IME backends do
// not consult it (D4676).
type TextInputFocusHandler interface {
	TextInputFocused(id string) bool
}

// TextInputSessionReader provides pure, session-scoped read queries for an
// active IME session. Implementations must return (zero, false) or -1 when
// session == 0 or does not match the currently focused IME session (D4676).
type TextInputSessionReader interface {
	TextStateFor(session uint64) (st TextState, ok bool)
	TextRectFor(session uint64, start, end int) (x, y, w, h float32, ok bool)
	TextIndexAtFor(session uint64, x, y float32) int
}

// TextInputSessionRangeReader optionally provides first-visual-interval range
// geometry for session-scoped IME queries (D4676).
type TextInputSessionRangeReader interface {
	TextRectRangeFor(session uint64, start, end int) (box Rect, first, last int, ok bool)
}

// TextChangeCause classifies why the focused field's committed document or
// selection changed before the latest SetTextInput synchronization.
type TextChangeCause uint8

const (
	TextChangeNone TextChangeCause = iota
	TextChangeIME
	TextChangeExternal
)

// TextRectRangeHandler also reports the UTF-8 byte range covered by TextRect's
// first visual interval, which may end before a line break or a bidi gap.
type TextRectRangeHandler interface {
	TextRectRange(start, end int) (box Rect, first, last int, ok bool)
}

// TextInput describes the focused self-drawn text field for SetTextInput.
// Platforms must copy all needed fields by value before SetTextInput returns.
type TextInput struct {
	// ID is the optional accessibility semantic identifier. It does not
	// participate in IME session equality (D4676).
	ID         string
	X, Y, W, H float32 // logical rect of the field's text area
	Text       string
	// CaretX, CaretY, CaretH give the caret (logical window coordinates) for
	// placing IME candidate windows; CaretH is 0 when unknown and the
	// field's rect is used instead.
	CaretX, CaretY, CaretH float32
	// Multiline reports whether the field accepts newlines. Within a single
	// non-zero Session, Multiline is immutable (D4679): switching between
	// single-line and multi-line inputs must allocate a new non-zero Session
	// (backends such as Web treat an unlawful in-place Multiline flip only as
	// a defensive silent-rebuild fallback).
	Multiline bool
	// Secure marks a single-line password field. ActiveIMESession returns 0
	// for Secure fields so Wayland, X11, Win32, and Web keep the input method
	// disabled (keys bypass XIM/IMM32/TextBridge). On macOS (ADR-022 §3.2
	// exception, D4679), a Secure field remains Drawn so HIToolbox secure
	// keyboard input and Roman dead-key layouts still work, while input
	// sources are restricted to Roman locales, switching Secure discards any
	// active marked text, and attributedSubstringForProposedRange returns nil.
	Secure bool
	// SelStart and SelEnd give the selection byte offsets into Text
	// (SelStart <= SelEnd; equal for a caret) so accessibility sees changes.
	SelStart, SelEnd int
	// Selecting is set while the pointer pressed in the field is still
	// held, extending its selection by characters: like NSTextView's
	// stillSelecting, the platform tells assistive technologies about the
	// selection once it is released, not at every character dragged over.
	// A held double or triple press, extending it by words or paragraphs,
	// leaves it unset: each one is told as it is selected, as NSTextView
	// does.
	Selecting bool
	// Session is a process-wide monotonic non-zero IME session token (D4676).
	// Zero strictly means no active IME session (never falls back to ID).
	// Callers and backends derive the active non-secure IME session via
	// ActiveIMESession (returning 0 for nil, Secure:true, or Session==0; see
	// Secure for the macOS ADR-022 §3.2 Roman dead-key exception).
	// Authorities must fail closed rather than wrap past math.MaxUint64.
	Session uint64
	// TextRev increments only when committed text changes (selection-only
	// updates leave TextRev unchanged).
	TextRev uint64
	// ChangeCause classifies the origin of the latest committed document or
	// selection update (IME vs external change).
	ChangeCause TextChangeCause
}

// TextState is a self-drawn field's document as an input method sees it:
// the committed text with the composition in place of the selection.
// Offsets are byte offsets into Text on character boundaries. Without a
// composition MarkStart and MarkEnd are -1; with one, the selection may lie
// inside or outside the marked range (e.g. Android setComposingRegion).
type TextState struct {
	Text               string
	SelStart, SelEnd   int
	MarkStart, MarkEnd int
	// SelectionReversed applies to every selection (both non-composing and
	// composing, D4676): when true, the logical caret is at SelStart and the
	// anchor is at SelEnd; otherwise the caret is at SelEnd and the anchor is
	// at SelStart (and during composition, committed selection uses
	// TextInput.SelStart / TextInput.SelEnd accordingly).
	SelectionReversed bool
}

// TextLinesHandler optionally describes the focused self-drawn field to
// assistive technology. The platform calls it on the UI thread when it needs
// a text update. An empty ID requests the focused field. A provider returns
// false for fields it does not publish.
type TextLinesHandler interface {
	TextLines(id string) (AccessibleText, bool)
}

// UnfocusedTextLinesHandler optionally describes a field in the published
// tree without a selection or character geometry. The bridge supplies the
// previous snapshot for this node so the provider can reuse its line source.
// Like TextLines, this query runs on the UI thread.
type UnfocusedTextLinesHandler interface {
	UnfocusedTextLines(id string, previous UnfocusedText) (UnfocusedText, bool)
}

// UnfocusedText describes a committed document's text and lexical lines.
// A password provider only supplies its grapheme count in MaskedLength.
type UnfocusedText struct {
	Text         string
	Source       *TextLineSource
	Layout       any // provider-owned identity for reusing the line source
	MaskedLength int
}

// AccessibleText describes one field. A focused field supplies the same
// document as TextState.Text and directed UTF-8 byte offsets in Anchor and
// Caret. Both offsets are -1 when a provider supplies text without a selection.
// Selecting has the same meaning as TextInput.Selecting.
type AccessibleText struct {
	ID, Text      string
	Anchor, Caret int
	Selecting     bool
	Lines         []TextLine // used when Source is nil
	Source        *TextLineSource
}

// TextLineSource provides indexed, read-only visual lines on the UI thread.
// Its identity is stable while the published layout and text are unchanged.
// At and every slice it returns must remain valid for the snapshot's lifetime.
type TextLineSource struct {
	Count int
	At    func(index int) TextLine
}

// LineCount returns the number of visual lines.
func (t AccessibleText) LineCount() int {
	if t.Source != nil {
		return t.Source.Count
	}
	return len(t.Lines)
}

// Line returns the visual line at index.
func (t AccessibleText) Line(index int) TextLine {
	if t.Source != nil {
		return t.Source.At(index)
	}
	return t.Lines[index]
}

// TextLine describes a visual line. Start and End are UTF-8 byte offsets
// in AccessibleText.Text, including a trailing hard line break. The line box
// uses logical coordinates with a top-left origin, in the space of the
// field's AXNode bounds: window coordinates, or the content of the nearest
// scroll container (see AXNode). The slices are read-only.
type TextLine struct {
	// ID identifies the hard line for the lifetime of this field. Wrapped
	// visual lines share it and have consecutive zero-based WrapIndex values.
	// A provider without stable IDs leaves both fields zero.
	ID                  uint64
	WrapIndex           int
	Start, End          int
	X, Y, Width, Height float32
	RightToLeft         bool
	// Clusters contains the UTF-8 byte length of each grapheme, in logical
	// text order. WordStarts contains indices into Clusters.
	Clusters, WordStarts []int
	// ClusterX and ClusterWidth describe each grapheme in the line box's
	// coordinates. They are nil for lines outside the field's visible area.
	ClusterX, ClusterWidth []float32
}

// AXTextTargetHandler optionally validates a focused offset-based text write
// (ReplaceText or SelectText) after it has been posted back to the UI thread.
// The target must still be the focused editable self-drawn field and it must
// not be composing. Whole-value writes via AXValueHandler do not require focus
// and are not gated by AXTextTarget.
type AXTextTargetHandler interface {
	AXTextTarget(id string) bool
}

// AXValueHandler optionally sets a semantic node's whole value. Values include
// plain text, editable combobox text, date/color values, and the decimal
// representation of numeric controls. AXSetValue applies to any non-Secure
// writable node advertising "set_value" without requiring focus; it rejects
// only Secure fields (defense in depth) and a focused target currently in IME
// composition (MarkStart >= 0).
type AXValueHandler interface {
	AXSetValue(id, value string)
}

// AXNode is the accessibility projection of one semantic node. Bounds are in
// logical coordinates with a top-left origin, relative to the content of the
// nearest ancestor that is a Scroller: window coordinates when there is none
// (ADR-096).
type AXNode struct {
	ID         string
	Role       string // button, checkbox, textfield, statictext, list, row, group, scrollarea, window
	Label      string
	Value      string
	ValueText  string   // optional localized value for accessibility
	Min, Max   *float64 // a range control's: Value is then a number; nil when unknown
	X, Y, W, H float32
	// Scroller marks a scroll container whose descendants are in its
	// content space; ShiftX and ShiftY map that space to the node's own
	// (the negated, zoomed scroll offset), and are zero for other nodes.
	// The node's bounds are in its parent's space and do not move with the
	// shift.
	ShiftX, ShiftY float32
	Scroller       bool
	Checked        int8 // -1 not checkable, 0 unchecked, 1 checked, 2 mixed
	// Disabled reports the combined physical OR semantic disabled state.
	// Focus eligibility is signaled solely by Actions containing "focus";
	// semantically disabled nodes may remain focusable while physical
	// disabled nodes omit "focus".
	Disabled bool
	ReadOnly bool
	Focused  bool
	Selected bool
	Secure   bool // password field (role textfield); Value and ValueText are empty
	// Description is help text (macOS AXHelp); Modal marks a dialog's
	// modal scope.
	Description string
	Modal       bool
	Busy        bool
	// Placeholder is a text field's hint; Required marks a form control
	// that needs a value.
	Placeholder   string
	Required      bool
	Invalid       bool
	Orientation   string // "horizontal", "vertical", or "" when unset
	SortDirection string // "ascending", "descending", or "" when unsorted
	// Editable marks a combobox the user types in (a Combobox, not a
	// Select); Multiline a textfield that edits lines (a TextArea).
	Editable                bool
	Multiline               bool
	HighlightableSuggestion bool   // Native selection requests highlight this option.
	Live                    string // "off", "polite", "assertive", or "" when unset.
	LiveAtomic              bool   // Announce the entire live region when changed.
	// ActiveDescendantID identifies the highlighted option of an editable
	// field with open suggestions, or the active row of a focused selectable
	// collection (List, Tree, or Table rows). The target can live in an
	// anchored layer or among the collection's realized children.
	ActiveDescendantID string
	// LabelledByIDs and DescribedByIDs carry exported semantic IDs (explicit or
	// process-local anonymous AX aliases) naming or describing this node.
	LabelledByIDs  []string
	DescribedByIDs []string
	// LabelFromRelation and DescFromRelation report whether Label or Description
	// was derived one-hop from LabelledByIDs or DescribedByIDs rather than an
	// explicit scalar or intrinsic text fallback.
	LabelFromRelation bool
	DescFromRelation  bool
	// Expanded is a tree item's or disclosure's state (nil: neither);
	// Level a tree item's depth from 1 (0: none); Index a row's position
	// from 0 or a menu radio item's position in its group, and Count a
	// collection's items or a menu radio group's size (nil when absent).
	Expanded     *bool
	HasPopup     string // "menu", "listbox" or "dialog"; empty when absent
	Level        int
	Index, Count *int
	// GridView distinguishes a virtualized collection grid and its cells
	// from a data grid with the same semantic roles.
	GridView                                     bool
	Multiselectable                              bool
	RowCount, ColumnCount, RowIndex, ColumnIndex *int
	// Actions are "press", "focus", "toggle", "set_value", "expand",
	// "collapse", "increment" and "decrement".
	Actions  []string
	Children []*AXNode
}

// HostKind identifies a kind of native host view.
type HostKind uint8

const (
	HostWebView HostKind = iota + 1
)

// HostMode is the display mode of a native host for the current frame.
type HostMode uint8

const (
	HostLive HostMode = iota + 1
	HostSnapshot
	HostHidden
)

// HostSpec describes one native host for the current frame. Rects are in
// logical pixels; the platform rounds them to device pixels.
type HostSpec struct {
	ID           string   // stable, unique per window
	Kind         HostKind // HostWebView, ...
	Rect         Rect     // full bounds of the node
	Clip         Rect     // visible part after ancestor clips; empty = not visible
	Mode         HostMode // HostLive, HostSnapshot, HostHidden
	Order        int      // paint order among hosts, back to front
	Focus        bool     // the ui focus is on this host
	Disabled     bool     // prevent native hit testing and focus
	WindowHidden bool     // suspend a composited host without changing its layout mode
	// Occlude is, for HostSnapshot, the bounding box (window coordinates)
	// of the visible part that something self-drawn covers. A platform
	// needs a snapshot of Clip ∩ Occlude only. Empty in other modes.
	Occlude Rect
	Config  any // kind-specific creation options (e.g. WebViewConfig)

	// Cutout is, for HostLive, a part of Clip (window coordinates) where
	// the GPU draws over the host (a WebView dialog card). The platform
	// masks it out at once without a snapshot, and the host takes no
	// pointer input or focus while it is set. CutoutRadius rounds the
	// hole's corners. A platform that cannot mask hides the host instead.
	Cutout       Rect
	CutoutRadius float32
}

// Visible reports whether a composited host should render its content.
func (s HostSpec) Visible() bool {
	return !s.WindowHidden && s.Mode != HostHidden && !s.Rect.Empty()
}

// HostImage is a snapshot of a native host. Region is relative to the
// host's Rect origin, in logical pixels. Pixels fills exactly that region.
type HostImage struct {
	Pixels Image
	Region Rect
}

// HostCapture is the optional asynchronous screenshot path for the visible
// native portion of a host. The callback receives owned pixels on the UI
// thread, or a zero HostImage if the host cannot be captured.
type HostCapture interface {
	CaptureHost(id string, done func(HostImage))
}

// HostNavigationPolicy lets a Handler check the actual URL before WebKit
// navigates. Without it only valid HTTP and HTTPS URLs are allowed.
type HostNavigationPolicy interface {
	HostAllowNavigation(id, url string) bool
}

func DefaultWebNavigation(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" &&
		(strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https"))
}

// WebViewConfig holds creation-time options for a HostWebView.
// Changing it destroys and recreates the native web view.
type WebViewConfig struct {
	Script string // user script injected at document start in the page world
	// Ephemeral gives each instance a new in-memory store. It never writes
	// website data to disk and is discarded when the instance is destroyed.
	// The zero value (or a nil HostSpec.Config) uses the default persistent store.
	Ephemeral bool
}

// WebViewCommandKind classifies commands sent to a HostWebView via Window.HostCommand.
type WebViewCommandKind uint8

const (
	WebViewCmdNavigate WebViewCommandKind = iota + 1
	WebViewCmdBack
	// WebViewCmdReload reloads the current page. After WebViewEventTerminated
	// it loads the last Navigate URL instead if that load had not committed
	// or failed, including the first load of a new instance.
	WebViewCmdReload
	WebViewCmdEval
	WebViewCmdPostMessage
	WebViewCmdClose
	// WebViewCmdReply completes a WebViewEventDialog or
	// WebViewEventFileChooser request. Unknown request IDs (already
	// completed or cancelled) are ignored.
	WebViewCmdReply
	// WebViewCmdOptionSelect answers a pending WebViewEventOptionMenu request
	// identified by ReqID. OK selects and activates item Index; !OK closes the
	// option menu without changing the page's selection.
	WebViewCmdOptionSelect
	// WebViewCmdContextAction answers a pending WebViewEventContextMenu request
	// identified by ReqID. OK activates backend Action; !OK dismisses the menu.
	WebViewCmdContextAction
)

// WebViewCommand is a command for a HostWebView.
type WebViewCommand struct {
	Kind  WebViewCommandKind
	URL   string // WebViewCmdNavigate
	JS    string // WebViewCmdEval
	Data  string // WebViewCmdPostMessage
	ReqID uint64 // WebViewCmdEval (ui-assigned) or WebViewCmdReply/OptionSelect/ContextAction (platform-assigned) request ID

	// WebViewCmdReply: OK accepts a dialog (alert: close, confirm: true,
	// prompt: Text); !OK cancels it (prompt: null). Paths are the chosen
	// files; none cancels a file chooser.
	// WebViewCmdOptionSelect: OK selects item Index; !OK dismisses.
	// WebViewCmdContextAction: OK triggers Action; !OK dismisses.
	OK     bool
	Text   string
	Paths  []string
	Index  int
	Action uint32
}

// WebViewEventKind classifies events reported by a HostWebView via Handler.HostEvent.
type WebViewEventKind uint8

const (
	WebViewEventLoad WebViewEventKind = iota + 1
	WebViewEventNavigate
	WebViewEventTitle
	WebViewEventMessage
	WebViewEventFocusIn
	WebViewEventFocusOut
	WebViewEventEval
	// WebViewEventSnapshot reports that HostSnapshot has a new image; the
	// ui repaints so the GPU draws it.
	WebViewEventSnapshot
	WebViewEventLoadStart
	// WebViewEventTerminated reports that the web content process ended
	// (crash, resource limit or unresponsive page). The page stays blank
	// until the ui reloads or navigates; the platform does not reload.
	// The platform cancels its pending requests before reporting it.
	WebViewEventTerminated
	// WebViewEventDialog is a JavaScript alert, confirm or prompt. The page
	// script is blocked until the ui sends WebViewCmdReply with ReqID; the
	// platform cancels pending requests when the host is destroyed or its
	// process ends. While a dialog is pending, snapshots fail.
	WebViewEventDialog
	// WebViewEventFileChooser is an <input type=file> request, answered
	// like WebViewEventDialog with WebViewCmdReply Paths.
	WebViewEventFileChooser
	// WebViewEventNewWindow reports a link or window.open (with a user
	// gesture) targeting a new window. The platform opens nothing.
	WebViewEventNewWindow
	// WebViewEventFrame reports that a composited host has a new rendered
	// frame ready in HostSnapshot; ui schedules a frame to composite it.
	WebViewEventFrame
	// WebViewEventCursor reports the pointer cursor shape requested by a
	// composited host's page content.
	WebViewEventCursor
	// WebViewEventTextInput reports editable focus and caret geometry changes
	// inside a composited host so ui can drive Window.SetTextInput.
	WebViewEventTextInput
	// WebViewEventOptionMenu reports a page <select> option menu request from
	// a composited host, answered with WebViewCmdOptionSelect.
	WebViewEventOptionMenu
	// WebViewEventContextMenu reports a page context menu request from a
	// composited host, answered with WebViewCmdContextAction.
	WebViewEventContextMenu
)

// WebViewDialogKind is the kind of a WebViewEventDialog.
type WebViewDialogKind uint8

const (
	WebViewDialogAlert WebViewDialogKind = iota + 1
	WebViewDialogConfirm
	WebViewDialogPrompt
)

// WebViewTextInput describes the editable state of a composited WebView's
// focused page input in host-local logical coordinates.
type WebViewTextInput struct {
	Active    bool
	Caret     Rect // host-local logical coordinates relative to the host content box
	Multiline bool
	Secure    bool
}

// WebViewOptionItem describes one entry in a page <select> option menu.
type WebViewOptionItem struct {
	Label    string
	Group    bool // optgroup header (non-selectable)
	Disabled bool
	Selected bool
}

// WebViewOptionMenu carries a page <select> option menu request in host-local
// logical coordinates.
type WebViewOptionMenu struct {
	Anchor Rect
	Items  []WebViewOptionItem
}

// WebViewContextMenuItem describes one entry in a page context menu.
type WebViewContextMenuItem struct {
	Action    uint32 // backend action identifier
	Label     string
	Disabled  bool
	Checked   bool
	Separator bool
	Submenu   []WebViewContextMenuItem
}

// WebViewContextMenu carries a page context menu request in host-local
// logical coordinates.
type WebViewContextMenu struct {
	X, Y  float32
	Items []WebViewContextMenuItem
}

// WebViewEvent is reported by a HostWebView through Handler.HostEvent.
type WebViewEvent struct {
	Kind   WebViewEventKind
	URL    string // WebViewEventLoad, WebViewEventNavigate
	Title  string // WebViewEventTitle
	Data   string // WebViewEventMessage, WebViewEventDialog message
	Origin string // WebViewEventMessage, WebViewEventDialog security origin (e.g. "https://example.com")
	Delta  int    // WebViewEventFocusOut: +1 next focusable, -1 previous, 0 blur
	ReqID  uint64 // WebViewEventEval, WebViewEventDialog, WebViewEventFileChooser, WebViewEventOptionMenu, WebViewEventContextMenu request ID
	Result string // WebViewEventEval result
	Err    error  // WebViewEventLoad or WebViewEventEval error

	// WebViewEventDialog: Dialog is its kind, Default the prompt's default
	// text and MainFrame whether the main frame opened it.
	Dialog    WebViewDialogKind
	Default   string
	MainFrame bool
	// WebViewEventFileChooser options.
	Multiple, Directories bool

	// WebViewEventCursor: requested cursor shape.
	Cursor Cursor
	// WebViewEventTextInput: page editable focus and local caret rect.
	TextInput WebViewTextInput
	// WebViewEventOptionMenu: page <select> popup items and local anchor.
	OptionMenu *WebViewOptionMenu
	// WebViewEventContextMenu: page context menu items and local position.
	ContextMenu *WebViewContextMenu
}

// AppIdentity identifies the application to the host operating system.
type AppIdentity struct {
	ID      string
	Name    string
	Version string
}

// ActivationKind identifies why the application was launched or reactivated.
type ActivationKind uint8

const (
	ActivationLaunch ActivationKind = iota
	ActivationReopen
	ActivationFiles
	ActivationURL
	ActivationNotification
	ActivationShortcut
	ActivationSecondInstance
)

// ActivationPayload carries an inbound activation event from the host OS or a
// secondary instance.
type ActivationPayload struct {
	Kind              ActivationKind
	HasVisibleWindows bool
	Paths             []string
	URL               string
	NotificationID    string
	ActionID          string
	InputText         string
	Dismissed         bool
	ShortcutID        string
	Arguments         []string
	WorkingDirectory  string
	ActivationToken   string
}

// IdentityPlatform is optionally implemented by a Platform that registers an
// explicit application identity with the host OS. SetIdentity is called on the
// UI thread before creating windows (and before Run when supported).
type IdentityPlatform interface {
	SetIdentity(id AppIdentity)
}

// ActivationPlatform is optionally implemented by a Platform that delivers
// inbound URL, file, or activation events on the UI thread.
type ActivationPlatform interface {
	SetActivationHandler(fn func(ActivationPayload))
}

// ActivationTokenConsumer is optionally implemented by a Platform (Wayland)
// that applies an externally supplied activation token to the next window
// activation.
type ActivationTokenConsumer interface {
	OfferActivationToken(token string)
}

// NotificationUrgency controls notification prominence on platforms that distinguish priority.
type NotificationUrgency uint8

const (
	NotificationUrgencyLow NotificationUrgency = iota
	NotificationUrgencyNormal
	NotificationUrgencyCritical
)

// NotificationPresentation controls foreground alert presentation behavior.
type NotificationPresentation uint8

const (
	NotificationPresentationDefault NotificationPresentation = iota
	NotificationPresentationBanner
	NotificationPresentationSilent
)

// NotificationAction describes an interactive button or reply field on a notification.
type NotificationAction struct {
	ID                   string
	Label                string
	TextInputPlaceholder string
	Destructive          bool
}

// NotificationSpec carries a system notification request across the platform boundary.
type NotificationSpec struct {
	ID           string
	Title        string
	Body         string
	Subtitle     string
	Group        string
	Urgency      NotificationUrgency
	Presentation NotificationPresentation
	Silent       bool
	Sound        string
	Actions      []NotificationAction
	IconPNG      []byte
}

// NotificationCapabilities describes what native system notification features
// are available in the current environment.
type NotificationCapabilities struct {
	Supported       bool
	RequiresPackage bool
	Actions         bool
	TextInput       bool
	Sound           bool
	Urgency         bool
	MaxActions      int
}

// PermissionKind identifies an OS permission managed through PermissionPlatform.
type PermissionKind uint8

const (
	PermissionNotifications PermissionKind = iota
)

// PermissionStatus describes the authorization state of a PermissionKind.
type PermissionStatus uint8

const (
	PermissionUnknown PermissionStatus = iota
	PermissionNotDetermined
	PermissionGranted
	PermissionDenied
	PermissionUnsupported
)

// NotificationPlatform is optionally implemented by platforms that support native
// desktop notifications.
type NotificationPlatform interface {
	NotificationCapabilities() NotificationCapabilities
	SendNotification(ctx context.Context, spec NotificationSpec, done func(error))
	DismissNotification(id string) error
	DismissAllNotifications() error
}

// PermissionPlatform is optionally implemented by platforms that expose permission
// status queries, interactive requests, or OS settings links.
type PermissionPlatform interface {
	PermissionStatus(ctx context.Context, kind PermissionKind, done func(PermissionStatus, error))
	RequestPermission(ctx context.Context, kind PermissionKind, done func(PermissionStatus, error))
	OpenPermissionSettings(kind PermissionKind) error
}

// Launcher is optionally implemented by platforms that open external URLs and
// local files with the host operating system's default handlers (ADR-083).
type Launcher interface {
	OpenURL(ctx context.Context, url string, from Window, done func(error))
	OpenFile(ctx context.Context, path string, from Window, done func(error))
}

// DragOperation is a bitmask of OS drag-and-drop operations matching ui.DropOperation.
type DragOperation uint8

const (
	DragNone DragOperation = 0
	DragCopy DragOperation = 1 << iota
	DragMove
	DragLink
)

// ExternalDragKind distinguishes hover, leave, and drop callbacks for external drags.
type ExternalDragKind uint8

const (
	ExternalDragMove ExternalDragKind = iota
	ExternalDragLeave
	ExternalDragDrop
)

// ExternalDragEvent describes an OS drag hovering over, leaving, or dropping onto a window.
type ExternalDragEvent struct {
	Kind        ExternalDragKind
	X, Y        float32
	Formats     ClipboardFormat
	Allowed     DragOperation
	AllowedSet  bool          // true when platform explicitly supplied Allowed (e.g. Wayland v3 source_actions(0) => DragNone; D4661)
	ConfirmedOp DragOperation // optional single action confirmed by the OS protocol on Drop (e.g. Wayland wl_data_offer.action); narrows core finalOp without polluting Allowed
	Data        ClipboardData // populated on ExternalDragDrop only
	FileHandles []FileHandle  // streaming handles on ExternalDragDrop when available (D4470)
}

// ExternalDragHandler is optionally implemented by Handler to receive external
// drag-and-drop events from the host OS.
type ExternalDragHandler interface {
	ExternalDrag(w Window, e ExternalDragEvent) DragOperation
}

// ExternalDragSource is optionally implemented by platforms that can start
// outbound OS drag-and-drop sessions (ADR-083 stage 3, D4472, D4474, D4661).
//
// Ownership and lifecycle contract:
//   - Returning a non-nil error means the session did not start and done will
//     not run; the caller retains and immediately releases d's resources.
//   - Returning nil hands off an active OS drag session and guarantees done
//     runs at most once while the app remains alive, delivering the chosen
//     operation on the UI thread.
//   - Canceling ctx is a best-effort cancellation request where supported by
//     the OS (macOS AppKit has no programmatic cancel API; Win32 cancels at
//     the next QueryContinueDrag poll; X11/Wayland cancel pre-drop and await
//     post-drop transfers). During window close while the app is still alive,
//     the backend MUST still invoke done(DragNone) once all native callbacks
//     and background writers have stopped reading d, so core can safely
//     release Framework-Owned file handles and PendingImage. During normal app
//     shutdown, core cancels ctx and forcibly releases Framework-Owned
//     resources as a D4474 safety fallback without waiting indefinitely for
//     done; any late done arrival is safely ignored.
//   - Modal-loop backends (e.g. Win32 DoDragDrop) must launch from a top-level
//     posted turn and hold DeferredDestroy on w while the drag loop runs.
type ExternalDragSource interface {
	StartExternalDrag(ctx context.Context, w Window, d ClipboardData, allowed DragOperation, done func(chosen DragOperation)) error
}

// TrayPanelAsyncResize is optionally implemented by a TrayPanel whose display
// server (such as X11 or Wayland) can deliver delayed asynchronous Resized
// configure receipts after SetContentSize/SetContentSizeAt, even when the
// backend also notifies the requested size synchronously.
type TrayPanelAsyncResize interface {
	AsyncResizeReceipts() bool
}

// SingleItemPostQueue is optionally implemented by a Platform whose Post pump
// dequeues and executes one callback at a time rather than draining an entire
// batch before returning, allowing UI-thread queues to rely on strict FIFO
// interleaving across nested message loops.
type SingleItemPostQueue interface {
	SingleItemPostQueue() bool
}
