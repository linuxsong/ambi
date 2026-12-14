package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

var clock = time.Date(2026, 11, 10, 15, 4, 0, 0, time.UTC)

// open starts the app with an instant server and a fixed clock.
func open(t *testing.T) (*Chat, *ui.Headless) {
	t.Helper()
	return openWith(t, &Server{})
}

func openWith(t *testing.T, s *Server) (*Chat, *ui.Headless) {
	t.Helper()
	c := NewChat(s, func() time.Time { return clock })
	opts := c.MainOptions()
	w := ui.NewHeadless(c.main, ui.HeadlessOptions{Width: opts.Width, Height: opts.Height, Title: opts.Title,
		OnCloseRequest: opts.OnCloseRequest, OnClosed: opts.OnClosed})
	t.Cleanup(w.Close)
	w.Run(func(app *ui.App) { c.Setup(app, app.Windows()[0]) })
	return c, w
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func noErrors(t *testing.T, w *ui.Headless) {
	t.Helper()
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
}

func label(w *ui.Headless, id string) string {
	if n := w.Find(id); n != nil {
		return n.Label
	}
	return "<missing " + id + ">"
}

// bubbleLabel returns the label of the message bubble in list row id.
func bubbleLabel(w *ui.Headless, id string) string {
	if n := w.Find(id); n != nil && len(n.Children) > 0 {
		return n.Children[0].Label
	}
	return "<missing " + id + ">"
}

// messages returns the message texts shown under scroll container id.
func messages(w *ui.Headless, id string) []string {
	var out []string
	n := w.Find(id)
	if n == nil {
		return nil
	}
	for _, m := range n.Children {
		m.Walk(func(n *ui.SemNode) {
			if strings.HasSuffix(n.ID, "/text") {
				out = append(out, n.Label)
			}
		})
	}
	return out
}

func last(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
}

// visibleIn reports whether element id lies entirely inside container.
func visibleIn(w *ui.Headless, container, id string) bool {
	c, n := w.Find(container), w.Find(id)
	if c == nil || n == nil {
		return false
	}
	return n.Bounds[1] >= c.Bounds[1]-0.5 && n.Bounds[1]+n.Bounds[3] <= c.Bounds[1]+c.Bounds[3]+0.5
}

func lastMsgID(c *Chat, conv string) string {
	return msgID(c.store.Find(conv).Last())
}

// incoming delivers a message from the simulated server.
func incoming(t *testing.T, w *ui.Headless, conv, from, text string) {
	t.Helper()
	arg, _ := json.Marshal(Incoming{Conversation: conv, From: from, Text: text})
	c := w.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: SimulateIncoming.Name(), Arg: arg}); err != nil {
		t.Fatal(err)
	}
	w.Settle()
}

func TestSendAndReceive(t *testing.T) {
	c, w := open(t)
	if got := label(w, "chat/conv/title"); got != "Ada Lovelace" {
		t.Fatalf("title = %q", got)
	}
	// Seeded content: multi-line text, emoji, photo attachment, timestamps.
	if w.Find("chat/conv/messages/m3/photo") == nil || w.Find("chat/conv/messages/m3/photo").Role != "image" {
		t.Fatal("photo attachment missing")
	}
	if got := label(w, "chat/conv/messages/m4/text"); !strings.Contains(got, "\n• the store") || !strings.Contains(got, "🃏") {
		t.Fatalf("multi-line text = %q", got)
	}
	if got := label(w, "chat/conv/messages/m1/time"); got != "13:04" {
		t.Fatalf("time = %q", got)
	}
	if n := w.Find("chat/conv/send"); !n.Disabled {
		t.Fatal("send must be disabled with an empty draft")
	}

	must(t, w.Click("chat/conv/composer-c1"))
	w.Type("Hello Ada")
	must(t, w.Press("enter")) // Enter is a newline in the TextArea
	w.Type("second line 🚀")
	if n := w.Find("chat/conv/send"); n.Disabled {
		t.Fatal("send should be enabled once there is a draft")
	}
	if text, _, _ := w.FieldText("chat/conv/composer-c1"); text != "Hello Ada\nsecond line 🚀" {
		t.Fatalf("draft = %q", text)
	}
	must(t, w.Press("mod-enter"))
	w.Settle()
	msgs := messages(w, "chat/conv/messages")
	if len(msgs) != 6 || msgs[4] != "Hello Ada\nsecond line 🚀" || msgs[5] != `Got it: "Hello Ada" 👍` {
		t.Fatalf("messages = %q", msgs)
	}
	if text, _, _ := w.FieldText("chat/conv/composer-c1"); text != "" {
		t.Fatalf("composer not cleared: %q", text)
	}
	if w.Focused() != "chat/conv/composer-c1" {
		t.Fatalf("focus = %q", w.Focused())
	}
	// Own and other bubbles.
	if got := bubbleLabel(w, "chat/conv/messages/"+lastMsgID(c, "c1")); got != `Ada at 15:04: Got it: "Hello Ada" 👍` {
		t.Fatalf("reply label = %q", got)
	}
	if w.Find("chat/conv/messages/m8/from") != nil {
		t.Fatal("own message must not show a sender")
	}
	// Sidebar preview follows the last message; no typing indicator left.
	if got := label(w, "chat/sidebar/convs/c1/preview"); got != `Ada: Got it: "Hello Ada" 👍` {
		t.Fatalf("preview = %q", got)
	}
	if w.Find("chat/conv/typing") != nil {
		t.Fatal("typing indicator still shown")
	}
	// Button send; whitespace-only drafts are not sent.
	w.Type("  ")
	if n := w.Find("chat/conv/send"); !n.Disabled {
		t.Fatal("whitespace draft should not be sendable")
	}
	must(t, w.Press("mod-enter"))
	w.Settle()
	if len(messages(w, "chat/conv/messages")) != 6 {
		t.Fatal("whitespace message was sent")
	}
	// Text in bubbles is selectable and copyable.
	must(t, w.Click("chat/conv/messages/m8/text"))
	must(t, w.Press("mod-a"))
	must(t, w.Press("mod-c"))
	if got := w.Clipboard(); got != "Hello Ada\nsecond line 🚀" {
		t.Fatalf("clipboard = %q", got)
	}
	noErrors(t, w)
}

