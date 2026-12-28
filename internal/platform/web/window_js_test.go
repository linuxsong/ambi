//go:build js && wasm

package web

import (
	"testing"
)

func TestAXPatchToJSMapRelations(t *testing.T) {
	patch := &axPatch{
		patchSeq: 1,
		upserts: []axPatchUpsert{
			{
				id:             10,
				role:           "textbox",
				labelledByIDs:  []uint32{2, 3},
				describedByIDs: []uint32{4},
			},
			{
				id:   11,
				role: "button",
			},
		},
	}
	m := patch.toJSMap()
	upserts, ok := m["upserts"].([]any)
	if !ok || len(upserts) != 2 {
		t.Fatalf("unexpected upserts: %#v", m["upserts"])
	}
	u0 := upserts[0].(map[string]any)
	lbl, ok := u0["labelledByIDs"].([]any)
	if !ok || len(lbl) != 2 || lbl[0].(float64) != 2 || lbl[1].(float64) != 3 {
		t.Fatalf("u0 labelledByIDs = %#v, want [2 3]", u0["labelledByIDs"])
	}
	desc, ok := u0["describedByIDs"].([]any)
	if !ok || len(desc) != 1 || desc[0].(float64) != 4 {
		t.Fatalf("u0 describedByIDs = %#v, want [4]", u0["describedByIDs"])
	}
	u1 := upserts[1].(map[string]any)
	if got := u1["labelledByIDs"].([]any); len(got) != 0 {
		t.Fatalf("u1 labelledByIDs = %#v, want []", got)
	}
	if got := u1["describedByIDs"].([]any); len(got) != 0 {
		t.Fatalf("u1 describedByIDs = %#v, want []", got)
	}
}
