package text

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/scene"
)

func goRegularTablesMap(t *testing.T) map[string][]byte {
	t.Helper()
	ld, err := ot.NewLoader(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	tabs := make(map[string][]byte, len(ld.Tables()))
	for _, tag := range ld.Tables() {
		raw, err := ld.RawTable(tag)
		if err != nil {
			t.Fatal(err)
		}
		tabs[tag.String()] = raw
	}
	return tabs
}

// buildTestTrakTable creates a minimal valid AAT 'trak' table with one horizontal
// track entry so tests can verify STAT-gated trak retention/dropping without
// depending on macOS system fonts.
func buildTestTrakTable() []byte {
	be := binary.BigEndian
	// Header (12 B): version 0x00010000, format 0, horizOffset 12, vertOffset 0, reserved 0
	// TrackData (8 B at 12): nTracks 1, nSizes 1, sizeTableOffset 28
	// TrackTableEntry (8 B at 20): track 0, nameIndex 256, offset 32
	// SizeTable (4 B at 28): 12.0 Fixed (0x000C0000)
	// Per-size values (2 B at 32): +20 units (plus 2 B pad)
	b := make([]byte, 36)
	be.PutUint32(b[0:4], 0x00010000)
	be.PutUint16(b[4:6], 0)
	be.PutUint16(b[6:8], 12)
	be.PutUint16(b[8:10], 0)
	be.PutUint16(b[10:12], 0)
	be.PutUint16(b[12:14], 1)
	be.PutUint16(b[14:16], 1)
	be.PutUint32(b[16:20], 28)
	be.PutUint32(b[20:24], 0)
	be.PutUint16(b[24:26], 256)
	be.PutUint16(b[26:28], 32)
	be.PutUint32(b[28:32], 12<<16)
	be.PutUint16(b[32:34], 20)
	return b
}

// buildTestSTATTable creates a minimal valid OpenType STAT v1.0 header.
func buildTestSTATTable() []byte {
	be := binary.BigEndian
	b := make([]byte, 20)
	be.PutUint16(b[0:2], 1)  // majorVersion
	be.PutUint16(b[2:4], 0)  // minorVersion
	be.PutUint16(b[4:6], 8)  // designAxisSize
	be.PutUint16(b[6:8], 0)  // designAxisCount
	be.PutUint32(b[8:12], 0) // designAxesOffset
	be.PutUint16(b[12:14], 0)
	be.PutUint32(b[14:18], 0)
	return b
}

// buildSyntheticSFNTWithTableCount builds a valid OpenType binary containing
// all Go Regular tables plus synthetic filler tables ('X000'..) to reach
// exactCount tables. If duplicateFirst is true, an extra duplicate record of
// an existing tag is prepended/appended in unsorted order to exercise dedup.
func buildSyntheticSFNTWithTableCount(t *testing.T, exactCount int, unsortedWithDup bool) ([]byte, map[ot.Tag][]byte) {
	t.Helper()
	base := goRegularTablesMap(t)
	if exactCount < len(base) {
		t.Fatalf("exactCount %d < base table count %d", exactCount, len(base))
	}
	want := make(map[ot.Tag][]byte, exactCount)
	var list []ot.Table
	for k, v := range base {
		tag := ot.MustNewTag(k)
		want[tag] = v
		list = append(list, ot.Table{Tag: tag, Content: v})
	}
	for i := 0; len(list) < exactCount; i++ {
		name := fmt.Sprintf("X%03d", i)
		tag := ot.MustNewTag(name)
		payload := []byte(fmt.Sprintf("payload-%03d!", i))
		want[tag] = payload
		list = append(list, ot.Table{Tag: tag, Content: payload})
	}
	slices.SortFunc(list, func(a, b ot.Table) int {
		if a.Tag < b.Tag {
			return -1
		}
		if a.Tag > b.Tag {
			return 1
		}
		return 0
	})
	if !unsortedWithDup {
		return ot.WriteOpentype(list, ot.TrueType), want
	}

	// Build an intentionally unsorted directory with a duplicate tag whose
	// second copy holds bogus data; first-entry-wins must keep want[tag].
	slices.Reverse(list)
	dupTag := list[0].Tag
	list = append(list, ot.Table{Tag: dupTag, Content: []byte("SHADOWED-DUPLICATE")})
	be := binary.BigEndian
	hdrLen := 12 + 16*len(list)
	off := hdrLen
	for _, tb := range list {
		off += (len(tb.Content) + 3) &^ 3
	}
	out := make([]byte, off)
	be.PutUint32(out[0:4], uint32(ot.TrueType))
	be.PutUint16(out[4:6], uint16(len(list)))
	pos := hdrLen
	for i, tb := range list {
		rec := out[12+16*i:]
		be.PutUint32(rec[0:4], uint32(tb.Tag))
		be.PutUint32(rec[8:12], uint32(pos))
		be.PutUint32(rec[12:16], uint32(len(tb.Content)))
		copy(out[pos:], tb.Content)
		pos += (len(tb.Content) + 3) &^ 3
	}
	return out, want
}

// buildTestWOFF packs tabs into a valid WOFF 1.0 binary with zlib-compressed
// tables so parseNonSFNT is directly exercised.
func buildTestWOFF(t *testing.T, tabs map[string][]byte) []byte {
	t.Helper()
	type entry struct {
		tag  ot.Tag
		orig []byte
		comp []byte
	}
	entries := make([]entry, 0, len(tabs))
	for k, v := range tabs {
		var buf bytes.Buffer
		zw := zlib.NewWriter(&buf)
		if _, err := zw.Write(v); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		comp := buf.Bytes()
		if len(comp) >= len(v) {
			comp = v
		}
		entries = append(entries, entry{tag: ot.MustNewTag(k), orig: v, comp: comp})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		if a.tag < b.tag {
			return -1
		}
		if a.tag > b.tag {
			return 1
		}
		return 0
	})

	const woffHdrSize = 44
	const woffEntrySize = 20
	dataOff := woffHdrSize + len(entries)*woffEntrySize
	totalSfnt := 12 + 16*len(entries)
	totalWoff := dataOff
	for _, e := range entries {
		totalSfnt += (len(e.orig) + 3) &^ 3
		totalWoff += (len(e.comp) + 3) &^ 3
	}

	out := make([]byte, totalWoff)
	be := binary.BigEndian
	copy(out[0:4], "wOFF")
	be.PutUint32(out[4:8], uint32(ot.TrueType))
	be.PutUint32(out[8:12], uint32(totalWoff))
	be.PutUint16(out[12:14], uint16(len(entries)))
	be.PutUint16(out[14:16], 0)
	be.PutUint32(out[16:20], uint32(totalSfnt))

	pos := dataOff
	for i, e := range entries {
		rec := out[woffHdrSize+i*woffEntrySize:]
		be.PutUint32(rec[0:4], uint32(e.tag))
		be.PutUint32(rec[4:8], uint32(pos))
		be.PutUint32(rec[8:12], uint32(len(e.comp)))
		be.PutUint32(rec[12:16], uint32(len(e.orig)))
		be.PutUint32(rec[16:20], 0)
		copy(out[pos:], e.comp)
		pos += (len(e.comp) + 3) &^ 3
	}
	return out
}

