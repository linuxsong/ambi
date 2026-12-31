package imagepolicy

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestFormatAndSniff(t *testing.T) {
	cases := []struct {
		name string
		hdr  []byte
		want Format
		str  string
		ok   bool
	}{
		{"empty", nil, FormatUnknown, "", false},
		{"png", []byte("\x89PNG\r\n\x1a\nxxxx"), FormatPNG, "png", true},
		{"jpeg_soi_2b", []byte{0xff, 0xd8}, FormatJPEG, "jpeg", true},
		{"gif87a", []byte("GIF87a"), FormatGIF, "gif", true},
		{"gif89a", []byte("GIF89a"), FormatGIF, "gif", true},
		{"bmp", []byte("BM"), FormatBMP, "bmp", true},
		{"tiff_le", []byte("II\x2a\x00"), FormatTIFF, "tiff", true},
		{"tiff_be", []byte("MM\x00\x2a"), FormatTIFF, "tiff", true},
		{"webp_vp8", []byte("RIFF\x10\x00\x00\x00WEBPVP8 "), FormatWebP, "webp", true},
		{"webp_vp8l", []byte("RIFF\x10\x00\x00\x00WEBPVP8L"), FormatWebP, "webp", true},
		{"webp_vp8x_static", []byte{'R', 'I', 'F', 'F', 0x20, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', 'X', 10, 0, 0, 0, 0x18}, FormatWebP, "webp", true},
		{"webp_vp8x_animated", []byte{'R', 'I', 'F', 'F', 0x20, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', 'X', 10, 0, 0, 0, 0x02}, FormatUnknown, "", false},
		{"webp_vp8x_short", []byte{'R', 'I', 'F', 'F', 0x20, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', 'X', 10, 0, 0, 0}, FormatUnknown, "", false},
		{"webp_unknown_fourcc", []byte("RIFF\x10\x00\x00\x00WEBPABCD"), FormatUnknown, "", false},
		{"avif", []byte("\x00\x00\x00\x1cftypavif\x00\x00\x00\x00avif"), FormatUnknown, "", false},
		{"heic", []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1"), FormatUnknown, "", false},
		{"svg", []byte("<svg xmlns='x'></svg>"), FormatUnknown, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SniffFormat(tc.hdr)
			if got != tc.want || got.String() != tc.str || got.IsSupported() != tc.ok {
				t.Fatalf("SniffFormat = (%v, %q, %v), want (%v, %q, %v)", got, got.String(), got.IsSupported(), tc.want, tc.str, tc.ok)
			}
		})
	}
}

func TestCheckDimensions(t *testing.T) {
	cases := []struct {
		w, h int
		want error
	}{
		{0, 1, image.ErrFormat},
		{1, 0, image.ErrFormat},
		{-4, 4, image.ErrFormat},
		{MaxImageDimension, 1, nil},
		{MaxImageDimension + 1, 1, ErrImageTooLarge},
		{1, MaxImageDimension + 1, ErrImageTooLarge},
		{8000, 4000, nil},
		{8001, 4000, ErrImageTooLarge},
	}
	for _, tc := range cases {
		err := CheckDimensions(tc.w, tc.h)
		if !errors.Is(err, tc.want) {
			t.Fatalf("CheckDimensions(%d, %d) = %v, want %v", tc.w, tc.h, err, tc.want)
		}
	}
}

func TestParseHeaderDimensions(t *testing.T) {
	pngBytes := makeTestPNG(t, 5, 3)
	jpegBytes := makeTestJPEG(t, 4, 2)
	var gifBuf bytes.Buffer
	palImg := image.NewPaletted(image.Rect(0, 0, 6, 4), color.Palette{color.Black, color.White})
	if err := gif.Encode(&gifBuf, palImg, nil); err != nil {
		t.Fatalf("gif.Encode: %v", err)
	}
	// 65537*65535 == math.MaxUint32 exercises 3-byte VP8X width and the exact uint32 canvas boundary.
	vp8x := buildWebP(t, buildWebPVP8X(0x00, 65537, 65535), buildWebPChunk("VP8 ", makeVP8Keyframe(1025, 513)))
	vp8lPayload := makeVP8LPayload(4097, 2049)
	vp8lPayload[4] |= 0x10 // alpha_is_used = 1, version bits [29:31] remain 0
	vp8l := buildWebP(t, buildWebPChunk("VP8L", vp8lPayload))
	vp8Payload := makeVP8Keyframe(1025, 513)
	vp8Payload[7] |= 0xc0 // top 2-bit horizontal scale must be masked off
	vp8Payload[9] |= 0xc0 // top 2-bit vertical scale must be masked off
	vp8 := buildWebP(t, buildWebPChunk("VP8 ", vp8Payload))

	okCases := []struct {
		name string
		data []byte
		fmt  Format
		w, h int
	}{
		{"png", pngBytes, FormatPNG, 5, 3},
		{"jpeg", jpegBytes, FormatJPEG, 4, 2},
		{"gif", gifBuf.Bytes(), FormatGIF, 6, 4},
		{"webp_vp8x", vp8x, FormatWebP, 65537, 65535},
		{"webp_vp8l", vp8l, FormatWebP, 4097, 2049},
		{"webp_vp8", vp8, FormatWebP, 1025, 513},
	}
	for _, tc := range okCases {
		t.Run(tc.name, func(t *testing.T) {
			f, w, h, err := ParseHeaderDimensions(tc.data)
			if err != nil || f != tc.fmt || w != tc.w || h != tc.h {
				t.Fatalf("ParseHeaderDimensions(%s) = (%v, %d, %d, %v), want (%v, %d, %d, nil)", tc.name, f, w, h, err, tc.fmt, tc.w, tc.h)
			}
		})
	}

	riffZero := buildWebP(t, buildWebPChunk("VP8L", makeVP8LPayload(4, 4)))
	binary.LittleEndian.PutUint32(riffZero[4:8], 0)
	riffTooSmall := buildWebP(t, buildWebPChunk("VP8L", makeVP8LPayload(4, 4)))
	binary.LittleEndian.PutUint32(riffTooSmall[4:8], 16) // < 12 + 5 + 1
	vp8lBadVersion := makeVP8LPayload(4, 4)
	vp8lBadVersion[4] |= 0x20                                            // version = 1 (bits 29..31 non-zero)
	vp8xPixelOverflow := buildWebP(t, buildWebPVP8X(0x00, 65536, 65536)) // math.MaxUint32 + 1

	errCases := []struct {
		name string
		data []byte
		want error
	}{
		{"bmp_unsupported", []byte("BM\x00\x00"), ErrUnsupportedContainer},
		{"tiff_unsupported", []byte("II\x2a\x00"), ErrUnsupportedContainer},
		{"unknown", []byte("nope"), image.ErrFormat},
		{"webp_vp8x_16b_truncated", []byte("RIFF\x18\x00\x00\x00WEBPVP8X"), image.ErrFormat},
		{"webp_vp8x_animated_public", buildWebP(t, buildWebPVP8X(webpFlagAnimation, 2, 2)), image.ErrFormat},
		{"webp_riff_size_zero", riffZero, ErrMalformedContainer},
		{"webp_chunk_exceeds_riff", riffTooSmall, ErrMalformedContainer},
		{"webp_vp8x_truncated", []byte("RIFF\x18\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00"), ErrMalformedContainer},
		{"webp_vp8x_pixel_overflow", vp8xPixelOverflow, ErrMalformedContainer},
		{"webp_vp8l_bad_sig", buildWebP(t, buildWebPChunk("VP8L", []byte{0x00, 1, 2, 3, 4})), ErrMalformedContainer},
		{"webp_vp8l_nonzero_version", buildWebP(t, buildWebPChunk("VP8L", vp8lBadVersion)), ErrMalformedContainer},
		{"webp_vp8_bad_startcode", buildWebP(t, buildWebPChunk("VP8 ", make([]byte, 10))), ErrMalformedContainer},
		{"webp_vp8_truncated", buildWebP(t, buildWebPChunk("VP8 ", make([]byte, 4))), ErrMalformedContainer},
		{"webp_vp8_zero_width", buildWebP(t, buildWebPChunk("VP8 ", makeVP8Keyframe(0, 4))), ErrMalformedContainer},
		{"webp_vp8_zero_height", buildWebP(t, buildWebPChunk("VP8 ", makeVP8Keyframe(4, 0))), ErrMalformedContainer},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := ParseHeaderDimensions(tc.data)
			if !errors.Is(err, tc.want) {
				t.Fatalf("ParseHeaderDimensions(%s) err = %v, want %v", tc.name, err, tc.want)
			}
		})
	}

	// Exercise direct internal defensive branches of parseWebPHeaderDimensions.
	if _, _, err := parseWebPHeaderDimensions([]byte("RIFF")); !errors.Is(err, ErrMalformedContainer) {
		t.Fatalf("truncated webp err = %v", err)
	}
	animVP8X := buildWebP(t, buildWebPVP8X(webpFlagAnimation, 2, 2))
	if _, _, err := parseWebPHeaderDimensions(animVP8X); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("animated VP8X err = %v", err)
	}
	unknownChunk := buildWebP(t, buildWebPChunk("XXXX", []byte{1, 2}))
	if _, _, err := parseWebPHeaderDimensions(unknownChunk); !errors.Is(err, ErrMalformedContainer) {
		t.Fatalf("unknown webp primary chunk err = %v", err)
	}
}

func TestPatchPlanValidationAndApply(t *testing.T) {
	src := []byte("0123456789")
	repl := []byte("AB")
	ops := []ByteOp{
		{Start: 1, End: 3, Replacement: repl},
		{Start: 3, End: 6}, // adjacent delete
		{Start: 8, End: 9, Replacement: []byte("Z")},
	}
	plan, err := NewPatchPlan(uint64(len(src)), ops)
	if err != nil {
		t.Fatalf("NewPatchPlan err = %v", err)
	}
	// Mutating caller outer slice and replacement bytes must not affect plan immutability.
	ops[0].Start = 0
	ops[0].End = 10
	ops[0].Replacement = []byte("XXXXXXXXXX")
	repl[0] = 'X'
	got, err := Apply(src, plan)
	if err != nil {
		t.Fatalf("Apply err = %v", err)
	}
	if string(got) != "0AB67Z9" {
		t.Fatalf("Apply = %q, want %q", got, "0AB67Z9")
	}

	emptyPlan, err := NewPatchPlan(uint64(len(src)), nil)
	if err != nil {
		t.Fatalf("empty NewPatchPlan err = %v", err)
	}
	emptyOut, err := Apply(src, emptyPlan)
	if err != nil || !bytes.Equal(emptyOut, src) {
		t.Fatalf("empty Apply = (%q, %v), want %q", emptyOut, err, src)
	}
	// Output must not alias src.
	emptyOut[0] = '!'
	if src[0] != '0' {
		t.Fatal("empty Apply aliased src buffer")
	}

	badOps := []struct {
		name     string
		inputLen uint64
		ops      []ByteOp
	}{
		{"empty_range", 10, []ByteOp{{Start: 2, End: 2}}},
		{"inverted_range", 10, []ByteOp{{Start: 5, End: 3}}},
		{"out_of_bounds", 10, []ByteOp{{Start: 8, End: 11}}},
		{"overlap", 10, []ByteOp{{Start: 1, End: 5}, {Start: 4, End: 6}}},
		{"unsorted", 10, []ByteOp{{Start: 5, End: 7}, {Start: 1, End: 2}}},
		{"mismatched_replacement_longer", 10, []ByteOp{{Start: 1, End: 3, Replacement: []byte("123")}}},
		{"mismatched_replacement_shorter", 10, []ByteOp{{Start: 1, End: 4, Replacement: []byte("12")}}},
	}
	for _, tc := range badOps {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewPatchPlan(tc.inputLen, tc.ops); !errors.Is(err, ErrInvalidPatchPlan) {
				t.Fatalf("NewPatchPlan(%s) err = %v, want ErrInvalidPatchPlan", tc.name, err)
			}
		})
	}

	// Tampered OutputLen, mismatched source length, and invalid op on direct struct.
	badOutput := plan
	badOutput.OutputLen++
	if _, err := Apply(src, badOutput); !errors.Is(err, ErrInvalidPatchPlan) {
		t.Fatalf("tampered OutputLen err = %v", err)
	}
	if _, err := Apply(src[:5], plan); !errors.Is(err, ErrInvalidPatchPlan) {
		t.Fatalf("short src err = %v", err)
	}
	badDirect := PatchPlan{InputLen: 5, OutputLen: 5, Ops: []ByteOp{{Start: 3, End: 2}}}
	if err := badDirect.Validate(); !errors.Is(err, ErrInvalidPatchPlan) {
		t.Fatalf("badDirect.Validate err = %v", err)
	}
}

func TestPlanJPEGNeutralizeOrientation(t *testing.T) {
	base := makeTestJPEG(t, 3, 2)
	for _, le := range []bool{true, false} {
		for orient := uint16(1); orient <= 8; orient++ {
			exifSeg, valOff := makeJPEGAPP1Exif(le, []exifTagSpec{{tag: 0x0112, typ: 3, count: 1, val: orient}})
			data := insertAfterSOI(base, exifSeg)
			plan, err := PlanNeutralizeOrientation(data)
			if err != nil {
				t.Fatalf("le=%v orient=%d err = %v", le, orient, err)
			}
			if plan.OutputLen != uint64(len(data)) {
				t.Fatalf("le=%v orient=%d changed length %d -> %d", le, orient, len(data), plan.OutputLen)
			}
			if orient == 1 {
				if len(plan.Ops) != 0 {
					t.Fatalf("le=%v orient=1 expected 0 ops, got %d", le, len(plan.Ops))
				}
				continue
			}
			if len(plan.Ops) != 1 {
				t.Fatalf("le=%v orient=%d expected 1 op, got %d", le, orient, len(plan.Ops))
			}
			absValOff := uint64(2 + valOff[0])
			if plan.Ops[0].Start != absValOff || plan.Ops[0].End != absValOff+2 {
				t.Fatalf("le=%v orient=%d op range = [%d,%d), want [%d,%d)", le, orient, plan.Ops[0].Start, plan.Ops[0].End, absValOff, absValOff+2)
			}
			out, err := Apply(data, plan)
			if err != nil {
				t.Fatalf("Apply err = %v", err)
			}
			if len(out) != len(data) {
				t.Fatalf("output len = %d, want %d", len(out), len(data))
			}
			wantBytes := []byte{0x00, 0x01}
			if le {
				wantBytes = []byte{0x01, 0x00}
			}
			if !bytes.Equal(out[absValOff:absValOff+2], wantBytes) {
				t.Fatalf("le=%v orient=%d patched bytes = %x, want %x", le, orient, out[absValOff:absValOff+2], wantBytes)
			}
			// Ensure only those 2 bytes changed.
			for i := range data {
				if uint64(i) == absValOff || uint64(i) == absValOff+1 {
					continue
				}
				if out[i] != data[i] {
					t.Fatalf("le=%v orient=%d unexpected byte change at %d", le, orient, i)
				}
			}
			// Verify real image/jpeg decoder accepts patched bytes and re-planning is idempotent.
			if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
				t.Fatalf("jpeg.Decode(patched le=%v orient=%d) err = %v", le, orient, err)
			}
			replan, err := PlanNeutralizeOrientation(out)
			if err != nil || len(replan.Ops) != 0 {
				t.Fatalf("le=%v orient=%d replan = (%+v, %v), want 0 ops", le, orient, replan, err)
			}
		}
	}

	// Plain JPEG without APP1, APP1 Exif without 0x0112, and ifd0 > 8 boundary.
	plainPlan, err := PlanNeutralizeOrientation(base)
	if err != nil || len(plainPlan.Ops) != 0 {
		t.Fatalf("plain JPEG plan = (%+v, %v), want 0 ops", plainPlan, err)
	}
	noOrientExif, _ := makeJPEGAPP1Exif(true, []exifTagSpec{{tag: 0x010f, typ: 2, count: 2, val: 0x41}})
	noOrientPlan, err := PlanNeutralizeOrientation(insertAfterSOI(base, noOrientExif))
	if err != nil || len(noOrientPlan.Ops) != 0 {
		t.Fatalf("no-0x0112 JPEG plan = (%+v, %v), want 0 ops", noOrientPlan, err)
	}
	ifd12Payload := []byte("Exif\x00\x00II\x2a\x00\x0c\x00\x00\x00\xde\xad\xbe\xef\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	ifd12JPEG := insertAfterSOI(base, makeJPEGSegment(0xe1, ifd12Payload))
	ifd12Plan, err := PlanNeutralizeOrientation(ifd12JPEG)
	if err != nil || len(ifd12Plan.Ops) != 1 {
		t.Fatalf("ifd0=12 JPEG plan = (%+v, %v), want 1 op", ifd12Plan, err)
	}
	ifd12Out, err := Apply(ifd12JPEG, ifd12Plan)
	if err != nil {
		t.Fatalf("Apply(ifd0=12) err = %v", err)
	}
	if got := ifd12Out[2+4+28 : 2+4+30]; !bytes.Equal(got, []byte{0x01, 0x00}) {
		t.Fatalf("ifd0=12 patched bytes = %x, want 0100", got)
	}

	// Multi-APP1 Exif + 0xFF fill + XMP APP1 + APP0 preserved untouched and decodable by image/jpeg.
	app0 := makeJPEGSegment(0xe0, []byte("JFIF\x00\x01\x02\x00\x00\x01\x00\x01\x00\x00"))
	xmp := makeJPEGSegment(0xe1, []byte("http://ns.adobe.com/xap/1.0/\x00<xmp/>"))
	exif1, off1 := makeJPEGAPP1Exif(true, []exifTagSpec{{tag: 0x010f, typ: 2, count: 2, val: 0x41}, {tag: 0x0112, typ: 3, count: 1, val: 6}})
	exif2, _ := makeJPEGAPP1Exif(false, []exifTagSpec{{tag: 0x0112, typ: 3, count: 1, val: 1}})
	exif3, off3 := makeJPEGAPP1Exif(false, []exifTagSpec{{tag: 0x0112, typ: 3, count: 1, val: 8}})
	var prefix bytes.Buffer
	prefix.Write([]byte{0xff, 0xff})
	prefix.Write(app0)
	prefix.Write(xmp)
	exif1Start := uint64(2 + prefix.Len())
	prefix.Write(exif1)
	prefix.Write(exif2)
	exif3Start := uint64(2 + prefix.Len())
	prefix.Write(exif3)
	multi := insertAfterSOI(base, prefix.Bytes())
	plan, err := PlanNeutralizeOrientation(multi)
	if err != nil {
		t.Fatalf("multi APP1 err = %v", err)
	}
	if len(plan.Ops) != 2 {
		t.Fatalf("multi APP1 ops = %d, want 2 (exif1 and exif3)", len(plan.Ops))
	}
	wantOff1 := exif1Start + uint64(off1[0])
	wantOff3 := exif3Start + uint64(off3[0])
	if plan.Ops[0].Start != wantOff1 || plan.Ops[0].End != wantOff1+2 ||
		plan.Ops[1].Start != wantOff3 || plan.Ops[1].End != wantOff3+2 {
		t.Fatalf("multi APP1 ops = %+v, want [%d,%d) and [%d,%d)", plan.Ops, wantOff1, wantOff1+2, wantOff3, wantOff3+2)
	}
	out, err := Apply(multi, plan)
	if err != nil {
		t.Fatalf("multi APP1 Apply err = %v", err)
	}
	if !bytes.Equal(out[wantOff1:wantOff1+2], []byte{0x01, 0x00}) ||
		!bytes.Equal(out[wantOff3:wantOff3+2], []byte{0x00, 0x01}) {
		t.Fatalf("multi APP1 patched bytes = (%x, %x), want (0100, 0001)", out[wantOff1:wantOff1+2], out[wantOff3:wantOff3+2])
	}
	if !bytes.Contains(out, xmp) || !bytes.Contains(out, app0) {
		t.Fatal("XMP or APP0 segment altered")
	}
	if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("jpeg.Decode(multi APP1 patched) err = %v", err)
	}
	if replan, err := PlanNeutralizeOrientation(out); err != nil || len(replan.Ops) != 0 {
		t.Fatalf("multi APP1 replan = (%+v, %v), want 0 ops", replan, err)
	}

	// Standalone TEM (0x01) and RST0..7 (0xD0..0xD7) markers with 0xFF padding are skipped cleanly
	// (tested directly against the planner since Go's image/jpeg rejects TEM before SOS).
	var standalonePrefix bytes.Buffer
	standalonePrefix.Write([]byte{0xff, 0xff, 0x01, 0xff, 0xd0, 0xff, 0xd7})
	standalonePrefix.Write(exif1)
	standaloneData := insertAfterSOI(base, standalonePrefix.Bytes())
	standalonePlan, err := PlanNeutralizeOrientation(standaloneData)
	if err != nil || len(standalonePlan.Ops) != 1 {
		t.Fatalf("standalone marker plan = (%+v, %v), want 1 op", standalonePlan, err)
	}

	// Minimal valid SOS header (Ns=1, Ls=8) and trailing payload after EOI (Motion Photo form)
	// remain accepted without scanning entropy-coded data to EOF.
	minimalSOS := []byte{0xff, 0xd8, 0xff, 0xda, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x3f, 0x00}
	if p, err := PlanNeutralizeOrientation(minimalSOS); err != nil || len(p.Ops) != 0 || p.OutputLen != uint64(len(minimalSOS)) {
		t.Fatalf("minimal valid SOS plan = (%+v, %v), want empty plan", p, err)
	}
	motionPhoto := append(insertAfterSOI(base, exif1), []byte("ftypmp42motion-photo-trailer")...)
	mpPlan, err := PlanNeutralizeOrientation(motionPhoto)
	if err != nil || len(mpPlan.Ops) != 1 || mpPlan.OutputLen != uint64(len(motionPhoto)) {
		t.Fatalf("motion photo JPEG plan = (%+v, %v), want 1 op preserving trailer", mpPlan, err)
	}
	mpOut, err := Apply(motionPhoto, mpPlan)
	if err != nil || !bytes.HasSuffix(mpOut, []byte("ftypmp42motion-photo-trailer")) {
		t.Fatalf("motion photo trailer altered or Apply failed: %v", err)
	}
}