func TestPasteScreenshot(t *testing.T) {
	c, w := open(t)
	// A screenshot tool may offer a file name as text next to the image.
	must(t, w.SetClipboardData(ui.DataPackage{Text: "Screenshot.png", Image: sketch(40, 30)}))
	must(t, w.Click("chat/conv/composer-c1"))
	w.Type("look")
	must(t, w.Press("mod-v"))
	w.Settle()
	if n := w.Find("chat/conv/attachment/photo"); n == nil || n.Role != "image" {
		t.Fatal("pasted image not attached")
	}
	if text, _, _ := w.FieldText("chat/conv/composer-c1"); text != "look" {
		t.Fatalf("an image paste inserted text: %q", text)
	}
	must(t, w.Press("mod-enter"))
	w.Settle()
	conv := c.store.Find("c1")
	sent := conv.Messages[len(conv.Messages)-2]
	if width, height := sent.Photo.Size(); sent.From != Me || sent.Text != "look" || width != 40 || height != 30 {
		t.Fatalf("sent %q from %q with a %dx%d photo", sent.Text, sent.From, width, height)
	}
	if w.Find("chat/conv/attachment") != nil {
		t.Fatal("attachment left after sending")
	}

	// An image alone can be sent; removing it empties the draft again.
	must(t, w.Press("mod-v"))
	w.Settle()
	if w.Find("chat/conv/send").Disabled {
		t.Fatal("an image alone should be sendable")
	}
	must(t, w.Click("chat/conv/attachment/remove"))
	if w.Find("chat/conv/attachment") != nil || !w.Find("chat/conv/send").Disabled {
		t.Fatal("removing the image left a draft")
	}
	must(t, w.Press("mod-v"))
	w.Settle()
	must(t, w.Click("chat/conv/send"))
	w.Settle()
	photoOnly := msgID(&conv.Messages[len(conv.Messages)-2])
	if got := bubbleLabel(w, "chat/conv/messages/"+photoOnly); got != "You at 15:04: Photo" {
		t.Fatalf("photo-only label = %q", got)
	}
	if got := label(w, "chat/sidebar/convs/c1/preview"); got != "Ada: Nice picture 🖼️" {
		t.Fatalf("preview = %q", got)
	}

	// Text is pasted as text.
	must(t, w.SetClipboardData(ui.TextPackage("plain")))
	must(t, w.Click("chat/conv/composer-c1"))
	must(t, w.Press("mod-v"))
	w.Settle()
	if text, _, _ := w.FieldText("chat/conv/composer-c1"); text != "plain" || w.Find("chat/conv/attachment") != nil {
		t.Fatalf("text paste: %q, attachment %v", text, w.Find("chat/conv/attachment") != nil)
	}
	noErrors(t, w)
}

