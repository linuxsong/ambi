package text

import (
	"encoding/binary"
	"strings"
	"testing"
)

// Exercise HarfBuzz clusters spanning ordinary UAX #14 opportunities,
// including a ligature ending with a space that must not be trimmed.
func TestWrapLigatureAcrossSpace(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 16}
	g := fs.Layout("A BC", st, LayoutOptions{}).Lines[0].Glyphs
	tabs := goRegularTablesMap(t)
	st.Family = "Ligatures"
	tabs["name"] = buildNameTable(st.Family, st.Family, "Regular")
	var gsub []byte
	for _, u := range []uint16{
		1, 0, 10, 30, 44, // GSUB header
		1, 0x4446, 0x4c54, 8, 4, 0, 0, 0xffff, 1, 0, // DFLT script
		1, 0x6c69, 0x6761, 8, 0, 1, 0, // liga
		1, 4, 4, 0, 1, 8, // one ligature lookup
		1, 8, 1, 14, 1, 1, uint16(g[0].ID), // coverage A
		2, 6, 14, // two ligatures
		uint16(g[3].ID), 3, uint16(g[1].ID), uint16(g[2].ID), // "A B" -> C
		uint16(g[3].ID), 2, uint16(g[1].ID), // "A " -> C
	} {
		gsub = binary.BigEndian.AppendUint16(gsub, u)
	}
	tabs["GSUB"] = gsub
	if _, err := fs.RegisterFont(buildTestSFNT(tabs)); err != nil {
		t.Fatal(err)
	}
	const s = "A BWW"
	for _, split := range []bool{false, true} {
		b := checkBlocks(t, fs, s, nil, st, LayoutOptions{MaxWidth: 1, BreakWords: split})
		p, _, _ := b.Paragraph(0)
		l := p.Lines[0]
		end := len(s)
		if split {
			end = len("A B")
		}
		if l.End != end || l.Glyphs[0].ID != g[3].ID {
			t.Errorf("split=%t: first line %+v, want ligature and end %d", split, l, end)
		}
	}
	p := fs.Layout("A \nmore", st, LayoutOptions{Wrap: true, MaxLines: 1, Ellipsis: true})
	if l := p.Lines[0]; !ellipsized(&l) || l.End != len("A ") || l.Glyphs[0].ID != g[3].ID {
		t.Errorf("trimmed inside a ligature: %+v", l)
	}
}

func TestWrapLinearScan(t *testing.T) {
	fs := newBidiFS(t)
	st := Style{Size: 16}.normalize()
	ell := fs.shape(ellipsisText, nil, st)
	for _, n := range []int{10000, 20000, 50000} {
		for _, tc := range []struct{ name, text string }{
			{"word", strings.Repeat("W", n)},
			{"rtl", strings.Repeat("ש", n)},
			{"url", "https://example.org/" + strings.Repeat("x", n)},
			{"spaces", strings.Repeat("W", n/2) + strings.Repeat(" ", n/2)},
			{"tabs", "W" + strings.Repeat("\t", n)},
		} {
			sh := fs.shape(tc.text, nil, st)
			if tc.name == "rtl" && !sh.reorders(0) {
				t.Fatal("RTL fixture does not exercise overhang measurement")
			}
			var visits int
			lines, more := sh.scanLines(24, true, true, 0, &visits)
			// Each rune may be measured in a whole-word attempt, in
			// a forced split, and as the first cluster of the next line.
			total := len(sh.runes)
			if visits < total || visits > 3*total || more || lines[len(lines)-1].b != total {
				t.Fatalf("%s n=%d: %d visits, %d lines, more=%t", tc.name, n, visits, len(lines), more)
			}
			if tc.name == "tabs" {
				if len(lines) != 1 || lines[0].w != 1 {
					t.Fatalf("n=%d: tabs did not hang", n)
				}
			} else if len(lines) < n/10 {
				t.Fatalf("%s n=%d: only %d lines", tc.name, n, len(lines))
			}
			if tc.name == "spaces" {
				cut, ok := sh.ellipsisCut(0, total, ell, 0)
				if !ok || cut != n/2 || lines[len(lines)-1].w != n/2 {
					t.Fatalf("n=%d: trailing spaces did not hang or trim before an ellipsis", n)
				}
			}
			t.Logf("%s n=%d: %d visits, %d lines", tc.name, n, visits, len(lines))
		}
	}
}