func TestPlanJPEGMalformedFailClosed(t *testing.T) {
	base := makeTestJPEG(t, 2, 2)
	goodExif, _ := makeJPEGAPP1Exif(true, []exifTagSpec{{tag: 0x0112, typ: 3, count: 1, val: 6}})

	// One good + one bad APP1 must fail closed as a whole.
	badOrderExif := makeJPEGSegment(0xe1, []byte("Exif\x00\x00XX\x00\x00\x00\x00\x00\x08"))
	dupOrientExif, _ := makeJPEGAPP1Exif(true, []exifTagSpec{
		{tag: 0x0112, typ: 3, count: 1, val: 6},
		{tag: 0x0112, typ: 3, count: 1, val: 6},
	})
	badTypeExif, _ := makeJPEGAPP1Exif(true, []exifTagSpec{{tag: 0x0112, typ: 4, count: 1, val: 6}})
	badCountExif, _ := makeJPEGAPP1Exif(true, []exifTagSpec{{tag: 0x0112, typ: 3, count: 2, val: 6}})
	badVal0Exif, _ := makeJPEGAPP1Exif(true, []exifTagSpec{{tag: 0x0112, typ: 3, count: 1, val: 0}})
	badVal9Exif, _ := makeJPEGAPP1Exif(true, []exifTagSpec{{tag: 0x0112, typ: 3, count: 1, val: 9}})
	badIFDOffExif := makeJPEGSegment(0xe1, []byte("Exif\x00\x00II\x2a\x00\x04\x00\x00\x00\x00\x00\x00\x00"))
	oobIFDOffExif := makeJPEGSegment(0xe1, []byte("Exif\x00\x00II\x2a\x00\x40\x00\x00\x00\x00\x00\x00\x00"))
	missingNextLink := makeJPEGSegment(0xe1, []byte("Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\x00\x00"))
	truncTIFF := makeJPEGSegment(0xe1, []byte("Exif\x00\x00II\x2a"))

	cases := []struct {
		name string
		data []byte
	}{
		{"missing_soi_direct", []byte{0x00, 0x00}},
		{"non_ff_prefix", []byte{0xff, 0xd8, 0x00, 0x01}},
		{"eof_after_ff", []byte{0xff, 0xd8, 0xff}},
		{"stuffed_zero_marker", []byte{0xff, 0xd8, 0xff, 0x00, 0xff, 0xda}},
		{"duplicate_soi", []byte{0xff, 0xd8, 0xff, 0xd8, 0xff, 0xda}},
		{"eoi_before_sos", []byte{0xff, 0xd8, 0xff, 0xd9}},
		{"missing_sos_eof", []byte{0xff, 0xd8, 0xff, 0x01}},
		{"trunc_seg_len", []byte{0xff, 0xd8, 0xff, 0xe0, 0x00}},
		{"seg_len_lt_2", []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x01}},
		{"seg_len_oob", []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0x00}},
		{"sos_len_0b", []byte{0xff, 0xd8, 0xff, 0xda}},
		{"sos_len_1b", []byte{0xff, 0xd8, 0xff, 0xda, 0x00}},
		{"sos_len_2_empty", []byte{0xff, 0xd8, 0xff, 0xda, 0x00, 0x02}},
		{"sos_len_oob", []byte{0xff, 0xd8, 0xff, 0xda, 0x00, 0x08, 0x01}},
		{"sos_ns_0", []byte{0xff, 0xd8, 0xff, 0xda, 0x00, 0x08, 0x00, 0x00, 0x00, 0x00, 0x3f, 0x00}},
		{"sos_ns_5", []byte{0xff, 0xd8, 0xff, 0xda, 0x00, 0x10, 0x05, 1, 0, 2, 0, 3, 0, 4, 0, 5, 0, 0, 0x3f, 0}},
		{"sos_len_mismatch_ns", []byte{0xff, 0xd8, 0xff, 0xda, 0x00, 0x09, 0x01, 0x01, 0x00, 0x00, 0x3f, 0x00, 0x00}},
		{"trunc_exif_tiff", insertAfterSOI(base, truncTIFF)},
		{"bad_tiff_byte_order", insertAfterSOI(base, badOrderExif)},
		{"ifd0_lt_8", insertAfterSOI(base, badIFDOffExif)},
		{"ifd0_oob", insertAfterSOI(base, oobIFDOffExif)},
		{"missing_next_ifd_link", insertAfterSOI(base, missingNextLink)},
		{"duplicate_orientation", insertAfterSOI(base, dupOrientExif)},
		{"bad_type", insertAfterSOI(base, badTypeExif)},
		{"bad_count", insertAfterSOI(base, badCountExif)},
		{"bad_val_0", insertAfterSOI(base, badVal0Exif)},
		{"bad_val_9", insertAfterSOI(base, badVal9Exif)},
		{"one_good_one_bad_app1", insertAfterSOI(base, append(goodExif, badVal9Exif...))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.name == "missing_soi_direct" {
				_, err = planJPEGNeutralizeOrientation(tc.data)
			} else {
				_, err = PlanNeutralizeOrientation(tc.data)
			}
			if !errors.Is(err, ErrMalformedContainer) {
				t.Fatalf("%s err = %v, want ErrMalformedContainer", tc.name, err)
			}
		})
	}
}

