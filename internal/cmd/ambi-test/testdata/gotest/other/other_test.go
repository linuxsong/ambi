package other

import (
	"testing"

	"fixture/stamp"
)

// TestSame is not exclusive, but the shared phase's -skip for small's
// exclusive TestSame skips it too; the exclusive phase has to run it.
func TestSame(t *testing.T) { stamp.Record(t, "other", 0) }
