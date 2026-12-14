//go:build unix

package scripts

import (
	"os/exec"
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
	all := exec.Command("go", "list", "./agent/...", "./chart/...", "./examples/...", "./internal/...", "./ui/...")
	all.Dir = ".."
	all.Env = append(all.Environ(), "GOOS=js", "GOARCH=wasm")
	out, err = all.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(strings.Fields(string(out)), func(pkg string) bool {
		return strings.HasSuffix(pkg, "/internal/cmd/ambi-test")
	})
	if !slices.Equal(got, want) {
		t.Fatalf("wasm packages = %v, want %v", got, want)
	}
}