// buildSyntheticNonContextualSubtable builds a minimal valid morx NonContextual
// subtable (type 4) using a Format 8 AATLookup.
func buildSyntheticNonContextualSubtable(firstGlyph uint16, mapped []uint16) []byte {
	be := binary.BigEndian
	lookupLen := 6 + 2*len(mapped)
	subLen := (12 + lookupLen + 3) &^ 3
	b := make([]byte, subLen)
	be.PutUint32(b[0:4], uint32(subLen))
	b[4] = 0 // coverage
	b[7] = 4 // MorxSubtableVersionNonContextual
	be.PutUint32(b[8:12], 1)
	be.PutUint16(b[12:14], 8) // format 8
	be.PutUint16(b[14:16], firstGlyph)
	be.PutUint16(b[16:18], uint16(len(mapped)))
	for i, v := range mapped {
		be.PutUint16(b[18+2*i:], v)
	}
	return b
}

// buildSyntheticLigatureSubtable builds one valid morx Ligature subtable (type 2).
func buildSyntheticLigatureSubtable(ligs []uint16) []byte {
	be := binary.BigEndian
	subDataLen := 64 + 2*len(ligs)
	subLen := (12 + subDataLen + 3) &^ 3
	b := make([]byte, subLen)
	be.PutUint32(b[0:4], uint32(subLen))
	b[4] = 0
	b[7] = 2 // MorxSubtableVersionLigature
	be.PutUint32(b[8:12], 1)

	d := b[12:]
	be.PutUint32(d[0:4], 4)   // nClasses = 4
	be.PutUint32(d[4:8], 28)  // classTableOffset
	be.PutUint32(d[8:12], 40) // stateArrayOffset
	be.PutUint32(d[12:16], 48)
	be.PutUint32(d[16:20], 56) // ligActionOffset
	be.PutUint32(d[20:24], 60) // componentOffset
	be.PutUint32(d[24:28], 64) // ligatureOffset
	be.PutUint16(d[28:30], 8)  // format 8
	be.PutUint16(d[30:32], 0)
	be.PutUint16(d[32:34], 2)
	be.PutUint32(d[56:60], 1<<31) // MLActionLast
	for i, g := range ligs {
		be.PutUint16(d[64+2*i:], g)
	}
	return b
}

// buildSyntheticMorxChains packs multiple chains (with optional features and
// arbitrary subtables, including 0-subtable chains) into a valid morx v2 table.
func buildSyntheticMorxChains(chains []struct {
	flags    uint32
	features [][4]uint32 // {type, setting, enable, disable}
	subs     [][]byte
}) []byte {
	be := binary.BigEndian
	var out []byte
	out = be.AppendUint16(out, 2)
	out = be.AppendUint16(out, 0)
	out = be.AppendUint32(out, uint32(len(chains)))

	for _, ch := range chains {
		featLen := 12 * len(ch.features)
		subsLen := 0
		for _, s := range ch.subs {
			subsLen += len(s)
		}
		chainLen := 16 + featLen + subsLen
		hdr := make([]byte, 16+featLen)
		be.PutUint32(hdr[0:4], ch.flags)
		be.PutUint32(hdr[4:8], uint32(chainLen))
		be.PutUint32(hdr[8:12], uint32(len(ch.features)))
		be.PutUint32(hdr[12:16], uint32(len(ch.subs)))
		for i, f := range ch.features {
			p := hdr[16+12*i:]
			be.PutUint16(p[0:2], uint16(f[0]))
			be.PutUint16(p[2:4], uint16(f[1]))
			be.PutUint32(p[4:8], f[2])
			be.PutUint32(p[8:12], f[3])
		}
		out = append(out, hdr...)
		for _, s := range ch.subs {
			out = append(out, s...)
		}
	}
	return out
}

// TestShapingResourceInlineCapAndHeapSpill exercises shapingResource at exact
// inlineTableCap (fast inline path), inlineTableCap+1 (heap spill slow path),
// larger sizes, and repeated reuse across init calls (AGENTS.md inline-cap rule).
func TestShapingResourceInlineCapAndHeapSpill(t *testing.T) {
	var reusable shapingResource
	cases := []struct {
		name         string
		count        int
		expectInline bool
	}{
		{"exact-inline-cap", inlineTableCap, true},
		{"cap-plus-1-spill", inlineTableCap + 1, false},
		{"larger-spill", inlineTableCap + 17, false},
		{"reuse-back-to-inline", inlineTableCap, true},
		{"reuse-spill-again", inlineTableCap + 1, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, want := buildSyntheticSFNTWithTableCount(t, tc.count, false)
			reusable.init(ot.TrueType)
			for tag, payload := range want {
				reusable.addData(tag, payload)
			}
			if err := reusable.finalize(); err != nil {
				t.Fatalf("finalize(%d tables): %v", tc.count, err)
			}
			if len(reusable.entries) != tc.count {
				t.Fatalf("len(entries) = %d, want %d", len(reusable.entries), tc.count)
			}
			entriesInline := &reusable.entries[0] == &reusable.inlineEnt[0]
			hdrInline := &reusable.hdr[0] == &reusable.hdrBuf[0]
			if entriesInline != tc.expectInline || hdrInline != tc.expectInline {
				t.Fatalf("inline state mismatch for count=%d: entriesInline=%v hdrInline=%v, want %v",
					tc.count, entriesInline, hdrInline, tc.expectInline)
			}

			ld, err := ot.NewLoader(&reusable)
			if err != nil {
				t.Fatalf("ot.NewLoader: %v", err)
			}
			if got := len(ld.Tables()); got != tc.count {
				t.Fatalf("ld.Tables() len = %d, want %d", got, tc.count)
			}
			for tag, expected := range want {
				got, err := ld.RawTable(tag)
				if err != nil {
					t.Fatalf("RawTable(%s): %v", tag, err)
				}
				if !bytes.Equal(got, expected) {
					t.Fatalf("RawTable(%s) content mismatch", tag)
				}
				if cap(got) != len(got) {
					t.Fatalf("RawTable(%s) violated ResourceSlicer cap==len: len=%d cap=%d", tag, len(got), cap(got))
				}
			}
			ft, err := font.NewFont(ld)
			if err != nil || ft == nil {
				t.Fatalf("font.NewFont failed for count=%d: %v", tc.count, err)
			}
			if _, ok := ft.Cmap.Lookup('A'); !ok {
				t.Fatalf("parsed font missing glyph 'A'")
			}
		})
	}
}