func TestPlanPNGStripEXIF(t *testing.T) {
	base := makeTestPNG(t, 3, 2)
	srcImg, err := png.Decode(bytes.NewReader(base))
	if err != nil {
		t.Fatalf("png.Decode(base): %v", err)
	}
	// Build PNG with eXIf before IDAT, empty eXIf, lookalike EXIF/exif kept, and non-spec eXIf after IDAT.
	chunks := splitPNGChunks(t, base)
	var assembled bytes.Buffer
	assembled.WriteString(pngSignature)
	assembled.Write(chunks[0]) // IHDR
	assembled.Write(makePNGChunk("eXIf", []byte("II\x2a\x00\x08\x00\x00\x00")))
	assembled.Write(makePNGChunk("eXIf", nil))
	assembled.Write(makePNGChunk("EXIF", []byte("keep-upper")))
	assembled.Write(makePNGChunk("exif", []byte("keep-lower")))
	for _, ch := range chunks[1 : len(chunks)-1] {
		assembled.Write(ch)
	}
	assembled.Write(makePNGChunk("eXIf", []byte("after-idat")))
	assembled.Write(chunks[len(chunks)-1]) // IEND

	data := assembled.Bytes()
	plan, err := PlanNeutralizeOrientation(data)
	if err != nil {
		t.Fatalf("PlanNeutralizeOrientation(png) err = %v", err)
	}
	if len(plan.Ops) != 3 {
		t.Fatalf("png ops = %d, want 3 (all eXIf chunks)", len(plan.Ops))
	}
	out, err := Apply(data, plan)
	if err != nil {
		t.Fatalf("Apply(png) err = %v", err)
	}
	if bytes.Contains(out, []byte("eXIf")) {
		t.Fatal("patched png still contains eXIf chunk")
	}
	if !bytes.Contains(out, []byte("EXIF")) || !bytes.Contains(out, []byte("exif")) {
		t.Fatal("case-sensitive lookalike chunk was erroneously stripped")
	}
	decoded, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("png.Decode(patched) err = %v", err)
	}
	if decoded.Bounds() != srcImg.Bounds() {
		t.Fatalf("png bounds mismatch after strip: got %v, want %v", decoded.Bounds(), srcImg.Bounds())
	}
	b := srcImg.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if decoded.At(x, y) != srcImg.At(x, y) {
				t.Fatalf("png pixel mismatch at (%d,%d): got %v, want %v", x, y, decoded.At(x, y), srcImg.At(x, y))
			}
		}
	}
	if replan, err := PlanNeutralizeOrientation(out); err != nil || len(replan.Ops) != 0 {
		t.Fatalf("png replan = (%+v, %v), want 0 ops", replan, err)
	}

	// Clean PNG without eXIf yields empty plan.
	cleanPlan, err := PlanNeutralizeOrientation(base)
	if err != nil || len(cleanPlan.Ops) != 0 {
		t.Fatalf("clean png plan = (%+v, %v), want 0 ops", cleanPlan, err)
	}

	// Malformed PNGs fail closed.
	msbLen := append([]byte(pngSignature), 0x80, 0x00, 0x00, 0x01, 'I', 'H', 'D', 'R', 0, 0, 0, 0)
	truncChunk := append([]byte(pngSignature), 0x00, 0x00, 0x00, 0x20, 'I', 'H', 'D', 'R', 0, 0, 0, 0)
	wrongFirst := append(append([]byte(pngSignature), makePNGChunk("tEXt", []byte("hi"))...), makePNGChunk("IEND", nil)...)
	badIHDRLen := append(append([]byte(pngSignature), makePNGChunk("IHDR", []byte{1, 2, 3})...), makePNGChunk("IEND", nil)...)
	dupIHDR := append(append(append([]byte(pngSignature), chunks[0]...), chunks[0]...), makePNGChunk("IEND", nil)...)
	nonZeroIEND := append(append([]byte(pngSignature), chunks[0]...), makePNGChunk("IEND", []byte{1})...)
	trailingIEND := append(bytes.Clone(base), 0x00)
	missingIEND := base[:len(base)-12]
	truncHeader := append([]byte(pngSignature), 0, 0, 0, 0, 'I')

	badCases := []struct {
		name string
		data []byte
	}{
		{"bad_sig_direct", []byte("nope")},
		{"trunc_chunk_header", truncHeader},
		{"msb_length_set", msbLen},
		{"chunk_oob", truncChunk},
		{"first_not_ihdr", wrongFirst},
		{"ihdr_wrong_len", badIHDRLen},
		{"duplicate_ihdr", dupIHDR},
		{"nonzero_iend", nonZeroIEND},
		{"trailing_after_iend", trailingIEND},
		{"missing_iend", missingIEND},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.name == "bad_sig_direct" {
				_, err = planPNGStripEXIF(tc.data)
			} else {
				_, err = PlanNeutralizeOrientation(tc.data)
			}
			if !errors.Is(err, ErrMalformedContainer) {
				t.Fatalf("%s err = %v, want ErrMalformedContainer", tc.name, err)
			}
		})
	}
}

