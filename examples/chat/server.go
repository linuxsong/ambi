package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// Server simulates the remote chat service in-process. Replies arrive after
// Latency (peer starts typing) plus TypingTime (the reply is delivered).
// Tests set both to 0 so Headless.Settle / Agent wait-idle see the reply.
type Server struct {
	Latency    time.Duration
	TypingTime time.Duration
	// Chatter is the interval of unsolicited messages from other
	// conversations (0 disables).
	Chatter time.Duration
	// Sleep waits on the server goroutine (injectable for tests).
	Sleep func(time.Duration)
}

// DefaultServer returns a server with human-like delays.
func DefaultServer() *Server {
	return &Server{Latency: 600 * time.Millisecond, TypingTime: 1500 * time.Millisecond, Chatter: 20 * time.Second, Sleep: time.Sleep}
}

// Reply returns the peer's answer to text.
func (s *Server) Reply(text string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if first == "" {
		return "Nice picture 🖼️"
	}
	return fmt.Sprintf("Got it: %q 👍", first)
}

// Replies belong to the shared chat, not the window that sent the message.
// Post both phases on the application queue, even if that window closes.
func (s *Server) respond(app *ui.App, c *Chat, conv *Conversation, text string) {
	if c.pending == 0 {
		c.idle = make(chan struct{})
	}
	c.pending++
	go func() {
		s.Sleep(s.Latency)
		app.Post(func() {
			conv.Typing++
			c.changed()
		})
		s.Sleep(s.TypingTime)
		app.Post(func() {
			conv.Typing--
			c.pending--
			if c.pending == 0 {
				close(c.idle)
				c.idle = nil
			}
			c.receive(conv.ID, conv.Peer, s.Reply(text))
		})
	}()
}

var chatterLines = []string{"Are you around? ☕", "Pushed a fix, PTAL", "lol 😂", "Meeting moved to 3pm"}

// startChatter delivers unsolicited messages while the main window is open.
func (s *Server) startChatter(ctx context.Context, app *ui.App, c *Chat) <-chan struct{} {
	if s.Chatter <= 0 {
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(s.Chatter)
		defer t.Stop()
		for i := 0; ; i++ {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				app.Post(func() {
					if ctx.Err() != nil {
						return
					}
					conv := c.store.Convs[1+i%(len(c.store.Convs)-1)]
					c.receive(conv.ID, conv.Peer, chatterLines[i%len(chatterLines)])
				})
			}
		}
	}()
	return done
}
