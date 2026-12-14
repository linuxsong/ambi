// Package testexcl mirrors github.com/linuxsong/ambi/internal/testexcl for
// the gotest fixture.
package testexcl

import (
	"os"
	"testing"
)

// Exclusive fails the test when it runs in gotest's shared phase.
func Exclusive(t testing.TB) {
	t.Helper()
	if os.Getenv("AMBI_TEST_SHARED_PHASE") == "1" {
		t.Fatalf("%s declares testexcl.Exclusive but ran in the shared phase", t.Name())
	}
}
