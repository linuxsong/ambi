package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type dailyPlan struct {
	Steps    string
	Coverage string
}

// Hash the effective policy and test settings, including custom benchmark
// groups. Exclude invocation controls: stage checks the daily plan even when
// its own step selection, merge base and revision differ.
func (r *Runner) dailyPlan() dailyPlan {
	h := sha256.New()
	fmt.Fprintf(h, "%s/%s\x00", r.localOS(), runtime.GOARCH)
	for _, kv := range r.Config.SortedSettings() {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "AMBI_TEST_STEPS", "AMBI_TEST_STEPS_STAGE", "AMBI_TEST_STEPS_COMMIT", "AMBI_TEST_STEPS_DAILY",
			"AMBI_TEST_REV", "AMBI_TEST_BASE", "AMBI_TEST_FORCE", "AMBI_TEST_KEEP_GOING",
			"AMBI_TEST_DAILY_REV", "AMBI_TEST_DAILY_FETCH", "AMBI_TEST_DAILY_MAX_AGE",
			"AMBI_TEST_LOCAL_CONFIG", "AMBI_TEST_STATE_DIR", "AMBI_TEST_BENCH_OUT", "AMBI_TEST_LOCK_FILE", "AMBI_TEST_LOCK_WAIT",
			"AMBI_TEST_MAX_PARALLEL":
			continue
		}
		fmt.Fprintf(h, "%s\x00", kv)
	}
	env := parseEnvSlice(r.Config.CleanEnv)
	for _, key := range append(r.Config.Fields("AMBI_TEST_KEEP_ENV"), "GOFLAGS", "GOOS", "GOARCH", "CGO_ENABLED") {
		if value, ok := env[key]; ok {
			fmt.Fprintf(h, "%s=%s\x00", key, value)
		}
	}
	steps := orderExclusiveBeforeGUI(r.Manifest, expandStepAliases(r.Config.Fields("AMBI_TEST_STEPS_DAILY")))
	return dailyPlan{Steps: strings.Join(steps, " "), Coverage: fmt.Sprintf("%x", h.Sum(nil))}
}

// LastResult mirrors the "key value" format of $AMBI_TEST_STATE_DIR/last-result
// introduced in D2082, preserving compatibility with existing state directories.
type LastResult struct {
	Result string
	Rev    string
	Time   int64
	Plan   dailyPlan
	Steps  string
	Log    string
}

func ReadLastResult(stateDir string) (LastResult, bool, error) {
	path := filepath.Join(stateDir, "last-result")
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LastResult{}, false, nil
		}
		return LastResult{}, false, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return LastResult{}, false, nil
	}
	var res LastResult
	for line := range strings.Lines(string(data)) {
		line = strings.TrimRight(line, "\r\n")
		k, v, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		switch k {
		case "result":
			res.Result = v
		case "rev":
			res.Rev = v
		case "time":
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				res.Time = n
			}
		case "plan":
			res.Plan.Steps = v
		case "coverage":
			res.Plan.Coverage = v
		case "steps":
			res.Steps = v
		case "log":
			res.Log = v
		}
	}
	return res, true, nil
}

func WriteLastResult(stateDir string, res LastResult) error {
	path := filepath.Join(stateDir, "last-result")
	var b strings.Builder
	fmt.Fprintf(&b, "result %s\n", res.Result)
	fmt.Fprintf(&b, "rev %s\n", res.Rev)
	fmt.Fprintf(&b, "time %d\n", res.Time)
	fmt.Fprintf(&b, "plan %s\ncoverage %s\n", res.Plan.Steps, res.Plan.Coverage)
	if res.Steps == "" {
		b.WriteString("steps\n")
	} else {
		fmt.Fprintf(&b, "steps %s\n", res.Steps)
	}
	fmt.Fprintf(&b, "log %s\n", res.Log)
	return writeFileAtomic(path, []byte(b.String()))
}

func ReadStateLine(stateDir, name string) (string, bool, error) {
	data, err := os.ReadFile(filepath.Join(stateDir, name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	s := strings.TrimSpace(string(data))
	if s == "" {
		return "", false, nil
	}
	return s, true, nil
}

func WriteStateLine(stateDir, name, val string) error {
	return writeFileAtomic(filepath.Join(stateDir, name), []byte(val+"\n"))
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// CheckDailyStatus prints the status of the last daily run and returns 0, 1 or 2.
func (r *Runner) CheckDailyStatus(w io.Writer) int {
	res, ok, err := ReadLastResult(r.StateDir)
	if err != nil {
		fmt.Fprintf(w, "daily: cannot read %s/last-result: %v\n", r.StateDir, err)
		return 1
	}
	if !ok {
		fmt.Fprintf(w, "daily: no daily run recorded in %s\n", r.StateDir)
		return 2
	}
	return r.dailyStatus(w, res)
}

func (r *Runner) dailyStatus(w io.Writer, res LastResult) int {
	maxAgeHours, err := r.Config.Int("AMBI_TEST_DAILY_MAX_AGE", 48)
	if err != nil {
		fmt.Fprintf(w, "daily: %v\n", err)
		return 1
	}
	age := r.Now().Unix() - res.Time
	fmt.Fprintf(w, "daily: %s at %s %dh ago (%s); log %s\n", res.Result, res.Rev, age/3600, res.Steps, res.Log)
	switch res.Result {
	case "pass":
		if !res.matches(r.dailyPlan()) {
			fmt.Fprintln(w, "daily: incomplete results or different policy, steps or coverage settings; rerun daily")
			return 2
		}
		if age > int64(maxAgeHours)*3600 {
			fmt.Fprintf(w, "daily: older than %dh\n", maxAgeHours)
			return 2
		}
		return 0
	case "attention":
		return 2
	default:
		fmt.Fprintln(w, "daily: a failed daily run blocks stage merges until it is fixed or attributed")
		return 1
	}
}

func (res LastResult) matches(plan dailyPlan) bool {
	return res.Rev != "" && res.Plan == plan && res.Result != "" && res.Result == res.stepResult()
}

// stepResult returns no verdict for a legacy, truncated or unfinished plan.
func (res LastResult) stepResult() string {
	planned, fields := strings.Fields(res.Plan.Steps), strings.Fields(res.Steps)
	if res.Plan.Coverage == "" || len(planned) == 0 || len(fields) != len(planned) {
		return ""
	}
	result := "pass"
	for i, tok := range fields {
		name, code, _ := strings.Cut(tok, "=")
		if name != planned[i] {
			return ""
		}
		switch code {
		case "0":
		case "accepted":
			if name != "bench" {
				return ""
			}
		case "1":
			result = "fail"
		case "2":
			if result != "fail" {
				result = "attention"
			}
		default:
			return ""
		}
	}
	return result
}

// AcceptBenchSteps changes only recorded bench decisions. An incomplete
// run still blocks merges and cannot be reused.
func (res *LastResult) AcceptBenchSteps() {
	fields := strings.Fields(res.Steps)
	changed := false
	for i, tok := range fields {
		if tok == "bench=1" || tok == "bench=2" {
			fields[i] = "bench=accepted"
			changed = true
		}
	}
	if changed {
		res.Steps = strings.Join(fields, " ")
		res.Result = res.stepResult()
		if res.Result == "" {
			res.Result = "fail"
		}
	}
}