func TestPlanWebPStripEXIF(t *testing.T) {
	// Simple VP8 / VP8L pass through untouched (including odd payload with 0x00 pad).
	simpleVP8Odd := buildWebP(t, buildWebPChunk("VP8 ", append(makeVP8Keyframe(2, 2), 0xaa)))
	simpleVP8LEven := buildWebP(t, buildWebPChunk("VP8L", append(makeVP8LPayload(2, 2), 0x00)))
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"simple_vp8_odd", simpleVP8Odd},
		{"simple_vp8l_even", simpleVP8LEven},
	} {
		plan, err := PlanNeutralizeOrientation(tc.data)
		if err != nil || len(plan.Ops) != 0 || plan.OutputLen != uint64(len(tc.data)) {
			t.Fatalf("%s plan = (%+v, %v), want 0 ops", tc.name, plan, err)
		}
	}

	// VP8X with ICCP, odd EXIF, ALPH, VP8 , even EXIF, XMP (out-of-order metadata).
	iccp := buildWebPChunk("ICCP", []byte{1, 2, 3, 4})
	exifOdd := buildWebPChunk("EXIF", []byte{10, 11, 12}) // 8 + 3 + 1 pad = 12
	alph := buildWebPChunk("ALPH", []byte{0x00, 0x01})
	vp8 := buildWebPChunk("VP8 ", makeVP8Keyframe(4, 3))
	exifEven := buildWebPChunk("EXIF", []byte{20, 21, 22, 23}) // 8 + 4 = 12
	xmp := buildWebPChunk("XMP ", []byte("<x/>"))
	origFlags := byte(0x20 | 0x10 | webpFlagEXIF | 0x04) // ICCP | Alpha | EXIF | XMP
	vp8x := buildWebP(t, buildWebPVP8X(origFlags, 4, 3), iccp, exifOdd, alph, vp8, exifEven, xmp)

	plan, err := PlanNeutralizeOrientation(vp8x)
	if err != nil {
		t.Fatalf("PlanNeutralizeOrientation(vp8x) err = %v", err)
	}
	out, err := Apply(vp8x, plan)
	if err != nil {
		t.Fatalf("Apply(vp8x) err = %v", err)
	}
	want := buildWebP(t, buildWebPVP8X(origFlags&^webpFlagEXIF, 4, 3), iccp, alph, vp8, xmp)
	if !bytes.Equal(out, want) {
		t.Fatalf("patched vp8x mismatch:\n got len=%d flags=0x%02x riff=%d\nwant len=%d flags=0x%02x riff=%d",
			len(out), out[20], binary.LittleEndian.Uint32(out[4:8]),
			len(want), want[20], binary.LittleEndian.Uint32(want[4:8]))
	}
	if replan, err := PlanNeutralizeOrientation(out); err != nil || len(replan.Ops) != 0 {
		t.Fatalf("vp8x replan = (%+v, %v), want 0 ops", replan, err)
	}

	// Dirty EXIF flag with no EXIF chunk clears only bit 0x08 at offset 20.
	dirtyFlags := byte(0x20 | webpFlagEXIF | 0x04)
	dirtyVP8X := buildWebP(t, buildWebPVP8X(dirtyFlags, 4, 3), vp8)
	dirtyPlan, err := PlanNeutralizeOrientation(dirtyVP8X)
	if err != nil || len(dirtyPlan.Ops) != 1 {
		t.Fatalf("dirty VP8X plan = (%+v, %v), want 1 op", dirtyPlan, err)
	}
	dirtyOut, err := Apply(dirtyVP8X, dirtyPlan)
	if err != nil {
		t.Fatalf("Apply(dirtyVP8X) err = %v", err)
	}
	if dirtyOut[20] != dirtyFlags&^webpFlagEXIF || !bytes.Equal(dirtyOut[4:8], dirtyVP8X[4:8]) {
		t.Fatalf("dirty VP8X out flags=0x%02x riff=%x, want flags=0x%02x riff=%x", dirtyOut[20], dirtyOut[4:8], dirtyFlags&^webpFlagEXIF, dirtyVP8X[4:8])
	}

	// EXIF chunk present even when VP8X EXIF flag was unset still strips chunk and updates RIFF size.
	unsetFlagWithExif := buildWebP(t, buildWebPVP8X(0x04, 4, 3), vp8, exifOdd)
	unsetPlan, err := PlanNeutralizeOrientation(unsetFlagWithExif)
	if err != nil {
		t.Fatalf("unset flag with EXIF err = %v", err)
	}
	unsetOut, err := Apply(unsetFlagWithExif, unsetPlan)
	if err != nil {
		t.Fatalf("Apply(unset flag) err = %v", err)
	}
	wantUnset := buildWebP(t, buildWebPVP8X(0x04, 4, 3), vp8)
	if !bytes.Equal(unsetOut, wantUnset) {
		t.Fatalf("unset flag patched mismatch")
	}

	// Clean VP8X without EXIF chunk or flag returns empty plan.
	cleanVP8X := buildWebP(t, buildWebPVP8X(0x04, 4, 3), vp8, xmp)
	cleanPlan, err := PlanNeutralizeOrientation(cleanVP8X)
	if err != nil || len(cleanPlan.Ops) != 0 {
		t.Fatalf("clean VP8X plan = (%+v, %v), want 0 ops", cleanPlan, err)
	}
}

