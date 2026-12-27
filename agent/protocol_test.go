package agent_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestPrune(t *testing.T) {
	tree := &agent.Node{ID: "a", Children: []*agent.Node{{ID: "b", Children: []*agent.Node{{ID: "c"}}}}}
	if p := tree.Prune(1); len(p.Children) != 1 || p.Children[0].Children != nil {
		t.Fatalf("Prune(1) = %+v", p)
	}
	if p := tree.Prune(2); p.Children[0].Children[0].ID != "c" {
		t.Fatalf("Prune(2) lost c")
	}
	if tree.Prune(0) != tree || len(tree.Children[0].Children) != 1 {
		t.Fatal("Prune(0) must return the tree unchanged")
	}
}

func TestNodePruneSkipsNilChildren(t *testing.T) {
	if p := (*agent.Node)(nil).Prune(1); p != nil {
		t.Fatalf("nil Prune(1) = %+v, want nil", p)
	}
	tree := &agent.Node{
		ID: "root",
		Children: []*agent.Node{
			nil,
			{ID: "a", Children: []*agent.Node{nil, {ID: "b"}}},
			nil,
		},
	}
	if tree.Prune(0) != tree || tree.Prune(-1) != tree {
		t.Fatal("Prune with depth <= 0 must return the receiver unchanged")
	}
	p1 := tree.Prune(1)
	if len(p1.Children) != 1 || p1.Children[0].ID != "a" || p1.Children[0].Children != nil {
		t.Fatalf("Prune(1) = %+v", p1)
	}
	p2 := tree.Prune(2)
	if len(p2.Children) != 1 || p2.Children[0].ID != "a" || len(p2.Children[0].Children) != 1 || p2.Children[0].Children[0].ID != "b" {
		t.Fatalf("Prune(2) = %+v", p2)
	}
	if len(tree.Children) != 3 || tree.Children[0] != nil || tree.Children[2] != nil ||
		len(tree.Children[1].Children) != 2 || tree.Children[1].Children[0] != nil {
		t.Fatalf("original tree modified: %+v", tree)
	}
}

func TestGridCoordinatesJSON(t *testing.T) {
	for _, v := range []*int{nil, new(0), new(7)} {
		n := agent.Node{Role: "grid", RowCount: v, ColumnCount: v, RowIndex: v, ColumnIndex: v}
		data, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(data, &members); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"row_count", "column_count", "row_index", "column_index"} {
			if _, ok := members[key]; ok != (v != nil) {
				t.Fatalf("%s presence in %s", key, data)
			}
		}
		var got agent.Node
		if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(got, n) {
			t.Fatalf("round trip of %s: %+v, %v", data, got, err)
		}
	}
}

func TestValueTextJSON(t *testing.T) {
	for _, text := range []string{"", "十一月"} {
		want := agent.Node{Role: "spinbutton", Value: "11", ValueText: text}
		data, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(data, &members); err != nil {
			t.Fatal(err)
		}
		if _, ok := members["value_text"]; ok != (text != "") {
			t.Fatalf("wrong value_text presence in %s", data)
		}
		var got agent.Node
		if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip of %s: %+v, %v", data, got, err)
		}
	}
}

