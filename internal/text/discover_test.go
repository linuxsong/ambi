package text

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

func TestLinuxNotoCJKPartialCollection(t *testing.T) {
	dir := t.TempDir()
	face := func(region string) []byte {
		return cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
			name16: "Noto Sans CJK " + region, weight: 400,
		})
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const collection = "NotoSansCJK-Regular.ttc"
	const jp = "NotoSansCJKjp-Regular.otf"
	write(collection, buildTestTTC(t, face("SC"), face("HK"), face("TC")))
	write(jp, face("JP"))
	fs := newGoFS(t)
	fs.discoverWith(linuxFonts(), dirFinder([]string{dir}))
	for _, tc := range []struct {
		lang, region, file string
		index              int
	}{
		{"ja", "JP", jp, 0},
		{"zh-CN", "SC", collection, 0},
		{"zh-HK", "HK", collection, 1},
		{"zh-TW", "TC", collection, 2},
		{"ko", "SC", collection, 0}, // No KR face: use the configured substitute.
	} {
		f := fs.cjk[fs.hanLocale(tc.lang)]
		if len(f) != 1 {
			t.Fatalf("%s: got %d faces, want 1", tc.lang, len(f))
		}
		if r := f[0]; r.family != "Noto Sans CJK "+tc.region || filepath.Base(r.path) != tc.file || r.index != tc.index {
			t.Errorf("%s: got %s %s[%d], want %s %s[%d]", tc.lang, r.family, r.path, r.index, tc.region, tc.file, tc.index)
		}
	}
}
