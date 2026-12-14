package main

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/ui"
)

// Pane shows one conversation: header, messages, typing indicator and
// composer. The main window and every conversation window embed their own
// Pane, each with its own drafts and scroll state. It addresses its
// elements with Refs, so it works wherever it is embedded.
type Pane struct {
	c            *Chat
	popout       bool // show "Open in New Window"
	conv         string
	drafts       map[string]*draft
	focus        bool            // focus the composer at the next render
	waiting      <-chan struct{} // current batch of replies observed by this pane
	draftVersion uint64          // advances when the active draft or paste request changes
	// pasteError says why the last image paste failed, until the next
	// paste or send.
	pasteError string

	// The message list sticks to the bottom by itself (StickToBottom);
	// OnScroll tells the pane whether the user scrolled up, to count the
	// messages arriving meanwhile for the "new messages" pill.
	atBottom bool
	unseen   int  // messages that arrived while scrolled up
	seen     int  // messages already accounted for
	toBottom bool // scroll to the end at the next render

	composer, messages ui.Ref
}

// draft is the unsent message of one conversation.
type draft struct {
	text  string
	photo *ui.ImageData // pasted image, sent with the text
}

func (d *draft) empty() bool { return strings.TrimSpace(d.text) == "" && d.photo == nil }

func newPane(c *Chat, popout bool) *Pane {
	return &Pane{c: c, popout: popout, drafts: map[string]*draft{}}
}

// open shows conversation id scrolled to its end.
func (p *Pane) open(id string) {
	p.conv, p.unseen, p.seen, p.atBottom, p.toBottom = id, 0, 0, true, true
	p.invalidatePaste()
	if conv := p.c.store.Find(id); conv != nil {
		p.seen = len(conv.Messages)
	}
}

func (p *Pane) draft() *draft {
	d := p.drafts[p.conv]
	if d == nil {
		d = new(draft)
		p.drafts[p.conv] = d
	}
	return d
}

// hasDraft reports whether any conversation has an unsent message in this
// pane.
func (p *Pane) hasDraft() bool {
	for _, d := range p.drafts {
		if !d.empty() {
			return true
		}
	}
	return false
}

func (p *Pane) discardDrafts() {
	clear(p.drafts)
	p.invalidatePaste()
}

func (p *Pane) invalidatePaste() {
	p.draftVersion++
	p.pasteError = ""
}

func msgID(m *Message) string { return "m" + strconv.Itoa(m.ID) }

func (p *Pane) sendDraft(cx *ui.Cx) error {
	d := p.draft()
	if err := p.c.send(cx, p.conv, d.text, d.photo); err != nil {
		return err
	}
	*d = draft{}
	p.invalidatePaste()
	p.composer.Focus(cx)
	return nil
}

// paste attaches a pasted image, such as a screenshot, to the draft; other
// content is pasted into the composer as text.
func (p *Pane) paste(cx *ui.Cx, formats ui.DataFormat) bool {
	if formats&ui.DataFormatImage == 0 {
		return false
	}
	p.invalidatePaste()
	id, version, h := p.conv, p.draftVersion, cx.Handle()
	cx.App().ReadClipboard(cx.WindowContext(), ui.DataFormatImage, func(pkg ui.DataPackage, err error) {
		h.Update(func(*ui.Cx) {
			if id != p.conv || version != p.draftVersion {
				return
			}
			switch {
			case err != nil:
				p.pasteError = "Could not paste the image: " + err.Error()
			case pkg.Image != nil:
				p.draft().photo = ui.NewImage(pkg.Image)
			}
		})
	})
	return true
}

func (p *Pane) jumpToLatest(cx *ui.Cx) error {
	p.messages.ScrollTo(cx, float32(math.Inf(1)), ui.ScrollOptions{})
	return nil
}

func (p *Pane) scrolled(cx *ui.Cx, s ui.ScrollInfo) {
	p.atBottom = s.AtBottom()
	if p.atBottom {
		p.unseen = 0
	}
}