// TestReadSFNTDirInlineCapAndHeapSpill tests sfntDir.read (ReaderAt),
// sfntDir.readBytes (in-memory slice), and readTableDir at inlineTableCap and
// inlineTableCap+1 with sorted, unsorted+duplicate, TTC, and error inputs.
func TestReadSFNTDirInlineCapAndHeapSpill(t *testing.T) {
	for _, tc := range []struct {
		name            string
		count           int
		unsortedWithDup bool
		expectInline    bool
	}{
		{"inline-cap-sorted", inlineTableCap, false, true},
		{"inline-cap-unsorted-dup", inlineTableCap, true, false}, // 33 raw records (1 dup) spills recs
		{"inline-cap-minus1-unsorted-dup", inlineTableCap - 1, true, true},
		{"cap-plus-1-sorted", inlineTableCap + 1, false, false},
		{"cap-plus-1-unsorted-dup", inlineTableCap + 1, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sfntBytes, want := buildSyntheticSFNTWithTableCount(t, tc.count, tc.unsortedWithDup)
			verify := func(label string, dir *sfntDir) {
				t.Helper()
				if len(dir.entries) != tc.count {
					t.Fatalf("%s: entries=%d want %d", label, len(dir.entries), tc.count)
				}
				isInline := &dir.entries[0] == &dir.inlineEnt[0]
				if isInline != tc.expectInline {
					t.Fatalf("%s: inline=%v want %v", label, isInline, tc.expectInline)
				}
				for _, e := range dir.entries {
					exp, ok := want[e.tag]
					if !ok {
						t.Fatalf("%s: unexpected tag %s", label, e.tag)
					}
					if int(e.length) != len(exp) {
						t.Fatalf("%s: tag %s length=%d want %d", label, e.tag, e.length, len(exp))
					}
					got := sfntBytes[e.offset : e.offset+e.length]
					if !bytes.Equal(got, exp) {
						t.Fatalf("%s: tag %s content mismatch (duplicate not first-wins?)", label, e.tag)
					}
				}
			}

			var dMem sfntDir
			if err := dMem.readBytes(sfntBytes, 0, true); err != nil {
				t.Fatalf("readBytes: %v", err)
			}
			verify("readBytes", &dMem)

			var dFile sfntDir
			if err := dFile.read(bytes.NewReader(sfntBytes), 0, true); err != nil {
				t.Fatalf("read: %v", err)
			}
			verify("read", &dFile)

			m, err := readTableDir(bytes.NewReader(sfntBytes), -1)
			if err != nil {
				t.Fatalf("readTableDir: %v", err)
			}
			if len(m) != tc.count {
				t.Fatalf("readTableDir len=%d want %d", len(m), tc.count)
			}
		})
	}

	// TTC multi-face with cap+1 face at index 1.
	face0, _ := buildSyntheticSFNTWithTableCount(t, inlineTableCap, false)
	face1, want1 := buildSyntheticSFNTWithTableCount(t, inlineTableCap+1, false)
	ttc := buildTestTTC(t, face0, face1)

	for _, strict := range []bool{true, false} {
		var d1, d2 sfntDir
		if err := d1.readBytes(ttc, 1, strict); err != nil {
			t.Fatalf("TTC readBytes(1, %v): %v", strict, err)
		}
		if err := d2.read(bytes.NewReader(ttc), 1, strict); err != nil {
			t.Fatalf("TTC read(1, %v): %v", strict, err)
		}
		if len(d1.entries) != len(want1) || len(d2.entries) != len(want1) {
			t.Fatalf("TTC face 1 entries (%d, %d) != %d", len(d1.entries), len(d2.entries), len(want1))
		}
	}

	// Non-strict index < 0 picks face 0 on TTC; strict index < 0 fails.
	var dNeg sfntDir
	if err := dNeg.readBytes(ttc, -1, false); err != nil || len(dNeg.entries) != inlineTableCap {
		t.Fatalf("TTC non-strict -1 readBytes: err=%v len=%d", err, len(dNeg.entries))
	}
	if err := dNeg.read(bytes.NewReader(ttc), -1, false); err != nil || len(dNeg.entries) != inlineTableCap {
		t.Fatalf("TTC non-strict -1 read: err=%v len=%d", err, len(dNeg.entries))
	}
	if err := dNeg.readBytes(ttc, -1, true); err == nil {
		t.Fatal("TTC strict -1 readBytes expected error")
	}
	if err := dNeg.read(bytes.NewReader(ttc), -1, true); err == nil {
		t.Fatal("TTC strict -1 read expected error")
	}

	// Error and container-detection cases for both readBytes and read.
	emptyTTC := []byte{'t', 't', 'c', 'f', 0, 1, 0, 0, 0, 0, 0, 0}
	truncTTC := []byte{'t', 't', 'c', 'f', 0, 1, 0, 0, 0, 0, 0, 1}
	badOffTTC := []byte{'t', 't', 'c', 'f', 0, 1, 0, 0, 0, 0, 0, 1, 0, 0, 0x10, 0}
	woffHdr := make([]byte, 12)
	copy(woffHdr[0:4], "wOFF")
	dfontHdr := make([]byte, 12)
	binary.BigEndian.PutUint32(dfontHdr[0:4], 0x00000100)
	badMagic := []byte("BAD!01234567")
	truncRecs := []byte{0, 1, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 1, 2, 3}

	for _, tc := range []struct {
		name    string
		data    []byte
		idx     int
		strict  bool
		wantErr error
	}{
		{"too-short", []byte("short"), 0, true, nil},
		{"empty-ttc", emptyTTC, 0, true, nil},
		{"trunc-ttc-off", truncTTC, 0, true, nil},
		{"bad-ttc-off", badOffTTC, 0, true, nil},
		{"ttc-oob", ttc, 2, true, nil},
		{"single-strict-oob", face0, 1, true, nil},
		{"bad-magic", badMagic, 0, true, nil},
		{"trunc-recs", truncRecs, 0, true, nil},
		{"woff-nonsfnt", woffHdr, 0, true, errNonSFNT},
		{"dfont-nonsfnt", dfontHdr, 0, true, errNonSFNT},
	} {
		var d1, d2 sfntDir
		e1 := d1.readBytes(tc.data, tc.idx, tc.strict)
		e2 := d2.read(bytes.NewReader(tc.data), tc.idx, tc.strict)
		if e1 == nil || e2 == nil {
			t.Errorf("%s: expected errors from both readBytes(%v) and read(%v)", tc.name, e1, e2)
		}
		if tc.wantErr != nil && (!errors.Is(e1, tc.wantErr) || !errors.Is(e2, tc.wantErr)) {
			t.Errorf("%s: got (%v, %v), want %v", tc.name, e1, e2, tc.wantErr)
		}
	}
}

