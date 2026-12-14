package svg

import (
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func FuzzParseSVG(f *testing.F) {
	seeds := []string{
		`<svg viewBox="0 0 24 24"><path d="M12 2L2 22h20z"/></svg>`,
		`<svg viewBox="0 0 24 24"><path d="M5 12h14M12 5v14" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>`,
		`<svg viewBox="0 0 24 24"><path d="M12 2a10 10 0 0110 10 10 10 0 11-10-10z"/></svg>`,
		`<!DOCTYPE svg><svg/>`,
		``,
		`<svg><g transform="rotate(45,10,10) scale(2,0.5)"><rect rx="2" width="10" height="10"/></g></svg>`,
		`<svg viewBox="0 0 24 24"><style>.a,#b{fill:currentColor}@import url(http://x);</style><defs><clipPath id="c"><circle cx="12" cy="12" r="8"/></clipPath><symbol id="s" viewBox="0 0 10 10"><rect width="10" height="10"/></symbol></defs><use href="#s" width="24" height="24" class="a" clip-path="url(#c)"/></svg>`,
		`<svg viewBox="0 0 24 24"><defs><g id="a"><use href="#b"/></g><g id="b"><use href="#a"/></g></defs><use href="#a"/></svg>`,
		`<svg viewBox="0 0 24 24"><defs><clipPath id="obb" clipPathUnits="objectBoundingBox"><rect x="0.25" y="0.25" width="0.5" height="0.5"/></clipPath></defs><rect x="2" y="2" width="20" height="20" clip-path="url(#obb)"/></svg>`,
		`<svg viewBox="0 0 24 24"><style>.u{fill:İİurl(#a);clip-path:Kurl(#c);stroke:currentColor}</style><defs><clipPath id="c" transform="translate(2,2)" clip-path="url(#p)"><g clip-path="url(#obb)"><rect x="0" y="0" width="20" height="20" opacity="0"/></g></clipPath><clipPath id="p"><rect x="0" y="0" width="16" height="16"/></clipPath><clipPath id="obb" clipPathUnits="objectBoundingBox"><rect x="10%" y="10%" width="80%" height="80%"/></clipPath><symbol id="s" viewBox="0 0 10 20"><rect x="10%" y="10%" width="80%" height="80%"/></symbol></defs><use href="#s" class="u" width="100%" height="100%" style="/* c */ opacity: inherit; width: auto; fill-opacity: inherit"/></svg>`,
		`<svg viewBox="0 0 24 24"><defs><clipPath id="c0"><rect width="1" height="1"/></clipPath><clipPath id="c1"><g clip-path="url(#c0)"/><g clip-path="url(#c0)"/></clipPath><clipPath id="c2"><g clip-path="url(#c1)"/><g clip-path="url(#c1)"/></clipPath></defs><rect width="24" height="24" clip-path="url(#c2)"/></svg>`,
		`<svg viewBox="0 0 24 24"><style>.x{fill:İurl(https://evil.com/#x);stroke:black}</style><rect width="24" height="24" class="x" style="stroke-width: inherit; stroke-miterlimit: inherit; stroke-dashoffset: inherit; stroke-opacity: inherit"/></svg>`,
		string(buildClipFanoutDAGSVG(12, 10, false)),
		`<svg viewBox="0 0 40 40"><defs><symbol id="ss" viewBox="0 0 10 10" preserveAspectRatio="xMidYMid slice"><rect width="10" height="10"/></symbol></defs><svg x="4" y="4" width="16" height="8" viewBox="0 0 10 10" preserveAspectRatio="xMidYMid slice"><rect width="10" height="10"/></svg><use href="#ss" x="20" y="4" width="8" height="16"/><svg x="4" y="20" width="8" height="8" overflow="visible"><rect x="-2" y="-2" width="12" height="12"/></svg></svg>`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		v, err := Parse(data)
		if err != nil || v == nil {
			return
		}
		_ = v.RasterizeTemplate(24, 24, false)
		_ = v.RasterizeTemplate(24, 24, true)
		if rgba := v.RasterizeRGBA(24, 24, false, scene.Color{R: 0.2, G: 0.4, B: 0.8, A: 0.9}); rgba != nil {
			for i := 0; i+3 < len(rgba.Pix); i += 4 {
				a := rgba.Pix[i+3]
				if rgba.Pix[i] > a || rgba.Pix[i+1] > a || rgba.Pix[i+2] > a {
					t.Fatalf("non-premultiplied RGBA pixel at byte %d: %v", i, rgba.Pix[i:i+4])
				}
			}
		}
	})
}

