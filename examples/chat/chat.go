package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// Outgoing is the argument of chat.send.
type Outgoing struct {
	Conversation string `json:"conversation"`
	Text         string `json:"text"`
}

// Incoming is the argument of chat.simulate_incoming.
type Incoming struct {
	Conversation string `json:"conversation"`
	From         string `json:"from"`
	Text         string `json:"text"`
}

// Actions shared by buttons, menus, keys and Agents.
var (
	Send             = ui.NewActionOf[Outgoing]("chat.send", ui.Mutate)
	SendDraft        = ui.NewAction("chat.send_draft", ui.Mutate)
	OpenConversation = ui.NewActionOf[string]("chat.open", ui.Interact)
	NewConversation  = ui.NewAction("chat.new", ui.Mutate)
	OpenInWindow     = ui.NewActionOf[string]("chat.open_in_window", ui.Interact)
	OpenCurrent      = ui.NewAction("chat.open_current_in_window", ui.Interact)
	OpenSettings     = ui.NewAction("chat.settings", ui.Interact)
	FocusSearch      = ui.NewAction("chat.focus_search", ui.Interact)
	JumpToLatest     = ui.NewAction("chat.jump_to_latest", ui.Interact)
	SimulateIncoming = ui.NewActionOf[Incoming]("chat.simulate_incoming", ui.Mutate)
)

// ThemeMode is the Settings theme choice.
type ThemeMode int

const (
	ThemeLight ThemeMode = iota
	ThemeDark
	ThemeSystem
)

// Settings apply to all windows.
type Settings struct {
	Theme    ThemeMode
	Notify   bool    // show an in-app banner for messages in hidden conversations
	FontSize float32 // base text size
}

// Chat is the application: the shared store, the simulated server and the
// windows showing them. All fields are used on the UI thread only.
type Chat struct {
	store    *Store
	revision ui.Value[uint64] // read by every window showing the shared store
	pending  int              // replies still in flight, including network latency
	idle     chan struct{}    // closed when the last pending reply arrives
	server   *Server
	settings Settings
	// SystemDark reports the OS appearance for ThemeSystem. ambi exposes no
	// appearance query, so main leaves it false (light).
	SystemDark func() bool

	main         *MainView
	mainWin      *ui.Window    // nil once the main window has closed
	windows      []*ConvWindow // open conversation windows
	settingsWin  *ui.Window    // nil while Settings is closed
	settingsView *SettingsView
	toast        string // latest notification banner text
}

// NewChat creates the application state; now is the clock for timestamps.
func NewChat(server *Server, now func() time.Time) *Chat {
	if server.Sleep == nil {
		server.Sleep = time.Sleep
	}
	c := &Chat{store: NewStore(now), server: server, SystemDark: func() bool { return false },
		settings: Settings{Notify: true, FontSize: ui.LightTheme().FontSize}}
	c.main = newMainView(c)
	return c
}

// MainOptions returns the main window's options.
func (c *Chat) MainOptions() ui.WindowOptions {
	return ui.WindowOptions{Title: c.title(), Width: 980, Height: 680, MinWidth: 640, MinHeight: 420,
		OnCloseRequest: c.main.closeRequest, OnClosed: func() { c.mainWin = nil }}
}

// Setup installs menus and application-level actions; main is the main
// window. main calls it from ui.Run; tests run it with Headless.Run.
func (c *Chat) Setup(app *ui.App, main *ui.Window) {
	c.mainWin = main
	c.main.chatter = c.server.startChatter(main.Context(), app, c)
	app.SetMenus(ui.Menu{Title: "File", Items: []ui.MenuItem{
		{Title: "New Conversation", Keys: "mod-n", Action: NewConversation},
		{Title: "Open in New Window", Keys: "mod-shift-n", Action: OpenCurrent},
		{Separator: true},
		{Title: "Settings…", Keys: "mod-,", Action: OpenSettings},
	}}, ui.Menu{Title: "Conversation", Items: []ui.MenuItem{
		{Title: "Search", Keys: "mod-f", Action: FocusSearch},
		{Title: "Jump to Latest", Keys: "mod-down", Action: JumpToLatest},
	}})
	app.On(Send.Handle(func(cx *ui.Cx, o Outgoing) error { return c.send(cx, o.Conversation, o.Text, nil) }))
	app.On(SimulateIncoming.Handle(func(cx *ui.Cx, in Incoming) error {
		if c.store.Find(in.Conversation) == nil {
			return fmt.Errorf("%w: no conversation %q", ui.ErrInvalidInput, in.Conversation)
		}
		c.receive(in.Conversation, in.From, in.Text)
		return nil
	}))
	app.On(OpenInWindow.Handle(func(cx *ui.Cx, id string) error { return c.openWindow(cx, id) }))
	app.On(OpenSettings.Handle(func(cx *ui.Cx) error { c.openSettings(cx); return nil }))
	// Actions about the main window's selection work from any window.
	app.On(NewConversation.Handle(func(cx *ui.Cx) error {
		conv := c.store.add(fmt.Sprintf("New conversation %d", len(c.store.Convs)+1), "Echo")
		c.main.selectConv(conv.ID)
		c.main.pane.focus = true
		c.changed()
		return nil
	}))
	app.On(FocusSearch.Handle(func(cx *ui.Cx) error {
		c.main.focusSearch = true
		cx.NotifyView(c.main)
		return nil
	}))
	app.On(OpenCurrent.Handle(func(cx *ui.Cx) error { return c.openWindow(cx, c.main.pane.conv) }))
}

