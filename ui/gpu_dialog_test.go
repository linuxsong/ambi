package ui

import (
	"flag"
	"testing"
)

func TestGPUDialogSuppressedByDefaultInTests(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "")
	t.Setenv("AMBI_AGENT", "")
	if !runningUnderGoTest() {
		t.Fatal("runningUnderGoTest must return true under go test")
	}
	if !fatalDialogBlockedByEnvOrTest() {
		t.Fatal("fatal GPU dialog must be suppressed by default during go test")
	}

	t.Run("opt_in_override", func(t *testing.T) {
		enableFatalDialogInTest(t)
		if fatalDialogBlockedByEnvOrTest() {
			t.Fatal("fatal GPU dialog should be allowed when allowFatalDialogInTests is true")
		}
	})

	t.Run("non_test_command_line", func(t *testing.T) {
		orig := flag.CommandLine
		t.Cleanup(func() { flag.CommandLine = orig })

		flag.CommandLine = flag.NewFlagSet("app", flag.ContinueOnError)
		if runningUnderGoTest() {
			t.Fatal("runningUnderGoTest must return false when test.v is not registered")
		}
		if fatalDialogBlockedByEnvOrTest() {
			t.Fatal("fatal GPU dialog should be allowed outside go test")
		}

		flag.CommandLine = nil
		if runningUnderGoTest() {
			t.Fatal("runningUnderGoTest must return false when flag.CommandLine is nil")
		}
	})
}
