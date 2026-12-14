// Package stamp records when fixture tests run, for the gotest tests that
// check what ran at the same time.
package stamp

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Record notes the start of t and, at its end, appends "name start end" in
// Unix nanoseconds to $GOTEST_FIXTURE_STAMPS/stamps. With the variable set
// the test first sleeps for d, so that tests that overlap are seen to.
func Record(t testing.TB, pkg string, d time.Duration) {
	dir := os.Getenv("GOTEST_FIXTURE_STAMPS")
	if dir == "" {
		return
	}
	start := time.Now()
	time.Sleep(d)
	t.Cleanup(func() {
		f, err := os.OpenFile(filepath.Join(dir, "stamps"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		fmt.Fprintf(f, "%s/%s %d %d\n", pkg, t.Name(), start.UnixNano(), time.Now().UnixNano())
	})
}