// TestShapingResourceIOContract verifies Read, ReadAt, Seek, Slice, caching,
// padding, deduplication, and error branches across all backing stores.
func TestShapingResourceIOContract(t *testing.T) {
	t.Run("zero-tables-and-dedup-and-zero-len", func(t *testing.T) {
		var empty shapingResource
		empty.init(ot.TrueType)
		empty.addData(tagHead, nil)          // zero-length skipped
		empty.addBacking(tagMaxp, 0, 0, nil) // zero-length skipped
		if err := empty.finalize(); err != nil {
			t.Fatalf("finalize empty: %v", err)
		}
		if empty.hdrLen != 12 || empty.total != 12 {
			t.Fatalf("empty hdrLen=%d total=%d, want 12", empty.hdrLen, empty.total)
		}

		// Duplicate tags: first entry wins even when inserted unsorted.
		var dup shapingResource
		dup.init(ot.OpenType)
		dup.addData(ot.MustNewTag("ZZZZ"), []byte("z1234"))
		dup.addData(ot.MustNewTag("AAAA"), []byte("first"))
		dup.addData(ot.MustNewTag("AAAA"), []byte("second"))
		if err := dup.finalize(); err != nil {
			t.Fatal(err)
		}
		if len(dup.entries) != 2 {
			t.Fatalf("dedup entries=%d, want 2", len(dup.entries))
		}
		if got := dup.cached(ot.MustNewTag("AAAA")); string(got) != "first" {
			t.Fatalf("first-entry-wins broken: got %q", got)
		}
		if got := dup.cached(ot.MustNewTag("NOPE")); got != nil {
			t.Fatalf("cached missing tag = %v, want nil", got)
		}

		// Verify Read, ReadAt, Seek, and Slice across header, table, padding, and table 2.
		full := make([]byte, dup.total)
		if n, err := dup.ReadAt(full, 0); err != nil || n != len(full) {
			t.Fatalf("ReadAt full: n=%d err=%v", n, err)
		}
		// Header slice + sub-table slice + cross-region slice (header + table + padding + table).
		hs, err := dup.Slice(0, 12)
		if err != nil || !bytes.Equal(hs, full[:12]) || cap(hs) != len(hs) {
			t.Fatalf("Slice header: err=%v len=%d cap=%d", err, len(hs), cap(hs))
		}
		sub, err := dup.Slice(int64(dup.entries[0].vOffset)+1, int64(dup.entries[0].vOffset)+4)
		if err != nil || string(sub) != "irs" || cap(sub) != len(sub) {
			t.Fatalf("Slice sub-table: got %q err=%v cap=%d", sub, err, cap(sub))
		}
		cross, err := dup.Slice(4, dup.total-1)
		if err != nil || !bytes.Equal(cross, full[4:dup.total-1]) || cap(cross) != len(cross) {
			t.Fatalf("Slice cross-region: err=%v len=%d cap=%d", err, len(cross), cap(cross))
		}
		// Alignment padding bytes between table 0 (len 5 -> padded to 8) and table 1 must be zero.
		padStart := int64(dup.entries[0].vOffset) + int64(dup.entries[0].length)
		for i := padStart; i < int64(dup.entries[1].vOffset); i++ {
			if full[i] != 0 {
				t.Fatalf("non-zero padding byte at %d: %d", i, full[i])
			}
		}

		// Read + Seek contract
		if pos, err := dup.Seek(0, io.SeekEnd); err != nil || pos != dup.total {
			t.Fatalf("SeekEnd: pos=%d err=%v", pos, err)
		}
		var one [1]byte
		if n, err := dup.Read(one[:]); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("Read at EOF: n=%d err=%v", n, err)
		}
		if pos, err := dup.Seek(-4, io.SeekCurrent); err != nil || pos != dup.total-4 {
			t.Fatalf("SeekCurrent: pos=%d err=%v", pos, err)
		}
		tail := make([]byte, 8)
		if n, err := dup.Read(tail); n != 4 || !errors.Is(err, io.EOF) {
			t.Fatalf("short Read at tail: n=%d err=%v", n, err)
		}
		if _, err := dup.Seek(-1, io.SeekStart); err == nil {
			t.Fatal("negative SeekStart expected error")
		}
		if _, err := dup.Seek(0, 99); err == nil {
			t.Fatal("invalid whence expected error")
		}
		if _, err := dup.ReadAt(one[:], -1); err == nil {
			t.Fatal("negative ReadAt expected error")
		}
		if n, err := dup.ReadAt(nil, 0); n != 0 || err != nil {
			t.Fatalf("empty ReadAt: n=%d err=%v", n, err)
		}
		if n, err := dup.ReadAt(one[:], dup.total); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("EOF ReadAt: n=%d err=%v", n, err)
		}
		for _, rng := range [][2]int64{{-1, 1}, {5, 4}, {0, dup.total + 1}, {dup.total, dup.total}} {
			if _, err := dup.Slice(rng[0], rng[1]); err == nil {
				t.Errorf("Slice(%d, %d) expected error", rng[0], rng[1])
			}
		}
	})

	t.Run("backing-stores-and-errors", func(t *testing.T) {
		// raw backing: valid + OOB error
		var rRaw shapingResource
		rRaw.init(ot.TrueType)
		rRaw.raw = []byte("0123456789")
		rRaw.addBacking(ot.MustNewTag("GOOD"), 2, 4, nil)
		rRaw.addBacking(ot.MustNewTag("OOB!"), 8, 5, nil)
		if err := rRaw.finalize(); err != nil {
			t.Fatal(err)
		}
		good, err := rRaw.Slice(int64(rRaw.entries[0].vOffset), int64(rRaw.entries[0].vOffset)+4)
		if err != nil || string(good) != "2345" || cap(good) != 4 {
			t.Fatalf("raw good slice: %q err=%v cap=%d", good, err, cap(good))
		}
		if _, err := rRaw.Slice(int64(rRaw.entries[1].vOffset), int64(rRaw.entries[1].vOffset)+5); err == nil {
			t.Fatal("raw OOB slice expected error")
		}

		// file backing: valid, truncated table (readAtExact returns ErrUnexpectedEOF),
		// cross-region/padding Slice over a truncated table (must NOT swallow EOF as zeros),
		// mismatched preloaded slice ignored in addBacking, and fileSize bound check.
		var rFile shapingResource
		rFile.init(ot.TrueType)
		rFile.file = bytes.NewReader([]byte("abcdef"))
		rFile.addBacking(ot.MustNewTag("FOK!"), 1, 5, []byte("wrong-len"))
		rFile.addBacking(ot.MustNewTag("FSH!"), 4, 5, nil)
		if err := rFile.finalize(); err != nil {
			t.Fatal(err)
		}
		fok, err := rFile.Slice(int64(rFile.entries[0].vOffset), int64(rFile.entries[0].vOffset)+5)
		if err != nil || string(fok) != "bcdef" || cap(fok) != 5 {
			t.Fatalf("file slice (ignoring mismatched preloaded): %q err=%v cap=%d", fok, err, cap(fok))
		}
		if _, err := rFile.Slice(int64(rFile.entries[1].vOffset), int64(rFile.entries[1].vOffset)+5); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("file short read err = %v, want io.ErrUnexpectedEOF", err)
		}
		// Cross-region Slice spanning FOK! + padding + truncated FSH! must fail with ErrUnexpectedEOF.
		if _, err := rFile.Slice(int64(rFile.entries[0].vOffset), rFile.total); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("cross-region Slice over truncated table err = %v, want io.ErrUnexpectedEOF", err)
		}
		// readAtExact directly on short read returns io.ErrUnexpectedEOF (not io.EOF).
		shortBuf := make([]byte, 10)
		if err := readAtExact(bytes.NewReader([]byte("abc")), shortBuf, 0); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("readAtExact short read err = %v, want io.ErrUnexpectedEOF", err)
		}

		// fileSize guard rejects oversized declared table lengths before make([]byte, length).
		var rBounded shapingResource
		rBounded.init(ot.TrueType)
		rBounded.file = bytes.NewReader([]byte("tiny"))
		rBounded.fileSize = 4
		rBounded.addBacking(ot.MustNewTag("HUGE"), 0, 0x7fffffff, nil)
		if err := rBounded.finalize(); err != nil {
			t.Fatal(err)
		}
		if _, err := rBounded.Slice(int64(rBounded.entries[0].vOffset), int64(rBounded.entries[0].vOffset)+0x7fffffff); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("fileSize guard err = %v, want io.ErrUnexpectedEOF", err)
		}

		// Missing backing store error
		var rNone shapingResource
		rNone.init(ot.TrueType)
		rNone.addBacking(ot.MustNewTag("NONE"), 0, 4, nil)
		if err := rNone.finalize(); err != nil {
			t.Fatal(err)
		}
		if _, err := rNone.Slice(int64(rNone.entries[0].vOffset), int64(rNone.entries[0].vOffset)+4); err == nil {
			t.Fatal("missing backing store expected error")
		}

		// Virtual offset uint32 overflow guard
		var rOver shapingResource
		rOver.init(ot.TrueType)
		rOver.addBacking(ot.MustNewTag("BIG1"), 0, math.MaxUint32-4, nil)
		rOver.addBacking(ot.MustNewTag("BIG2"), 0, 32, nil)
		if err := rOver.finalize(); !errors.Is(err, errVirtualOffsetBounds) {
			t.Fatalf("overflow finalize err = %v, want %v", err, errVirtualOffsetBounds)
		}
	})
}

