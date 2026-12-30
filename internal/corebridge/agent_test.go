package corebridge

import (
	"go/parser"
	"go/token"
	"image"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestAgentDTOAndInterfaces(t *testing.T) {
	t.Parallel()

	if AgentCapRead != 0 || AgentCapInteract != 1 || AgentCapMutate != 2 || AgentCapSensitive != 3 {
		t.Fatalf("unexpected agent capability ordering: %d %d %d %d",
			AgentCapRead, AgentCapInteract, AgentCapMutate, AgentCapSensitive)
	}

	errVal := AgentError{Code: AgentErrDenied, Message: "denied"}
	if errVal.Code != "denied" || errVal.Message != "denied" {
		t.Fatalf("unexpected AgentError: %+v", errVal)
	}

	emptyOpts := []string{}
	node := AgentNodeSnapshot{
		ID:              "root",
		Role:            "searchbox",
		Options:         emptyOpts,
		InlineSemantics: []AgentInlineSemanticSpan{{Start: 0, End: 4, Role: "code"}},
	}
	if node.Options == nil || len(node.Options) != 0 {
		t.Fatalf("expected non-nil empty Options slice, got %#v", node.Options)
	}
	nodeNil := AgentNodeSnapshot{}
	if nodeNil.Options != nil {
		t.Fatalf("expected nil Options slice, got %#v", nodeNil.Options)
	}

	// Compile-time check that AgentRuntime and AgentWindow contracts remain pure stdlib.
	var _ = (AgentRuntime)(nil)
	var _ = (AgentWindow)(nil)
	var _ = (HeadlessAgentExt)(nil)
	var _ = func(w AgentWindow, cb func(*image.RGBA, *AgentError)) {
		_, _ = w.Observe(true, AgentCapRead)
		w.Screenshot(true, cb)
	}
	var _ = AgentWindowInfo{InstanceID: 1, ID: "w1", HasPresented: true}
	var _ = AgentWindowWaitState{Gen: 2, PresentedGen: 1, WaitersReady: true, Stable: true}
	var _ = AgentActionInfo{Name: "open", Capability: AgentCapRead, HasArg: true}
	var _ = AgentObserveSnapshot{Window: "w1", Rev: 3, Frame: 2, Tree: &node}
	var _ = AgentActRequest{Rev: 3, Target: "root", Op: "set_value", Value: []byte(`"hi"`), ValueString: "hi", ValueIsString: true}
	var _ = AgentInvokeRequest{
		Action:     "open",
		Arg:        []byte(`1`),
		DecodeArg:  func([]byte, any) error { return nil },
		Target:     "root",
		GrantedCap: AgentCapMutate,
	}
	var _ = AgentExecResult{NextGen: 4, Executed: true, Err: &errVal}
}

func TestNoHeavyStdlibImports(t *testing.T) {
	t.Parallel()
	forbidden := map[string]bool{
		"encoding/json": true,
		"net/http":      true,
		"regexp":        true,
		"flag":          true,
		"net":           true,
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	parsed := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		parsed++
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("unquote import %s in %s: %v", imp.Path.Value, name, err)
			}
			for bad := range forbidden {
				if path == bad || strings.HasPrefix(path, bad+"/") {
					t.Fatalf("forbidden heavy stdlib import %q in %s violates zero-bloat corebridge contract", path, name)
				}
			}
		}
	}
	if parsed == 0 {
		t.Fatal("expected at least one Go file")
	}
}

func TestFilterPublicRelationIDs(t *testing.T) {
	t.Parallel()

	if got := FilterPublicRelationIDs(nil, func(string) bool { return true }); got != nil {
		t.Fatalf("nil ids = %#v, want nil", got)
	}
	if got := FilterPublicRelationIDs([]string{"a"}, nil); got != nil {
		t.Fatalf("nil predicate = %#v, want nil", got)
	}
	public := map[string]bool{
		"field-label":        true,
		"__ambi_ad:explicit": true,
	}
	got := FilterPublicRelationIDs(
		[]string{"", "field-label", "__ambi_rel:anon/1", "__ambi_ad:explicit"},
		func(id string) bool { return public[id] },
	)
	want := []string{"field-label", "__ambi_ad:explicit"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("FilterPublicRelationIDs = %#v, want %#v", got, want)
	}
	if gotAllDropped := FilterPublicRelationIDs([]string{"", "anon"}, func(string) bool { return false }); gotAllDropped != nil {
		t.Fatalf("all-dropped = %#v, want nil", gotAllDropped)
	}
}
