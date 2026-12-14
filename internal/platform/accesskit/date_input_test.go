package accesskit

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDateInputRolesAndActions(t *testing.T) {
	for _, tt := range []struct {
		role, value string
		wantRole    role
	}{
		{"datefield", "2026-11-25", 33},
		{"timefield", "14:30:05", 37},
		{"daterangefield", "2026-11-25/2026-11-30", roleGroup},
	} {
		t.Run(tt.role, func(t *testing.T) {
			field := &platform.AXNode{ID: "field", Role: tt.role, Value: tt.value, Actions: []string{"set_value"}}
			part := &platform.AXNode{
				ID: "field/part", Role: "spinbutton", Value: "11", Min: new(1.0), Max: new(12.0),
				Actions: []string{"set_value", "increment", "decrement"},
			}
			field.Children = []*platform.AXNode{part}
			var m mapper
			update := m.updateSnapshot(windowTree(field), platform.AccessibleText{})
			fieldID, partID := m.id("field"), m.id("field/part")
			gotField, gotPart := nodeWithID(t, update, fieldID), nodeWithID(t, update, partID)
			if gotField.role != tt.wantRole || gotField.numericValue != nil || gotField.readOnly ||
				!slices.Equal(gotField.actions, []action{actionSetValue}) {
				t.Errorf("field mapping: %+v", gotField)
			}
			if gotPart.role != roleSpinButton || gotPart.readOnly || gotPart.numericValue == nil || *gotPart.numericValue != 11 ||
				!slices.Equal(gotPart.actions, []action{actionSetValue, actionIncrement, actionDecrement}) {
				t.Errorf("segment mapping: %+v", gotPart)
			}
			for _, a := range []struct {
				id   uint64
				act  action
				num  *float64
				val  string
				name string
				want string
			}{
				{fieldID, actionSetValue, nil, tt.value, "set_value", tt.value},
				{partID, actionSetValue, new(3.0), "", "set_value", "3"},
				{partID, actionIncrement, nil, "", "increment", ""},
				{partID, actionDecrement, nil, "", "decrement", ""},
			} {
				got, ok := m.action(actionRequest{target: a.id, action: a.act, value: a.val, numeric: a.num})
				if !ok || got.name != a.name || got.value != a.want {
					t.Errorf("native action %v = %+v (%t), want %s %q", a.act, got, ok, a.name, a.want)
				}
			}
			if op, ok := m.action(actionRequest{target: fieldID, action: actionIncrement}); ok {
				t.Errorf("whole field accepted increment: %+v", op)
			}

			readOnlyPart := *part
			readOnlyPart.Actions = []string{"focus"}
			changed := *field
			changed.Children = []*platform.AXNode{&readOnlyPart}
			update = m.updateSnapshot(windowTree(&changed), platform.AccessibleText{})
			if got := nodeWithID(t, update, partID); !got.readOnly || !slices.Equal(got.actions, []action{actionFocus}) {
				t.Errorf("read-only spinbutton mapping: %+v", got)
			}
			for _, a := range []action{actionSetValue, actionIncrement, actionDecrement} {
				if op, ok := m.action(actionRequest{target: partID, action: a}); ok {
					t.Errorf("read-only spinbutton accepted %v: %+v", a, op)
				}
			}

			readOnly := *field
			readOnly.Actions = nil
			disabledPart := *part
			disabledPart.Disabled = true
			readOnly.Children = []*platform.AXNode{&disabledPart}
			update = m.updateSnapshot(windowTree(&readOnly), platform.AccessibleText{})
			if got := nodeWithID(t, update, fieldID); !got.readOnly || len(got.actions) != 0 {
				t.Errorf("read-only field mapping: %+v", got)
			}
			if op, ok := m.action(actionRequest{target: fieldID, action: actionSetValue, value: tt.value}); ok {
				t.Errorf("read-only field accepted set_value: %+v", op)
			}
			if op, ok := m.action(actionRequest{target: partID, action: actionDecrement}); ok {
				t.Errorf("disabled segment accepted decrement: %+v", op)
			}
		})
	}
}