func TestPasteStaysWithActiveDraft(t *testing.T) {
	for _, change := range []string{"send", "switch back", "discard"} {
		t.Run(change, func(t *testing.T) {
			c, w := open(t)
			p := c.main.pane
			must(t, w.SetClipboardData(ui.DataPackage{Image: sketch(40, 30)}))
			// Change the draft in the same UI turn, before ReadClipboard can reply.
			action := ui.NewAction("test.paste", ui.Mutate)
			w.Run(func(app *ui.App) {
				app.On(action.Handle(func(cx *ui.Cx) error {
					p.paste(cx, ui.DataFormatImage)
					switch change {
					case "send":
						p.draft().text = "first"
						if err := p.sendDraft(cx); err != nil {
							return err
						}
					case "switch back":
						p.open("c2")
						p.open("c1")
					case "discard":
						p.discardDrafts()
					}
					p.draft().text = "next"
					cx.NotifyView(p)
					return nil
				}))
			})
			must(t, w.Dispatch(action))
			w.Settle()
			if d := p.draft(); d.photo != nil || d.text != "next" || p.pasteError != "" {
				t.Fatalf("stale paste changed the draft: %+v, error %q", d, p.pasteError)
			}
			noErrors(t, w)
		})
	}
}

func TestComposerHistoryIsPerConversation(t *testing.T) {
	_, w := open(t)
	must(t, w.Click("chat/conv/composer-c1"))
	w.Type("private draft")
	must(t, w.Press("mod-a"))
	must(t, w.Press("backspace"))
	must(t, w.Click("chat/sidebar/convs/c2"))
	must(t, w.Click("chat/conv/composer-c2"))
	must(t, w.Press("mod-z"))
	if text, _, _ := w.FieldText("chat/conv/composer-c2"); text != "" {
		t.Fatalf("undo restored another conversation's draft: %q", text)
	}
	noErrors(t, w)
}

func TestStickyScrollAndNewMessagesPill(t *testing.T) {
	c, w := open(t)
	const list = "chat/conv/messages"
	atEnd := func() bool { return visibleIn(w, list, list+"/"+lastMsgID(c, "c1")) }
	for i := range 8 {
		incoming(t, w, "c1", "Ada", strings.Repeat("filler ", 10+i))
	}
	// At the end: new messages keep the list scrolled to the bottom.
	if !atEnd() || w.Find("chat/conv/latest") != nil {
		t.Fatal("list did not stick to the bottom")
	}

	// Scrolling up with the wheel detaches: new messages neither move the
	// list nor go unnoticed.
	must(t, w.Scroll(list, -300))
	anchor := w.Find(list).Children[0].ID // a built row (the list is virtualized)
	before := w.Find(anchor).Bounds
	incoming(t, w, "c1", "Ada", "are you there?")
	incoming(t, w, "c1", "Ada", "hello??")
	if got := label(w, "chat/conv/latest"); got != "2 new messages" {
		t.Fatalf("pill = %q", got)
	}
	if w.Find(anchor).Bounds != before || atEnd() {
		t.Fatalf("list moved while reading history: %v -> %v", before, w.Find(anchor).Bounds)
	}
	if c.store.Find("c1").Unread != 0 {
		t.Fatal("open conversation counted as unread")
	}
	// Scrolling back to the bottom re-attaches and hides the pill.
	must(t, w.Scroll(list, 10000))
	if w.Find("chat/conv/latest") != nil || !atEnd() {
		t.Fatal("scrolling to the bottom did not re-attach")
	}
	incoming(t, w, "c1", "Ada", "welcome back")
	if !atEnd() || w.Find("chat/conv/latest") != nil {
		t.Fatal("not following after scrolling back")
	}

	// The pill jumps to the newest message, and the list follows again.
	must(t, w.Scroll(list, -300))
	incoming(t, w, "c1", "Ada", "one more")
	if got := label(w, "chat/conv/latest"); got != "1 new message" {
		t.Fatalf("pill = %q", got)
	}
	must(t, w.Click("chat/conv/latest"))
	if w.Find("chat/conv/latest") != nil || !atEnd() {
		t.Fatal("pill did not jump to latest")
	}
	incoming(t, w, "c1", "Ada", "ok bye")
	if !atEnd() {
		t.Fatal("not following after the jump")
	}

	// The focused list scrolls with keys: Home detaches, End re-attaches.
	w.Focus(list)
	must(t, w.Press("home"))
	incoming(t, w, "c1", "Ada", "x")
	if w.Find("chat/conv/latest") == nil || atEnd() {
		t.Fatal("home did not leave the bottom")
	}
	must(t, w.Press("end"))
	if w.Find("chat/conv/latest") != nil || !atEnd() {
		t.Fatal("end did not return to the latest message")
	}

	// Sending while reading history always shows your message.
	must(t, w.Scroll(list, -300))
	incoming(t, w, "c1", "Ada", "y")
	must(t, w.Click("chat/conv/composer-c1"))
	w.Type("reply")
	must(t, w.Press("mod-enter"))
	w.Settle()
	if w.Find("chat/conv/latest") != nil || !atEnd() {
		t.Fatal("sending did not return to the latest message")
	}
	noErrors(t, w)
}

