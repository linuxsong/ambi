// Package darwin implements platform.Platform on macOS (arm64) with AppKit,
// QuartzCore and Foundation through purego and purego/objc, without cgo.
//
// # Threading
//
// The package locks the main goroutine to the main OS thread in init. New,
// Run and every Platform/Window method except Post and Quit must run on that
// thread (they panic otherwise); every Handler method is invoked on it. Run
// blocks in -[NSApplication run]. Post appends to a mutex-protected FIFO and
// signals a CFRunLoopSource on the main run loop (CFRunLoopSourceSignal +
// CFRunLoopWakeUp), a native wakeup that also works inside AppKit's nested
// loops (live resize, menu tracking, modal panels) because the source is
// scheduled in the common modes. Nothing polls or sleeps.
//
// Objective-C classes are registered once per process and every purego
// callback is created once. Objective-C objects never hold Go pointers:
// native ids map to Go objects in main-thread-only maps (accessibility
// records, which assistive technologies may query from other threads, use a
// mutex).
//
// # Windows and frames
//
// Each window has a layer-backed content view whose backing layer is a
// CAMetalLayer (Target returns it as SurfaceMetalLayer). The view is flipped,
// so event and accessibility coordinates are logical pixels from the
// top-left. The layer's contentsScale and drawableSize follow the bounds and
// backing scale; Resized is reported on size and scale changes. RequestFrame
// unpauses the view's display link (-[NSView displayLinkWithTarget:selector:],
// macOS 14+; a one-shot NSTimer otherwise), which pauses again once a Frame
// finishes without a new request. Frames from the display link carry its
// targetTimestamp and refresh interval as FrameInfo (ADR-021); timer and
// resize frames carry none. While the window is not visible
// (hidden; miniaturized, where the display link stops firing; or occluded)
// a request also arms the timer, so the UI can commit frames without
// drawing. An occlusion change can arm this timer for an already pending
// request. Occluded reports the window's occlusion state using the same
// visibility bit as the Metal surface. A visible occlusion change,
// deminiaturization, key focus, app activation or active Space change
// requests a frame so the UI can check whether to replay a stale frame.
// Hidden windows wait for VisibilityChanged instead. These signals do not
// keep the display link or timer running once the frame has been delivered.
// When a resize arrives while a frame is requested
// (including during live resize), Frame runs synchronously right after
// Resized so content tracks the window edge. The view's layer contents
// placement is top-left, so the previous drawable stays anchored there
// until that frame arrives. Window lifetime ends on Close or
// windowWillClose: the display link stops, Handler.Closed runs once, and the
// native objects are released on the next loop turn.
//
// Overlay windows extend the view under a transparent title bar. The
// content layout rectangle supplies the native height, and AppKit still
// draws and handles the standard window buttons. Frame notifications
// reapply a custom or app-placed position after AppKit lays out the title
// bar. Full screen reports an empty band and preserves the last requested
// placement for when the window returns.
//
// # Lifecycle
//
// A user quit (Cmd-Q, the Dock's Quit, a quit Apple event) is always
// cancelled (NSTerminateCancel) so AppKit never calls exit(): it goes to
// AppHandler.QuitRequested, which calls Quit to accept, or without a
// handler stops Run directly. Logout, restart and shutdown are never
// cancelled; AppKit then calls applicationWillTerminate:, where
// AppHandler.Terminate runs before the process exits. AppHandler.Reopen
// answers applicationShouldHandleReopen:hasVisibleWindows:; when it returns
// false, or without a handler, AppKit applies its default.
//
// Hide orders the window out (which also drops it from the Window menu);
// WindowOptions.Hidden creates it without ordering it in. A window in
// native full screen is ordered out only after it has left full screen
// (toggleFullScreen:, then windowDidExitFullScreen:): ordered out there, it
// would leave a black full-screen Space behind. A Hide during a full-screen
// transition waits for its end, and a failed exit drops it. Activate cancels
// such a pending Hide (the window stays out of full screen), deminiaturizes
// the window, orders it front as the key window and activates the
// application. VisibilityChanged reports these Hide and Activate transitions,
// as well as detached native sheets hidden when their parent window closes.
//
// # Tray
//
// NewTray adds an NSStatusItem of variable length to the system status bar
// (TrayAvailable is always true). The icon becomes an NSImage 18 points
// high (width by aspect ratio) with one sRGB NSBitmapImageRep holding all
// pixels of the image, so a 36 px high icon is sharp on Retina displays;
// Template sets the image's template flag. A non-empty Title is shown
// right of the image. Tray menus are NSMenus without auto-enabling: items
// carry their ID as the represented object, Disabled and Checked map to
// enabled and state, Items to submenus, and Key and Role are ignored.
// Without Activate the menu is the status item's menu, which AppKit opens
// on any click. With Activate the button sends its action on left and
// right mouse up: a right click or Control-click on the button attaches the
// menu for one performClick:, which tracks it before returning; anything
// else, including a press without a mouse event on the button
// (accessibility), calls Activated. Update keeps the NSMenu and replaces
// its items, so a menu that is open updates in place. Close cancels menu
// tracking, detaches the target and removes the item; the native objects
// are released after the run loop is back in its default mode.
//
// # Input
//
// Key names follow platform.KeyEvent; letters and punctuation come from the
// active layout without modifiers (charactersByApplyingModifiers:0), falling
// back to the ANSI key position for non-ASCII layouts. flagsChanged reports
// modifier keys as "shift", "ctrl", "alt", "cmd", "fn" and "capslock" (Down
// is the lock state for caps lock). An unconsumed key-down with printable
// text and without Command/Control is also delivered as Handler.Text. Scroll
// deltas are negated AppKit scrollingDelta values (line deltas scaled to
// pixels), so positive DY reveals content further down under either
// scrolling-direction preference.
//
// The standard Edit menu role items (undo, redo, cut, copy, paste, select
// all) reach the content view through the responder chain; while it is
// first responder it reports each as its key chord ("mod-z", "mod-shift-z",
// "mod-x", "mod-c", "mod-v", "mod-a"). Otherwise AppKit would disable the
// items there, and disabled items still swallow their key equivalents.
//
// # Self-drawn fields
//
// The ui edits and draws every text field (ADR-022): the content view
// stays first responder and acts as an NSTextInputClient, implemented in Go
// on top of the Handler's TextState, TextRect and TextIndexAt (UTF-16
// NSRanges converted to byte offsets, input method ranges widened to whole
// code points or, for queries, composed character sequences). The view
// adopts the protocol after its class is registered, adding the methods
// with the protocol's own type encodings. It has an input context only
// while a text field is focused (-[NSApplication updateWindows] refreshes
// AppKit's cached one), so elsewhere input methods stay out as before.
//
// Key-downs go through -[NSTextInputContext handleEvent:], which also runs
// the key bindings; Command chords without a composition skip it. Text
// inserted through the input context (both composition commits and
// non-composition inserts or replacement-range rewrites) arrives as
// Handler.IMECommit with the active Session, while compositions arrive as
// Handler.Preedit. Commands
// (doCommandBySelector:) reach Handler.Key at most once per key-down: as
// typed, except Control chords and commands without a key event, which map
// to the macOS chord with the same meaning (Control-A becomes Command-Left,
// moveWordLeft: Option-Left); complete: (Option-Escape, F5) becomes
// Control-Space, the ui's explicit completion trigger. Modifier changes
// still reach Handler.Key and are also passed to the input method (Shift
// switches Chinese input methods to ASCII).
//
// Input methods drop their composition silently when the view stops
// getting the user's input, so the view commits it atomically via
// Handler.IMECommit and discards the input method's copy when the window
// resigns key, the view resigns first responder or a click is not taken by
// the input method, before the ui hears of it. Moving focus via SetTextInput
// silently discards the input method's copy; explicit synchronous flush uses
// platform.CompositionController.CommitComposition(session).
//
// A Secure field gets what NSSecureTextField gives its field editor,
// following WebKit's password fields: secure keyboard input
// (EnableSecureEventInput, balanced per window) while the content view is
// first responder in the key window with it focused, input sources limited
// to Roman ones (NSAllRomanInputSourcesLocaleIdentifier) on the view's
// input context, and no text for input methods to read back
// (attributedSubstringForProposedRange:actualRange: returns nil); dead keys
// still compose.
//
// # Clipboard
//
// The app implements platform.Clipboard on the general pasteboard. A write
// declares all its types at once (declareTypes:owner:, the owner an
// instance of a private NSObject subclass) and writes text and, for
// Sensitive content, the nspasteboard.org Concealed and Transient markers
// right away. An image still encoding is declared as public.png without
// data: the PNG is written when encoding ends, unless the pasteboard
// changed meanwhile, and pasteboard:provideDataForType: waits for it when
// someone asks first. pasteboardChangedOwner: cancels the encoding after
// another writer. OwnsClipboard compares changeCount with the one recorded
// after the last write; ClipboardFormats reads only the types. Images are
// read as PNG, else TIFF, and are not reported when a file URL is present
// (copied files come with their icon). Before the app exits, an image still
// encoding is waited for at most platform.ClipboardQuitWait and written;
// otherwise the pasteboard is declared again without it, so no promise
// outlives the process. With pasteboard privacy on, AppKit may ask the user
// before a content read and run a nested event loop inside it; posted
// functions and frames wait until the read returns, since reads are made
// from ui callbacks.
//
// # Accessibility
//
// macOS uses the built-in pure-Go NSAccessibility backend by default. It
// projects the semantic tree onto NSAccessibilityElement objects under the
// content view, with frames in screen coordinates (refreshed when the window
// moves or resizes); interactive WebViews stand in for their host nodes.
// PublishesAccessibility stays false until an accessibility client first
// queries the view, when the view notifies the handler and stages the initial
// tree synchronously if outside a frame. Press, toggle and focus requests from
// assistive technologies only enqueue Handler.AXAction through Post.
//
// Setting AMBI_ACCESSKIT=1 opts into the pinned AccessKit library when a
// verified local library is present and the bundle has not disabled it; if the
// library is unavailable or fails to load, the window logs once and falls back
// to built-in NSAccessibility. When active, the AppKit loop publishes later
// updates after the frame handler returns, and the view appends live WebViews
// to the adapter's children and checks them first for hits and focus.
//
// A focusable textfield node that is not Secure is an
// AmbiPlatformAXTextField, which answers NSAccessibility's text attributes
// (value, character count, selection, insertion line, visible range, string
// and attributed string, line and frame of a range, range at a point) so
// VoiceOver reads and navigates it like an NSTextField. The focused Drawn
// field answers from the Handler's TextState, TextRect and TextIndexAt;
// other fields from their published value. Lines are hard lines, and the
// whole text is visible and has one style. As on NSTextView, an editable
// field's value, selected text and selection (AXSelectedTextRange and
// AXSelectedTextRanges) are settable: its element is an
// AmbiPlatformAXEditableTextField, whose setters only enqueue, through
// Post, Handler.ReplaceText or Handler.SelectText, which apply while the
// element is still the focused Drawn field and nothing is being composed.
// A read-only field's class has no setters: AppKit tells other processes
// the attributes whose setters the class implements are settable. The
// element posts AXSelectedTextChanged, with no user info like NSTextView,
// when a TextInput moves the selection; one the pointer is still making
// (TextInput.Selecting) is posted once it is released, and until then the
// element answers the selection it last posted, or the one its field got
// focus with. The content view answers accessibilityFocusedUIElement with
// the focused node's element.
package darwin
