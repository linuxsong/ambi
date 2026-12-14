package main

import (
	"fmt"
	"strings"

	"github.com/linuxsong/ambi/ui"
)

// MainView is the main window: the conversation sidebar and a Pane.
type MainView struct {
	c       *Chat
	pane    *Pane
	search  string
	confirm bool      // asking whether to discard drafts before closing
	theme   *ui.Theme // theme of the last render (tests read it; Headless has no color access)

	focusSearch bool            // focus request from another window
	chatter     <-chan struct{} // closed when the main window stops receiving chatter
	searchField ui.Ref
}

func newMainView(c *Chat) *MainView {
	v := &MainView{c: c, pane: newPane(c, true)}
	v.selectConv(c.store.Convs[0].ID)
	return v
}

func (v *MainView) selectConv(id string) {
	v.pane.open(id)
	v.c.markRead(id)
}

// visible returns the conversations matching the search.
func (v *MainView) visible() []*Conversation {
	var out []*Conversation
	for _, conv := range v.c.store.Convs {
		if conv.matches(v.search) {
			out = append(out, conv)
		}
	}
	return out
}

func (v *MainView) closeRequest(cx *ui.Cx) bool {
	if !v.pane.hasDraft() {
		return true
	}
	v.confirm = true
	cx.NotifyView(v)
	return false
}

// Render describes the main window.
func (v *MainView) Render(cx *ui.Cx) ui.Element {
	v.theme = cx.Theme()
	v.c.revision.Get(cx)
	if v.focusSearch {
		v.focusSearch = false
		v.searchField.Focus(cx)
	}
	th := cx.Theme()
	right := ui.Div().Column().Grow(1)
	if t := v.c.toast; t != "" {
		right.Child(ui.Div().ID("toast").Row().Gap(8).AlignItems(ui.Center).Margin(8).PaddingX(12).PaddingY(8).
			Radius(8).Background(th.Surface).Border(1, th.Accent).Shadow(ui.BoxShadow{Offset: ui.Point{Y: 1}, Blur: 2, Color: ui.RGBA(0x000000, 0.12)}).
			Child(ui.Text(t).ID("text").Truncate().Grow(1)).
			Child(ui.Button("dismiss", "").Icon(ui.IconClose).Label("Dismiss").
				OnClick(func(cx *ui.Cx) { v.c.toast = "" })))
	}
	right.Child(ui.Embed(v.pane))
	root := ui.Div().ID("chat").Row().Background(th.Background).TextColor(th.Text).
		On(OpenConversation.Handle(func(cx *ui.Cx, id string) error {
			if v.c.store.Find(id) == nil {
				return fmt.Errorf("%w: no conversation %q", ui.ErrInvalidInput, id)
			}
			v.selectConv(id)
			v.c.changed()
			return nil
		})).
		Child(v.sidebar(cx)).Child(ui.Divider()).Child(right)
	if v.confirm {
		root.Child(confirmDialog(cx, func(cx *ui.Cx) {
			v.confirm = false
			v.pane.discardDrafts()
			cx.Window().Close()
		}, func(cx *ui.Cx) { v.confirm = false }))
	}
	return root
}

func (v *MainView) sidebar(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	convs := v.visible()
	sel := -1
	for i, conv := range convs {
		if conv.ID == v.pane.conv {
			sel = i
		}
	}
	side := ui.Div().ID("sidebar").Column().Width(300).Shrink(0).Background(th.Surface).
		Child(ui.Div().Row().Gap(8).Padding(12).AlignItems(ui.Center).
			Child(ui.TextField("search", v.search).OnChange(func(_ *ui.Cx, s string) { v.search = s }).Placeholder("Search").Label("Search").Grow(1).
				Ref(&v.searchField)).
			Child(ui.Button("new", "").Icon(ui.IconPlus).Label("New conversation").Action(NewConversation)))
	if len(convs) == 0 {
		return side.Child(ui.Text("No matches").ID("nomatch").Padding(16).TextColor(th.TextMuted))
	}
	return side.Child(ui.List("convs", ui.Slice(convs, func(c *Conversation) string { return c.ID }),
		func(cx *ui.Cx, conv *Conversation, _ int) ui.Element { return convRow(cx, conv) }).
		RowHeight(64).Grow(1).Label("Conversations").Selected(sel).
		OnSelect(func(cx *ui.Cx, i int) {
			v.selectConv(convs[i].ID)
			v.c.changed()
		}))
}

