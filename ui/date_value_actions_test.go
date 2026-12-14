package ui

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func TestDateFieldAgentValuesAndNativeSteps(t *testing.T) {
	d := func(day int) Date { return DateOf(2026, time.November, day) }
	value, changes := d(25), 0
	h := headless(t, newView(func(*Cx) Element {
		return Column(
			DateField("date", value).CalendarButton(false).
				Locale(Locale{RegionalFormat: "en-US"}).Min(d(1)).Max(d(30)).
				Unavailable(func(x Date) bool { return x == d(27) }).
				OnChange(func(_ *Cx, next Date) { value, changes = next, changes+1 }),
			DateField("readonly", value).CalendarButton(false).ReadOnly(true).
				OnChange(func(_ *Cx, next Date) { value, changes = next, changes+1 }),
			DateField("disabled", value).CalendarButton(false).Disabled(true).
				OnChange(func(_ *Cx, next Date) { value, changes = next, changes+1 }),
		)
	}))
	set := func(c *agent.Client, id, wire string) error {
		_, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: id, Op: agent.OpSetValue, Value: json.RawMessage(wire)})
		return err
	}

	read := hello(t, h, agent.CapInteract)
	agentCode(t, set(read, "date", `"2026-11-26"`), agent.ErrDenied)
	agentCode(t, set(read, "date/day", `"26"`), agent.ErrDenied)
	if changes != 0 || value != d(25) {
		t.Fatal("unauthorized writes changed the value")
	}
	write := hello(t, h, agent.CapMutate)
	for _, tc := range []struct {
		id, wire, want string
	}{
		{"date", `"2026-02-30"`, agent.ErrBadRequest},
		{"date", `"2026-10-31"`, agent.ErrBadRequest},
		{"date", `"2026-11-27"`, agent.ErrBadRequest},
		{"date", `"11/26/2026"`, agent.ErrBadRequest},
		{"date", `null`, agent.ErrBadRequest},
		{"date/day", `26`, agent.ErrBadRequest},
		{"date/day", `"0"`, agent.ErrBadRequest},
		{"date/day", `"2.5"`, agent.ErrBadRequest},
		{"readonly", `"2026-11-26"`, agent.ErrBadRequest},
		{"readonly/day", `"26"`, agent.ErrBadRequest},
		{"disabled", `"2026-11-26"`, agent.ErrDisabled},
		{"disabled/day", `"26"`, agent.ErrDisabled},
	} {
		if err := set(write, tc.id, tc.wire); agent.ErrorCode(err) != tc.want || value != d(25) || changes != 0 {
			t.Errorf("%s set_value %s = %v, value = %s, changes = %d", tc.id, tc.wire, err, value, changes)
		}
	}
	for _, id := range []string{"readonly", "readonly/day"} {
		node := h.Find(id)
		if node == nil || !node.ReadOnly || slices.Contains(node.Actions, agent.OpSetValue) {
			t.Errorf("read-only semantics for %s = %+v", id, node)
		}
	}

	if err := set(write, "date", `"2026-11-26"`); err != nil || value != d(26) || h.Find("date").Value != "2026-11-26" {
		t.Fatalf("valid date = %s, %v", value, err)
	}
	if err := set(write, "date/day", `"28"`); err != nil || value != d(28) {
		t.Fatalf("valid day segment = %s, %v", value, err)
	}
	h.do(func() {
		(*platformHandler)(h.w).AXAction("date/day", "increment")
		(*platformHandler)(h.w).AXAction("readonly/day", "increment")
		(*platformHandler)(h.w).AXAction("disabled/day", "increment")
	})
	if value != d(29) {
		t.Fatalf("native increment = %s, want %s", value, d(29))
	}
	h.do(func() { (*platformHandler)(h.w).AXAction("date/day", "decrement") })
	if value != d(28) {
		t.Fatalf("native decrement = %s, want %s", value, d(28))
	}

	if err := set(write, "date", `""`); err != nil || !value.IsZero() || h.Find("date").Value != "" {
		t.Fatalf("cleared date = %s, %v", value, err)
	}
	noErrors(t, h)
}

func TestTimeFieldAgentValuePrecisionAndPrivacy(t *testing.T) {
	minutes := TimeOf(14, 30, 42)
	seconds := TimeOf(14, 30, 42)
	h := headless(t, newView(func(*Cx) Element {
		return Column(
			TimeField("minute", minutes).HourCycle(HourCycle24).Min(TimeOf(8, 0, 0)).Max(TimeOf(18, 0, 0)).
				OnChange(func(_ *Cx, v TimeOfDay) { minutes = v }),
			Div().ID("private").Private().Child(
				TimeField("second", seconds).Locale(Locale{RegionalFormat: "en-US"}).HourCycle(HourCycle12).ShowSeconds(true).
					OnChange(func(_ *Cx, v TimeOfDay) { seconds = v }),
			),
		)
	}))
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	write := hello(t, h, agent.CapMutate)
	set := func(id, value string) error {
		_, err := write.Act(agent.ActParams{Rev: h.Rev(), Target: id, Op: agent.OpSetValue, Value: json.RawMessage(strconv.Quote(value))})
		return err
	}
	const secID = "private/second"
	for _, tc := range []struct {
		id, wire string
	}{
		{"minute", "12:34:00"},
		{"minute", "18:01"},
		{"minute", "07:59"},
		{"minute", "99:59"},
		{"minute", "12.34"},
		{secID, "12:34"},
		{secID, "12:34:60"},
	} {
		agentCode(t, set(tc.id, tc.wire), agent.ErrBadRequest)
	}
	if minutes != TimeOf(14, 30, 42) || seconds != TimeOf(14, 30, 42) {
		t.Fatal("invalid time changed a value")
	}
	if err := set("minute", "12:34"); err != nil || minutes != TimeOf(12, 34, 0) || h.Find("minute").Value != "12:34" {
		t.Fatalf("minute edit = %s, %v", minutes, err)
	}
	if err := set(secID, "12:34:56"); err != nil || seconds != TimeOf(12, 34, 56) {
		t.Fatalf("second edit = %s, %v", seconds, err)
	}
	h.do(func() { (*platformHandler)(h.w).AXSetValue(secID+"/second", "35") })
	if seconds != TimeOf(12, 34, 35) {
		t.Fatalf("native seconds edit = %s", seconds)
	}
	const periodID = secID + "/dayPeriod"
	for _, tc := range []struct {
		client *agent.Client
		show   bool
	}{
		{write, false},
		{hello(t, h, agent.CapSensitive), true},
	} {
		obs, err := tc.client.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		part := obs.Tree.Find(periodID)
		field := obs.Tree.Find(secID)
		if part == nil || field == nil || !field.Private || !part.Private ||
			tc.show && (field.Value != "12:34:35" || part.ValueText == "") ||
			!tc.show && (field.Value != "" || part.Value != "" || part.ValueText != "") {
			t.Errorf("sensitive=%t: field %+v, segment %+v", tc.show, field, part)
		}
	}
	if err := set(secID, ""); err != nil || !seconds.IsZero() {
		t.Fatalf("cleared time = %s, %v", seconds, err)
	}
	noErrors(t, h)
}
