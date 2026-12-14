//go:build darwin && !ios && arm64

package darwin

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// An Objective-C exception raised by a message sent from Go cannot be caught
// (purego has no @try) and ends the process, but the crash output names the
// exception, its reason and the Go code that sent the message: Foundation
// logs the first two and the Go runtime dumps the goroutine stacks on the
// resulting SIGABRT.
func TestObjCExceptionIsDiagnosable(t *testing.T) {
	if os.Getenv("AMBI_RAISE_EXCEPTION") == "1" {
		if err := loadRuntime(); err != nil {
			t.Fatal(err)
		}
		withPool(func() { send(send(class("NSArray"), "array"), "objectAtIndex:", uint64(3)) })
		t.Fatal("no exception")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestObjCExceptionIsDiagnosable$")
	cmd.Env = append(os.Environ(), "AMBI_RAISE_EXCEPTION=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("child did not die:\n%s", out)
	}
	for _, want := range []string{
		"uncaught exception 'NSRangeException', reason: '*** -[__NSArray0 objectAtIndex:]: index 3",
		"darwin.TestObjCExceptionIsDiagnosable.func1()",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("crash output lacks %q:\n%s", want, out)
		}
	}
}
