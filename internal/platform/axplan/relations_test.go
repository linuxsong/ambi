package axplan_test

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform/axplan"
)

func sanitizeForTest(s string) string {
	if s == "" {
		return ""
	}
	hasNUL := strings.IndexByte(s, 0) >= 0
	if !hasNUL && utf8.ValidString(s) {
		return s
	}
	valid := strings.ToValidUTF8(s, "\uFFFD")
	if !hasNUL {
		return valid
	}
	return strings.ReplaceAll(valid, "\x00", "")
}

func TestIsUniqueRelationID(t *testing.T) {
	counts := map[string]int{"one": 1, "dup": 2, "zero": 0}
	cases := []struct {
		id   string
		want bool
	}{
		{"", false},
		{"missing", false},
		{"zero", false},
		{"dup", false},
		{"one", true},
	}
	for _, tc := range cases {
		if got := axplan.IsUniqueRelationID(counts, tc.id); got != tc.want {
			t.Errorf("IsUniqueRelationID(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
	if axplan.IsUniqueRelationID(nil, "one") {
		t.Error("IsUniqueRelationID(nil, one) = true, want false")
	}
}

func TestJoinedNamesEqual(t *testing.T) {
	cases := []struct {
		names []string
		want  string
		eq    bool
	}{
		{nil, "", false},
		{[]string{}, "", false},
		{[]string{"Name"}, "Name", true},
		{[]string{"Name"}, "Other", false},
		{[]string{"First", "Last"}, "First Last", true},
		{[]string{"First", "Last"}, "Last First", false},
		{[]string{"First", "Last"}, "First  Last", false},
		{[]string{"First", "Middle", "Last"}, "First Middle Last", true},
	}
	for _, tc := range cases {
		if got := axplan.JoinedNamesEqual(tc.names, tc.want); got != tc.eq {
			t.Errorf("JoinedNamesEqual(%v, %q) = %v, want %v", tc.names, tc.want, got, tc.eq)
		}
	}
}

func TestResolveRelationTargets(t *testing.T) {
	type nodeInfo struct {
		axplan.RelationTarget
		parentID uint64
	}
	nodes := map[string]nodeInfo{
		"win":      {RelationTarget: axplan.RelationTarget{ID: 1, Name: "Window"}, parentID: 0},
		"group":    {RelationTarget: axplan.RelationTarget{ID: 2, Name: "Section"}, parentID: 1},
		"src":      {RelationTarget: axplan.RelationTarget{ID: 3, Name: "Self"}, parentID: 2},
		"desc":     {RelationTarget: axplan.RelationTarget{ID: 4, Name: "Inner"}, parentID: 3},
		"a":        {RelationTarget: axplan.RelationTarget{ID: 5, Name: "First"}, parentID: 1},
		"b":        {RelationTarget: axplan.RelationTarget{ID: 6, Name: "Last"}, parentID: 1},
		"empty":    {RelationTarget: axplan.RelationTarget{ID: 7, Name: ""}, parentID: 1},
		"chained":  {RelationTarget: axplan.RelationTarget{ID: 8, Name: "Chained", LabelFromRelation: true}, parentID: 1},
		"zeroID":   {RelationTarget: axplan.RelationTarget{ID: 0, Name: "Zero"}, parentID: 1},
		"dirty":    {RelationTarget: axplan.RelationTarget{ID: 9, Name: "Bad\x00\xff"}, parentID: 1},
		"onlyNUL":  {RelationTarget: axplan.RelationTarget{ID: 10, Name: "\x00"}, parentID: 1},
		"dup":      {RelationTarget: axplan.RelationTarget{ID: 11, Name: "Dup"}, parentID: 1},
		"peerA":    {RelationTarget: axplan.RelationTarget{ID: 12, Name: "Alpha"}, parentID: 1},
		"peerB":    {RelationTarget: axplan.RelationTarget{ID: 13, Name: "Beta"}, parentID: 1},
		"notFound": {RelationTarget: axplan.RelationTarget{ID: 99, Name: "Ghost"}, parentID: 1},
	}
	idCounts := map[string]int{
		"win": 1, "group": 1, "src": 1, "desc": 1,
		"a": 1, "b": 1, "empty": 1, "chained": 1,
		"zeroID": 1, "dirty": 1, "onlyNUL": 1, "dup": 2,
		"peerA": 1, "peerB": 1, "notFound": 1,
	}
	byID := make(map[uint64]nodeInfo, len(nodes))
	for _, info := range nodes {
		if info.ID != 0 {
			byID[info.ID] = info
		}
	}
	lookup := func(rawID string) (axplan.RelationTarget, bool) {
		if rawID == "notFound" {
			return axplan.RelationTarget{}, false
		}
		info, ok := nodes[rawID]
		if !ok {
			return axplan.RelationTarget{}, false
		}
		return info.RelationTarget, true
	}
	parentOf := func(id uint64) (uint64, bool) {
		info, ok := byID[id]
		if !ok {
			return 0, false
		}
		return info.parentID, true
	}

	cases := []struct {
		name     string
		req      axplan.RelationRequest
		wantIDs  []uint64
		wantOkay bool
	}{
		{
			name: "not derived suppressed",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"a"}, Expected: "First", Derived: false,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
		},
		{
			name: "zero source rejected",
			req: axplan.RelationRequest{
				SourceID: 0, RawIDs: []string{"a"}, Expected: "First", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
		},
		{
			name: "empty raw IDs rejected",
			req: axplan.RelationRequest{
				SourceID: 3, Expected: "First", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
		},
		{
			name: "nil lookup rejected",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"a"}, Expected: "First", Derived: true,
				IDCounts: idCounts, ParentOf: parentOf,
			},
		},
		{
			name: "empty idCounts rejected",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"a"}, Expected: "First", Derived: true,
				Lookup: lookup, ParentOf: parentOf,
			},
		},
		{
			name: "empty expected rejected",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"a"}, Expected: "", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
		},
		{
			name: "valid multi-target preserves declaration order",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"a", "b"}, Expected: "First Last", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
			wantIDs: []uint64{5, 6}, wantOkay: true,
		},
		{
			name: "reversed order mismatches joined text",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"b", "a"}, Expected: "First Last", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
		},
		{
			name: "partial missing target mismatches joined text",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"a", "otherWindow"}, Expected: "First Other", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
		},
		{
			name: "filters empty missing lookup-miss zero-id self ancestor chained dup and repeated target",
			req: axplan.RelationRequest{
				SourceID: 3,
				RawIDs:   []string{"", "missing", "notFound", "zeroID", "src", "group", "win", "chained", "empty", "dup", "a", "b", "a"},
				Expected: "First Last",
				Derived:  true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
			wantIDs: []uint64{5, 6}, wantOkay: true,
		},
		{
			name: "all filtered out rejected",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"group", "src", "chained", "empty", "dup"}, Expected: "Section", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
		},
		{
			name: "descendant target allowed",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"desc"}, Expected: "Inner", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
			wantIDs: []uint64{4}, wantOkay: true,
		},
		{
			name: "sanitize aligns target and expected and filters sanitized-empty",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"onlyNUL", "dirty", "b"}, Expected: "Bad\x00\xff Last", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf, Sanitize: sanitizeForTest,
			},
			wantIDs: []uint64{9, 6}, wantOkay: true,
		},
		{
			name: "sanitize mismatch with leading space rejected",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"onlyNUL", "b"}, Expected: "\x00 Last", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf, Sanitize: sanitizeForTest,
			},
		},
		{
			name: "mutual direct-named peers allowed without closure",
			req: axplan.RelationRequest{
				SourceID: 12, RawIDs: []string{"peerB"}, Expected: "Beta", Derived: true,
				IDCounts: idCounts, Lookup: lookup, ParentOf: parentOf,
			},
			wantIDs: []uint64{13}, wantOkay: true,
		},
		{
			name: "nil parentOf fails closed",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"group"}, Expected: "Section", Derived: true,
				IDCounts: idCounts, Lookup: lookup,
			},
		},
		{
			name: "unknown parent fails closed",
			req: axplan.RelationRequest{
				SourceID: 3, RawIDs: []string{"a"}, Expected: "First", Derived: true,
				IDCounts: idCounts, Lookup: lookup,
				ParentOf: func(uint64) (uint64, bool) { return 0, false },
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotIDs, gotOK := axplan.ResolveRelationTargets(tc.req)
			if gotOK != tc.wantOkay || !slices.Equal(gotIDs, tc.wantIDs) {
				t.Fatalf("ResolveRelationTargets() = (%v, %v), want (%v, %v)", gotIDs, gotOK, tc.wantIDs, tc.wantOkay)
			}
		})
	}
}

