//go:build unix

package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWasmTestPackages(t *testing.T) {
	cmd := exec.Command("bash", "wasm-test.sh", "--list")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(string(out))
	all := exec.Command("go", "list", "./...")
	all.Dir = ".."
	all.Env = append(all.Environ(), "GOOS=js", "GOARCH=wasm")
	out, err = all.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(strings.Fields(string(out)), func(pkg string) bool {
		return pkg == "github.com/linuxsong/ambi/internal/cmd/ambi-test" ||
			strings.HasPrefix(pkg, "github.com/linuxsong/ambi/internal/cmd/ambi-test/") ||
			pkg == "github.com/linuxsong/ambi/cmd" || strings.HasPrefix(pkg, "github.com/linuxsong/ambi/cmd/") ||
			pkg == "github.com/linuxsong/ambi/e2e" || strings.HasPrefix(pkg, "github.com/linuxsong/ambi/e2e/") ||
			pkg == "github.com/linuxsong/ambi/scripts" || strings.HasPrefix(pkg, "github.com/linuxsong/ambi/scripts/")
	})
	if !slices.Equal(got, want) {
		t.Fatalf("wasm packages = %v, want %v", got, want)
	}
}

func TestWasmTestArgParsing(t *testing.T) {
	stubDir := t.TempDir()
	logFile := filepath.Join(stubDir, "go.log")
	writeStub := func(name, body string) {
		p := filepath.Join(stubDir, name)
		if err := os.WriteFile(p, []byte("#!/usr/bin/env bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeStub("node", "exit 0\n")
	writeStub("go", `printf '%s\n' "$*" >>"$STUB_GO_LOG"
if [[ $1 == list ]]; then
  printf 'github.com/linuxsong/ambi/core\n'
  printf 'github.com/linuxsong/ambi/internal/cmd/ambi-test/sub\n'
  printf 'github.com/linuxsong/ambi/cmd/foo\n'
fi
exit 0
`)

	cases := []struct {
		name     string
		args     []string
		wantList bool
		wantTest string
	}{
		{
			name:     "valued_flag_p_inserts_selected_packages",
			args:     []string{"-p", "1"},
			wantList: true,
			wantTest: "-p 1 github.com/linuxsong/ambi/core",
		},
		{
			name:     "double_dash_terminator_inserts_before",
			args:     []string{"-p", "1", "--", "-test.short"},
			wantList: true,
			wantTest: "-p 1 github.com/linuxsong/ambi/core -- -test.short",
		},
		{
			name:     "args_terminator_inserts_before",
			args:     []string{"--count", "2", "-args", "-custom=1"},
			wantList: true,
			wantTest: "--count 2 github.com/linuxsong/ambi/core -args -custom=1",
		},
		{
			name:     "double_args_terminator_inserts_before",
			args:     []string{"--args", "-custom=2"},
			wantList: true,
			wantTest: "github.com/linuxsong/ambi/core --args -custom=2",
		},
		{
			name:     "explicit_package_skips_go_list",
			args:     []string{"-p", "1", "./core"},
			wantList: false,
			wantTest: "-p 1 ./core",
		},
		{
			name:     "double_dash_valued_flag_and_explicit_package",
			args:     []string{"--tags", "foo", "--timeout=5m", "./core"},
			wantList: false,
			wantTest: "--tags foo --timeout=5m ./core",
		},
		{
			name:     "test_prefix_valued_flags_still_discover_packages",
			args:     []string{"-test.run", "^TestFoo$", "-test.bench", ".", "-test.timeout", "5m"},
			wantList: true,
			wantTest: "-test.run ^TestFoo$ -test.bench . -test.timeout 5m github.com/linuxsong/ambi/core",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(logFile, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", append([]string{"wasm-test.sh"}, tc.args...)...)
			cmd.Env = append(os.Environ(),
				"PATH="+stubDir+string(os.PathListSeparator)+os.Getenv("PATH"),
				"STUB_GO_LOG="+logFile,
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("wasm-test.sh %v failed: %v\n%s", tc.args, err, out)
			}
			raw, err := os.ReadFile(logFile)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			gotList := false
			gotTest := ""
			for _, line := range lines {
				if strings.HasPrefix(line, "list ") {
					gotList = true
				}
				if strings.HasPrefix(line, "test ") {
					gotTest = line
				}
			}
			if gotList != tc.wantList {
				t.Fatalf("go list called = %v, want %v (log=%q)", gotList, tc.wantList, raw)
			}
			if !strings.HasSuffix(gotTest, " "+tc.wantTest) {
				t.Fatalf("go test line = %q, want suffix %q", gotTest, " "+tc.wantTest)
			}
			if strings.Contains(gotTest, "ambi-test/sub") {
				t.Fatalf("go test line leaked ambi-test subpackage: %q", gotTest)
			}
		})
	}

	t.Run("missing_value_for_valued_flag_exits_2", func(t *testing.T) {
		cmd := exec.Command("bash", "wasm-test.sh", "-run")
		cmd.Env = append(os.Environ(),
			"PATH="+stubDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"STUB_GO_LOG="+logFile,
		)
		out, err := cmd.CombinedOutput()
		if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 2 {
			t.Fatalf("wasm-test.sh -run err=%v, want exit 2\n%s", err, out)
		}
		if !strings.Contains(string(out), "missing value for -run") {
			t.Fatalf("unexpected output: %s", out)
		}
	})

	t.Run("go_list_exit_code_propagated_on_normal_run", func(t *testing.T) {
		failDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(failDir, "node"), []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(failDir, "go"), []byte("#!/usr/bin/env bash\nif [[ $1 == list ]]; then exit 7; fi\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "wasm-test.sh", "-p", "1")
		cmd.Env = append(os.Environ(), "PATH="+failDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 7 {
			t.Fatalf("wasm-test.sh -p 1 with failing go list err=%v, want exit 7\n%s", err, out)
		}
	})
}
