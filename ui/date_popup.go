package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/cldr"
)

const (
	datePopupButton = "choose-date"
	datePopupDialog = "calendar-dialog"
	datePopupGrid   = "calendar"
)

func (f *DateFieldElement) addCalendarPopup(b *builder, root *DivElement, segments *segmentedField) {
	if segments.storage == nil || segments.disabled || segments.readOnly {
		return
	}
	state := segments.state()
	dialogID := joinID(segments.full, datePopupDialog)
	calendarID := joinID(dialogID, datePopupGrid)
	buttonID := joinID(segments.full, datePopupButton)
	closePopup := func(cx *Cx, keyboard bool) {
		state := segments.state()
		if state.popupDate.IsZero() {
			return
		}
		state.popupDate = Date{}
		segments.storage.comp = state
		w := cx.w
		w.markDirty()
		if w.focus != "" && w.focus != buttonID && !onOrIn(w.focus, dialogID) {
			return
		}
		focus := state.lastFocus
		if focus == "" {
			for _, token := range segments.tokens {
				if token.width != 0 {
					focus = segments.segmentID(token.part)
					break
				}
			}
		}
		if focus != "" {
			w.setFocus(focus, keyboard)
		}
	}
	openPopup := func(cx *Cx) {
		state := segments.state()
		if !state.popupDate.IsZero() {
			return
		}
		selection := popupSelectedDate(state)
		calendar := f.popupCalendar(selection)
		day := calendar.entryDay(cx.w, calendarID, initialPopupDate(cx.w.app, selection, state))
		if !calendar.fits(day) {
			return
		}
		state.popupDate = day
		segments.storage.comp = state
		if live := cx.w.states[calendarID]; live != nil {
			// A closed popup can reopen before the old frame is released.
			live.comp = calendarState{value: selection, day: day}
		}
		cx.w.markDirty()
		cx.Focus(calendarDayID(calendarID, day))
	}

	root.OnKeyDown(func(cx *Cx, e KeyEvent) bool {
		if e.Key != KeyDown || e.Mods != ModAlt {
			return false
		}
		openPopup(cx)
		return true
	})
	chooseDate := b.appStrings().ChooseDate
	open := !state.popupDate.IsZero()
	m := segments.metrics
	if m.baseHeight <= 0 {
		m = b.controlMetrics(&f.style)
	}
	if !f.hideCalendar {
		segHeightScale := max(float32(1), segments.textScale)
		button := Button(datePopupButton, "").Label(chooseDate).Icon(IconCalendar).
			Width(m.baseHeight).Height(roundControlPx((m.baseHeight-4)*segHeightScale)).
			OnClick(func(cx *Cx) {
				if segments.state().popupDate.IsZero() {
					openPopup(cx)
				} else {
					closePopup(cx, cx.w.focusVisible)
				}
			}).lowerButtonMetrics(b.th, false, m)
		root.Child(button.Expanded(open))
	}
	if !open {
		return
	}

	calendar := f.popupCalendar(popupSelectedDate(state))
	calendar.initialDay = state.popupDate
	calendar.OnChange(func(cx *Cx, day Date) {
		if f.setDate(cx, segments.storage, segments.full, day) {
			closePopup(cx, cx.w.focusVisible)
		}
	})
	th := b.th
	popup := Div().ID(datePopupDialog).Role(RoleDialog).Label(chooseDate).Column().
		Background(th.Surface).Border(1, th.Border).Radius(m.radius).Padding(2).Shadow(shadowMdPreset).
		Child(calendar)
	popup.defaults = new(Style).applyControlBodyDefaults(m.fontSize)
	layer := Anchored(popup).OnDismiss(func(cx *Cx) { closePopup(cx, true) })
	layer.popup = true
	root.Child(layer)
}

func (f *DateFieldElement) popupCalendar(selection Date) *CalendarElement {
	c := Calendar(datePopupGrid, selection).Min(f.min).Max(f.max).Unavailable(f.unavailable)
	c.locale, c.firstWeekday = f.locale, f.firstWeekday
	return c
}

func popupSelectedDate(state segmentFieldState) Date {
	if state.committed == "" {
		return Date{}
	}
	date, _ := ParseDate(state.committed)
	return date
}

func initialPopupDate(app *App, selection Date, state segmentFieldState) Date {
	day := selection
	if day.IsZero() {
		day = DateFromTime(app.calendarNow())
	}
	if day.IsZero() {
		day = DateOf(1, time.January, 1)
	}
	year, month := day.Year(), day.Month()
	if draft := state.draft[cldr.Year]; draft.set && draft.number >= 1 && draft.number <= lastDateYear {
		year = draft.number
	}
	if draft := state.draft[cldr.Month]; draft.set && draft.number >= 1 && draft.number <= 12 {
		month = time.Month(draft.number)
	}
	if year != day.Year() || month != day.Month() {
		return DateOf(year, month, 1)
	}
	return day
}