func TestPlanWebPMalformedAndAnimatedRejected(t *testing.T) {
	vp8 := buildWebPChunk("VP8 ", makeVP8Keyframe(2, 2))
	exifOddNoPad := []byte{'E', 'X', 'I', 'F', 1, 0, 0, 0, 0xaa}
	exifOddNonZeroPad := []byte{'E', 'X', 'I', 'F', 1, 0, 0, 0, 0xaa, 0x01}
	badVP8XSize := buildWebPChunk("VP8X", []byte{0, 0, 0, 0, 0, 0, 0, 0, 0})

	malformed := []struct {
		name string
		data []byte
		want error
	}{
		{"bad_riff_header_direct", []byte("RIFF\x04\x00\x00\x00NOPE"), ErrMalformedContainer},
		{"riff_size_lt_4", []byte("RIFF\x03\x00\x00\x00WEBP"), ErrMalformedContainer},
		{"riff_size_mismatch", append(buildWebP(t, vp8), 0x00), ErrMalformedContainer},
		{"trunc_first_chunk_direct", []byte("RIFF\x06\x00\x00\x00WEBPVP"), ErrMalformedContainer},
		{"simple_trailing_exif", buildWebP(t, vp8, buildWebPChunk("EXIF", []byte{1, 2})), ErrMalformedContainer},
		{"trunc_chunk_header", buildWebP(t, buildWebPVP8X(0x00, 2, 2), vp8, []byte("EXIF\x01")), ErrMalformedContainer},
		{"trunc_chunk_payload", buildWebP(t, buildWebPVP8X(0x00, 2, 2), vp8, []byte("EXIF\x08\x00\x00\x00\x01\x02")), ErrMalformedContainer},
		{"missing_odd_pad", buildWebP(t, buildWebPVP8X(webpFlagEXIF, 2, 2), vp8, exifOddNoPad), ErrMalformedContainer},
		{"nonzero_odd_pad", buildWebP(t, buildWebPVP8X(webpFlagEXIF, 2, 2), vp8, exifOddNonZeroPad), ErrMalformedContainer},
		{"vp8x_bad_size", buildWebP(t, badVP8XSize), ErrMalformedContainer},
		{"duplicate_vp8x_chunk", buildWebP(t, buildWebPVP8X(0x00, 2, 2), buildWebPVP8X(0x00, 2, 2), vp8), ErrMalformedContainer},
		{"unknown_primary_direct", buildWebP(t, buildWebPChunk("JUNK", []byte{1, 2})), ErrMalformedContainer},
		{"anim_flag_direct", buildWebP(t, buildWebPVP8X(webpFlagAnimation, 2, 2), vp8), image.ErrFormat},
		{"anim_chunk", buildWebP(t, buildWebPVP8X(0x00, 2, 2), buildWebPChunk("ANIM", make([]byte, 6)), vp8), image.ErrFormat},
		{"anmf_chunk", buildWebP(t, buildWebPVP8X(0x00, 2, 2), buildWebPChunk("ANMF", make([]byte, 16)), vp8), image.ErrFormat},
	}
	for _, tc := range malformed {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			switch tc.name {
			case "bad_riff_header_direct", "riff_size_lt_4", "trunc_first_chunk_direct", "unknown_primary_direct", "anim_flag_direct":
				_, err = planWebPStripEXIF(tc.data)
			default:
				_, err = PlanNeutralizeOrientation(tc.data)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("%s err = %v, want %v", tc.name, err, tc.want)
			}
		})
	}

	// Defensive guard: removed EXIF bytes exceeding riffSize-4 fail closed.
	exifOnly := buildWebP(t, buildWebPVP8X(webpFlagEXIF, 2, 2), buildWebPChunk("EXIF", []byte{1, 2}))
	if _, err := planWebPVP8XStripEXIF(exifOnly, uint64(len(exifOnly)), 4, 10, 30); !errors.Is(err, ErrMalformedContainer) {
		t.Fatalf("removed > riffSize-4 err = %v, want ErrMalformedContainer", err)
	}
}