func TestResolveRelationTargetsParentChainBounds(t *testing.T) {
	idCounts := map[string]int{"t": 1, "u": 1}
	lookup := func(rawID string) (axplan.RelationTarget, bool) {
		if rawID == "t" {
			return axplan.RelationTarget{ID: 100, Name: "Target"}, true
		}
		if rawID == "u" {
			return axplan.RelationTarget{ID: 999, Name: "Unrelated"}, true
		}
		return axplan.RelationTarget{}, false
	}

	// Cyclic parent chain containing target (2 -> 100 -> 2): rejected.
	cyclicHit := func(id uint64) (uint64, bool) {
		switch id {
		case 2:
			return 100, true
		case 100:
			return 2, true
		default:
			return 0, false
		}
	}
	if ids, ok := axplan.ResolveRelationTargets(axplan.RelationRequest{
		SourceID: 2, RawIDs: []string{"t"}, Expected: "Target", Derived: true,
		IDCounts: idCounts, Lookup: lookup, ParentOf: cyclicHit,
	}); ok || len(ids) != 0 {
		t.Fatalf("cyclicHit = (%v, %v), want rejected", ids, ok)
	}

	// Cyclic parent chain not containing unrelated target (2 -> 3 -> 2): fail closed.
	cyclicMiss := func(id uint64) (uint64, bool) {
		switch id {
		case 2:
			return 3, true
		case 3:
			return 2, true
		default:
			return 0, false
		}
	}
	if ids, ok := axplan.ResolveRelationTargets(axplan.RelationRequest{
		SourceID: 2, RawIDs: []string{"u"}, Expected: "Unrelated", Derived: true,
		IDCounts: idCounts, Lookup: lookup, ParentOf: cyclicMiss,
	}); ok || len(ids) != 0 {
		t.Fatalf("cyclicMiss = (%v, %v), want fail-closed rejection", ids, ok)
	}

	// Acyclic chain at exact MaxRelationAncestorDepth: root (id 1) is detected as
	// ancestor, while unrelated target (id 200) is accepted.
	srcAtMax := uint64(axplan.MaxRelationAncestorDepth + 1)
	deepParent := func(id uint64) (uint64, bool) {
		if id <= 1 {
			return 0, true
		}
		return id - 1, true
	}
	if ids, ok := axplan.ResolveRelationTargets(axplan.RelationRequest{
		SourceID: srcAtMax, RawIDs: []string{"u"}, Expected: "Unrelated", Derived: true,
		IDCounts: idCounts, Lookup: lookup, ParentOf: deepParent,
	}); !ok || !slices.Equal(ids, []uint64{999}) {
		t.Fatalf("deep non-ancestor = (%v, %v), want ([999], true)", ids, ok)
	}
	rootLookup := func(rawID string) (axplan.RelationTarget, bool) {
		return axplan.RelationTarget{ID: 1, Name: "Root"}, rawID == "r"
	}
	if ids, ok := axplan.ResolveRelationTargets(axplan.RelationRequest{
		SourceID: srcAtMax, RawIDs: []string{"r"}, Expected: "Root", Derived: true,
		IDCounts: map[string]int{"r": 1}, Lookup: rootLookup, ParentOf: deepParent,
	}); ok || len(ids) != 0 {
		t.Fatalf("deep root ancestor = (%v, %v), want rejected", ids, ok)
	}

	// Exceeding MaxRelationAncestorDepth fails closed.
	srcOverMax := uint64(axplan.MaxRelationAncestorDepth + 2)
	if ids, ok := axplan.ResolveRelationTargets(axplan.RelationRequest{
		SourceID: srcOverMax, RawIDs: []string{"u"}, Expected: "Unrelated", Derived: true,
		IDCounts: idCounts, Lookup: lookup, ParentOf: deepParent,
	}); ok || len(ids) != 0 {
		t.Fatalf("over-depth chain = (%v, %v), want fail-closed rejection", ids, ok)
	}
}
