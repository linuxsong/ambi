package text

import (
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

func TestApplicationFamilyShadowsCJKFallback(t *testing.T) {
	const name = "Noto Sans CJK JP"
	const systemPath = "test:system-jp"
	fs := newGoFS(t)
	cjk := func(family string) []byte {
		return cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
			name16: family, weight: 400, noSpaceFor: '直',
		})
	}
	fs.cjk[cjkJP] = family{fs.register(&faceRec{
		family: name, path: systemPath, data: cjk(name), weight: WeightRegular,
	})}
	fs.cjkI[cjkJP] = fs.obliques(fs.cjk[cjkJP])
	if _, err := fs.RegisterFont(cloneSFNTWithOverrides(t, goregular.TTF, fontOverride{
		name16: name, weight: 400,
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.RegisterFont(cjk("Second")); err != nil {
		t.Fatal(err)
	}
	for _, italic := range []bool{false, true} {
		chain := fs.chainFor(WeightBold, " noto SANS cjk jp ", italic, "ja")
		if chain.primary.family != name || !chain.primary.syntheticBold || chain.primary.oblique != italic {
			t.Fatalf("wrong application primary: %s, bold %t italic %t", chain.primary.family, chain.primary.syntheticBold, chain.primary.oblique)
		}
		for _, r := range chain.faces {
			if r.path == systemPath {
				t.Errorf("italic %t: shadowed system face in automatic fallback", italic)
			}
		}
		if r := fs.faceFor(chain, []rune("直")); r.path == systemPath {
			t.Errorf("italic %t: missing glyph resolved to shadowed face", italic)
		}
		explicit := fs.chainFor(WeightBold, FormatFamilies(name, "Second"), italic, "ja")
		if r := fs.faceFor(explicit, []rune("直")); r.family != "Second" {
			t.Errorf("explicit fallback = %q", r.family)
		}
		defaults := fs.chainFor(WeightBold, "", italic, "ja")
		if r := fs.faceFor(defaults, []rune("直")); r.path != systemPath {
			t.Errorf("default fallback = %q, want %q", r.path, systemPath)
		}
	}
}