func TestPlanOtherContainers(t *testing.T) {
	gifData := []byte("GIF89a\x01\x00\x01\x00")
	plan, err := PlanNeutralizeOrientation(gifData)
	if err != nil || len(plan.Ops) != 0 || plan.OutputLen != uint64(len(gifData)) {
		t.Fatalf("GIF plan = (%+v, %v), want empty plan", plan, err)
	}
	bmpData := []byte("BM\x00\x00\x00\x00")
	plan, err = PlanNeutralizeOrientation(bmpData)
	if err != nil || len(plan.Ops) != 0 || plan.OutputLen != uint64(len(bmpData)) {
		t.Fatalf("BMP plan = (%+v, %v), want empty plan", plan, err)
	}
	if _, err := PlanNeutralizeOrientation([]byte("II\x2a\x00\x08\x00\x00\x00")); !errors.Is(err, ErrUnsupportedContainer) {
		t.Fatalf("TIFF err = %v, want ErrUnsupportedContainer", err)
	}
	if _, err := PlanNeutralizeOrientation([]byte("not an image")); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("unknown err = %v, want image.ErrFormat", err)
	}
}

// --- Test fixture helpers ---

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x * 40), G: uint8(y * 60), B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x * 50), G: uint8(y * 80), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

type exifTagSpec struct {
	tag   uint16
	typ   uint16
	count uint32
	val   uint16
}