// A long history is virtualized: only the messages near the viewport are
// built, and keys reach both ends.
func TestLongHistory(t *testing.T) {
	c, w := open(t)
	const list = "chat/conv/messages"
	conv := c.store.Find("c1")
	for i := range 3000 {
		c.store.post(conv, Message{From: "Ada", Text: strings.Repeat("history ", 1+i%40)})
	}
	incoming(t, w, "c1", "Ada", "latest") // re-renders
	rows := len(w.Find(list).Children)
	if rows > 40 || w.Find(list+"/m1") != nil {
		t.Fatalf("built %d rows", rows)
	}
	if !visibleIn(w, list, list+"/"+lastMsgID(c, "c1")) {
		t.Fatal("not at the latest message")
	}
	w.Focus(list)
	must(t, w.Press("home"))
	if !visibleIn(w, list, list+"/m1") || w.Find(list+"/"+lastMsgID(c, "c1")) != nil {
		t.Fatal("home did not reach the first message")
	}
	must(t, w.Press("end"))
	if !visibleIn(w, list, list+"/"+lastMsgID(c, "c1")) {
		t.Fatal("end did not reach the latest message")
	}
	noErrors(t, w)
}

func TestMessageAndUnreadFills(t *testing.T) {
	_, w := open(t)
	th := ui.DarkTheme()
	th.AccentFill = ui.RGB(0xff00ff)
	w.Run(func(app *ui.App) { app.SetTheme(th) })
	noErrors(t, w)
	img, err := w.Screenshot()
	if gpu, ok := errors.AsType[*ui.GPUError](err); errors.Is(err, ui.ErrNoRenderer) &&
		(!ok || gpu.Stage == ui.GPUStageLibrary || gpu.Stage == ui.GPUStageAdapter || gpu.Stage == ui.GPUStageDevice) {
		t.Skip(err)
	}
	must(t, err)
	// Sample the padding to the left of the message and inside the badge.
	for id, offset := range map[string]float32{"chat/conv/messages/m2/text": -5, "chat/sidebar/convs/c2/unread": 3} {
		b := w.Find(id).Bounds
		if c := img.RGBAAt(int(b[0]+offset), int(b[1]+b[3]/2)); c.R < 250 || c.G > 5 || c.B < 250 {
			t.Errorf("%s: background %v, want AccentFill", id, c)
		}
	}
}

func TestUnreadCountsAndNotifications(t *testing.T) {
	c, w := open(t)
	if got := label(w, "chat/sidebar/convs/c2/unread"); got != "1" {
		t.Fatalf("c2 unread = %q", got)
	}
	if w.Find("chat/sidebar/convs/c1/unread") != nil {
		t.Fatal("open conversation shows unread")
	}
	if w.Title() != "Chat (3)" {
		t.Fatalf("title = %q", w.Title())
	}
	incoming(t, w, "c2", "Grace", "COBOL tonight?")
	if got := label(w, "chat/sidebar/convs/c2/unread"); got != "2" {
		t.Fatalf("c2 unread = %q", got)
	}
	if got := label(w, "chat/sidebar/convs/c2/preview"); got != "Grace: COBOL tonight?" {
		t.Fatalf("preview = %q", got)
	}
	if w.Title() != "Chat (4)" {
		t.Fatalf("title = %q", w.Title())
	}
	if got := label(w, "chat/toast/text"); got != "Grace Hopper — Grace: COBOL tonight?" {
		t.Fatalf("toast = %q", got)
	}
	// Messages in the open conversation are read right away.
	incoming(t, w, "c1", "Ada", "hi")
	if c.store.Find("c1").Unread != 0 || w.Title() != "Chat (4)" {
		t.Fatal("visible conversation counted as unread")
	}
	// Opening the conversation clears its count and its banner.
	must(t, w.Click("chat/sidebar/convs/c2"))
	if w.Find("chat/sidebar/convs/c2/unread") != nil || w.Find("chat/toast") != nil {
		t.Fatal("opening did not mark read")
	}
	if label(w, "chat/conv/title") != "Grace Hopper" || w.Title() != "Chat (2)" {
		t.Fatalf("title %q / %q", label(w, "chat/conv/title"), w.Title())
	}
	if n := w.Find("chat/sidebar/convs/c2"); n == nil || !n.Selected {
		t.Fatal("row not selected")
	}
	// Keyboard selection in the sidebar.
	must(t, w.Press("down"))
	if label(w, "chat/conv/title") != "Team Ambi" || w.Title() != "Chat" {
		t.Fatalf("down: %q / %q", label(w, "chat/conv/title"), w.Title())
	}
	noErrors(t, w)
}