func FuzzRasterizeSVG(f *testing.F) {
	f.Add([]byte(`<svg viewBox="0 0 24 24"><path d="M2 2h20v20H2z" stroke="black" stroke-width="2" stroke-dasharray="3 1"/></svg>`), uint16(32), uint16(32), false)
	f.Add([]byte(`<svg viewBox="0 0 100 100"><circle cx="50" cy="50" r="40" fill="red" opacity="0.5"/></svg>`), uint16(96), uint16(64), true)
	f.Add([]byte(`<svg viewBox="0 0 40 40"><defs><clipPath id="obb" clipPathUnits="objectBoundingBox"><rect x="25%" y="25%" width="50%" height="50%"/></clipPath><clipPath id="p"><rect x="0" y="0" width="30" height="30"/></clipPath><clipPath id="c" transform="translate(4,4)" clip-path="url(#p)"><g clip-path="url(#obb)"><use href="#u" opacity="0" clip-path="url(#obb)"/></g></clipPath><symbol id="u" viewBox="0 0 10 20"><rect x="10%" y="10%" width="80%" height="80%"/></symbol></defs><rect width="40" height="40" fill="black" clip-path="url(#c)" style="/*x*/ opacity: inherit; width: bogus"/></svg>`), uint16(40), uint16(40), false)
	f.Add(buildClipFanoutDAGSVG(12, 10, false), uint16(24), uint16(24), false)
	f.Add([]byte(`<svg viewBox="0 0 40 40"><defs><symbol id="s" viewBox="0 0 10 10" preserveAspectRatio="xMidYMid slice"><rect width="10" height="10"/></symbol></defs><svg x="5" y="5" width="20" height="10" viewBox="0 0 10 10" preserveAspectRatio="xMidYMid slice"><rect width="10" height="10"/></svg><use href="#s" x="5" y="20" width="10" height="20" overflow="visible"/></svg>`), uint16(40), uint16(40), true)
	f.Fuzz(func(t *testing.T, data []byte, w, h uint16, mirror bool) {
		v, err := Parse(data)
		if err != nil || v == nil {
			return
		}
		pw := int(w%256) + 1
		ph := int(h%256) + 1
		m := v.RasterizeTemplate(pw, ph, mirror)
		if m != nil && (m.Rect.Dx() != pw || m.Rect.Dy() != ph) {
			t.Fatalf("mask size mismatch: %v vs %dx%d", m.Rect, pw, ph)
		}
		rgba := v.RasterizeRGBA(pw, ph, mirror, scene.Color{R: 0.1, G: 0.5, B: 0.9, A: 0.75})
		if rgba != nil {
			if rgba.Rect.Dx() != pw || rgba.Rect.Dy() != ph {
				t.Fatalf("rgba size mismatch: %v vs %dx%d", rgba.Rect, pw, ph)
			}
			for i := 0; i+3 < len(rgba.Pix); i += 4 {
				a := rgba.Pix[i+3]
				if rgba.Pix[i] > a || rgba.Pix[i+1] > a || rgba.Pix[i+2] > a {
					t.Fatalf("non-premultiplied RGBA pixel at byte %d: %v", i, rgba.Pix[i:i+4])
				}
			}
		}
	})
}
