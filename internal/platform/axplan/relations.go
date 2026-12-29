package axplan

import (
	"slices"
	"strings"
)

// MaxRelationAncestorDepth bounds parent-chain traversal when rejecting
// ancestor relation targets against malformed cyclic snapshots.
const MaxRelationAncestorDepth = 256

// RelationTarget describes one candidate target node in the current window
// accessibility snapshot for LabelledBy or DescribedBy relation resolution.
type RelationTarget struct {
	ID                uint64
	Name              string
	LabelFromRelation bool
}

// RelationRequest describes one node's candidate relation list and expected
// exported authoritative text.
type RelationRequest struct {
	SourceID uint64
	RawIDs   []string
	Expected string
	Derived  bool
	IDCounts map[string]int
	Lookup   func(rawID string) (RelationTarget, bool)
	ParentOf func(nodeID uint64) (uint64, bool)
	Sanitize func(string) string
}

// IsUniqueRelationID reports whether rawID is non-empty and appears exactly
// once in idCounts.
func IsUniqueRelationID(idCounts map[string]int, rawID string) bool {
	return rawID != "" && idCounts[rawID] == 1
}

// JoinedNamesEqual reports whether names joined by a single ASCII space match
// want byte-for-byte.
func JoinedNamesEqual(names []string, want string) bool {
	if len(names) == 0 {
		return false
	}
	if len(names) == 1 {
		return names[0] == want
	}
	return strings.Join(names, " ") == want
}

func normalizeRelationText(s string, sanitize func(string) string) string {
	if sanitize == nil {
		return s
	}
	return sanitize(s)
}

func isRelationAncestor(sourceID, targetID uint64, parentOf func(uint64) (uint64, bool)) bool {
	if parentOf == nil {
		return true
	}
	cur := sourceID
	for range MaxRelationAncestorDepth + 1 {
		parentID, ok := parentOf(cur)
		if !ok {
			return true
		}
		if parentID == 0 {
			return false
		}
		if parentID == targetID {
			return true
		}
		cur = parentID
	}
	// Fail closed on cyclic or unexpectedly deep parent chains.
	return true
}

// ResolveRelationTargets validates and deduplicates a node's LabelledBy or
// DescribedBy relation targets in declaration order. It returns (ids, true)
// only when Derived is true, ParentOf is provided and proves each target is
// not an ancestor, at least one valid unique direct-named non-self non-ancestor
// target survives filtering, and the surviving target names joined by a single
// ASCII space match Expected exactly.
func ResolveRelationTargets(req RelationRequest) ([]uint64, bool) {
	if !req.Derived || req.SourceID == 0 || len(req.RawIDs) == 0 || req.Lookup == nil || req.ParentOf == nil || len(req.IDCounts) == 0 {
		return nil, false
	}
	expected := normalizeRelationText(req.Expected, req.Sanitize)
	if expected == "" {
		return nil, false
	}
	outIDs := make([]uint64, 0, len(req.RawIDs))
	outNames := make([]string, 0, len(req.RawIDs))
	for _, rawID := range req.RawIDs {
		if !IsUniqueRelationID(req.IDCounts, rawID) {
			continue
		}
		target, ok := req.Lookup(rawID)
		if !ok || target.ID == 0 || target.ID == req.SourceID || target.LabelFromRelation {
			continue
		}
		if slices.Contains(outIDs, target.ID) || isRelationAncestor(req.SourceID, target.ID, req.ParentOf) {
			continue
		}
		name := normalizeRelationText(target.Name, req.Sanitize)
		if name == "" {
			continue
		}
		outIDs = append(outIDs, target.ID)
		outNames = append(outNames, name)
	}
	if len(outIDs) == 0 || !JoinedNamesEqual(outNames, expected) {
		return nil, false
	}
	return outIDs, true
}
