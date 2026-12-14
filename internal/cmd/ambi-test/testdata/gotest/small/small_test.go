package small

import (
	"os"
	"testing"
	"time"

	"fixture/stamp"
	"fixture/testexcl"
)

func TestOne(t *testing.T) {
	if One() != 1 {
		t.Fatal("One() != 1")
	}
}

func TestSlowPlain(t *testing.T) { stamp.Record(t, "small", 300*time.Millisecond) }

// TestSame runs alone after the shared phase, which skips it here and in
// package other.
func TestSame(t *testing.T) {
	testexcl.Exclusive(t)
	stamp.Record(t, "small", 100*time.Millisecond)
	if os.Getenv("GOTEST_FIXTURE") == "samefail" {
		t.Fatal("plain exclusive fixture failure")
	}
}