// TestMorxPlanInlineCapAndHeapSpill exercises morxPlan.inspect and
// parseMorxSplit at inlineMorxChainCap / inlineMorxChainCap+1 and
// inlineMorxSubCap / inlineMorxSubCap+1, including multi-chain cross-boundary
// ligatures, mixed subtable chunk coalescing, 0-subtable chains, features,
// and malformed/truncated fallbacks.
func TestMorxPlanInlineCapAndHeapSpill(t *testing.T) {
	base := goRegularTablesMap(t)
	headRaw := base["head"]
	maxpRaw := base["maxp"]

	parseNativeMorx := func(t *testing.T, morxRaw []byte) font.Morx {
		t.Helper()
		var res shapingResource
		res.init(ot.TrueType)
		res.addData(tagCmap, minimalCmap[:])
		res.addData(tagHead, headRaw)
		res.addData(tagMaxp, maxpRaw)
		res.addData(tagMorx, morxRaw)
		if err := res.finalize(); err != nil {
			t.Fatal(err)
		}
		ld, err := ot.NewLoader(&res)
		if err != nil {
			t.Fatal(err)
		}
		ft, err := font.NewFont(ld)
		if err != nil {
			t.Fatal(err)
		}
		return ft.Morx
	}

	// 1. Multi-chain cap (4) and cap+1 (5), including a 0-subtable chain with
	// features and a cross-chain trailing ligature in chain 0 followed by chain 1.
	for _, nChains := range []int{inlineMorxChainCap, inlineMorxChainCap + 1} {
		t.Run(fmt.Sprintf("chains-%d", nChains), func(t *testing.T) {
			var chains []struct {
				flags    uint32
				features [][4]uint32
				subs     [][]byte
			}
			for ci := range nChains {
				var subs [][]byte
				switch ci {
				case 0:
					// Ligature at end of chain 0 (non-trailing in whole morx -> triggers split!)
					subs = [][]byte{
						buildSyntheticNonContextualSubtable(1, []uint16{2, 3}),
						buildSyntheticLigatureSubtable([]uint16{10, 11, 12}),
					}
				case 1:
					// Empty subtable chain preserving Flags + Features
					subs = nil
				default:
					subs = [][]byte{
						buildSyntheticLigatureSubtable([]uint16{uint16(20 + ci), uint16(30 + ci)}),
						buildSyntheticNonContextualSubtable(2, []uint16{4}),
					}
				}
				chains = append(chains, struct {
					flags    uint32
					features [][4]uint32
					subs     [][]byte
				}{
					flags:    uint32(ci + 1),
					features: [][4]uint32{{1, uint32(ci), 1, ^uint32(0)}},
					subs:     subs,
				})
			}
			raw := buildSyntheticMorxChains(chains)

			var plan morxPlan
			if !plan.inspect(raw) {
				t.Fatalf("nChains=%d expected needsSplit=true", nChains)
			}
			expectInline := nChains <= inlineMorxChainCap
			if got := &plan.chains[0] == &plan.inlineChains[0]; got != expectInline {
				t.Fatalf("nChains=%d chain inline=%v, want %v", nChains, got, expectInline)
			}

			got := parseMorxSplit(&plan, raw, headRaw, maxpRaw)
			want := parseNativeMorx(t, raw)
			if len(got) != nChains || len(want) != nChains {
				t.Fatalf("chains len got=%d want=%d (expected %d)", len(got), len(want), nChains)
			}
			for ci := range nChains {
				if got[ci].DefaultFlags != want[ci].DefaultFlags || !slices.Equal(got[ci].Features, want[ci].Features) {
					t.Fatalf("chain %d metadata mismatch: got %+v want %+v", ci, got[ci], want[ci])
				}
				if len(got[ci].Subtables) != len(want[ci].Subtables) {
					t.Fatalf("chain %d subtables=%d want %d", ci, len(got[ci].Subtables), len(want[ci].Subtables))
				}
				for si := range got[ci].Subtables {
					if gLig, ok := got[ci].Subtables[si].Data.(font.MorxLigatureSubtable); ok {
						wLig := want[ci].Subtables[si].Data.(font.MorxLigatureSubtable)
						// Split ligature slice must be exact and strictly smaller than over-read native slice.
						if len(gLig.Ligatures) >= len(wLig.Ligatures) {
							t.Fatalf("chain %d sub %d ligatures not trimmed: got=%d native=%d", ci, si, len(gLig.Ligatures), len(wLig.Ligatures))
						}
						if !slices.Equal(gLig.Ligatures, wLig.Ligatures[:len(gLig.Ligatures)]) {
							t.Fatalf("chain %d sub %d ligature prefix mismatch", ci, si)
						}
					}
				}
			}
		})
	}

	// 2. Subtable count cap (16) and cap+1 (17) exercising inlineSubs spill.
	for _, nSubs := range []int{inlineMorxSubCap, inlineMorxSubCap + 1} {
		t.Run(fmt.Sprintf("subs-%d", nSubs), func(t *testing.T) {
			subs := make([][]byte, 0, nSubs)
			for i := range nSubs {
				if i%2 == 0 {
					subs = append(subs, buildSyntheticLigatureSubtable([]uint16{uint16(i + 1), uint16(i + 2)}))
				} else {
					subs = append(subs, buildSyntheticNonContextualSubtable(1, []uint16{uint16(i + 3)}))
				}
			}
			raw := buildSyntheticMorxChains([]struct {
				flags    uint32
				features [][4]uint32
				subs     [][]byte
			}{{flags: 7, features: [][4]uint32{{2, 0, 1, 0}}, subs: subs}})

			var plan morxPlan
			if !plan.inspect(raw) {
				t.Fatalf("nSubs=%d expected needsSplit=true", nSubs)
			}
			expectInline := nSubs <= inlineMorxSubCap
			if got := &plan.subs[0] == &plan.inlineSubs[0]; got != expectInline {
				t.Fatalf("nSubs=%d subs inline=%v, want %v", nSubs, got, expectInline)
			}
			// Also test nil headRaw fallback (uses minimalHead).
			got := parseMorxSplit(&plan, raw, nil, maxpRaw)
			if len(got) != 1 || len(got[0].Subtables) != nSubs {
				t.Fatalf("nSubs=%d got %d chains / %d subs", nSubs, len(got), len(got[0].Subtables))
			}
			// Verify nil maxpRaw returns nil cleanly.
			if gotNil := parseMorxSplit(&plan, raw, headRaw, nil); gotNil != nil {
				t.Fatalf("parseMorxSplit(nil maxp) = %v, want nil", gotNil)
			}
		})
	}

	// 3. Malformed/corrupt morx tables rejected by inspect or safely truncated in parseMorxSplit.
	t.Run("malformed-and-corrupt", func(t *testing.T) {
		var plan morxPlan
		be := binary.BigEndian
		// Version < 2, nChains == 0, bogus huge nChains
		for _, bad := range [][]byte{
			{0, 1, 0, 0, 0, 0, 0, 1},
			{0, 2, 0, 0, 0, 0, 0, 0},
			{0, 2, 0, 0, 0x7f, 0, 0, 0},
		} {
			if plan.inspect(bad) {
				t.Errorf("bad morx %x unexpectedly accepted", bad)
			}
		}

		// Multi-chain with non-contiguous padding gap between chains (p != chainEnd)
		sub := buildSyntheticLigatureSubtable([]uint16{1, 2})
		gapRaw := buildSyntheticMorxChains([]struct {
			flags    uint32
			features [][4]uint32
			subs     [][]byte
		}{
			{flags: 1, subs: [][]byte{sub}},
			{flags: 2, subs: [][]byte{sub}},
		})
		// Inflate chain 0 length by 4 bytes without matching subtable bytes
		extra := make([]byte, len(gapRaw)+4)
		chain0End := 8 + 16 + len(sub)
		copy(extra[:chain0End], gapRaw[:chain0End])
		copy(extra[chain0End+4:], gapRaw[chain0End:])
		be.PutUint32(extra[12:16], uint32(16+len(sub)+4))
		if plan.inspect(extra) {
			t.Fatal("non-contiguous multi-chain gap unexpectedly accepted")
		}

		// Ligature subtable with ligatureOffset > length must be rejected
		badLig := buildSyntheticLigatureSubtable([]uint16{1, 2})
		be.PutUint32(badLig[12+24:12+28], uint32(len(badLig)+16))
		badLigRaw := buildSyntheticMorxChains([]struct {
			flags    uint32
			features [][4]uint32
			subs     [][]byte
		}{{flags: 1, subs: [][]byte{badLig, buildSyntheticNonContextualSubtable(1, []uint16{2})}}})
		if plan.inspect(badLigRaw) {
			t.Fatal("ligature subtable with OOB ligatureOffset unexpectedly accepted")
		}

		// Corrupt inner subtable payload in chain 0 (valid outer lengths, invalid AAT lookup format 99)
		badSub := buildSyntheticNonContextualSubtable(1, []uint16{2})
		be.PutUint16(badSub[12:14], 99) // unsupported AATLookup format
		corruptRaw := buildSyntheticMorxChains([]struct {
			flags    uint32
			features [][4]uint32
			subs     [][]byte
		}{{flags: 1, subs: [][]byte{buildSyntheticLigatureSubtable([]uint16{1, 2}), badSub}}})
		if !plan.inspect(corruptRaw) {
			t.Fatal("outer-valid corrupt morx should pass inspect")
		}
		if got := parseMorxSplit(&plan, corruptRaw, headRaw, maxpRaw); got != nil {
			t.Fatalf("corrupt chain 0 parseMorxSplit = %+v, want nil", got)
		}
	})
}

