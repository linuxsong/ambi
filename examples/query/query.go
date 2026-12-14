package main

import (
	"context"
	"fmt"
	"hash/fnv"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/linuxsong/ambi/ui"
)

const (
	placeholder   = "Search, e.g. level:error | SELECT status, count(*) AS cnt GROUP BY status"
	searchLabel   = "Search"
	windowPadding = 16
	searchGap     = 8
)

// Query is the root view: a CLS query box with highlighting, completion
// and history, and the result of the last search.
type Query struct {
	text string
	src  source
	dark bool

	// values asks the server for field values; debounce is how long the
	// user must pause typing before it is asked.
	values   func(ctx context.Context, field, prefix string) []string
	debounce time.Duration

	// History browsing with Up and Down: browse indexes browsing (-1 when
	// not browsing), draft is the text from before.
	browse   int
	browsing []string
	draft    string

	searches int
	last     string // the last submitted query
}

// NewQuery returns the query view with the sample index and history.
func NewQuery() *Query {
	return &Query{
		src:    source{fields: sampleFields, history: slices.Clone(sampleHistory)},
		values: fetchValues, debounce: 250 * time.Millisecond, browse: -1,
	}
}

// Render describes the window.
func (q *Query) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	theme, explicit := "Dark theme", "Ctrl-Space"
	syntax := &lightSyntax
	if q.dark {
		theme = "Light theme"
		syntax = &darkSyntax
	}
	if runtime.GOOS == "darwin" {
		explicit = "F5"
	}
	return ui.Div().Column().Gap(12).Padding(windowPadding).
		Child(ui.Div().Row().Gap(8).AlignItems(ui.Center).
			Child(ui.Text("Log search").TextRole(ui.TextRoleTitle)).
			Child(ui.Spacer()).
			Child(ui.Button("theme", theme).OnClick(func(cx *ui.Cx) {
				// An explicit choice ends the system tracking installed at startup.
				cx.App().OnSystemPreferencesChange(nil)
				q.setDark(cx.App(), !q.dark)
			}))).
		Child(ui.Div().Row().Gap(searchGap).AlignItems(ui.Start).
			Child(ui.Editor("query", q.text).Label("Query").Placeholder(placeholder).Mono().Grow(1).
				MaxRows(6).SubmitOnEnter().OnSubmit(q.submit).
				OnChange(func(_ *ui.Cx, s string) { q.text = s; q.browse = -1 }).
				OnKeyDown(q.browseHistory).
				Decorations(syntax.decorations).
				Complete(q.complete)).
			Child(ui.Button("search", searchLabel).Primary().OnClick(q.submit))).
		Child(ui.Text(fmt.Sprintf("Enter searches, Shift-Enter adds a line, Up/Down browse history, %s completes.", explicit)).
			FontSize(12).TextColor(th.TextMuted)).
		Child(q.result(th))
}

func (q *Query) result(th *ui.Theme) ui.Element {
	if q.searches == 0 {
		return ui.Text("No search yet.").ID("count").TextColor(th.TextMuted)
	}
	shown := q.last
	if shown == "" {
		shown = "(everything)"
	}
	return ui.Div().Column().Gap(6).Padding(12).Radius(th.Radius).Border(1, th.Border).Background(th.Surface).
		Child(ui.Text(shown).ID("submitted").Mono().Selectable()).
		Child(ui.Text(fmt.Sprintf("%d matching logs (simulated)", fakeCount(q.last))).ID("count").TextColor(th.TextMuted))
}

// complete answers the editor's completion requests.
func (q *Query) complete(cx *ui.Cx, r *ui.CompletionRequest) {
	if r.Trigger == ui.TriggerFocus && strings.TrimSpace(r.Text) != "" {
		return // focus offers the history only in an empty box
	}
	items, lookup := q.src.complete(r.Text, r.Caret)
	if lookup == nil {
		r.Show(items)
		return
	}
	values, debounce := q.values, q.debounce
	r.Go(func(ctx context.Context) []ui.Completion {
		t := time.NewTimer(debounce)
		defer t.Stop()
		select {
		case <-ctx.Done(): // the user typed on: skip the server
			return nil
		case <-t.C:
		}
		return lookup.items(values(ctx, lookup.field.Name, lookup.prefix))
	})
}

// historyBoundary lets the editor move between hard and soft lines. The
// editor exposes byte offsets, so only treat a whole logical line as a
// boundary if it fits without wrapping.
func (q *Query) historyBoundary(cx *ui.Cx, caret int, up bool) bool {
	if up && caret == 0 || !up && caret == len(q.text) {
		return true
	}
	start := strings.LastIndexByte(q.text[:caret], '\n') + 1
	line, _, _ := strings.Cut(q.text[start:], "\n")
	if up && start > 0 || !up && start+len(line) < len(q.text) {
		return false
	}
	// A recalled query places the caret at the end. Keep consecutive Up
	// presses browsing until the user moves into the query.
	if q.browse >= 0 && caret == len(q.text) {
		return true
	}
	// The editor and button have 8 and 12 px of padding and a 1 px border.
	const insets = 2*(8+1) + 2*(12+1)
	width := cx.WindowSize().Width - 2*windowPadding - searchGap - insets
	return cx.MeasureText(line, ui.TextStyle{Mono: true}).Width+cx.MeasureText(searchLabel, ui.TextStyle{}).Width <= width
}

// The completion list takes Up and Down before browseHistory runs.
func (q *Query) browseHistory(cx *ui.Cx, e ui.KeyEvent) bool {
	if e.Mods != 0 || e.Key != "up" && e.Key != "down" {
		return false
	}
	start, end, ok := cx.EditorSelection(cx.ID("query"))
	if !ok || start != end || end > len(q.text) {
		return false
	}
	up := e.Key == "up"
	if !up && q.browse < 0 || !q.historyBoundary(cx, start, up) {
		return false
	}
	switch {
	case q.browse < 0:
		q.draft, q.browsing = q.text, nil
		for _, h := range q.src.history {
			if h != q.draft {
				q.browsing = append(q.browsing, h)
			}
		}
		if len(q.browsing) == 0 {
			return false
		}
		q.browse = 0
	case !up && q.browse == 0:
		q.text, q.browse = q.draft, -1
		return true
	case up:
		q.browse = min(q.browse+1, len(q.browsing)-1)
	default:
		q.browse--
	}
	q.text = q.browsing[q.browse]
	return true
}

// submit runs the search and records it in the history.
func (q *Query) submit(cx *ui.Cx) {
	q.last = strings.TrimSpace(q.text)
	q.searches++
	q.browse = -1
	if q.last != "" {
		q.src.history = slices.Insert(slices.DeleteFunc(q.src.history, func(h string) bool { return h == q.last }), 0, q.last)
	}
}

func (q *Query) setDark(app *ui.App, dark bool) {
	q.dark = dark
	p := app.SystemPreferences()
	if dark {
		p.Appearance = ui.AppearanceDark
	} else {
		p.Appearance = ui.AppearanceLight
	}
	app.SetTheme(ui.ThemeForPreferences(p))
}

// fakeCount stands in for the number of logs a query matches.
func fakeCount(query string) int {
	h := fnv.New32a()
	h.Write([]byte(query))
	return int(h.Sum32() % 50000)
}
