// Package win32 implements platform.Platform on Windows with the Win32 API
// (user32, kernel32, dwmapi, imm32, and shell32 for some desktop integration),
// called through LazyDLL without cgo. New and the windows exist
// only on Windows; the remaining files hold pure helpers that build and
// are tested on every OS. ADR-019 describes the design; this package is
// its phase 1 (windows, input, clipboard, cursors, appearance and the
// application lifecycle) and the file dialogs, trays, menu bars and input methods of
// phase 2. ADR-030 adds Overlay windows: the title bar shares the client
// area, the UI draws the caption buttons, and synchronous hit testing
// preserves native dragging, resizing, and Windows 11 snap layouts.
// Overlay windows use the in-window menu bar instead of an HMENU. A
// standalone Alt press in any window without an HMENU is reported as
// an unmodified "alt" key press.
//
// Threading: Run locks the calling goroutine to its OS thread, which
// becomes the UI thread, and runs a GetMessageW loop. New makes the process
// per-monitor DPI aware (V2). A hidden top-level helper window (not a
// message-only window, which would miss broadcasts) receives the wake and
// frame messages, owns the clipboard and the tray icons and gets
// WM_SETTINGCHANGE, WM_QUERYENDSESSION and WM_ENDSESSION. Post and Quit
// post a message to it, so they also run inside the system's modal loops
// (moving or resizing a window, the window menu, file dialogs, menu
// bars and tray menus); the loop never sleeps to poll.
//
// Frames: a goroutine waits for the next composition of the desktop
// window manager (DwmFlush) after each RequestFrame and posts one frame
// tick; when DwmFlush does not wait, ticks are paced at ~60 Hz on a fixed
// cadence instead. A tick's frames get its time plus ~16.7 ms as their
// FrameInfo Target (ADR-021). Inside the resize loop a requested frame is
// delivered right after Resized, so the content tracks the window edge. The
// window class has no background brush and no CS_HREDRAW/CS_VREDRAW, and
// WM_ERASEBKGND does nothing: until the next frame the previous one stays
// anchored at the top left. Occluded reports minimized and cloaked windows
// (another virtual desktop); restoring and uncloaking (a WinEvent hook on
// the UI thread's windows) request a frame.
//
// Input: coordinates are logical pixels (physical / DPI × 96). Click
// counts are counted with the system's double-click time and rectangle
// (CS_DBLCLKS would stop at double clicks); a press captures the mouse
// until all buttons are up, and Leave comes from TrackMouseEvent. Touch and
// pen input use WM_POINTER* (dynamically probed without EnableMouseInPointer):
// PT_TOUCH and PT_PEN are tracked per contact with unique positive PointerID
// values, normalized pressure (0.5 fallback on active contact without hardware
// pressure), contact geometry, tilt, twist, barrel button, and eraser state,
// while handled messages return 0 and residual client WM_MOUSE* messages
// carrying MI_WP_SIGNATURE are dropped to avoid double delivery. Non-client
// WM_NCPOINTER* messages stay on DefWindowProc so overlay title bars keep
// native drag, resize, and caption buttons. Precision
// touchpad gestures use DirectManipulation (lazily created per window after
// the first frame, including on windows/arm64 via a pure-Go assembly
// trampoline for ZoomToRect): DM_POINTERHITTEST binds PT_TOUCHPAD contacts,
// the frame clock pumps Update while active (stopping on OnInteraction(END)
// or 25 consecutive idle ticks), and deltas become ScrollEvent gestures with
// phases, system inertia (ScrollMomentum / ScrollMomentumEnd), Pinch /
// Magnify zoom, and Precise true unless disabled via
// AMBI_WIN32_DIRECT_MANIPULATION=0. Wheel notches (40 logical pixels per
// 120 units from WM_MOUSEWHEEL / WM_MOUSEHWHEEL) and environments without
// DirectManipulation or a precision touchpad continue to report Precise false
// without phases. Keys are named from the virtual key
// (letters and digits keep their names on any layout) or the unshifted
// character; KeyEvent.Text carries the WM_CHAR characters TranslateMessage
// produced for the key, taken from the queue. AltGr (right Alt plus a
// synthesized left Ctrl) is not reported as Ctrl+Alt. Alt or an unhandled
// F10 activates the window's menu bar if it has one. Other unhandled
// system keys keep their meaning (Alt+F4, Alt+Space).
//
// Input methods (IMM32; the Text Services Framework serves it to its input
// methods): a window has its input context only when it has keyboard focus
// and SetTextInput has a non-password field, so keys elsewhere reach Handler.Key.
// The input method keeps its candidate window, placed under the field's
// caret (CFS_EXCLUDE; Chinese input methods also follow a hidden system
// caret), and IMR_QUERYCHARPOSITION is answered from TextRect for drawn
// multi-line editors. Its composition window is hidden: compositions go to
// Handler.Preedit and results to Handler.IMECommit. A click or a focus loss
// commits the composition (ImmNotifyIME CPS_COMPLETE; the shown text if
// the input method does not at once); another field cancels it.
// Reconversion and document context (IMR_RECONVERTSTRING,
// IMR_DOCUMENTFEED) are not provided.
//
// Lifetime: Close (and an accepted WM_CLOSE) hides the window, calls
// Handler.Closed and only then destroys the window, so a GPU surface
// released in Closed goes away before its HWND. After Quit, Run closes the
// remaining windows the same way. When the session ends, WM_QUERYENDSESSION
// is accepted without asking the application (as on macOS, logout is not a
// quit request) and WM_ENDSESSION calls AppHandler.Terminate and Quit.
//
// Visibility: Hide hides the window and WindowOptions.Hidden creates it
// without showing it; frames are still delivered. Activate shows it,
// restores a minimized window and calls SetForegroundWindow, which Windows
// may turn into a flashing taskbar button.
//
// Appearance: DarkAppearance reads AppsUseLightTheme, which also picks the
// title bar color (DWMWA_USE_IMMERSIVE_DARK_MODE); WM_SETTINGCHANGE with
// "ImmersiveColorSet" updates the title bars and calls the
// WatchAppearance callback. MotionMode reads the "Animation effects"
// setting (SPI_GETCLIENTAREAANIMATION). WM_SETTINGCHANGE with "intl" calls
// the WatchLocale callback (platform.LocaleWatcher).
//
// Clipboard: the helper window owns what the app writes (ADR-024 §5.5).
// Text and the sensitive markers are set at once; an image is declared
// as "PNG" and CF_DIBV5 with delayed rendering, encoded in the background
// and set when a reader asks for it (WM_RENDERFORMAT), which waits for
// encoding if needed. Setting it once encoding ends would notify
// clipboard listeners a second time. Run sets it before destroying the
// helper window. Opening the clipboard
// retries for a moment while answering sent messages, so a reader that
// holds it open while waiting for our image is not blocked. Images are
// read as "PNG", otherwise as the DIB the writer put on the clipboard;
// GDI (gdi32) converts the DIBs that are not 32-bit.
//
// File dialogs and COM: OpenFiles and SaveFile show IFileOpenDialog and
// IFileSaveDialog (UI-thread STA COM initialized on first use via initCOM in
// com_windows.go—shared with WebView2 and DirectManipulation—and balanced on
// Quit), modal to the application's active window. Background WinRT notification
// workers acquire a thread-pinned apartment with paired RoUninitialize via
// acquireWinRTThread. The dialog runs from its own helper message, not from
// Post, and done is called right after it closes, like a posted function;
// one dialog is shown at a time, and a request meanwhile fails. Suffixes
// become one filter ("*.log; *.txt"); the save dialog appends the first
// one to a name without a suffix, asks before replacing a file and creates
// none. Quit closes the dialog, which reports a cancel.
//
// Trays: each tray is a Shell_NotifyIconW icon (NOTIFYICON_VERSION_4) of
// the helper window, drawn at the small icon size of its DPI; a template
// icon is tinted white on a dark taskbar and black on a light one. It is
// added again when Explorer restarts (TaskbarCreated). The primary click
// and Enter call Activated with TraySpec.Activate and open the menu
// otherwise; the secondary click and the menu key open the menu, a popup
// menu built from the spec each time (Key and Role are ignored).
// TrayAvailable is always true. Close and Quit close an open tray menu;
// when Run returns, the remaining icons are removed.
//
// Pointers passed to the system as uintptr move to the heap (call is
// //go:uintptrescapes): window procedures run in Go during GetMessageW,
// modal loops, dialogs and menus, and may move the goroutine stack.
package win32
