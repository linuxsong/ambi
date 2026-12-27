//go:build !js && !wasm

package theme_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var allThemeExportedFactories = []string{
	// 6 theme presets + WithAccent
	"Light",
	"Dark",
	"WarmPaper",
	"Midnight",
	"HighContrastLight",
	"HighContrastDark",
	"WithAccent",
	// 3 ComponentStyles presets
	"DefaultComponentStyles",
	"CompactComponentStyles",
	"HighContrastComponentStyles",
	// 22 layout Style presets
	"GapExtraSmall",
	"GapSmall",
	"GapMedium",
	"GapLarge",
	"GapExtraLarge",
	"PaddingExtraSmall",
	"PaddingSmall",
	"PaddingMedium",
	"PaddingLarge",
	"PaddingExtraLarge",
	"FlexGrow",
	"WidthFull",
	"HeightFull",
	"SizeFull",
	"AlignItemsStart",
	"AlignItemsCenter",
	"AlignItemsEnd",
	"AlignItemsStretch",
	"JustifyContentStart",
	"JustifyContentCenter",
	"JustifyContentEnd",
	"JustifyContentSpaceBetween",
}

func buildFixtureSymbols(t *testing.T, repoRoot, mainSrc string) []string {
	t.Helper()

	dir := t.TempDir()
	rawMod, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		t.Fatalf("read repo go.mod: %v", err)
	}
	var modLines []string
	replacedModule := false
	for line := range strings.SplitSeq(string(rawMod), "\n") {
		if !replacedModule && strings.HasPrefix(strings.TrimSpace(line), "module ") {
			modLines = append(modLines, "module dcefixture")
			replacedModule = true
			continue
		}
		modLines = append(modLines, line)
	}
	if !replacedModule {
		t.Fatal("failed to locate module directive in repo go.mod")
	}
	modLines = append(modLines,
		"",
		"require github.com/linuxsong/ambi v0.0.0",
		fmt.Sprintf("replace github.com/linuxsong/ambi => %s", filepath.ToSlash(repoRoot)),
		"",
	)
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(strings.Join(modLines, "\n")), 0o600); err != nil {
		t.Fatalf("write fixture go.mod: %v", err)
	}
	rawSum, err := os.ReadFile(filepath.Join(repoRoot, "go.sum"))
	if err != nil {
		t.Fatalf("read repo go.sum: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), rawSum, 0o600); err != nil {
		t.Fatalf("write fixture go.sum: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o600); err != nil {
		t.Fatalf("write fixture main.go: %v", err)
	}

	binPath := filepath.Join(dir, "fixture.bin")
	env := append(os.Environ(),
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOWORK=off",
	)
	buildCmd := exec.Command("go", "build", "-mod=readonly", "-gcflags=all=-l", "-o", binPath, ".")
	buildCmd.Dir = dir
	buildCmd.Env = env
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build fixture failed: %v\n%s", err, out)
	}

	nmCmd := exec.Command("go", "tool", "nm", binPath)
	nmCmd.Dir = dir
	nmCmd.Env = env
	nmOut, err := nmCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go tool nm failed: %v\n%s", err, nmOut)
	}
	lines := strings.Split(strings.TrimSpace(string(nmOut)), "\n")
	if len(lines) == 0 || (len(lines) == 1 && lines[0] == "") {
		t.Fatal("go tool nm returned zero symbol lines")
	}
	return lines
}

func countThemeFactorySymbols(nmLines []string, name string) int {
	// Match exact top-level function symbol or its nested closures/inits (e.g. ".func1")
	// without matching unrelated prefix-sharing names (e.g. Light vs HighContrastLight).
	exact := "github.com/linuxsong/ambi/theme." + name
	prefix := exact + "."
	count := 0
	for _, line := range nmLines {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		sym := fields[len(fields)-1]
		if sym == exact || strings.HasPrefix(sym, prefix) {
			count++
		}
	}
	return count
}

func checkDCEAllowOnly(nmLines []string, allowed string) (missingAllowed bool, leaked []string) {
	for _, name := range allThemeExportedFactories {
		cnt := countThemeFactorySymbols(nmLines, name)
		if name == allowed {
			if cnt < 1 {
				missingAllowed = true
			}
			continue
		}
		if cnt != 0 {
			leaked = append(leaked, fmt.Sprintf("%s(%d)", name, cnt))
		}
	}
	return missingAllowed, leaked
}

func TestThemePerPresetDCEClosure(t *testing.T) {
	t.Parallel()
	if len(allThemeExportedFactories) != 32 {
		t.Fatalf("expected 32 exported theme factories in denylist, got %d", len(allThemeExportedFactories))
	}
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	fixtures := []struct {
		name    string
		allowed string
		mainSrc string
	}{
		{
			name:    "LightOnly",
			allowed: "Light",
			mainSrc: `package main

import (
	"fmt"
	"github.com/linuxsong/ambi/theme"
)

func main() {
	th := theme.Light()
	fmt.Println(th.FontSize)
}
`,
		},
		{
			name:    "DefaultComponentStylesOnly",
			allowed: "DefaultComponentStyles",
			mainSrc: `package main

import (
	"fmt"
	"github.com/linuxsong/ambi/theme"
)

func main() {
	cs := theme.DefaultComponentStyles()
	fmt.Println(cs.Options().Tooltip.IsZero())
}
`,
		},
		{
			name:    "CompactComponentStylesOnly",
			allowed: "CompactComponentStyles",
			mainSrc: `package main

import (
	"fmt"
	"github.com/linuxsong/ambi/theme"
)

func main() {
	cs := theme.CompactComponentStyles()
	fmt.Println(cs.Options().Tooltip.IsZero())
}
`,
		},
		{
			name:    "HighContrastComponentStylesOnly",
			allowed: "HighContrastComponentStyles",
			mainSrc: `package main

import (
	"fmt"
	"github.com/linuxsong/ambi/theme"
)

func main() {
	cs := theme.HighContrastComponentStyles()
	fmt.Println(cs.Options().Tooltip.IsZero())
}
`,
		},
	}

	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			t.Parallel()
			lines := buildFixtureSymbols(t, repoRoot, fx.mainSrc)
			missing, leaked := checkDCEAllowOnly(lines, fx.allowed)
			if missing {
				t.Fatalf("positive symbol check failed: expected >= 1 match for theme.%s", fx.allowed)
			}
			if len(leaked) != 0 {
				t.Fatalf("DCE leaked non-referenced theme factories: %v", leaked)
			}
		})
	}

	// Self-verification negative fixture: calling two presets must be caught by the denylist check.
	t.Run("SelfCheckDetectsDualPresetLeak", func(t *testing.T) {
		t.Parallel()
		dualSrc := `package main

import (
	"fmt"
	"github.com/linuxsong/ambi/theme"
)

func main() {
	a := theme.DefaultComponentStyles()
	b := theme.CompactComponentStyles()
	fmt.Println(a != b)
}
`
		lines := buildFixtureSymbols(t, repoRoot, dualSrc)
		missing, leaked := checkDCEAllowOnly(lines, "DefaultComponentStyles")
		if missing {
			t.Fatal("negative self-check missing DefaultComponentStyles")
		}
		foundCompact := false
		for _, item := range leaked {
			if strings.HasPrefix(item, "CompactComponentStyles(") {
				foundCompact = true
				break
			}
		}
		if !foundCompact {
			t.Fatalf("negative self-check failed to detect CompactComponentStyles in leaked=%v", leaked)
		}
	})
}