func TestSearch(t *testing.T) {
	_, w := open(t)
	rows := func() []string {
		var out []string
		if l := w.Find("chat/sidebar/convs"); l != nil {
			l.Walk(func(n *ui.SemNode) {
				if strings.HasSuffix(n.ID, "/title") {
					out = append(out, n.Label)
				}
			})
		}
		return out
	}
	if got := strings.Join(rows(), "|"); got != "Ada Lovelace|Grace Hopper|Team Ambi|Echo Bot" {
		t.Fatalf("rows = %q", got)
	}
	must(t, w.Press("mod-f"))
	if w.Focused() != "chat/sidebar/search" {
		t.Fatalf("mod-f focus = %q", w.Focused())
	}
	w.Type("MOTH") // message content, case-insensitive
	if got := strings.Join(rows(), "|"); got != "Grace Hopper" {
		t.Fatalf("rows = %q", got)
	}
	must(t, w.Press("mod-a"))
	w.Type("team")
	if got := strings.Join(rows(), "|"); got != "Team Ambi" {
		t.Fatalf("rows = %q", got)
	}
	must(t, w.Press("mod-a"))
	w.Type("zzz")
	if w.Find("chat/sidebar/nomatch") == nil || w.Find("chat/sidebar/convs") != nil {
		t.Fatal("no-match state missing")
	}
	// The open conversation stays open while filtered out.
	if label(w, "chat/conv/title") != "Ada Lovelace" {
		t.Fatal("filtering changed the open conversation")
	}
	must(t, w.Press("mod-a"))
	must(t, w.Press("backspace"))
	if len(rows()) != 4 {
		t.Fatalf("rows after clearing = %q", rows())
	}
	noErrors(t, w)
}

func TestTypingIndicator(t *testing.T) {
	gate := make(chan struct{})
	s := &Server{TypingTime: time.Nanosecond, Sleep: func(d time.Duration) {
		if d == time.Nanosecond {
			<-gate // hold the reply while the peer is "typing"
		}
	}}
	_, w := openWith(t, s)
	must(t, w.Click("chat/conv/composer-c1"))
	w.Type("are you typing?")
	must(t, w.Press("mod-enter")) // Press does not wait for the reply
	deadline := time.Now().Add(5 * time.Second)
	for w.Find("chat/conv/typing") == nil {
		if time.Now().After(deadline) {
			close(gate)
			t.Fatal("typing indicator never appeared")
		}
		time.Sleep(time.Millisecond)
	}
	if got := label(w, "chat/conv/typing"); got != "Ada is typing…" {
		t.Fatalf("typing = %q", got)
	}
	close(gate)
	w.Settle()
	if w.Find("chat/conv/typing") != nil {
		t.Fatal("typing indicator stayed after the reply")
	}
	if got := last(messages(w, "chat/conv/messages")); got != `Got it: "are you typing?" 👍` {
		t.Fatalf("last = %q", got)
	}
	noErrors(t, w)
}

func TestChatterStopsWithMainWindow(t *testing.T) {
	c, w := openWith(t, &Server{Chatter: time.Hour})
	must(t, w.Click("chat/conv/popout"))
	if !w.RequestClose() || windowCount(w) != 1 {
		t.Fatal("expected only the conversation window to remain")
	}
	select {
	case <-c.main.chatter:
	case <-time.After(5 * time.Second):
		t.Fatal("chatter did not stop when the main window closed")
	}
	noErrors(t, w)
}