func makeJPEGSegment(marker byte, payload []byte) []byte {
	out := make([]byte, 4+len(payload))
	out[0] = 0xff
	out[1] = marker
	binary.BigEndian.PutUint16(out[2:4], uint16(len(payload)+2))
	copy(out[4:], payload)
	return out
}

func makeJPEGAPP1Exif(le bool, tags []exifTagSpec) ([]byte, []int) {
	var bo binary.ByteOrder = binary.BigEndian
	order := "MM\x00\x2a"
	if le {
		bo = binary.LittleEndian
		order = "II\x2a\x00"
	}
	var payload bytes.Buffer
	payload.WriteString(jpegExifPrefix)
	payload.WriteString(order)
	var u32 [4]byte
	bo.PutUint32(u32[:], 8)
	payload.Write(u32[:])
	var u16 [2]byte
	bo.PutUint16(u16[:], uint16(len(tags)))
	payload.Write(u16[:])
	var valOffsets []int
	for _, spec := range tags {
		entryStart := 4 + payload.Len() // relative to segment start (marker+len = 4)
		var entry [12]byte
		bo.PutUint16(entry[0:2], spec.tag)
		bo.PutUint16(entry[2:4], spec.typ)
		bo.PutUint32(entry[4:8], spec.count)
		bo.PutUint16(entry[8:10], spec.val)
		payload.Write(entry[:])
		if spec.tag == 0x0112 {
			valOffsets = append(valOffsets, entryStart+8)
		}
	}
	bo.PutUint32(u32[:], 0)
	payload.Write(u32[:])
	return makeJPEGSegment(0xe1, payload.Bytes()), valOffsets
}

