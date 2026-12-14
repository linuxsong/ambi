//go:build !ambi_metrics

package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRunWithoutMetricsTagBacksOff(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"-json"}, &stdout, &stderr)
	var rep report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("report is not JSON: %v\n%s", err, stdout.String())
	}
	if code != exitAttention || rep.ExitCode != exitAttention || rep.Reason != "env_unavailable" {
		t.Fatalf("run without -tags ambi_metrics: exit %d, report %+v; want exit 2 env_unavailable", code, rep)
	}
}
