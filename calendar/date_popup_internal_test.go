package calendar

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
)

func TestDateFieldPopupDomainInternal(t *testing.T) {
	t.Parallel()

	// Verify calendarComp keeps zero reverse-coupling handles.
	for field := range reflect.TypeFor[calendarComp]().Fields() {
		for _, forbidden := range []string{"ownsNode", "onMountHost", "dateField", "open"} {
			if strings.EqualFold(field.Name, forbidden) {
				t.Fatalf("calendarComp contains forbidden reverse-coupling field %s", field.Name)
			}
		}
	}

	dates := cldr.DateLocale("en-US")
	cfg := segmentConfig{
		dates:  dates,
		tokens: dateformat.ParseSegmentPattern(dates.Pattern(cldr.NumericDate)),
	}
	props := core.NewCustomState(dateFieldProps{
		value:          DateOf(2026, time.May, 10),
		calendarButton: true,
	}, func(dateFieldProps, dateFieldProps) bool { return false })
	comp := &dateFieldComp{
		props:             props,
		open:              core.NewState(false),
		fieldAnchorRef:    core.NewRef(),
		calendarButtonRef: core.NewRef(),
	}
	comp.engine = newSegmentEngine(comp.adapter(), cfg)

	// Unbound / zero / external NodeIDs must never be owned.
	if comp.fieldOwnsNode(cfg, 0) {
		t.Fatal("fieldOwnsNode(0) must be false")
	}
	if comp.fieldOwnsNode(cfg, core.NodeID(9999)) {
		t.Fatal("fieldOwnsNode(external) must be false")
	}
	// anchorRefFor prefers user Ref when provided, else internal fieldAnchorRef.
	if got := comp.anchorRefFor(dateFieldProps{}); got != comp.fieldAnchorRef {
		t.Fatal("anchorRefFor without user Ref did not return fieldAnchorRef")
	}
	userRef := core.NewRef()
	if got := comp.anchorRefFor(dateFieldProps{common: commonConfig{ident: elemIdentity{ref: userRef}}}); got != userRef {
		t.Fatal("anchorRefFor with user Ref did not reuse user Ref")
	}
}

func TestDateFieldInternalPopupLatch(t *testing.T) {
	t.Parallel()

	loc := core.Locale{RegionalFormat: "en-US", Languages: []string{"en-US"}}
	dates := cldr.DateLocale("en-US")
	cfg := segmentConfig{
		dates:    dates,
		tokens:   dateformat.ParseSegmentPattern(dates.Pattern(cldr.NumericDate)),
		external: "2026-05-10",
	}
	var comp *dateFieldComp
	reentered := false
	props := core.NewCustomState(dateFieldProps{
		value:          DateOf(2026, time.May, 10),
		locale:         &loc,
		calendarButton: true,
		onChange: func(cx *core.Cx, _ Date) {
			if !reentered {
				reentered = true
				// Same-stack reentrant ordinary edit during settlePopupOpen closes open latch.
				comp.engine.step(cx, cfg, cldr.Day, 1)
			}
		},
	}, func(dateFieldProps, dateFieldProps) bool { return false })
	comp = &dateFieldComp{
		props:             props,
		open:              core.NewState(false),
		fieldAnchorRef:    core.NewRef(),
		calendarButtonRef: core.NewRef(),
	}
	comp.engine = newSegmentEngine(comp.adapter(), cfg)

	// Make valid pending draft on Day ("2"), then call openPopup directly so same-stack
	// reentrant step closes open and openPopup's post-settle guard exits without restoring true.
	dummyCx := &core.Cx{}
	comp.engine.typeText(dummyCx, cfg, cldr.Day, "2")
	comp.openPopup(dummyCx, comp.calendarButtonRef)
	if !reentered {
		t.Fatal("openPopup -> settlePopupOpen did not invoke OnChange for valid pending draft")
	}
	if comp.open.Peek() {
		t.Fatal("same-stack reentrant ordinary edit did not keep open latch false")
	}
	if got := comp.engine.state.Peek().committed; got != "2026-05-03" {
		t.Fatalf("committed after same-stack reentrant step = %q, want 2026-05-03", got)
	}

	// Re-calling openPopup while already open or ReadOnly is a no-op; acceptPopupDate rejects ReadOnly and invalid dates.
	comp.open.Set(true)
	comp.openPopup(dummyCx, comp.calendarButtonRef)
	if !comp.open.Peek() {
		t.Fatal("openPopup while already open unexpectedly closed popup")
	}
	if comp.acceptPopupDate(dummyCx, Date{}) {
		t.Fatal("acceptPopupDate(zero Date) must return false")
	}
	roProps := props.Peek()
	roProps.readOnly = true
	props.Set(roProps)
	if comp.acceptPopupDate(dummyCx, DateOf(2026, time.May, 15)) {
		t.Fatal("acceptPopupDate while ReadOnly must return false")
	}
	if comp.setWireValue(dummyCx, "2026-05-15") {
		t.Fatal("setWireValue while ReadOnly must return false")
	}
}
