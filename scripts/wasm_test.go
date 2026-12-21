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
	all := exec.Command("go", "list", "./...")
	all.Dir = ".."
	all.Env = append(all.Environ(), "GOOS=js", "GOARCH=wasm")
	out, err = all.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(strings.Fields(string(out)), func(pkg string) bool {
		return pkg == "github.com/linuxsong/ambi/internal/cmd/ambi-test" ||
			pkg == "github.com/linuxsong/ambi/cmd" || strings.HasPrefix(pkg, "github.com/linuxsong/ambi/cmd/") ||
			pkg == "github.com/linuxsong/ambi/e2e" || strings.HasPrefix(pkg, "github.com/linuxsong/ambi/e2e/") ||
			pkg == "github.com/linuxsong/ambi/scripts" || strings.HasPrefix(pkg, "github.com/linuxsong/ambi/scripts/")
	})
	if !slices.Equal(got, want) {
		t.Fatalf("wasm packages = %v, want %v", got, want)
	}
}
