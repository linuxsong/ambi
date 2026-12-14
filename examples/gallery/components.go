package main

import (
	"fmt"
	"math"

	"github.com/linuxsong/ambi/ui"
)

// Rating is a reusable star rating defined outside package ui, with the
// same public API any application or library can use:
//
//   - ui.ComponentBase and Build make *Rating an element for .Child(...);
//   - ui.KeyedState keeps a child view per rating, so hovering redraws only
//     that view and not the view the rating appears in;
//   - ui.Canvas draws the stars;
//   - Focusable, OnKeyDown, Role, Label and Value make it usable with the
//     keyboard, screen readers and Agents, and rateAction lets Agents set
//     it directly.
//
// Like the built-in controls, it is controlled: the caller owns Value and
// updates it in OnChange.
type Rating struct {
	ui.ComponentBase
	ID       string
	Label    string
	Value    int // 0 (unrated) to Max
	Max      int // number of stars; 0 means 5
	OnChange func(cx *ui.Cx, v int)
}

// rateAction sets a rating (dispatch it to the rating's ID).
var rateAction = ui.NewActionOf[int]("gallery.rate", ui.Mutate)

const starSize = 28

// ratingView is the child view a Rating keeps in KeyedState.
type ratingView struct {
	r     Rating     // the props of the last Build
	owner *ui.Handle // the view the rating appears in
	hover int        // star under the pointer (1-based), 0 for none
}

// Build implements ui.ComponentBase.
func (r *Rating) Build(cx *ui.Cx) ui.Element {
	v := ui.KeyedState[ratingView](cx, r.ID)
	v.r, v.owner = *r, cx.Handle()
	if v.r.Max <= 0 {
		v.r.Max = 5
	}
	cx.NotifyView(v) // render the child view with the new props in this frame
	return ui.Embed(v)
}

// Render implements ui.View.
func (v *ratingView) Render(cx *ui.Cx) ui.Element {
	th, r := cx.Theme(), v.r
	shown := r.Value
	if v.hover > 0 {
		shown = v.hover // preview the rating under the pointer
	}
	stars := ui.Canvas(func(p *ui.Painter) {
		for i := range r.Max {
			x := float32(i)*starSize + starSize/2
			star := starPath(x, starSize/2, starSize/2-2, starSize/4-1)
			if i < shown {
				p.FillPath(star, th.Accent)
			} else {
				p.StrokePath(star, ui.Stroke{Width: 1.5, Join: ui.JoinRound}, th.Border)
			}
		}
	}).ID("stars").Width(float32(r.Max) * starSize).Height(starSize).Cursor(ui.CursorPointer).
		OnPointerMove(func(cx *ui.Cx, e ui.PointerEvent) bool {
			v.hover = min(r.Max, max(1, int(e.LocalX/starSize)+1))
			return true
		}).
		OnPointerLeave(func(cx *ui.Cx, _ ui.PointerEvent) { v.hover = 0 }).
		OnClick(func(cx *ui.Cx) { v.set(v.hover) })
	return ui.Div().ID(r.ID).Row().Gap(10).AlignItems(ui.Center).
		Role(ui.RoleSlider).Label(r.Label).Value(fmt.Sprintf("%d of %d", r.Value, r.Max)).
		Focusable().OnKeyDown(func(cx *ui.Cx, e ui.KeyEvent) bool { return v.key(e) }).
		On(rateAction.Handle(func(cx *ui.Cx, n int) error {
			if n < 0 || n > r.Max {
				return fmt.Errorf("rating %d is outside 0..%d", n, r.Max)
			}
			v.set(n)
			return nil
		})).
		Child(stars).
		Child(ui.Text(fmt.Sprintf("%d/%d", shown, r.Max)).ID("value").Mono().TextColor(th.TextMuted))
}

// key changes the rating with the arrow keys, Home and End.
func (v *ratingView) key(e ui.KeyEvent) bool {
	n := v.r.Value
	switch e.Key {
	case ui.KeyRight, ui.KeyUp:
		n++
	case ui.KeyLeft, ui.KeyDown:
		n--
	case ui.KeyHome:
		n = 0
	case ui.KeyEnd:
		n = v.r.Max
	default:
		return false
	}
	v.set(min(v.r.Max, max(0, n)))
	return true
}

// set schedules OnChange with a fresh context for the owner. Update
// re-renders the owner to pass the new Value back in.
func (v *ratingView) set(n int) {
	change := v.r.OnChange
	if n == v.r.Value || change == nil {
		return
	}
	v.owner.Update(func(cx *ui.Cx) { change(cx, n) })
}

// starPath returns a five-pointed star centered at (cx, cy).
func starPath(cx, cy, outer, inner float32) *ui.Path {
	p := ui.NewPath()
	for i := range 10 {
		r := outer
		if i%2 == 1 {
			r = inner
		}
		a := float64(i)*math.Pi/5 - math.Pi/2
		x, y := cx+r*float32(math.Cos(a)), cy+r*float32(math.Sin(a))
		if i == 0 {
			p.MoveTo(x, y)
		} else {
			p.LineTo(x, y)
		}
	}
	return p.Close()
}

// componentsPage shows custom components: two independent Ratings.
type componentsPage struct {
	food, service int
}

func (p *componentsPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	row := func(title string, r *Rating) *ui.DivElement {
		return ui.Div().Row().Gap(16).AlignItems(ui.Center).
			Child(ui.Text(title).Width(80)).Child(r)
	}
	return ui.Div().ID("components").Column().Gap(16).
		Child(ui.Div().Column().Gap(12).Padding(16).Background(th.Surface).Border(1, th.Border).Radius(10).
			Child(ui.Text("Rating: a component built from public API").TextRole(ui.TextRoleHeadline)).
			Child(ui.Text("Hover to preview, click to rate; when focused, use the arrow keys, Home and End.").
				FontSize(12).TextColor(th.TextMuted)).
			Child(row("Food", &Rating{ID: "food", Label: "Food", Value: p.food,
				OnChange: func(cx *ui.Cx, v int) { p.food = v }})).
			Child(row("Service", &Rating{ID: "service", Label: "Service", Value: p.service,
				OnChange: func(cx *ui.Cx, v int) { p.service = v }})).
			Child(ui.Text(fmt.Sprintf("Food %d, service %d", p.food, p.service)).ID("summary")))
}
