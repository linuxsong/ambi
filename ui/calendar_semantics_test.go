package ui

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestCalendarSemanticProjection(t *testing.T) {
	var live semanticLive
	var clicks int
	v := newView(func(cx *Cx) Element {
		title := Div().ID("month").Role(RoleHeading).Label("November 2026").Child(Text("November 2026"))
		title.attrs().live = live
		header := Div().ID("sunday").Role(RoleColumnHeader).Label("Sunday")
		header.attrs().grid = &gridSemantics{rowIndex: new(0), columnIndex: new(0)}
		headers := Div().ID("headers").Role(RoleRow).Child(header)
		headers.attrs().grid = &gridSemantics{rowIndex: new(0)}
		day := Div().ID("2026-11-01").Role(RoleGridCell).Label("Sunday, November 1, 2026").
			Value("2026-11-01").Description("Unavailable").Focusable().Size(32).
			OnClick(func(cx *Cx) { clicks++ })
		day.attrs().grid = &gridSemantics{rowIndex: new(1), columnIndex: new(0)}
		day.attrs().unavailable = true
		row := Div().ID("week").Role(RoleRow).Child(day)
		row.attrs().grid = &gridSemantics{rowIndex: new(1)}
		grid := Div().ID("grid").Role(RoleGrid).Column().Child(headers, row)
		grid.attrs().grid = &gridSemantics{rowCount: new(7), columnCount: new(7)}
		return Div().Column().Child(title, grid)
	})
	h := headless(t, v)
	const dayID = "grid/week/2026-11-01"
	var p axWindow
	h.do(func() {
		w := h.w
		w.plat, w.surface = &p, &countingSurface{}
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		w.invalidate(v)
		w.produceFrame(true)
		before := w.presented
		live = semanticLivePolite
		w.invalidate(v)
		w.produceFrame(true)
		after := w.presented

		if before.semHash == after.semHash || before.axHash == after.axHash {
			t.Error("live property should change both semantic and accessibility hashes")
		}
		if len(p.trees) != 2 || p.trees[1] != after.ax {
			t.Errorf("published %d accessibility trees, want 2", len(p.trees))
		}
		if old, new := findAX(before.ax, "month"), findAX(after.ax, "month"); old == nil || old.Live != "" || new == nil || new.Live != "polite" {
			t.Errorf("expected live title only on the new frame, got %v and %v", old, new)
		}
		if n := findAX(after.ax, "grid/headers/sunday"); n == nil || n.RowIndex == nil || *n.RowIndex != 0 ||
			n.ColumnIndex == nil || *n.ColumnIndex != 0 {
			t.Errorf("column header's zero coordinates were lost: %+v", n)
		}
		if n := findAX(after.ax, dayID); n == nil || !n.Disabled || n.RowIndex == nil || *n.RowIndex != 1 ||
			n.ColumnIndex == nil || *n.ColumnIndex != 0 || slices.Contains(n.Actions, "press") {
			t.Errorf("unexpected accessibility day: %+v", n)
		}
	})
	if n := h.Find("grid"); n == nil || n.RowCount == nil || *n.RowCount != 7 || n.ColumnCount == nil || *n.ColumnCount != 7 {
		t.Fatalf("unexpected semantic grid: %+v", n)
	}
	if n := h.Find(dayID); n == nil || !n.Disabled || !slices.Equal(n.Actions, []string{agent.OpFocus}) {
		t.Fatalf("unexpected unavailable day semantics: %+v", n)
	}
	client := hello(t, h, agent.CapMutate)
	if err := act(t, h, client, dayID, agent.OpActivate); agent.ErrorCode(err) != agent.ErrBadRequest || clicks != 0 {
		t.Fatalf("unavailable day was activated by the Agent, clicks = %d, error = %v", clicks, err)
	}
	must(t, act(t, h, client, dayID, agent.OpFocus))
	if n := h.Find(dayID); n == nil || !n.Focused {
		t.Fatalf("unavailable day was not focused: %+v", n)
	}
	must(t, h.Click(dayID))
	if clicks != 1 {
		t.Fatalf("pointer interaction on the unavailable day ran %d times, want 1", clicks)
	}
	noErrors(t, h)
}