// TestParseFontPreFilterSTATTrakCOLRAndMorx checks all non-CoreText parseFont
// paths (in-memory bytes, on-disk file, and WOFF 1.0): STAT-gated trak,
// COLR hiding + outline retention for GlyphRasterizer, and pre-parse morx split.
func TestParseFontPreFilterSTATTrakCOLRAndMorx(t *testing.T) {
	baseFace, err := font.ParseTTF(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	gA, _ := baseFace.NominalGlyph('i')
	gB, _ := baseFace.NominalGlyph('W')
	colrRaw, cpalRaw := testColorTables(1, uint16(gA), uint16(gB))
	morxRaw := buildSyntheticMultiLigatureMorx(6, 256)
	trakRaw := buildTestTrakTable()
	statRaw := buildTestSTATTable()

	for _, withSTAT := range []bool{true, false} {
		tabs := goRegularTablesMap(t)
		tabs["trak"] = trakRaw
		tabs["morx"] = morxRaw
		tabs["COLR"] = colrRaw
		tabs["CPAL"] = cpalRaw
		if withSTAT {
			tabs["STAT"] = statRaw
		}
		sfntBytes := buildTestSFNT(tabs)
		woffBytes := buildTestWOFF(t, tabs)

		diskPath := filepath.Join(t.TempDir(), fmt.Sprintf("font_stat_%v.ttf", withSTAT))
		if err := os.WriteFile(diskPath, sfntBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		woffPath := filepath.Join(t.TempDir(), fmt.Sprintf("font_stat_%v.woff", withSTAT))
		if err := os.WriteFile(woffPath, woffBytes, 0o644); err != nil {
			t.Fatal(err)
		}

		sources := []struct {
			name string
			rec  *faceRec
		}{
			{"bytes", &faceRec{path: "mem:combo", data: sfntBytes, color: ColorLayers}},
			{"disk", &faceRec{path: diskPath, color: ColorLayers}},
			{"woff-bytes", &faceRec{path: "mem:woff", data: woffBytes, color: ColorLayers}},
			{"woff-disk", &faceRec{path: woffPath, color: ColorLayers}},
		}

		for _, src := range sources {
			t.Run(fmt.Sprintf("stat=%v/%s", withSTAT, src.name), func(t *testing.T) {
				ft, err := parseFont(src.rec)
				if err != nil {
					t.Fatalf("parseFont: %v", err)
				}
				if ft.STAT != nil {
					t.Fatal("STAT was not hidden before font.NewFont")
				}
				if ft.Trak.IsEmpty() == withSTAT {
					t.Fatalf("withSTAT=%v: ft.Trak.IsEmpty()=%v", withSTAT, ft.Trak.IsEmpty())
				}
				if ft.COLR != nil {
					t.Fatal("COLR was not hidden for ColorLayers face")
				}
				if src.rec.colr == nil || len(src.rec.colr.glyphLayers(uint32(gA))) != 2 {
					t.Fatalf("COLRv0 layers missing: %+v", src.rec.colr)
				}
				if len(ft.Morx) != 1 || len(ft.Morx[0].Subtables) != 6 {
					t.Fatalf("unexpected morx structure: %d chains", len(ft.Morx))
				}
				for si, sub := range ft.Morx[0].Subtables {
					lig, ok := sub.Data.(font.MorxLigatureSubtable)
					if !ok || len(lig.Ligatures) != 256 {
						t.Fatalf("subtable %d: ok=%v len=%d, want 256", si, ok, len(lig.Ligatures))
					}
				}
				// ADR-053 §7.3 contract #3: non-CoreText faces MUST keep outlines!
				face := font.NewFace(ft)
				outline, ok := face.GlyphDataOutline(gA)
				if !ok || len(outline.Segments) == 0 {
					t.Fatal("non-CoreText face lost glyph outlines")
				}
			})
		}
	}

	// WOFF with trailing-only morx (needsSplit == false) passes through intact.
	tabsNoSplit := goRegularTablesMap(t)
	tabsNoSplit["morx"] = buildSyntheticMultiLigatureMorx(1, 32)
	woffNoSplit := buildTestWOFF(t, tabsNoSplit)
	if ft, err := parseFont(&faceRec{path: "mem:woff-nosplit", data: woffNoSplit}); err != nil || len(ft.Morx) != 1 || len(ft.Morx[0].Subtables) != 1 {
		t.Fatalf("parseFont(woff no-split morx): ft=%v err=%v", ft != nil, err)
	}

	// Malformed WOFF 1.0 declaring non-SFNT flavors ("wOFF" / "ttcf") must be
	// rejected cleanly instead of smuggling container magic into shapingResource.
	for _, badFlavor := range []string{"wOFF", "ttcf"} {
		badWoff := slices.Clone(woffNoSplit)
		copy(badWoff[4:8], badFlavor)
		badWoffPath := filepath.Join(t.TempDir(), "bad_"+badFlavor+".woff")
		if err := os.WriteFile(badWoffPath, badWoff, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := parseFont(&faceRec{path: "mem:bad-woff-" + badFlavor, data: badWoff}); err == nil {
			t.Errorf("parseFont(mem WOFF flavor=%q) expected error", badFlavor)
		}
		if _, err := parseFont(&faceRec{path: badWoffPath}); err == nil {
			t.Errorf("parseFont(disk WOFF flavor=%q) expected error", badFlavor)
		}
	}

	// Corrupt on-disk SFNT declaring a 2 GiB table length must be rejected via
	// fileSize bounds before allocating (both in loadEntry for cmap and readEntry for morx).
	for _, targetTag := range []string{"cmap", "morx"} {
		corruptTabs := goRegularTablesMap(t)
		corruptTabs["morx"] = buildSyntheticMultiLigatureMorx(2, 16)
		corruptBytes := buildTestSFNT(corruptTabs)
		numTables := int(binary.BigEndian.Uint16(corruptBytes[4:6]))
		patched := false
		for i := range numTables {
			rec := corruptBytes[12+16*i : 12+16*(i+1)]
			if string(rec[0:4]) == targetTag {
				binary.BigEndian.PutUint32(rec[12:16], 0x7fffffff)
				patched = true
				break
			}
		}
		if !patched {
			t.Fatalf("did not find %s record to patch", targetTag)
		}
		corruptPath := filepath.Join(t.TempDir(), "oversize_"+targetTag+".ttf")
		if err := os.WriteFile(corruptPath, corruptBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		ft, err := parseFont(&faceRec{path: corruptPath})
		if targetTag == "cmap" {
			if err == nil {
				t.Fatal("parseFont(disk oversized cmap) expected error")
			}
		} else {
			// Optional morx fails bounded readEntry without allocating 2 GiB; font still parses without morx.
			if err != nil || len(ft.Morx) != 0 {
				t.Fatalf("parseFont(disk oversized morx): err=%v morx=%d", err, len(ft.Morx))
			}
		}
	}

	// Missing COLR/CPAL for ColorLayers must fail cleanly on bytes, disk, and WOFF.
	woffNoColr := buildTestWOFF(t, goRegularTablesMap(t))
	noColrPath := filepath.Join(t.TempDir(), "nocolr.ttf")
	if err := os.WriteFile(noColrPath, goregular.TTF, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []*faceRec{
		{path: "mem:nocolr", data: goregular.TTF, color: ColorLayers},
		{path: noColrPath, color: ColorLayers},
		{path: "mem:woff-nocolr", data: woffNoColr, color: ColorLayers},
		{path: "mem:woff-oob", data: woffNoColr, index: 2},
	} {
		if _, err := parseFont(rec); err == nil {
			t.Errorf("parseFont(%s) expected error", rec.path)
		}
	}
}

// TestShapingFontPreFilterAndMorx verifies the CoreText shapingFont path using
// an in-memory table callback (so it runs on all platforms including Linux,
// Windows, and js/wasm).
func TestShapingFontPreFilterAndMorx(t *testing.T) {
	tabs := goRegularTablesMap(t)
	tabs["trak"] = buildTestTrakTable()
	tabs["morx"] = buildSyntheticMultiLigatureMorx(5, 128)
	// Add a fake non-empty GPOS + fvar/HVAR probe to verify conditional outline skipping.
	byTag := make(map[ot.Tag][]byte, len(tabs))
	for k, v := range tabs {
		byTag[ot.MustNewTag(k)] = v
	}

	// Without STAT: STAT must not be copied, trak must not be copied, morx split cleanly.
	var copiedSTAT, copiedTrak bool
	ft, err := shapingFont(
		func(tag ot.Tag) []byte {
			if tag == tagSTAT {
				copiedSTAT = true
			}
			if tag == tagTrak {
				copiedTrak = true
			}
			return byTag[tag]
		},
		func(tag ot.Tag) bool { return tag != tagSTAT && len(byTag[tag]) > 0 },
	)
	if err != nil {
		t.Fatalf("shapingFont(no STAT): %v", err)
	}
	if copiedSTAT || copiedTrak || ft.STAT != nil || !ft.Trak.IsEmpty() {
		t.Fatalf("no-STAT invariant broken: copiedSTAT=%v copiedTrak=%v STAT=%v trakEmpty=%v",
			copiedSTAT, copiedTrak, ft.STAT != nil, ft.Trak.IsEmpty())
	}
	if len(ft.Morx) != 1 || len(ft.Morx[0].Subtables) != 5 {
		t.Fatalf("shapingFont morx chains=%d", len(ft.Morx))
	}
	for i, sub := range ft.Morx[0].Subtables {
		if lig := sub.Data.(font.MorxLigatureSubtable); len(lig.Ligatures) != 128 {
			t.Fatalf("sub %d ligatures=%d, want 128", i, len(lig.Ligatures))
		}
	}

	// With STAT: trak is fetched and kept, STAT stays hidden (nil).
	copiedSTAT, copiedTrak = false, false
	ft2, err := shapingFont(
		func(tag ot.Tag) []byte {
			if tag == tagSTAT {
				copiedSTAT = true
			}
			if tag == tagTrak {
				copiedTrak = true
			}
			return byTag[tag]
		},
		func(tag ot.Tag) bool { return tag == tagSTAT || len(byTag[tag]) > 0 },
	)
	if err != nil {
		t.Fatalf("shapingFont(with STAT): %v", err)
	}
	if copiedSTAT || !copiedTrak || ft2.STAT != nil || ft2.Trak.IsEmpty() {
		t.Fatalf("with-STAT invariant broken: copiedSTAT=%v copiedTrak=%v STAT=%v trakEmpty=%v",
			copiedSTAT, copiedTrak, ft2.STAT != nil, ft2.Trak.IsEmpty())
	}

	// When hasTable is nil and table(tagSTAT) returns a non-nil empty slice,
	// STAT must be treated as absent (consistent with len(d) > 0 for all tables).
	copiedTrak = false
	ftEmptySTAT, err := shapingFont(
		func(tag ot.Tag) []byte {
			if tag == tagSTAT {
				return []byte{}
			}
			if tag == tagTrak {
				copiedTrak = true
			}
			return byTag[tag]
		},
		nil,
	)
	if err != nil {
		t.Fatalf("shapingFont(empty STAT slice): %v", err)
	}
	if copiedTrak || ftEmptySTAT.STAT != nil || !ftEmptySTAT.Trak.IsEmpty() {
		t.Fatalf("empty STAT slice treated as present: copiedTrak=%v STAT=%v trakEmpty=%v",
			copiedTrak, ftEmptySTAT.STAT != nil, ftEmptySTAT.Trak.IsEmpty())
	}

	// Presence of kerx (without GPOS) and fvar+HVAR skips fetching outline tables;
	// fvar without HVAR fetches outlines including gvar.
	for _, tc := range []struct {
		name        string
		hasKerx     bool
		hasFvar     bool
		hasHVAR     bool
		wantOutline bool
		wantGvar    bool
	}{
		{"kerx-and-fvar-hvar-skips-outlines", true, true, true, false, false},
		{"kerx-and-fvar-no-hvar-fetches-outlines-and-gvar", true, true, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fetchedGlyf, fetchedGvar bool
			ft3, err := shapingFont(
				func(tag ot.Tag) []byte {
					switch tag {
					case tagKerx:
						if tc.hasKerx {
							return []byte{0, 0} // non-empty presence marker; ignored if invalid by go-text
						}
						return nil
					case tagFvar:
						if tc.hasFvar {
							return []byte{0, 0}
						}
						return nil
					case tagHVAR:
						if tc.hasHVAR {
							return []byte{0, 0}
						}
						return nil
					case tagGlyf:
						fetchedGlyf = true
						return byTag[tagGlyf]
					case tagGvar:
						fetchedGvar = true
						return []byte{0, 0}
					default:
						return byTag[tag]
					}
				},
				func(ot.Tag) bool { return false },
			)
			if err != nil || ft3 == nil {
				t.Fatalf("shapingFont(%s): %v", tc.name, err)
			}
			if fetchedGlyf != tc.wantOutline || fetchedGvar != tc.wantGvar {
				t.Fatalf("%s: fetchedGlyf=%v (want %v), fetchedGvar=%v (want %v)",
					tc.name, fetchedGlyf, tc.wantOutline, fetchedGvar, tc.wantGvar)
			}
		})
	}
}

// TestStage2ParseAndGlyphRasterizerConcurrent verifies ADR-053 §7.3 & ADR-040
// stage 2 concurrency invariants under -race: dynamically cold-loading morx,
// COLRv0, and TTC faces on the shaping thread while a lock-free GlyphRasterizer
// renders published faces concurrently.
func TestStage2ParseAndGlyphRasterizerConcurrent(t *testing.T) {
	baseFace, err := font.ParseTTF(bytes.NewReader(goregular.TTF))
	if err != nil {
		t.Fatal(err)
	}
	gI, _ := baseFace.NominalGlyph('i')
	gW, _ := baseFace.NominalGlyph('W')
	colrRaw, cpalRaw := testColorTables(1, uint16(gI), uint16(gW))

	tabs := goRegularTablesMap(t)
	tabs["COLR"] = colrRaw
	tabs["CPAL"] = cpalRaw
	tabs["morx"] = buildSyntheticMultiLigatureMorx(6, 128)
	tabs["trak"] = buildTestTrakTable()
	tabs["STAT"] = buildTestSTATTable()
	comboTTF := buildTestSFNT(tabs)

	diskPath := filepath.Join(t.TempDir(), "combo_stage2.ttf")
	if err := os.WriteFile(diskPath, comboTTF, 0o644); err != nil {
		t.Fatal(err)
	}

	fs := newGoFS(t)
	memRec := fs.register(&faceRec{family: "MemCombo", weight: WeightRegular, path: "test:mem-combo", data: comboTTF, color: ColorLayers})
	diskRec := fs.register(&faceRec{family: "DiskCombo", weight: WeightRegular, path: diskPath, color: ColorLayers})
	rast := fs.NewGlyphRasterizer()

	var wg sync.WaitGroup
	wg.Add(2)
	// Shaping / loading goroutine
	go func() {
		defer wg.Done()
		for range 16 {
			_ = fs.GlyphLayers(memRec.id, uint32(gI))
			_ = fs.GlyphLayers(diskRec.id, uint32(gI))
			_ = fs.Layout("Hello Stage 2", Style{Size: 16}, LayoutOptions{})
		}
	}()
	// Lock-free rasterizer goroutine
	go func() {
		defer wg.Done()
		keys := []scene.GlyphKey{
			{Face: memRec.id, Glyph: uint32(gI), Size: 24, SubX: 0},
			{Face: memRec.id, Glyph: uint32(gW), Size: 24, SubX: 1},
			{Face: diskRec.id, Glyph: uint32(gI), Size: 24, SubX: 2},
			{Face: diskRec.id, Glyph: uint32(gW), Size: 24, SubX: 3},
		}
		for range 100 {
			for _, k := range keys {
				_, _, _, _ = rast.RasterizeGlyph(k)
			}
		}
	}()
	wg.Wait()

	// Final deterministic pixel match between FontSystem and GlyphRasterizer.
	for _, rec := range []*faceRec{memRec, diskRec} {
		layers := fs.GlyphLayers(rec.id, uint32(gI))
		if len(layers) != 2 {
			t.Fatalf("%s: expected 2 COLRv0 layers, got %d", rec.family, len(layers))
		}
		for _, layer := range layers {
			k := scene.GlyphKey{Face: rec.id, Glyph: uint32(layer.Glyph), Size: 24}
			wm, wox, woy, wok := fs.RasterizeGlyph(k)
			gm, gox, goy, gok := rast.RasterizeGlyph(k)
			assertRasterMatch(t, rec.family, k, gm, wm, gox, goy, wox, woy, gok, wok)
		}
	}
}