func TestOverlappingRepliesOutliveSender(t *testing.T) {
	typing := make(chan chan struct{}, 2)
	stop := make(chan struct{})
	defer close(stop)
	s := &Server{TypingTime: time.Second, Sleep: func(d time.Duration) {
		if d == time.Second {
			gate := make(chan struct{})
			typing <- gate
			select {
			case <-gate:
			case <-stop:
			}
		}
	}}
	_, w := openWith(t, s)
	must(t, w.Click("chat/conv/popout"))
	sender := w.Windows()[1]
	send := func(text string) chan struct{} {
		t.Helper()
		must(t, sender.Click("window/conv/composer-c1"))
		sender.Type(text)
		must(t, sender.Press("mod-enter"))
		select {
		case gate := <-typing:
			return gate
		case <-time.After(5 * time.Second):
			t.Fatal("reply did not start")
			return nil
		}
	}
	first, second := send("one"), send("two")
	if !sender.RequestClose() || w.Find("chat/conv/typing") == nil {
		t.Fatal("closing the sender lost the typing indicator")
	}
	client := w.Agent()
	_, err := client.Hello(agent.HelloParams{Client: "test"})
	must(t, err)
	rev := w.Rev()
	close(first)
	_, err = client.Wait(agent.WaitParams{AfterRev: rev, Stable: true, TimeoutMS: 5000})
	must(t, err)
	if last(messages(w, "chat/conv/messages")) != s.Reply("one") || w.Find("chat/conv/typing") == nil {
		t.Fatal("first reply missing or cleared the second typing indicator")
	}
	close(second)
	w.Settle()
	if last(messages(w, "chat/conv/messages")) != s.Reply("two") || w.Find("chat/conv/typing") != nil {
		t.Fatal("second reply missing or typing indicator stuck")
	}
	noErrors(t, w)
}

func TestNewConversationShortcut(t *testing.T) {
	_, w := open(t)
	must(t, w.Press("mod-n"))
	if got := label(w, "chat/conv/title"); got != "New conversation 5" {
		t.Fatalf("title = %q", got)
	}
	if w.Focused() != "chat/conv/composer-c5" {
		t.Fatalf("focus = %q", w.Focused())
	}
	if n := w.Find("chat/sidebar/convs/c5"); n == nil || !n.Selected {
		t.Fatal("new conversation not selected")
	}
	w.Type("ping")
	must(t, w.Click("chat/conv/send"))
	w.Settle()
	if got := strings.Join(messages(w, "chat/conv/messages"), "|"); got != `ping|Got it: "ping" 👍` {
		t.Fatalf("messages = %q", got)
	}
	noErrors(t, w)
}

func TestCloseWithDraftAsks(t *testing.T) {
	c, w := open(t)
	must(t, w.Click("chat/conv/composer-c1"))
	w.Type("unsent")
	// Switching conversations keeps the draft of the first one.
	must(t, w.Click("chat/sidebar/convs/c4"))
	if text, _, _ := w.FieldText("chat/conv/composer-c4"); text != "" {
		t.Fatalf("c4 draft = %q", text)
	}
	if w.RequestClose() {
		t.Fatal("closed with an unsent draft")
	}
	if w.Find("chat/confirm") == nil {
		t.Fatal("confirmation not shown")
	}
	must(t, w.Click("chat/confirm/cancel"))
	if w.Find("chat/confirm") != nil {
		t.Fatal("cancel did not dismiss")
	}
	must(t, w.Click("chat/sidebar/convs/c1"))
	if text, _, _ := w.FieldText("chat/conv/composer-c1"); text != "unsent" {
		t.Fatalf("draft lost: %q", text)
	}
	if w.RequestClose() {
		t.Fatal("closed with an unsent draft")
	}
	must(t, w.Press("escape"))
	if w.Find("chat/confirm") != nil {
		t.Fatal("escape did not dismiss")
	}
	w.RequestClose()
	must(t, w.Click("chat/confirm/confirm"))
	var open int
	var forgotten bool
	w.Run(func(app *ui.App) { open, forgotten = len(app.Windows()), c.mainWin == nil })
	if open != 0 || !forgotten {
		t.Fatalf("%d windows open after discard (forgotten %v)", open, forgotten)
	}
	noErrors(t, w)
}

func TestCloseWithoutDraft(t *testing.T) {
	_, w := open(t)
	if !w.RequestClose() {
		t.Fatal("window without draft refused to close")
	}
}

func windowCount(w *ui.Headless) int { return len(w.Windows()) }

