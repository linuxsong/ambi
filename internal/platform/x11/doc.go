// Package x11 implements platform.Platform on Linux with Xlib, loaded at run
// time through purego (no cgo, no GTK). The constructor New exists only on
// linux/amd64 and linux/arm64; the remaining files hold pure helpers that build and are
// tested on every OS.
//
// Threading: Run locks the calling goroutine to its OS thread and that thread
// becomes the UI thread. One Xlib connection serves every window, the
// clipboard and XIM; Target exposes it so wgpu can create a Vulkan Xlib
// surface on the same Display. The loop blocks in ppoll(2) on the connection
// and on a self-pipe written by Post and Quit; it never sleeps to poll. The
// one bounded exception: for 250 ms after a Frame the poll timeout is capped
// at 10 ms, because Mesa's WSI threads may read X events off the shared
// socket into Xlib's queue while a present is in flight, which would not
// wake poll (see presentGuard).
//
// Frames: X11 has no display-refresh callback. RequestFrame is answered on
// the next loop iteration, paced per window on a fixed cadence at the
// refresh rate of the RandR CRTC the window overlaps most (60 Hz when
// RandR or the rate is unavailable; late wake-ups do not lower the rate).
// Handler.Frame gets the next tick of that cadence as its Target (ADR-021).
// The surface's FIFO present mode throttles further. Expose also schedules
// a Frame with ContentLost set so the handler can re-present lost content.
// A requested frame carries ContentLost only if it coalesces with Expose.
//
// Text: Key events carry normalized key names and
// the ui runtime edits text itself; typed text arrives via Handler.Text and
// IME-committed text arrives via Handler.IMECommit. XIM contexts use on-the-spot preedit (XIMPreeditCallbacks)
// when the input method offers it: the composition is reported through
// Handler.Preedit and drawn by the ui inside the field. Otherwise, or with
// AMBI_XIM_STYLE=nothing, they use XIMPreeditNothing|XIMStatusNothing and
// the input method draws its own preedit window. SetTextInput moves the IME
// spot (candidate window) below the caret, focuses the input context and
// resets it, dropping the composition, when the field changes. A commit
// ends the composition (ibus-x11 commits without clearing its preedit). In
// a password field (TextInput.Secure) the context is unfocused and key
// events skip XFilterEvent and are decoded with the keyboard layout, so the
// input method never sees them; late commits are dropped. Requests that
// wait for the input method (reset, spot) are sent from the event loop when
// Xlib's queue is empty, after the events the input method queued have
// passed XFilterEvent; and while any such request takes longer than 300 ms
// the server is woken with a root window property change (fcitx5 5.1 can
// leave a request unread until another X event reaches it).
// AMBI_X11_IME_TRACE=1 logs input method activity to stderr (password keys
// redacted). When the input method server dies, Xlib frees the XIM and its
// XICs itself; XNDestroyCallback makes the platform drop them and fall back
// to the built-in method, and an instantiate callback reconnects when the
// configured server (re)appears.
//
// Lifetime: Close (and an accepted WM_DELETE_WINDOW) unmaps the window,
// calls Handler.Closed and only then destroys the X window, so a GPU surface
// released in Closed goes away before its drawable. After Quit, Run closes
// the remaining windows the same way and then closes the display, giving the
// release order GPU surface → X window → display.
//
// Visibility: Hide withdraws the window (ICCCM 4.1.4) and WindowOptions.Hidden
// leaves it unmapped; frames are still delivered. Activate maps it (also
// restoring an iconic window), raises it and sends _NET_ACTIVE_WINDOW.
// While Run is active the first SIGTERM calls AppHandler.Terminate and Quit
// on the UI thread; a second one kills the process.
//
// Tray: TraySupport is implemented over D-Bus by package sni
// (StatusNotifierItem with a dbusmenu, one session bus connection per
// item), independent of X11. The first TrayAvailable or NewTray call starts
// an availability monitor on its own connection, which reports changes
// through AppHandler.TrayAvailableChanged. Without a session bus
// TrayAvailable is false and NewTray fails; without a tray host NewTray
// succeeds and the item appears once a StatusNotifierWatcher starts. Run
// removes the remaining items and stops the monitor when it returns.
package x11
