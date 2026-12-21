package apicheck

import (
	"flag"
	"image"
	"reflect"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

type emptyView struct{}

func (emptyView) Render(*ui.Cx) ui.Element { return ui.Div() }

func TestControlSizeStylegenCoverage(t *testing.T) {
	wantSig := reflect.TypeFor[func(ui.ControlSize)]()
	elements := []any{
		&ui.Style{},
		&ui.DivElement{},
		&ui.TextElement{},
		&ui.ButtonElement{},
		&ui.CheckboxElement{},
		&ui.TextFieldElement{},
		&ui.SearchFieldElement{},
		&ui.TextAreaElement{},
		&ui.EditorElement{},
		&ui.SelectElement[string]{},
		&ui.NumberFieldElement{},
		&ui.ComboboxElement{},
		&ui.DateFieldElement{},
		&ui.TimeFieldElement{},
		&ui.DateRangeFieldElement{},
		&ui.ColorPickerElement{},
		&ui.ColorFieldElement{},
		&ui.SegmentedElement{},
		&ui.TabsElement{},
		&ui.DisclosureElement{},
		&ui.FieldElement{},
		&ui.CalendarElement{},
		&ui.FormElement{},
		&ui.GroupBoxElement{},
		&ui.CardElement{},
	}
	for _, el := range elements {
		rt := reflect.TypeOf(el)
		m, ok := rt.MethodByName("ControlSize")
		if !ok {
			t.Errorf("%s missing ControlSize method", rt)
			continue
		}
		if m.Type.NumIn() != 2 || m.Type.In(1) != wantSig.In(0) || m.Type.NumOut() != 1 || m.Type.Out(0) != rt {
			t.Errorf("%s.ControlSize signature = %s, want func(ui.ControlSize) %s", rt, m.Type, rt)
		}
	}
}

func TestElevationStylegenLeafExclusionAndShadowPreserved(t *testing.T) {
	t.Parallel()
	excluded := []struct {
		name string
		typ  reflect.Type
	}{
		{"SpinnerElement", reflect.TypeFor[*ui.SpinnerElement]()},
		{"ProgressElement", reflect.TypeFor[*ui.ProgressElement]()},
		{"IconElement", reflect.TypeFor[*ui.IconElement]()},
		{"SliderElement", reflect.TypeFor[*ui.SliderElement]()},
		{"RangeSliderElement", reflect.TypeFor[*ui.RangeSliderElement]()},
	}
	for _, tc := range excluded {
		if _, ok := tc.typ.MethodByName("Elevation"); ok {
			t.Errorf("%s unexpectedly exposes Elevation", tc.name)
		}
		if _, ok := tc.typ.MethodByName("Shadow"); !ok {
			t.Errorf("%s lost Shadow method", tc.name)
		}
	}

	included := []struct {
		name string
		typ  reflect.Type
	}{
		{"DivElement", reflect.TypeFor[*ui.DivElement]()},
		{"TextElement", reflect.TypeFor[*ui.TextElement]()},
		{"ImageElement", reflect.TypeFor[*ui.ImageElement]()},
		{"WebViewElement", reflect.TypeFor[*ui.WebViewElement]()},
		{"ButtonElement", reflect.TypeFor[*ui.ButtonElement]()},
		{"DialogElement", reflect.TypeFor[*ui.DialogElement]()},
		{"PopoverElement", reflect.TypeFor[*ui.PopoverElement]()},
		{"SheetElement", reflect.TypeFor[*ui.SheetElement]()},
		{"SelectElement[string]", reflect.TypeFor[*ui.SelectElement[string]]()},
	}
	for _, tc := range included {
		if _, ok := tc.typ.MethodByName("Elevation"); !ok {
			t.Errorf("%s missing Elevation method", tc.name)
		}
		if _, ok := tc.typ.MethodByName("Shadow"); !ok {
			t.Errorf("%s missing Shadow method", tc.name)
		}
	}
}

func TestGridContainerAndItemMethodSurfaces(t *testing.T) {
	containerMethods := []string{
		"Grid", "GridColumns", "GridRows", "GridColumnCount",
		"GridAutoRows", "GridAutoColumns", "GridAutoFlow", "JustifyItems",
	}
	itemMethods := []string{
		"GridColumn", "GridRow", "GridColumnAuto", "GridRowAuto",
		"GridColumnSpan", "GridRowSpan", "JustifySelf",
	}
	divType := reflect.TypeFor[*ui.DivElement]()
	textType := reflect.TypeFor[*ui.TextElement]()
	btnType := reflect.TypeFor[*ui.ButtonElement]()
	gvType := reflect.TypeFor[*ui.GridViewElement[int]]()
	for _, m := range containerMethods {
		if _, ok := divType.MethodByName(m); !ok {
			t.Errorf("DivElement missing container method %s", m)
		}
		for _, other := range []reflect.Type{textType, btnType, gvType} {
			if _, ok := other.MethodByName(m); ok {
				t.Errorf("%s unexpectedly exposes container method %s", other, m)
			}
		}
	}
	for _, m := range itemMethods {
		for _, typ := range []reflect.Type{divType, textType, btnType, gvType} {
			if _, ok := typ.MethodByName(m); !ok {
				t.Errorf("%s missing item method %s", typ, m)
			}
		}
	}
}

func TestSearchFieldMethodSet(t *testing.T) {
	search, field := reflect.TypeFor[*ui.SearchFieldElement](), reflect.TypeFor[*ui.TextFieldElement]()
	for f := range search.Elem().Fields() {
		if f.Anonymous && (f.Type == field || f.Type == field.Elem()) {
			t.Fatal("SearchFieldElement embeds TextFieldElement")
		}
	}
	if _, ok := search.MethodByName("Secure"); ok {
		t.Fatal("SearchFieldElement exposes Secure")
	}
	for m := range field.Methods() {
		if m.Name == "Secure" {
			continue
		}
		s, ok := search.MethodByName(m.Name)
		if !ok || s.Type.NumIn() != m.Type.NumIn() || s.Type.NumOut() != 1 || s.Type.Out(0) != search {
			t.Fatalf("%s has incompatible search-field signature: %v", m.Name, s.Type)
		}
		for j := 1; j < m.Type.NumIn(); j++ {
			if s.Type.In(j) != m.Type.In(j) {
				t.Errorf("%s parameter %d: %v, want %v", m.Name, j, s.Type.In(j), m.Type.In(j))
			}
		}
	}
	if want := field.NumMethod() + 1; search.NumMethod() != want {
		t.Errorf("search field has %d methods, want %d (Suggestions and SuggestionContent replace Secure)", search.NumMethod(), want)
	}
}

func TestTextRoleStylegenSkipMatrix(t *testing.T) {
	allowed := []any{
		&ui.DivElement{},
		&ui.TextElement{},
		&ui.ButtonElement{},
		&ui.CheckboxElement{},
		&ui.TextFieldElement{},
		&ui.SearchFieldElement{},
		&ui.TextAreaElement{},
		&ui.EditorElement{},
		&ui.SelectElement[string]{},
		&ui.RadioElement[int]{},
		&ui.RadioGroupElement[int]{},
		&ui.TabsElement{},
		&ui.SegmentedElement{},
		&ui.DisclosureElement{},
		&ui.NumberFieldElement{},
		&ui.ComboboxElement{},
		&ui.DateFieldElement{},
		&ui.TimeFieldElement{},
		&ui.RangeCalendarElement{},
		&ui.DateRangeFieldElement{},
		&ui.ColorPickerElement{},
		&ui.ColorFieldElement{},
		&ui.DialogElement{},
		&ui.PopoverElement{},
		&ui.SheetElement{},
		&ui.ToolbarElement{},
		&ui.InfoBarElement{},
		&ui.FieldElement{},
	}
	skipped := []any{
		&ui.ListElement[int]{},
		&ui.GridViewElement[int]{},
		&ui.TableElement[int]{},
		&ui.TreeElement[int]{},
		&ui.TreeTableElement[int]{},
		&ui.SplitElement{},
		&ui.ImageElement{},
		&ui.IconElement{},
		&ui.SpinnerElement{},
		&ui.ProgressElement{},
		&ui.SliderElement{},
		&ui.RangeSliderElement{},
		&ui.WebViewElement{},
	}
	for _, sample := range allowed {
		rt := reflect.TypeOf(sample)
		if _, ok := rt.MethodByName("TextRole"); !ok {
			t.Errorf("%s must expose TextRole method", rt)
		}
	}
	for _, sample := range skipped {
		rt := reflect.TypeOf(sample)
		if _, ok := rt.MethodByName("TextRole"); ok {
			t.Errorf("%s must skip TextRole method", rt)
		}
	}
}

var (
	cxWithoutWindowProbe = ui.NewAction("apicheck.cxWithoutWindow", ui.Interact)
	cxWithoutWindowArg   = ui.NewAction("apicheck.orphan", ui.Interact)
)

// Application-level handlers run while no window is open get a context
// whose window operations do nothing.
func TestCxWithoutWindow(t *testing.T) {
	h := ui.NewHeadless(emptyView{}, ui.HeadlessOptions{})
	defer h.Close()
	ran := false
	h.Run(func(a *ui.App) {
		a.SetQuitOnLastWindowClosed(false)
		a.On(cxWithoutWindowProbe.Handle(func(cx *ui.Cx) error {
			ran = true
			if cx.Window() != nil || cx.App() != a || cx.Theme() == nil {
				t.Fatal("context accessors")
			}
			rv := reflect.ValueOf(cx)
			for i := 0; i < rv.NumMethod(); i++ {
				m := rv.Type().Method(i)
				args := make([]reflect.Value, m.Type.NumIn()-1)
				for j := range args {
					args[j] = reflect.Zero(m.Type.In(j + 1))
					if m.Type.In(j+1) == reflect.TypeFor[ui.ActionCall]() {
						args[j] = reflect.ValueOf(ui.ActionCall(cxWithoutWindowArg))
					}
				}
				func() {
					defer func() {
						if p := recover(); p != nil {
							t.Errorf("Cx.%s without a window: panic %v", m.Name, p)
						}
					}()
					rv.Method(i).Call(args)
				}()
			}
			r := &ui.Ref{}
			r.Focus(cx)
			r.ScrollIntoView(cx, ui.ScrollOptions{})
			r.ScrollToIndex(cx, 1, ui.ScrollOptions{})
			r.ScrollTo(cx, 1, ui.ScrollOptions{})
			*ui.KeyedState[int](cx, "k") = 1
			cx.Handle().Update(func(*ui.Cx) { t.Error("Handle.Update ran without a window") })
			return nil
		}))
		_, err := a.NewTray(ui.TrayOptions{
			Icon: image.NewRGBA(image.Rect(0, 0, 16, 16)),
			Menu: []ui.MenuItem{{ID: "run", Title: "Run", Action: cxWithoutWindowProbe}},
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	if !h.RequestClose() {
		t.Fatal("window did not close")
	}
	if err := h.SelectTrayItem(0, "run"); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("tray action did not run without a window")
	}
	found := false
	for _, err := range h.Errors() {
		found = found || strings.Contains(err.Error(), "ui: no window:") && strings.Contains(err.Error(), "Task")
	}
	if !found {
		t.Errorf("Task without a window was not reported: %v", h.Errors())
	}
}

func TestGoTestFlagAvailableOutsideUI(t *testing.T) {
	if flag.CommandLine == nil || flag.Lookup("test.v") == nil {
		t.Fatal("expected go test binary outside package ui to register test.v on flag.CommandLine")
	}
}
