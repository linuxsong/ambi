package ui

import "testing"

func init() {
	suppressGPUDialogInTests = true
}

func TestGPUDialogSuppressedByDefaultInTests(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "")
	t.Setenv("AMBI_AGENT", "")
	if !fatalDialogBlockedByEnvOrTest() {
		t.Fatal("fatal GPU dialog must be suppressed by default during go test")
	}
}