func TestSnakeCaseProtocolFieldsJSON(t *testing.T) {
	if agent.WindowKindTrayPanel != "tray_panel" {
		t.Fatalf("WindowKindTrayPanel = %q, want tray_panel", agent.WindowKindTrayPanel)
	}
	n := agent.Node{
		Role:     "button",
		HasPopup: "menu",
		Options:  []string{},
	}
	data, err := json.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		t.Fatal(err)
	}
	if _, ok := members["has_popup"]; !ok {
		t.Fatalf("missing snake_case has_popup in %s", data)
	}
	if _, ok := members["hasPopup"]; ok {
		t.Fatalf("unexpected camelCase hasPopup in %s", data)
	}
	if raw, ok := members["options"]; !ok || string(raw) != "[]" {
		t.Fatalf("expected non-nil empty options=[], got %q in %s", raw, data)
	}
	var got agent.Node
	if err := json.Unmarshal(data, &got); err != nil || got.HasPopup != "menu" || got.Options == nil || len(got.Options) != 0 {
		t.Fatalf("node round trip: %+v, err=%v", got, err)
	}

	omitted, err := json.Marshal(agent.Node{Role: "textfield"})
	if err != nil {
		t.Fatal(err)
	}
	var omittedMembers map[string]json.RawMessage
	if err := json.Unmarshal(omitted, &omittedMembers); err != nil {
		t.Fatal(err)
	}
	if _, ok := omittedMembers["options"]; ok {
		t.Fatalf("nil options should be omitted: %s", omitted)
	}

	winRes := agent.WindowsResult{
		Windows: []agent.WindowInfo{
			{ID: "w1", Title: "Main"},
			{ID: "w2", Title: "Export", Kind: agent.WindowKindDialog, Parent: "w1", Modal: agent.WindowModalWindow},
			{ID: "w3", Title: "Inspector", Kind: agent.WindowKindUtility, Parent: "w1"},
			{ID: "w4", Title: "License", Kind: agent.WindowKindDialog, Modal: agent.WindowModalApplication},
			{ID: "tp1", Title: "Tray", Kind: agent.WindowKindTrayPanel, Hidden: true},
		},
	}
	if agent.WindowKindDialog != "dialog" || agent.WindowKindUtility != "utility" ||
		agent.WindowModalWindow != "window" || agent.WindowModalApplication != "application" {
		t.Fatalf("unexpected window constants: dialog=%q utility=%q window=%q app=%q",
			agent.WindowKindDialog, agent.WindowKindUtility, agent.WindowModalWindow, agent.WindowModalApplication)
	}
	wData, err := json.Marshal(winRes)
	if err != nil {
		t.Fatal(err)
	}
	var rawWin struct {
		Windows []map[string]json.RawMessage `json:"windows"`
	}
	if err := json.Unmarshal(wData, &rawWin); err != nil {
		t.Fatal(err)
	}
	if _, ok := rawWin.Windows[0]["kind"]; ok {
		t.Fatalf("regular window should omit kind: %s", wData)
	}
	if _, ok := rawWin.Windows[0]["parent"]; ok {
		t.Fatalf("top-level window should omit parent: %s", wData)
	}
	if _, ok := rawWin.Windows[0]["modal"]; ok {
		t.Fatalf("non-modal window should omit modal: %s", wData)
	}
	var gotWin agent.WindowsResult
	if err := json.Unmarshal(wData, &gotWin); err != nil || !reflect.DeepEqual(gotWin, winRes) {
		t.Fatalf("WindowsResult round trip of %s: %+v, %v", wData, gotWin, err)
	}
}

func TestSortDirectionJSON(t *testing.T) {
	for _, dir := range []string{"", "ascending", "descending"} {
		want := agent.Node{Role: "columnheader", Label: "Size", SortDirection: dir}
		data, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(data, &members); err != nil {
			t.Fatal(err)
		}
		if _, ok := members["sort_direction"]; ok != (dir != "") {
			t.Fatalf("sort_direction presence mismatch for %q in %s", dir, data)
		}
		if _, ok := members["sortDirection"]; ok {
			t.Fatalf("unexpected camelCase sortDirection in %s", data)
		}
		var got agent.Node
		if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip of %s: %+v, %v", data, got, err)
		}
	}
}

func TestInlineSemanticsJSON(t *testing.T) {
	emptyData, err := json.Marshal(agent.Node{Role: "statictext", Label: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	var emptyMembers map[string]json.RawMessage
	if err := json.Unmarshal(emptyData, &emptyMembers); err != nil {
		t.Fatal(err)
	}
	if _, ok := emptyMembers["inline_semantics"]; ok {
		t.Fatalf("nil InlineSemantics should be omitted: %s", emptyData)
	}

	want := agent.Node{
		Role:  "statictext",
		Label: "run go test now",
		InlineSemantics: []agent.InlineSemanticSpan{
			{Start: 4, End: 11, Role: "code"},
			{Start: 12, End: 15, Role: "emphasis"},
		},
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		t.Fatal(err)
	}
	if _, ok := members["inline_semantics"]; !ok {
		t.Fatalf("missing inline_semantics in %s", data)
	}
	var got agent.Node
	if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip of %s: %+v, err=%v", data, got, err)
	}
}

func TestNodeRelationsJSON(t *testing.T) {
	emptyData, err := json.Marshal(agent.Node{Role: "textfield", Label: "Email"})
	if err != nil {
		t.Fatal(err)
	}
	var emptyMembers map[string]json.RawMessage
	if err := json.Unmarshal(emptyData, &emptyMembers); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"labelled_by", "described_by", "labelledBy", "describedBy"} {
		if _, ok := emptyMembers[key]; ok {
			t.Fatalf("unexpected %s in %s", key, emptyData)
		}
	}

	want := agent.Node{
		ID:          "email",
		Role:        "textfield",
		LabelledBy:  []string{"email-label", "__ambi_rel:explicit"},
		DescribedBy: []string{"email-help"},
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"labelled_by", "described_by"} {
		if _, ok := members[key]; !ok {
			t.Fatalf("missing %s in %s", key, data)
		}
	}
	for _, bad := range []string{"labelledBy", "describedBy", "label_derived_private", "description_derived_private"} {
		if _, ok := members[bad]; ok {
			t.Fatalf("unexpected %s in %s", bad, data)
		}
	}
	var got agent.Node
	if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip of %s: %+v, err=%v", data, got, err)
	}
}
