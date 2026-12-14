// Package testexcl lets a test declare that it must not share the machine
// with other test processes (D3403 stage 3, D3410).
//
// A top-level test whose verdict depends on wall-clock time it measures,
// such as a ratio of durations or a bound under one second, starts with
//
//	testexcl.Exclusive(t)
//
// as a statement of its own. scripts/test.sh gotest finds the call in the
// source, keeps the test out of the processes that run at the same time
// and runs it after them, alone. Elsewhere (go test, AMBI_TEST_GO_SHARDS=1)
// the call does nothing.
package testexcl

import (
	"os"
	"testing"
)

// SharedPhaseEnv is set to 1 by gotest for the processes of its shared
// phase, which run at the same time as each other.
const SharedPhaseEnv = "AMBI_TEST_SHARED_PHASE"

// Exclusive marks the calling top-level test as one that must run alone.
// If it runs in gotest's shared phase anyway, because gotest did not see the
// call (it is not a statement of the top-level test function, or it is made
// on a subtest), the test fails, so the declaration cannot be lost silently.
func Exclusive(t testing.TB) {
	t.Helper()
	if os.Getenv(SharedPhaseEnv) == "1" {
		t.Fatalf("%s declares testexcl.Exclusive but ran in the shared phase of scripts/test.sh gotest, next to other test processes; "+
			"call testexcl.Exclusive(t) as a statement of the top-level test function so that gotest runs it alone (D3410)", t.Name())
	}
}