func insertAfterSOI(jpegBytes, extra []byte) []byte {
	out := make([]byte, 0, len(jpegBytes)+len(extra))
	out = append(out, jpegBytes[:2]...)
	out = append(out, extra...)
	out = append(out, jpegBytes[2:]...)
	return out
}

func makePNGChunk(typ string, payload []byte) []byte {
	out := make([]byte, 12+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(payload)))
	copy(out[4:8], typ)
	copy(out[8:8+len(payload)], payload)
	sum := crc32.ChecksumIEEE(out[4 : 8+len(payload)])
	binary.BigEndian.PutUint32(out[8+len(payload):], sum)
	return out
}

func splitPNGChunks(t *testing.T, data []byte) [][]byte {
	t.Helper()
	var chunks [][]byte
	pos := 8
	for pos < len(data) {
		n := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		end := pos + 12 + n
		chunks = append(chunks, data[pos:end])
		pos = end
	}
	return chunks
}

func buildWebPChunk(fourCC string, payload []byte) []byte {
	pad := len(payload) & 1
	out := make([]byte, 8+len(payload)+pad)
	copy(out[0:4], fourCC)
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(payload)))
	copy(out[8:8+len(payload)], payload)
	return out
}

func buildWebPVP8X(flags byte, w, h int) []byte {
	var payload [10]byte
	payload[0] = flags
	w1 := uint32(w - 1)
	h1 := uint32(h - 1)
	payload[4] = byte(w1)
	payload[5] = byte(w1 >> 8)
	payload[6] = byte(w1 >> 16)
	payload[7] = byte(h1)
	payload[8] = byte(h1 >> 8)
	payload[9] = byte(h1 >> 16)
	return buildWebPChunk("VP8X", payload[:])
}

func buildWebP(t *testing.T, chunks ...[]byte) []byte {
	t.Helper()
	bodyLen := 4 // "WEBP"
	for _, ch := range chunks {
		bodyLen += len(ch)
	}
	out := make([]byte, 0, 8+bodyLen)
	out = append(out, "RIFF"...)
	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], uint32(bodyLen))
	out = append(out, u32[:]...)
	out = append(out, "WEBP"...)
	for _, ch := range chunks {
		out = append(out, ch...)
	}
	return out
}

func makeVP8LPayload(w, h int) []byte {
	var payload [5]byte
	payload[0] = 0x2f
	bits := uint32(w-1) | (uint32(h-1) << 14)
	binary.LittleEndian.PutUint32(payload[1:5], bits)
	return payload[:]
}

func makeVP8Keyframe(w, h int) []byte {
	var payload [10]byte
	payload[0] = 0x00 // keyframe bit = 0
	payload[3] = 0x9d
	payload[4] = 0x01
	payload[5] = 0x2a
	binary.LittleEndian.PutUint16(payload[6:8], uint16(w))
	binary.LittleEndian.PutUint16(payload[8:10], uint16(h))
	return payload[:]
}