// Render describes the conversation.
func (p *Pane) Render(cx *ui.Cx) ui.Element {
	p.c.revision.Get(cx)
	// Settle and Agent wait-idle follow the shared work. Closing a pane
	// cancels only its wait, never the replies themselves.
	if idle := p.c.idle; idle != nil && idle != p.waiting {
		p.waiting = idle
		cx.Task("replies", func(ctx context.Context) func(*ui.Cx) {
			select {
			case <-idle:
			case <-ctx.Done():
			}
			return nil
		})
	}
	th := cx.Theme()
	conv := p.c.store.Find(p.conv)
	if conv == nil {
		return ui.Div().ID("conv").Grow(1).AlignItems(ui.Center).JustifyContent(ui.Center).
			Child(ui.Text("Select a conversation").ID("empty").TextColor(th.TextMuted))
	}
	if p.focus {
		p.focus = false
		p.composer.Focus(cx)
	}
	// Count messages that arrived since the last render while scrolled up;
	// your own message always scrolls to the end.
	if n := len(conv.Messages); n > p.seen {
		for _, m := range conv.Messages[p.seen:] {
			p.toBottom = p.toBottom || m.From == Me
		}
		if !p.atBottom && !p.toBottom {
			p.unseen += n - p.seen
		}
		p.seen = n
	}
	if p.toBottom {
		p.toBottom, p.unseen = false, 0
		_ = p.jumpToLatest(cx)
	}

	header := ui.Div().Row().Gap(8).AlignItems(ui.Center).PaddingX(16).PaddingY(10).
		Child(ui.Text(conv.Title).ID("title").TextRole(ui.TextRoleTitle).Truncate().Grow(1))
	if p.popout {
		header.Child(ui.Button("popout", "Open in New Window").Action(OpenInWindow.With(conv.ID)))
	}

	// A virtualized list of rows as tall as their message: only the
	// messages near the viewport are built, however long the history.
	n := len(conv.Messages)
	list := ui.List("messages", ui.Slice(conv.Messages, func(m Message) string { return msgID(&m) }),
		func(cx *ui.Cx, m Message, i int) ui.Element {
			row := p.bubble(cx, &m)
			if i == 0 {
				row.PaddingTop(16)
			}
			if i == n-1 {
				row.PaddingBottom(16)
			}
			return row
		}).
		EstimatedRowHeight(76).Grow(1).StickToBottom().OnScroll(p.scrolled).Focusable().Label("Messages").
		Ref(&p.messages)
	body := ui.Div().Column().Grow(1).Basis(0).Child(list)
	if p.unseen > 0 {
		label := "1 new message"
		if p.unseen > 1 {
			label = fmt.Sprintf("%d new messages", p.unseen)
		}
		body.Child(ui.Button("latest", label).Icon(ui.IconChevronDown).Primary().Action(JumpToLatest).
			Absolute().Bottom(12).Right(24).Shadow(ui.BoxShadow{Offset: ui.Point{Y: 4}, Blur: 12, Color: ui.RGBA(0x000000, 0.16)}))
	}

	typing := ui.Div().Height(20).PaddingX(16)
	if conv.Typing > 0 {
		typing.Child(ui.Text(conv.Peer + " is typing…").ID("typing").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted))
	}

	d := p.draft()
	input := ui.Div().Column().Gap(8).Grow(1)
	if d.photo != nil {
		input.Child(ui.Div().ID("attachment").Row().Gap(4).AlignItems(ui.Start).
			Child(ui.Image(d.photo).ID("photo").Width(96).Height(64).Fit(ui.FitCover).Radius(6).Label("Pasted image")).
			Child(ui.Button("remove", "").Icon(ui.IconClose).Label("Remove image").
				OnClick(func(cx *ui.Cx) {
					d.photo = nil
					p.invalidatePaste()
					p.composer.Focus(cx)
				})))
	}
	if p.pasteError != "" {
		input.Child(ui.Text(p.pasteError).ID("paste-error").TextRole(ui.TextRoleCaption).TextColor(th.Danger))
	}
	input.Child(ui.TextArea("composer-"+conv.ID, d.text).OnChange(func(_ *ui.Cx, s string) {
		d.text = s
		if s == "" {
			p.invalidatePaste()
		}
	}).Rows(3).Label("Message").
		Placeholder("Message — Enter for a new line, mod-Enter sends; paste a screenshot to attach it").
		Action(SendDraft).OnPaste(p.paste).Ref(&p.composer))
	composer := ui.Div().Row().Gap(8).AlignItems(ui.End).Padding(12).
		Child(input).
		Child(ui.Button("send", "Send").Primary().Action(SendDraft).Disabled(d.empty()))

	return ui.Div().ID("conv").Column().Grow(1).
		On(SendDraft.Handle(p.sendDraft)).
		On(JumpToLatest.Handle(p.jumpToLatest)).
		Child(header).Child(ui.Divider()).Child(body).Child(typing).Child(ui.Divider()).Child(composer)
}

// bubble returns the row content for message m: the bubble, aligned to
// the right for your own messages.
func (p *Pane) bubble(cx *ui.Cx, m *Message) *ui.DivElement {
	th := cx.Theme()
	own := m.From == Me
	who := m.From
	if own {
		who = "You"
	}
	b := ui.Div().Column().Gap(4).PaddingX(12).PaddingY(8).Radius(14).MaxWidth(440).
		Role(ui.RoleGroup).Label(fmt.Sprintf("%s at %s: %s", who, m.At.Format("15:04"), m.summary()))
	if own {
		b.Background(th.AccentFill).TextColor(th.AccentText)
	} else {
		b.Background(th.Surface).Border(1, th.Border).
			Child(ui.Text(m.From).ID("from").TextRole(ui.TextRoleCaption).Bold())
	}
	if m.Photo != nil {
		b.Child(ui.Image(m.Photo).ID("photo").Width(160).Height(100).Fit(ui.FitCover).Radius(8).
			Label("Photo from " + who))
	}
	if m.Text != "" {
		b.Child(ui.Text(m.Text).ID("text").Selectable())
	}
	b.Child(ui.Text(m.At.Format("15:04")).ID("time").TextRole(ui.TextRoleCaption).Opacity(0.7).AlignSelf(ui.End))
	row := ui.Div().Row().PaddingX(16).PaddingY(4)
	if own {
		row.JustifyContent(ui.End)
	}
	return row.Child(b)
}