func TestConversationWindowStaysInSync(t *testing.T) {
	c, w := open(t)
	must(t, w.Click("chat/conv/popout"))
	if windowCount(w) != 2 {
		t.Fatalf("windows = %d", windowCount(w))
	}
	w2 := w.Windows()[1]
	if w2.Title() != "Ada Lovelace" || label(w2, "window/conv/title") != "Ada Lovelace" {
		t.Fatalf("second window: %q / %q", w2.Title(), label(w2, "window/conv/title"))
	}
	if w2.Find("window/conv/popout") != nil {
		t.Fatal("conversation window offers to pop out again")
	}
	if a, b := messages(w, "chat/conv/messages"), messages(w2, "window/conv/messages"); strings.Join(a, "|") != strings.Join(b, "|") {
		t.Fatalf("windows differ:\n%q\n%q", a, b)
	}
	if !visibleIn(w2, "window/conv/messages", "window/conv/messages/"+lastMsgID(c, "c1")) {
		t.Fatal("second window did not open at the latest message")
	}

	// Send from the second window: both windows show the message and reply.
	must(t, w2.Click("window/conv/composer-c1"))
	w2.Type("from window two")
	must(t, w2.Press("mod-enter"))
	w2.Settle()
	want := `from window two|Got it: "from window two" 👍`
	for _, x := range []struct {
		w    *ui.Headless
		list string
	}{{w, "chat/conv/messages"}, {w2, "window/conv/messages"}} {
		m := messages(x.w, x.list)
		if got := strings.Join(m[len(m)-2:], "|"); got != want {
			t.Fatalf("%s: %q", x.list, got)
		}
		if !visibleIn(x.w, x.list, x.list+"/"+lastMsgID(c, "c1")) {
			t.Fatalf("%s did not stick to the bottom", x.list)
		}
	}
	if got := label(w, "chat/sidebar/convs/c1/preview"); got != `Ada: Got it: "from window two" 👍` {
		t.Fatalf("main sidebar preview = %q", got)
	}
	// Drafts are per window.
	if text, _, _ := w.FieldText("chat/conv/composer-c1"); text != "" {
		t.Fatalf("main composer = %q", text)
	}

	// The main window switches away; c1 is still visible in window two, so it
	// does not collect unread messages.
	must(t, w.Click("chat/sidebar/convs/c4"))
	incoming(t, w, "c1", "Ada", "still here")
	if c.store.Find("c1").Unread != 0 || w.Find("chat/sidebar/convs/c1/unread") != nil {
		t.Fatal("conversation shown in window two counted as unread")
	}
	if last(messages(w2, "window/conv/messages")) != "still here" {
		t.Fatal("window two missed the incoming message")
	}

	// Closing window two with a draft asks first.
	must(t, w2.Click("window/conv/composer-c1"))
	w2.Type("draft in window two")
	if w2.RequestClose() {
		t.Fatal("window two closed with a draft")
	}
	must(t, w2.Click("window/confirm/cancel"))
	if w2.RequestClose() {
		t.Fatal("window two closed with a draft")
	}
	must(t, w2.Click("window/confirm/confirm"))
	if windowCount(w) != 1 {
		t.Fatalf("windows = %d after discard", windowCount(w))
	}
	// The main window is unaffected and c1 collects unread messages again.
	incoming(t, w, "c1", "Ada", "where did you go?")
	if got := label(w, "chat/sidebar/convs/c1/unread"); got != "1" {
		t.Fatalf("c1 unread = %q", got)
	}
	noErrors(t, w)
}

func TestSettingsApplyToAllWindows(t *testing.T) {
	c, w := open(t)
	must(t, w.Press("mod-shift-n")) // current conversation in a new window
	must(t, w.Press("mod-,"))
	must(t, w.Press("mod-,")) // brings the open Settings window to the front
	ws := w.Windows()
	if len(ws) != 3 || ws[2].Title() != "Settings" {
		t.Fatalf("windows = %d", len(ws))
	}
	// Once closed, Settings opens again.
	if !ws[2].RequestClose() || windowCount(w) != 2 {
		t.Fatal("settings did not close")
	}
	must(t, w.Press("mod-,"))
	if ws = w.Windows(); len(ws) != 3 || ws[2].Title() != "Settings" {
		t.Fatalf("windows = %d after reopening", len(ws))
	}
	conv, settings := ws[1], ws[2]
	if n := settings.Find("settings/theme/light"); n == nil || n.Checked == nil || !*n.Checked {
		t.Fatal("light not selected")
	}

	// Font size: the text in every window grows.
	h1, h2 := w.Find("chat/conv/messages/m1/text").Bounds[3], conv.Find("window/conv/messages/m4/text").Bounds[3]
	settings.Focus("settings/fontsize")
	for range 4 {
		must(t, settings.Press("right"))
	}
	if got := label(settings, "settings/fontsize_value"); got != "18 px" {
		t.Fatalf("font size = %q", got)
	}
	if g1, g2 := w.Find("chat/conv/messages/m1/text").Bounds[3], conv.Find("window/conv/messages/m4/text").Bounds[3]; g1 <= h1 || g2 <= h2 {
		t.Fatalf("text did not grow: main %v -> %v, window %v -> %v", h1, g1, h2, g2)
	}

	// Theme: the semantic tree has no colors, so check the windows' themes
	// through what their views rendered with.
	must(t, settings.Click("settings/theme/dark"))
	if n := settings.Find("settings/theme/dark"); !*n.Checked || *settings.Find("settings/theme/light").Checked {
		t.Fatal("radio state")
	}
	themeIs := func(want *ui.Theme) {
		t.Helper()
		w.Run(func(*ui.App) {
			for name, got := range map[string]*ui.Theme{"main": c.main.theme, "conversation": c.windows[0].theme, "settings": c.settingsView.theme} {
				if got == nil || got.Background != want.Background || got.FontSize != 18 {
					t.Errorf("%s window rendered with %+v", name, got)
				}
			}
		})
	}
	themeIs(ui.DarkTheme())
	c.SystemDark = func() bool { return false }
	must(t, settings.Click("settings/theme/system"))
	themeIs(ui.LightTheme())

	// Notifications off: unread counts still update, no banner.
	must(t, settings.Click("settings/notify"))
	if n := settings.Find("settings/notify"); n.Role != "switch" || *n.Checked {
		t.Fatalf("notify switch = %+v", n)
	}
	incoming(t, w, "c3", "Ken", "quiet please")
	if w.Find("chat/toast") != nil {
		t.Fatal("banner shown with notifications off")
	}
	if got := label(w, "chat/sidebar/convs/c3/unread"); got != "3" {
		t.Fatalf("c3 unread = %q", got)
	}
	noErrors(t, w)
}