// changed re-renders every view showing chat data, in all windows, and
// updates the unread count in the main window's title.
func (c *Chat) changed() {
	if c.mainWin != nil {
		c.mainWin.SetTitle(c.title())
	}
	c.revision.Update(func(n *uint64) { *n++ })
}

func (c *Chat) title() string {
	if n := c.store.UnreadTotal(); n > 0 {
		return fmt.Sprintf("Chat (%d)", n)
	}
	return "Chat"
}

// visible reports whether a window currently shows conversation id.
func (c *Chat) visible(id string) bool {
	if c.mainWin != nil && c.main.pane.conv == id {
		return true
	}
	return slices.ContainsFunc(c.windows, func(w *ConvWindow) bool { return w.pane.conv == id })
}

// send posts the user's message, with an optional photo, and asks the
// server for a reply.
func (c *Chat) send(cx *ui.Cx, id, text string, photo *ui.ImageData) error {
	conv := c.store.Find(id)
	if conv == nil {
		return fmt.Errorf("%w: no conversation %q", ui.ErrInvalidInput, id)
	}
	text = strings.TrimSpace(text)
	if text == "" && photo == nil {
		return fmt.Errorf("%w: empty message", ui.ErrInvalidInput)
	}
	c.store.post(conv, Message{From: Me, Text: text, Photo: photo})
	c.server.respond(cx.App(), c, conv, text)
	c.changed()
	return nil
}

// receive delivers a message from someone else.
func (c *Chat) receive(id, from, text string) {
	conv := c.store.Find(id)
	if conv == nil {
		return
	}
	c.store.post(conv, Message{From: from, Text: text})
	if !c.visible(id) {
		conv.Unread++
		if c.settings.Notify {
			c.toast = fmt.Sprintf("%s — %s: %s", conv.Title, from, text)
		}
	}
	c.changed()
}

// markRead clears the unread count of a conversation shown in a window.
func (c *Chat) markRead(id string) {
	if conv := c.store.Find(id); conv != nil {
		conv.Unread = 0
	}
	if strings.HasPrefix(c.toast, c.titleOf(id)+" — ") {
		c.toast = ""
	}
}

func (c *Chat) titleOf(id string) string {
	if conv := c.store.Find(id); conv != nil {
		return conv.Title
	}
	return ""
}

// openWindow shows a conversation in a window of its own.
func (c *Chat) openWindow(cx *ui.Cx, id string) error {
	conv := c.store.Find(id)
	if conv == nil {
		return fmt.Errorf("%w: no conversation %q", ui.ErrInvalidInput, id)
	}
	w := newConvWindow(c, id)
	cx.App().OpenWindow(ui.WindowOptions{Title: conv.Title, Width: 520, Height: 640, MinWidth: 360, MinHeight: 360,
		OnCloseRequest: w.closeRequest,
		OnClosed:       func() { c.windows = slices.DeleteFunc(c.windows, func(x *ConvWindow) bool { return x == w }) }}, w)
	c.windows = append(c.windows, w)
	c.markRead(id)
	c.changed()
	return nil
}

// openSettings opens the Settings window, or brings it to the front.
func (c *Chat) openSettings(cx *ui.Cx) {
	if c.settingsWin != nil {
		c.settingsWin.Activate()
		return
	}
	c.settingsView = &SettingsView{c: c}
	c.settingsWin = cx.App().OpenWindow(ui.WindowOptions{Title: "Settings", Width: 380, Height: 320, FixedSize: true,
		OnClosed: func() { c.settingsWin = nil }}, c.settingsView)
}

// applySettings installs the theme for all windows.
func (c *Chat) applySettings(cx *ui.Cx) {
	base := ui.LightTheme()
	if c.settings.Theme == ThemeDark || c.settings.Theme == ThemeSystem && c.SystemDark() {
		base = ui.DarkTheme()
	}
	base.FontSize = c.settings.FontSize
	cx.App().SetTheme(base)
	c.changed()
}
