package core

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestM16PrepCPublicSurfaceSentinel(t *testing.T) {
	// Compile-time lock on core public relation API approved by D4475 #1 / D4478.
	lockSig := func(
		_ func(*SemanticsBuilder, ...*Ref) *SemanticsBuilder,
		_ func(*SemanticsBuilder, ...*Ref) *SemanticsBuilder,
		_ func(SemNode) int,
		_ func(SemNode, int) string,
		_ func(SemNode) int,
		_ func(SemNode, int) string,
	) {
	}
	lockSig(
		(*SemanticsBuilder).LabelledBy,
		(*SemanticsBuilder).DescribedBy,
		SemNode.LabelledByIDCount,
		SemNode.LabelledByID,
		SemNode.DescribedByIDCount,
		SemNode.DescribedByID,
	)

	// Zero-value SemNode never panics.
	var zero SemNode
	if zero.LabelledByIDCount() != 0 || zero.LabelledByID(0) != "" || zero.LabelledByID(-1) != "" {
		t.Fatalf("zero SemNode LabelledBy accessors invalid")
	}
	if zero.DescribedByIDCount() != 0 || zero.DescribedByID(0) != "" || zero.DescribedByID(-1) != "" {
		t.Fatalf("zero SemNode DescribedBy accessors invalid")
	}
	if len(slices.Collect(zero.LabelledByIDs())) != 0 || len(slices.Collect(zero.DescribedByIDs())) != 0 {
		t.Fatalf("zero SemNode iterators must be empty")
	}

	// Anonymous ActiveDescendant alias is not indexed by SemanticTree.Find (D4478 A'-4),
	// and iter.Seq supports early break on multi-target LabelledBy/DescribedBy.
	optRef, lbl1, lbl2, d1, d2 := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	root := Column(
		WithSemantics(NewSemantics().Role(RoleOption).Label("Opt1").Build(), Div().Ref(optRef)),
		Text("L1").Ref(lbl1),
		Text("L2").Ref(lbl2),
		Text("D1").Ref(d1),
		Text("D2").Ref(d2),
		WithSemantics(
			NewSemantics().Role(RoleComboBox).
				ActiveDescendant(optRef).
				LabelledBy(lbl1, lbl2).
				DescribedBy(d1, d2).
				Build(),
			Div().ID("host"),
		),
	)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                300,
		Height:               200,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	st := hc.win.pipeline.tree.sem.tree
	host, ok := st.Find("host")
	if !ok {
		t.Fatal("missing host")
	}
	alias := host.ActiveDescendantID()
	if !strings.HasPrefix(alias, anonActiveDescPrefix) {
		t.Fatalf("ActiveDescendantID() = %q, want prefix %q", alias, anonActiveDescPrefix)
	}
	if _, found := st.Find(alias); found {
		t.Fatalf("anonymous ActiveDescendant alias %q must not be indexed by SemanticTree.Find", alias)
	}
	if host.LabelledByIDCount() != 2 || host.LabelledByID(-1) != "" || host.LabelledByID(2) != "" {
		t.Fatalf("unexpected LabelledByID bounds behavior: count=%d", host.LabelledByIDCount())
	}
	if host.DescribedByIDCount() != 2 || host.DescribedByID(-1) != "" || host.DescribedByID(2) != "" {
		t.Fatalf("unexpected DescribedByID bounds behavior: count=%d", host.DescribedByIDCount())
	}
	lblSeen := 0
	for id := range host.LabelledByIDs() {
		if id == "" {
			t.Fatal("empty LabelledBy ID")
		}
		lblSeen++
		break
	}
	descSeen := 0
	for id := range host.DescribedByIDs() {
		if id == "" {
			t.Fatal("empty DescribedBy ID")
		}
		descSeen++
		break
	}
	if lblSeen != 1 || descSeen != 1 {
		t.Fatalf("early break counts: lbl=%d desc=%d, want 1/1", lblSeen, descSeen)
	}
}