func TestAgentReadsAndSends(t *testing.T) {
	_, w := open(t)
	c := w.Agent()
	hello, err := c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapMutate}})
	must(t, err)
	names := map[string]bool{}
	for _, a := range hello.Actions {
		names[a.Name] = true
	}
	for _, n := range []string{"chat.send", "chat.open", "chat.open_in_window", "chat.new", "chat.settings"} {
		if !names[n] {
			t.Fatalf("action %s not advertised: %v", n, hello.Actions)
		}
	}
	// Read the conversation list and open one.
	obs, err := c.Observe(agent.ObserveParams{Root: "chat/sidebar/convs"})
	must(t, err)
	if n := obs.Tree.Find("chat/sidebar/convs/c4/title"); n == nil || n.Label != "Echo Bot" {
		t.Fatalf("conversation list: %+v", obs.Tree)
	}
	_, err = c.Invoke(agent.InvokeParams{Action: "chat.open", Arg: json.RawMessage(`"c4"`)})
	must(t, err)
	// Send and wait for the simulated reply.
	_, err = c.Invoke(agent.InvokeParams{Action: "chat.send", Arg: json.RawMessage(`{"conversation":"c4","text":"hello from an agent"}`), RequestID: "s1"})
	must(t, err)
	_, err = c.Invoke(agent.InvokeParams{Action: "chat.send", Arg: json.RawMessage(`{"conversation":"c4","text":"hello from an agent"}`), RequestID: "s1"})
	must(t, err) // replay is idempotent
	_, err = c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 5000})
	must(t, err)
	obs, err = c.Observe(agent.ObserveParams{Root: "chat/conv/messages"})
	must(t, err)
	var got []string
	for _, row := range obs.Tree.Children {
		got = append(got, row.Children[0].Label)
	}
	if strings.Join(got, "|") != `You at 15:04: hello from an agent|Echo at 15:04: Got it: "hello from an agent" 👍` {
		t.Fatalf("conversation = %q", got)
	}
	// Invalid input fails without reaching OnError.
	_, err = c.Invoke(agent.InvokeParams{Action: "chat.send", Arg: json.RawMessage(`{"conversation":"c4","text":"  "}`)})
	if agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("empty send: %v", err)
	}
	// Agents can drive the second window too.
	_, err = c.Invoke(agent.InvokeParams{Action: "chat.open_in_window", Arg: json.RawMessage(`"c4"`)})
	must(t, err)
	hello, err = c.Hello(agent.HelloParams{Client: "test", Capabilities: []string{agent.CapMutate}})
	must(t, err)
	if len(hello.Windows) != 2 || hello.Windows[1].Title != "Echo Bot" {
		t.Fatalf("windows = %+v", hello.Windows)
	}
	win := hello.Windows[1].ID
	obs, err = c.Observe(agent.ObserveParams{Window: win})
	must(t, err)
	_, err = c.Act(agent.ActParams{Window: win, Rev: obs.Rev, Target: "window/conv/composer-c4", Op: agent.OpSetValue, Value: json.RawMessage(`"via window two"`)})
	must(t, err)
	_, err = c.Invoke(agent.InvokeParams{Window: win, Action: "chat.send_draft", Target: "window/conv/composer-c4"})
	must(t, err)
	_, err = c.Wait(agent.WaitParams{Window: win, Idle: true, TimeoutMS: 5000})
	must(t, err)
	if got := last(messages(w, "chat/conv/messages")); got != `Got it: "via window two" 👍` {
		t.Fatalf("main window last = %q", got)
	}
	noErrors(t, w)
}
