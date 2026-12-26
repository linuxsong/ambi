package vulkannative

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestExpectedShaderDigests(t *testing.T) {
	for _, tc := range []struct {
		name string
		val  string
	}{
		{name: "ExpectedWGSLSHA256", val: ExpectedWGSLSHA256},
		{name: "ExpectedSPIRVSHA256", val: ExpectedSPIRVSHA256},
		{name: "ExpectedSPVSHA256", val: ExpectedSPVSHA256},
	} {
		if len(tc.val) != 64 {
			t.Fatalf("%s length = %d, want 64", tc.name, len(tc.val))
		}
		if tc.val != strings.ToLower(tc.val) {
			t.Fatalf("%s must be lowercase hex, got %q", tc.name, tc.val)
		}
		if _, err := hex.DecodeString(tc.val); err != nil {
			t.Fatalf("%s is not valid hex %q: %v", tc.name, tc.val, err)
		}
	}
	if ExpectedSPVSHA256 != ExpectedSPIRVSHA256 {
		t.Fatalf("ExpectedSPVSHA256 (%s) != ExpectedSPIRVSHA256 (%s)", ExpectedSPVSHA256, ExpectedSPIRVSHA256)
	}
}
