package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Categories are the fixed expense categories.
var Categories = []string{"Food", "Transport", "Housing", "Fun", "Health", "Other"}

// DateLayout is the on-screen and on-disk date format.
const DateLayout = "2006-01-02"

// Expense is one spending record. Amounts are stored in cents.
type Expense struct {
	ID       int    `json:"id"`
	Cents    int64  `json:"cents"`
	Category string `json:"category"`
	Note     string `json:"note"`
	Date     string `json:"date"` // DateLayout
}

var amountRE = regexp.MustCompile(`^\d{1,12}(\.\d{1,2})?$`)

// ParseAmount parses a positive decimal with up to two fractional digits into cents.
func ParseAmount(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("enter an amount")
	}
	if !amountRE.MatchString(s) {
		return 0, errors.New("amount must be a number with up to 2 decimals")
	}
	whole, frac, _ := strings.Cut(s, ".")
	w, _ := strconv.ParseInt(whole, 10, 64)
	f, _ := strconv.ParseInt((frac + "00")[:2], 10, 64)
	if cents := w*100 + f; cents > 0 {
		return cents, nil
	}
	return 0, errors.New("amount must be greater than 0")
}

// Money formats cents as "$1,234.50".
func Money(cents int64) string {
	s := strconv.FormatInt(cents/100, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return fmt.Sprintf("$%s.%02d", s, cents%100)
}

// Form is the editable state of an expense, shared by the add form and the
// edit dialog.
type Form struct {
	Amount   string
	Category int // index into Categories
	Note     string
	Date     string
	Err      string // inline validation message
}

// Expense validates the form and returns the expense it describes (ID 0).
func (f *Form) Expense() (Expense, error) {
	cents, err := ParseAmount(f.Amount)
	if err != nil {
		return Expense{}, err
	}
	date := strings.TrimSpace(f.Date)
	if _, err := time.Parse(DateLayout, date); err != nil {
		return Expense{}, errors.New("date must be YYYY-MM-DD")
	}
	return Expense{Cents: cents, Category: Categories[f.Category], Note: strings.TrimSpace(f.Note), Date: date}, nil
}

func formOf(e Expense) Form {
	return Form{
		Amount:   fmt.Sprintf("%d.%02d", e.Cents/100, e.Cents%100),
		Category: max(0, indexOf(Categories, e.Category)),
		Note:     e.Note,
		Date:     e.Date,
	}
}

func indexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

// Store holds expenses and persists them as JSON ("" path = memory only).
type Store struct {
	Items  []Expense
	nextID int
	path   string
}

// LoadStore reads path if it exists.
func LoadStore(path string) (*Store, error) {
	s := &Store{nextID: 1, path: path}
	if path == "" {
		return s, nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &s.Items); err != nil {
		return nil, fmt.Errorf("budget: %s: %w", path, err)
	}
	for _, e := range s.Items {
		s.nextID = max(s.nextID, e.ID+1)
	}
	return s, nil
}

func (s *Store) save() error {
	if s.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(s.Items, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0o644)
}

func (s *Store) index(id int) int {
	for i, e := range s.Items {
		if e.ID == id {
			return i
		}
	}
	return -1
}

// Get returns the expense with id.
func (s *Store) Get(id int) (Expense, bool) {
	if i := s.index(id); i >= 0 {
		return s.Items[i], true
	}
	return Expense{}, false
}

// Add stores e under a new ID.
func (s *Store) Add(e Expense) error {
	e.ID = s.nextID
	s.nextID++
	s.Items = append(s.Items, e)
	return s.save()
}

// Update replaces the expense with e.ID.
func (s *Store) Update(e Expense) error {
	i := s.index(e.ID)
	if i < 0 {
		return fmt.Errorf("no expense %d", e.ID)
	}
	s.Items[i] = e
	return s.save()
}

// Delete removes the expense with id.
func (s *Store) Delete(id int) error {
	i := s.index(id)
	if i < 0 {
		return fmt.Errorf("no expense %d", id)
	}
	s.Items = append(s.Items[:i], s.Items[i+1:]...)
	return s.save()
}

// Filter returns expenses in category ("" = all) whose note contains query
// (case-insensitive), newest first.
func (s *Store) Filter(category, query string) []Expense {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []Expense
	for _, e := range s.Items {
		if (category == "" || e.Category == category) && strings.Contains(strings.ToLower(e.Note), q) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date > out[j].Date
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// Totals returns the sum of items and the per-category sums in Categories order.
func Totals(items []Expense) (total int64, byCat []int64) {
	byCat = make([]int64, len(Categories))
	for _, e := range items {
		total += e.Cents
		if i := indexOf(Categories, e.Category); i >= 0 {
			byCat[i] += e.Cents
		}
	}
	return total, byCat
}