func convRow(cx *ui.Cx, conv *Conversation) ui.Element {
	th := cx.Theme()
	preview, when := "No messages yet", ""
	if m := conv.Last(); m != nil {
		who := m.From
		if who == Me {
			who = "You"
		}
		// One line: the message's lines joined, as chat apps show them.
		preview, when = who+": "+strings.Join(strings.Fields(m.summary()), " "), m.At.Format("15:04")
	}
	bottom := ui.Div().Row().Gap(6).AlignItems(ui.Center).
		Child(ui.Text(preview).ID("preview").Truncate().Grow(1).TextRole(ui.TextRoleCaption).TextColor(th.TextMuted))
	if conv.Unread > 0 {
		bottom.Child(ui.Text(fmt.Sprint(conv.Unread)).ID("unread").TextRole(ui.TextRoleCaption).Bold().
			MinWidth(20).TextAlign(ui.Center).PaddingX(6).Radius(10).Background(th.AccentFill).TextColor(th.AccentText))
	}
	return ui.Div().Column().Gap(2).PaddingX(12).PaddingY(8).
		Child(ui.Div().Row().Gap(6).AlignItems(ui.Center).
			Child(ui.Text(conv.Title).ID("title").TextRole(ui.TextRoleBodyStrong).Truncate().Grow(1)).
			Child(ui.Text(when).TextRole(ui.TextRoleCaption).TextColor(th.TextMuted))).
		Child(bottom)
}

// confirmDialog asks whether to discard unsent drafts.
func confirmDialog(cx *ui.Cx, discard, cancel func(cx *ui.Cx)) ui.Element {
	return ui.AlertDialog("confirm").Width(360).Title("Discard unsent message?").
		Message("Closing this window loses what you typed in the composer.").
		Confirm("Discard and Close", discard).Destructive().
		Cancel("Keep Editing", cancel)
}

// ConvWindow is a window showing a single conversation.
type ConvWindow struct {
	c       *Chat
	pane    *Pane
	confirm bool
	theme   *ui.Theme // theme of the last render
}

func newConvWindow(c *Chat, id string) *ConvWindow {
	w := &ConvWindow{c: c, pane: newPane(c, false)}
	w.pane.open(id)
	return w
}

func (w *ConvWindow) closeRequest(cx *ui.Cx) bool {
	if !w.pane.hasDraft() {
		return true
	}
	w.confirm = true
	cx.NotifyView(w)
	return false
}

// Render describes the conversation window.
func (w *ConvWindow) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	w.theme = th
	root := ui.Div().ID("window").Column().Background(th.Background).TextColor(th.Text).Child(ui.Embed(w.pane))
	if w.confirm {
		root.Child(confirmDialog(cx, func(cx *ui.Cx) {
			w.confirm = false
			w.pane.discardDrafts()
			cx.Window().Close()
		}, func(cx *ui.Cx) { w.confirm = false }))
	}
	return root
}

// SettingsView is the Settings window; changes apply to every window.
type SettingsView struct {
	c     *Chat
	theme *ui.Theme // theme of the last render
}

// Render describes the settings.
func (v *SettingsView) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	v.theme = th
	s := &v.c.settings
	themes := ui.RadioGroup("theme", s.Theme).Label("Theme").Row().Gap(16).
		OnSelect(func(cx *ui.Cx, mode ThemeMode) {
			s.Theme = mode
			v.c.applySettings(cx)
		})
	for _, m := range []struct {
		id, name string
		mode     ThemeMode
	}{{"light", "Light", ThemeLight}, {"dark", "Dark", ThemeDark}, {"system", "System", ThemeSystem}} {
		themes.Child(ui.Radio(m.id, m.mode).Text(m.name))
	}
	return ui.Div().ID("settings").Column().Gap(16).Padding(20).Background(th.Background).TextColor(th.Text).
		Child(ui.Text("Theme").TextRole(ui.TextRoleBodyStrong)).Child(themes).
		Child(ui.Checkbox("notify", s.Notify).Text("Show notifications for new messages").Switch().
			OnToggle(func(cx *ui.Cx, on bool) {
				s.Notify = on
				if !on {
					v.c.toast = ""
				}
				v.c.changed()
			})).
		Child(ui.Text("Font size").TextRole(ui.TextRoleBodyStrong)).
		Child(ui.Div().Row().Gap(12).AlignItems(ui.Center).
			Child(ui.Slider("fontsize", s.FontSize, 11, 20).Step(1).Label("Font size").Grow(1).
				OnChange(func(cx *ui.Cx, x float32) {
					s.FontSize = x
					v.c.applySettings(cx)
				})).
			Child(ui.Text(fmt.Sprintf("%.0f px", s.FontSize)).ID("fontsize_value").Width(48)))
}
