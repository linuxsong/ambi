package testexcl

import (
	"strings"
	"testing"
)

// recorder catches Fatalf without ending the calling test.
type recorder struct {
	testing.TB
	failed string
}

func (r *recorder) Helper()      {}
func (r *recorder) Name() string { return "TestTiming" }
func (r *recorder) Fatalf(format string, args ...any) {
	r.failed = format
}

func TestExclusiveFailsOnlyInTheSharedPhase(t *testing.T) {
	for _, tc := range []struct {
		env  string
		fail bool
	}{
		{"", false},
		{"0", false},
		{"1", true},
	} {
		t.Setenv(SharedPhaseEnv, tc.env)
		r := &recorder{TB: t}
		Exclusive(r)
		if got := r.failed != ""; got != tc.fail || (got && !strings.Contains(r.failed, "shared phase")) {
			t.Errorf("%s=%q: failed=%q, want failure %v", SharedPhaseEnv, tc.env, r.failed, tc.fail)
		}
	}
}
