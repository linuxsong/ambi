package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Card is one kanban card.
type Card struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	Desc  string `json:"desc,omitempty"`
}

// Column is a named list of cards.
type Column struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Cards []Card `json:"cards"`
}

// State is the persisted, undoable board content.
type State struct {
	Columns []Column `json:"columns"`
	NextID  int      `json:"next_id"`
}

func defaultState() State {
	return State{NextID: 1, Columns: []Column{
		{ID: "todo", Title: "Todo"},
		{ID: "doing", Title: "Doing"},
		{ID: "done", Title: "Done"},
	}}
}

// clone deep-copies s for the undo history.
func (s State) clone() State {
	out := State{NextID: s.NextID, Columns: make([]Column, len(s.Columns))}
	for i, c := range s.Columns {
		c.Cards = slices.Clone(c.Cards)
		out.Columns[i] = c
	}
	return out
}

// locate returns the column and index of card id, or -1, -1.
func (s *State) locate(id int) (col, idx int) {
	for ci, c := range s.Columns {
		for i, card := range c.Cards {
			if card.ID == id {
				return ci, i
			}
		}
	}
	return -1, -1
}

func (s *State) column(id string) int {
	for i, c := range s.Columns {
		if c.ID == id {
			return i
		}
	}
	return -1
}

func (s *State) add(col int, title string) Card {
	c := Card{ID: s.NextID, Title: title}
	s.NextID++
	s.Columns[col].Cards = append(s.Columns[col].Cards, c)
	return c
}

// move puts card id at index (clamped) of column col.
func (s *State) move(id, col, index int) error {
	fc, fi := s.locate(id)
	if fc < 0 {
		return fmt.Errorf("no card %d", id)
	}
	if col < 0 || col >= len(s.Columns) {
		return fmt.Errorf("no column %d", col)
	}
	card := s.Columns[fc].Cards[fi]
	s.Columns[fc].Cards = slices.Delete(s.Columns[fc].Cards, fi, fi+1)
	index = min(max(index, 0), len(s.Columns[col].Cards))
	s.Columns[col].Cards = slices.Insert(s.Columns[col].Cards, index, card)
	return nil
}

func (s *State) remove(id int) error {
	c, i := s.locate(id)
	if c < 0 {
		return fmt.Errorf("no card %d", id)
	}
	s.Columns[c].Cards = slices.Delete(s.Columns[c].Cards, i, i+1)
	return nil
}

func loadState(path string) (State, error) {
	if path == "" {
		return defaultState(), nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return defaultState(), nil
	}
	if err != nil {
		return State{}, err
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return State{}, fmt.Errorf("kanban: %s: %w", path, err)
	}
	if len(s.Columns) == 0 {
		return State{}, fmt.Errorf("kanban: %s: no columns", path)
	}
	for _, c := range s.Columns {
		for _, card := range c.Cards {
			s.NextID = max(s.NextID, card.ID+1)
		}
	}
	return s, nil
}

func saveState(path string, s State) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func cleanTitle(s string) string { return strings.Join(strings.Fields(s), " ") }
