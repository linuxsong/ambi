package ui

import (
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
)

func TestStringsReflectCompleteness(t *testing.T) {
	def := DefaultStrings()
	resolvedZero := resolveStrings(Strings{})

	if def.DateRangePlaceholder != "Start date \u2013 End date" {
		t.Fatalf("DateRangePlaceholder = %q (%x), want Start date \\u2013 End date", def.DateRangePlaceholder, def.DateRangePlaceholder)
	}

	// Verify exact English defaults for all 18 planned controls/navigation strings
	// (including DateRangePlaceholder) and all 8 plural/count/formatted templates.
	wantStrings := map[string]string{
		"Back":                     "Back",
		"Now":                      "Now",
		"Done":                     "Done",
		"SplitButtonDropdownLabel": "More options",
		"CopyLink":                 "Copy Link",
		"DateRangePlaceholder":     "Start date \u2013 End date",
		"Breadcrumb":               "Breadcrumb",
		"MorePathItems":            "More path items",
		"AllTabs":                  "All tabs",
		"MoreTabs":                 "More tabs",
		"PinToStart":               "Pin to Start",
		"PinToEnd":                 "Pin to End",
		"Unpin":                    "Unpin",
		"MoveLeft":                 "Move Left",
		"MoveRight":                "Move Right",
		"ResetColumns":             "Reset Columns",
		"SortAscending":            "Ascending",
		"SortDescending":           "Descending",
	}

	// Reverse-verify every required string, func, and map field exists on Strings
	// so deleting or renaming a required field cannot silently pass.
	requiredFuncs := []string{
		"ColorFormat",
		"ColorSaturationBrightness",
		"Degrees",
		"CloseTab",
		"ResizeColumn",
		"ResizePane",
		"RangeSliderStart",
		"RangeSliderEnd",
		"RemoveItem",
		"CountOverflow",
		"MoreCount",
		"SelectSummary",
		"SortPriority",
		"DragItemsCount",
		"MovedItemAnnouncement",
		"TooltipShortcut",
		"WebDialogTitle",
		"MenuAbout",
		"MenuHide",
		"MenuQuit",
	}
	requiredMaps := []string{"KeyNames"}

	st := reflect.TypeFor[Strings]()
	defVal := reflect.ValueOf(def)
	zeroResVal := reflect.ValueOf(resolvedZero)

	for name, want := range wantStrings {
		sf, ok := st.FieldByName(name)
		if !ok || !sf.IsExported() {
			t.Errorf("required string field Strings.%s is missing or unexported", name)
			continue
		}
		if sf.Type.Kind() != reflect.String {
			t.Errorf("required field Strings.%s has kind %v, want string", name, sf.Type.Kind())
			continue
		}
		if got := defVal.FieldByIndex(sf.Index).String(); got != want {
			t.Errorf("DefaultStrings().%s = %q, want %q", name, got, want)
		}
	}
	for _, name := range requiredFuncs {
		sf, ok := st.FieldByName(name)
		if !ok || !sf.IsExported() {
			t.Errorf("required func field Strings.%s is missing or unexported", name)
			continue
		}
		if sf.Type.Kind() != reflect.Func {
			t.Errorf("required field Strings.%s has kind %v, want func", name, sf.Type.Kind())
		}
	}
	for _, name := range requiredMaps {
		sf, ok := st.FieldByName(name)
		if !ok || !sf.IsExported() {
			t.Errorf("required map field Strings.%s is missing or unexported", name)
			continue
		}
		if sf.Type.Kind() != reflect.Map {
			t.Errorf("required field Strings.%s has kind %v, want map", name, sf.Type.Kind())
		}
	}

	for i := range st.NumField() {
		f := st.Field(i)
		if !f.IsExported() {
			continue
		}
		dv := defVal.Field(i)
		zv := zeroResVal.Field(i)

		switch f.Type.Kind() {
		case reflect.String:
			gotDef := dv.String()
			gotZero := zv.String()
			if gotDef == "" {
				t.Errorf("DefaultStrings().%s is empty", f.Name)
			}
			if gotZero != gotDef {
				t.Errorf("resolveStrings(Strings{}).%s = %q, want %q", f.Name, gotZero, gotDef)
			}
			if want, ok := wantStrings[f.Name]; ok && gotDef != want {
				t.Errorf("DefaultStrings().%s = %q, want %q", f.Name, gotDef, want)
			}

			// Single-field override must preserve custom value and fall back every other field.
			var partial Strings
			reflect.ValueOf(&partial).Elem().Field(i).SetString("custom-" + f.Name)
			res := resolveStrings(partial)
			resVal := reflect.ValueOf(res)
			if got := resVal.Field(i).String(); got != "custom-"+f.Name {
				t.Errorf("resolveStrings single override %s = %q, want %q", f.Name, got, "custom-"+f.Name)
			}
			for j := range st.NumField() {
				if j == i || !st.Field(j).IsExported() {
					continue
				}
				if st.Field(j).Type.Kind() == reflect.String && resVal.Field(j).String() != defVal.Field(j).String() {
					t.Errorf("overriding %s mutated sibling string field %s", f.Name, st.Field(j).Name)
				}
			}

		case reflect.Map:
			if f.Name != "KeyNames" || f.Type != reflect.TypeFor[map[KeyName]string]() {
				t.Fatalf("unexpected map field Strings.%s of type %v; update resolveStrings and TestStringsReflectCompleteness", f.Name, f.Type)
			}
			defMap := dv.Interface().(map[KeyName]string)
			zeroMap := zv.Interface().(map[KeyName]string)
			if len(defMap) != len(namedKeys) {
				t.Errorf("DefaultStrings().%s len = %d, want %d", f.Name, len(defMap), len(namedKeys))
			}
			for k := range namedKeys {
				if defMap[k] == "" {
					t.Errorf("DefaultStrings().%s[%v] is empty", f.Name, k)
				}
				if zeroMap[k] != defMap[k] {
					t.Errorf("resolveStrings(Strings{}).%s[%v] = %q, want %q", f.Name, k, zeroMap[k], defMap[k])
				}
			}
			var partial Strings
			customMap := reflect.MakeMap(f.Type)
			customMap.SetMapIndex(reflect.ValueOf(KeyEnter), reflect.ValueOf("CustomReturn"))
			customMap.SetMapIndex(reflect.ValueOf(KeyEscape), reflect.ValueOf(""))
			reflect.ValueOf(&partial).Elem().Field(i).Set(customMap)
			res := resolveStrings(partial)
			resMap := reflect.ValueOf(res).Field(i).Interface().(map[KeyName]string)
			if resMap[KeyEnter] != "CustomReturn" {
				t.Errorf("Strings.%s[KeyEnter] = %q, want CustomReturn", f.Name, resMap[KeyEnter])
			}
			if resMap[KeyEscape] != defMap[KeyEscape] {
				t.Errorf("Strings.%s[KeyEscape] empty fallback = %q, want %q", f.Name, resMap[KeyEscape], defMap[KeyEscape])
			}

		case reflect.Func:
			if f.Type.NumOut() != 1 || f.Type.Out(0).Kind() != reflect.String {
				t.Fatalf("unexpected func field %s signature %v; update TestStringsReflectCompleteness", f.Name, f.Type)
			}
			if dv.IsNil() {
				t.Errorf("DefaultStrings().%s is nil", f.Name)
				continue
			}
			if zv.IsNil() {
				t.Errorf("resolveStrings(Strings{}).%s is nil", f.Name)
				continue
			}
			args := sampleArgsForStringsFunc(t, f.Name, f.Type)
			defOut := dv.Call(args)[0].String()
			zeroOut := zv.Call(args)[0].String()
			if defOut == "" {
				t.Errorf("DefaultStrings().%s returned empty string for sample args", f.Name)
			}
			if zeroOut != defOut {
				t.Errorf("resolveStrings(Strings{}).%s(...) = %q, want %q", f.Name, zeroOut, defOut)
			}

			// Single-function override must be preserved by resolveStrings.
			var partial Strings
			customTag := "custom-fn-" + f.Name
			customFn := reflect.MakeFunc(f.Type, func([]reflect.Value) []reflect.Value {
				return []reflect.Value{reflect.ValueOf(customTag)}
			})
			reflect.ValueOf(&partial).Elem().Field(i).Set(customFn)
			res := resolveStrings(partial)
			resFn := reflect.ValueOf(res).Field(i)
			if got := resFn.Call(args)[0].String(); got != customTag {
				t.Errorf("resolveStrings single func override %s = %q, want %q", f.Name, got, customTag)
			}

		default:
			t.Fatalf("unsupported field %s.%s of kind %v; update TestStringsReflectCompleteness", st.Name(), f.Name, f.Type.Kind())
		}
	}

	// Explicit default template formatting and pluralization checks.
	templateCases := []struct {
		name string
		got  string
		want string
	}{
		{"RemoveItem", def.RemoveItem("Go"), "Remove Go"},
		{"RemoveItem_empty", def.RemoveItem(""), "Remove"},
		{"CountOverflow", def.CountOverflow(99), "99+"},
		{"MoreCount", def.MoreCount(4), "+4"},
		{"SelectSummary", def.SelectSummary("Go, Rust", 2), "Go, Rust (+2)"},
		{"SelectSummary_zero", def.SelectSummary("Go", 0), "Go"},
		{"SelectSummary_emptyPreview", def.SelectSummary("", 3), "+3"},
		{"SortPriority", def.SortPriority("Ascending", 1), "Ascending (1)"},
		{"SortPriority_zeroPrio", def.SortPriority("Descending", 0), "Descending"},
		{"SortPriority_emptyDir", def.SortPriority("", 2), "2"},
		{"DragItemsCount_singular", def.DragItemsCount(1), "1 item"},
		{"DragItemsCount_plural", def.DragItemsCount(3), "3 items"},
		{"MovedItemAnnouncement", def.MovedItemAnnouncement("Inbox", 3, 10), "Moved Inbox to position 3 of 10"},
		{"MovedItemAnnouncement_empty", def.MovedItemAnnouncement("", 2, 5), "Moved to position 2 of 5"},
		{"TooltipShortcut", def.TooltipShortcut("Save", "Ctrl+S"), "Save (Ctrl+S)"},
		{"TooltipShortcut_noShortcut", def.TooltipShortcut("Save", ""), "Save"},
		{"TooltipShortcut_noLabel", def.TooltipShortcut("", "Ctrl+S"), "Ctrl+S"},
	}
	for _, tc := range templateCases {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func sampleArgsForStringsFunc(t *testing.T, name string, fnType reflect.Type) []reflect.Value {
	t.Helper()
	args := make([]reflect.Value, fnType.NumIn())
	for i := range fnType.NumIn() {
		pt := fnType.In(i)
		switch pt.Kind() {
		case reflect.String:
			args[i] = reflect.ValueOf(fmt.Sprintf("%s-%d", name, i))
		case reflect.Int:
			args[i] = reflect.ValueOf(i + 2)
		case reflect.Bool:
			args[i] = reflect.ValueOf(true)
		default:
			t.Fatalf("unsupported parameter type %v in Strings.%s", pt, name)
		}
	}
	return args
}

func TestStringsReflectCompletenessAppRoundTrip(t *testing.T) {
	app := newApp(nil, nil)
	app.SetStrings(Strings{
		Back:                  "Zurueck",
		PinToStart:            "Anheften",
		DragItemsCount:        func(n int) string { return fmt.Sprintf("%d Elemente", n) },
		MovedItemAnnouncement: func(label string, pos, total int) string { return fmt.Sprintf("%s: %d/%d", label, pos, total) },
		TooltipShortcut:       func(label, shortcut string) string { return label + " [" + shortcut + "]" },
	})
	got := app.Strings()
	def := DefaultStrings()

	if got.Back != "Zurueck" || got.PinToStart != "Anheften" {
		t.Fatalf("custom string fields not preserved: %+v", got)
	}
	if got.Done != def.Done || got.CopyLink != def.CopyLink || got.ResetColumns != def.ResetColumns {
		t.Fatalf("unset string fields did not fall back: %+v", got)
	}
	if got.DragItemsCount(2) != "2 Elemente" || got.MovedItemAnnouncement("Row", 1, 4) != "Row: 1/4" ||
		got.TooltipShortcut("Copy", "Ctrl+C") != "Copy [Ctrl+C]" {
		t.Fatalf("custom template functions failed")
	}
	if got.RemoveItem("Tag") != "Remove Tag" || got.CountOverflow(99) != "99+" ||
		got.MoreCount(5) != "+5" || got.SelectSummary("A", 2) != "A (+2)" ||
		got.SortPriority("Ascending", 1) != "Ascending (1)" {
		t.Fatalf("unset template functions did not fall back")
	}
	if !maps.Equal(got.KeyNames, def.KeyNames) {
		t.Fatalf("KeyNames did not match defaults")
	}
	if !strings.Contains(got.DateRangePlaceholder, "\u2013") {
		t.Fatalf("DateRangePlaceholder lost en-dash: %q", got.DateRangePlaceholder)
	}
}
