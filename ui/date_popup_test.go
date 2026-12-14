package ui

import (
	"testing"
	"time"
)

const calendarPopupPath = "date/calendar-dialog/calendar"

func TestDateFieldPopupKeyboard(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		value := DateOf(2026, time.November, 25)
		changes := 0
		view := newView(func(*Cx) Element {
			return Div().Column().AlignItems(Start).Gap(12).Child(
				DateField("date", value).Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(_ *Cx, next Date) { value, changes = next, changes+1 }),
				Button("after", "After"),
			)
		})
		h := headless(t, view)
		const month = "date/month"
		h.Focus(month)
		must(t, h.Press("alt-down"))
		if dialog := h.Find("date/calendar-dialog"); dialog == nil || dialog.Role != string(RoleDialog) {
			t.Fatalf("popup dialog = %+v", dialog)
		}
		if got := h.Focused(); got != calendarPopupPath+"/grid/2026-11-25" {
			t.Fatalf("opening focus = %q", got)
		}
		must(t, h.Press("pagedown"))
		if got := h.Focused(); got != calendarPopupPath+"/grid/2026-12-25" {
			t.Fatalf("paging focus = %q", got)
		}
		must(t, h.Press("escape"))
		if h.Find("date/calendar-dialog") != nil || h.Focused() != month || changes != 0 {
			t.Fatalf("cancel: dialog=%v focus=%q changes=%d", h.Find("date/calendar-dialog") != nil, h.Focused(), changes)
		}
		must(t, h.Click("date/choose-date"))
		must(t, h.Press("right"))
		must(t, h.Press("enter"))
		if h.Find("date/calendar-dialog") != nil || h.Focused() != month ||
			changes != 1 || value != DateOf(2026, time.November, 26) {
			t.Fatalf("selection: value=%v focus=%q changes=%d", value, h.Focused(), changes)
		}
		noErrors(t, h)
	})
}

func TestDateFieldPopupPartialDraft(t *testing.T) {
	view := newView(func(*Cx) Element {
		return DateField("date", Date{}).CalendarButton(false).Locale(Locale{RegionalFormat: "en-US"}).
			OnChange(func(*Cx, Date) { t.Error("partial draft committed") })
	})
	h := NewHeadless(view, HeadlessOptions{Width: 500, Height: 450, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	if h.Find("date/choose-date") != nil {
		t.Fatal("CalendarButton(false) showed a button")
	}
	h.Focus("date/year")
	h.Type("2028")
	h.Focus("date/month")
	h.Type("4")
	h.Focus("date/year")
	must(t, h.Press("alt-down"))
	if n := h.Find(calendarPopupPath + "/grid"); n == nil || n.Label != "April 2028" {
		t.Fatalf("partial draft opened calendar %+v", n)
	}
	must(t, h.Press("escape"))
	if year, month, date := h.Find("date/year"), h.Find("date/month"), h.Find("date"); year == nil || year.Value != "2028" ||
		month == nil || month.Value != "4" || date == nil || date.Value != "" || h.Focused() != "date/year" {
		t.Fatalf("cancel lost draft: year=%+v month=%+v date=%+v focus=%q", year, month, date, h.Focused())
	}
	noErrors(t, h)
}
