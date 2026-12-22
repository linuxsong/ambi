package core_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
)

func assertExactSignature[F any](got F) {
	_ = got
}

func TestControlFlowPublicAPISignatures(t *testing.T) {
	t.Parallel()

	// Lock the 7 declarative control-flow exported signatures.
	assertExactSignature[func(bool, core.Element) core.Element](core.When)
	assertExactSignature[func(bool, func() core.Element) core.Element](core.WhenFunc)
	assertExactSignature[func(bool, core.Element, core.Element) core.Element](core.IfElse)
	assertExactSignature[func(bool, func() core.Element, func() core.Element) core.Element](core.IfElseFunc)
	assertExactSignature[func(...core.Element) core.Element](core.Fragment)
	assertExactSignature[func([]int, func(int) string, func(*core.Cx, int, int) core.Element) core.Element](core.Each[int])
	assertExactSignature[func(core.ListSource[string], func(string) string, func(*core.Cx, int, string) core.Element) core.Element](core.EachList[string])

	// Lock the 4 transparent identity wrapper exported signatures.
	assertExactSignature[func(string, core.Element) core.Element](core.Keyed)
	assertExactSignature[func(core.GlobalKey, core.Element) core.Element](core.GlobalKeyed)
	assertExactSignature[func(string, core.Element) core.Element](core.WithID)
	assertExactSignature[func(string, core.Element) core.Element](core.WithScopeID)
}
