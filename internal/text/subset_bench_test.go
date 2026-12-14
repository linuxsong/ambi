package text

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font/gofont/goregular"
)

// buildTestSFNT packs tabs into a valid single-face OpenType binary using
// go-text's writer. Used only by tests and benchmarks.
func buildTestSFNT(tabs map[string][]byte) []byte {
	ts := make([]ot.Table, 0, len(tabs))
	for tag, data := range tabs {
		ts = append(ts, ot.Table{Tag: ot.MustNewTag(tag), Content: data})
	}
	slices.SortFunc(ts, func(a, b ot.Table) int {
		if a.Tag < b.Tag {
			return -1
		}
		if a.Tag > b.Tag {
			return 1
		}
		return 0
	})
	return ot.WriteOpentype(ts, ot.TrueType)
}

// buildSyntheticMultiLigatureMorx constructs a valid morx v2 table with
// nSubtables ligature subtables, each holding ligsPerSub ligature GIDs.
// Without pre-parse subtable slicing, go-text's ParseMorxSubtableLigature reads
// each subtable's ligature array to the end of the entire morx table.
func buildSyntheticMultiLigatureMorx(nSubtables, ligsPerSub int) []byte {
	be := binary.BigEndian
	subDataLen := 64 + 2*ligsPerSub
	subLen := 12 + subDataLen
	chainLen := 16 + nSubtables*subLen
	out := make([]byte, 8+chainLen)

	// morx header: version 2, unused 0, nChains 1
	be.PutUint16(out[0:], 2)
	be.PutUint16(out[2:], 0)
	be.PutUint32(out[4:], 1)

	// MorxChain header: defaultFlags 1, chainLength, nFeatures 0, nSubtables
	be.PutUint32(out[8:], 1)
	be.PutUint32(out[12:], uint32(chainLen))
	be.PutUint32(out[16:], 0)
	be.PutUint32(out[20:], uint32(nSubtables))

	off := 24
	for s := range nSubtables {
		sub := out[off : off+subLen]
		// MorxChainSubtable header (12 B)
		be.PutUint32(sub[0:], uint32(subLen))
		sub[4] = 0 // coverage
		sub[7] = 2 // version = MorxSubtableVersionLigature
		be.PutUint32(sub[8:], 1)

		d := sub[12:]
		// AATStateTableExt header (16 B)
		be.PutUint32(d[0:], 4)   // nClasses = 4
		be.PutUint32(d[4:], 28)  // classTableOffset
		be.PutUint32(d[8:], 40)  // stateArrayOffset
		be.PutUint32(d[12:], 48) // entryTableOffset
		// Ligature subtable offsets (12 B)
		be.PutUint32(d[16:], 56) // ligActionOffset
		be.PutUint32(d[20:], 60) // componentOffset
		be.PutUint32(d[24:], 64) // ligatureOffset
		// Class table: Format 8 AATLookup (offset 28..38)
		be.PutUint16(d[28:], 8) // format = 8
		be.PutUint16(d[30:], 0) // firstGlyph = 0
		be.PutUint16(d[32:], 2) // glyphCount = 2
		// State array: 1 state * 4 classes (offset 40..48, all zero -> entry 0)
		// Entry table: 1 entry * 6 B (offset 48..54, all zero)
		// LigActions: 1 uint32 with MLActionLast (offset 56..60)
		be.PutUint32(d[56:], 1<<31)
		// Components: 2 uint16 zeros (offset 60..64)
		// Ligatures: ligsPerSub uint16 GIDs (offset 64..)
		for i := range ligsPerSub {
			be.PutUint16(d[64+2*i:], uint16((s+i)%16+1))
		}
		off += subLen
	}
	return out
}

func buildTTFWithMorx(tb testing.TB, morx []byte) []byte {
	tb.Helper()
	ld, err := ot.NewLoader(bytes.NewReader(goregular.TTF))
	if err != nil {
		tb.Fatal(err)
	}
	tabs := make(map[string][]byte, len(ld.Tables())+1)
	for _, tag := range ld.Tables() {
		tabs[tag.String()], err = ld.RawTable(tag)
		if err != nil {
			tb.Fatal(err)
		}
	}
	tabs["morx"] = morx
	return buildTestSFNT(tabs)
}

func BenchmarkParseFontColdBytes(b *testing.B) {
	b.Run("GoRegular", func(b *testing.B) {
		rec := &faceRec{path: "bench:goregular", data: goregular.TTF}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			ft, err := parseFont(rec)
			if err != nil || ft == nil {
				b.Fatalf("parseFont(GoRegular): %v", err)
			}
		}
	})

	b.Run("Arabic", func(b *testing.B) {
		rec := &faceRec{path: "bench:arabic", data: arabicTTF}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			ft, err := parseFont(rec)
			if err != nil || ft == nil {
				b.Fatalf("parseFont(Arabic): %v", err)
			}
		}
	})

	b.Run("MultiLigatureMorx", func(b *testing.B) {
		morx := buildSyntheticMultiLigatureMorx(12, 2048)
		ttf := buildTTFWithMorx(b, morx)
		rec := &faceRec{path: "bench:morx-multi", data: ttf}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			ft, err := parseFont(rec)
			if err != nil || ft == nil || len(ft.Morx) != 1 || len(ft.Morx[0].Subtables) != 12 {
				b.Fatalf("parseFont(MultiLigatureMorx): ft=%v err=%v", ft != nil, err)
			}
		}
	})

	b.Run("DiskCOLRv0", func(b *testing.B) {
		face, err := font.ParseTTF(bytes.NewReader(goregular.TTF))
		if err != nil {
			b.Fatal(err)
		}
		a, _ := face.NominalGlyph('i')
		g2, _ := face.NominalGlyph('W')
		colr, cpal := testColorTables(1, uint16(a), uint16(g2))
		ld, err := ot.NewLoader(bytes.NewReader(goregular.TTF))
		if err != nil {
			b.Fatal(err)
		}
		tabs := map[string][]byte{"COLR": colr, "CPAL": cpal}
		for _, tag := range ld.Tables() {
			tabs[tag.String()], err = ld.RawTable(tag)
			if err != nil {
				b.Fatal(err)
			}
		}
		path := filepath.Join(b.TempDir(), "colrv0.ttf")
		if err := os.WriteFile(path, buildTestSFNT(tabs), 0o644); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			rec := &faceRec{path: path, color: ColorLayers}
			ft, err := parseFont(rec)
			if err != nil || ft == nil || rec.colr == nil || ft.COLR != nil {
				b.Fatalf("parseFont(DiskCOLRv0): ft=%v colr=%v err=%v", ft != nil, rec.colr != nil, err)
			}
		}
	})
}
