package main

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

// Me is the author name of messages the user sends.
const Me = "me"

// Message is one chat message.
type Message struct {
	ID    int
	From  string // Me or a participant name
	Text  string
	At    time.Time
	Photo *ui.ImageData // optional small image attachment
}

// summary returns the text, or "Photo" for a photo sent without text.
func (m *Message) summary() string {
	if m.Text == "" && m.Photo != nil {
		return "Photo"
	}
	return m.Text
}

// Conversation is a thread with one or more participants.
type Conversation struct {
	ID       string // "c1"...; used as List key and element ID, so no "/"
	Title    string
	Peer     string // who replies in this conversation
	Messages []Message
	Unread   int
	Typing   int // Number of replies currently being typed
}

// Last returns the last message, or nil.
func (c *Conversation) Last() *Message {
	if len(c.Messages) == 0 {
		return nil
	}
	return &c.Messages[len(c.Messages)-1]
}

// matches reports whether the conversation title or a message contains q.
func (c *Conversation) matches(q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" || strings.Contains(strings.ToLower(c.Title), q) {
		return true
	}
	for _, m := range c.Messages {
		if strings.Contains(strings.ToLower(m.Text), q) {
			return true
		}
	}
	return false
}

// Store holds all conversations. It is only touched on the UI thread.
type Store struct {
	Convs  []*Conversation
	nextID int
	now    func() time.Time
}

// NewStore returns a store seeded with demo conversations.
func NewStore(now func() time.Time) *Store {
	s := &Store{nextID: 1, now: now}
	t := now().Add(-2 * time.Hour)
	at := func(min int) time.Time { return t.Add(time.Duration(min) * time.Minute) }
	ada := s.add("Ada Lovelace", "Ada")
	s.post(ada, Message{From: "Ada", Text: "Did you see the new engine sketches?", At: at(0)})
	s.post(ada, Message{From: Me, Text: "Not yet — send them over!", At: at(3)})
	s.post(ada, Message{From: "Ada", Text: "Here you go 📎", At: at(5), Photo: ui.NewImage(sketch(160, 100))})
	s.post(ada, Message{From: "Ada", Text: "Notes:\n• the mill holds 1000 numbers\n• the store is punched cards 🃏", At: at(6)})
	grace := s.add("Grace Hopper", "Grace")
	s.post(grace, Message{From: "Grace", Text: "Found a moth in the relay 🦋", At: at(40)})
	grace.Unread = 1
	team := s.add("Team Ambi", "Linus")
	s.post(team, Message{From: "Ken", Text: "Standup in 5", At: at(60)})
	s.post(team, Message{From: "Linus", Text: "🎉 shipped the release", At: at(61)})
	team.Unread = 2
	s.add("Echo Bot", "Echo")
	return s
}

func (s *Store) add(title, peer string) *Conversation {
	c := &Conversation{ID: fmt.Sprintf("c%d", len(s.Convs)+1), Title: title, Peer: peer}
	s.Convs = append(s.Convs, c)
	return c
}

func (s *Store) post(c *Conversation, m Message) *Message {
	m.ID = s.nextID
	s.nextID++
	if m.At.IsZero() {
		m.At = s.now()
	}
	c.Messages = append(c.Messages, m)
	return c.Last()
}

// Find returns the conversation with the given ID, or nil.
func (s *Store) Find(id string) *Conversation {
	for _, c := range s.Convs {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// UnreadTotal sums the unread counts.
func (s *Store) UnreadTotal() int {
	n := 0
	for _, c := range s.Convs {
		n += c.Unread
	}
	return n
}

// sketch draws a small sky-and-sun picture used as an attachment.
func sketch(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{uint8(40 + 120*y/h), uint8(110 + 80*y/h), 230, 255}
			if dx, dy := x-w*3/4, y-h/3; dx*dx+dy*dy < (h/6)*(h/6) {
				c = color.RGBA{255, 210, 60, 255}
			}
			if y > h*3/4 {
				c = color.RGBA{60, 150, 80, 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}
