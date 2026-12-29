package axplan

import "testing"

func TestIsRelationAncestorNilParentOfFailsClosed(t *testing.T) {
	if !isRelationAncestor(1, 2, nil) {
		t.Fatal("isRelationAncestor(1, 2, nil) = false, want true (fail closed)")
	}
}
