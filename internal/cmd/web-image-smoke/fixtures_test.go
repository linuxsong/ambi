//go:build js && wasm

package main

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"math"
	"testing"
)

func iccTagTable(t *testing.T, profile []byte) map[string][]byte {
	t.Helper()
	if got := binary.BigEndian.Uint32(profile[:4]); int(got) != len(profile) {
		t.Fatalf("profile size field = %d, want %d", got, len(profile))
	}
	count := int(binary.BigEndian.Uint32(profile[128:132]))
	tags := make(map[string][]byte, count)
	for i := range count {
		entry := profile[132+i*12 : 132+(i+1)*12]
		offset := int(binary.BigEndian.Uint32(entry[4:8]))
		size := int(binary.BigEndian.Uint32(entry[8:12]))
		if offset%4 != 0 || offset+size > len(profile) {
			t.Fatalf("tag %q offset=%d size=%d is misaligned or out of range (profile %d bytes)", entry[:4], offset, size, len(profile))
		}
		tags[string(entry[:4])] = profile[offset : offset+size]
	}
	return tags
}

func s15(raw []byte) float64 {
	return float64(int32(binary.BigEndian.Uint32(raw))) / 65536
}

func TestDisplayP3ICCIsSpecValidV4(t *testing.T) {
	profile := displayP3ICC()
	if got := binary.BigEndian.Uint32(profile[8:12]); got != 0x04000000 {
		t.Fatalf("profile version = %#x, want 0x04000000", got)
	}
	tags := iccTagTable(t, profile)
	for _, name := range []string{"desc", "cprt", "wtpt", "chad", "rXYZ", "gXYZ", "bXYZ", "rTRC", "gTRC", "bTRC"} {
		if tags[name] == nil {
			t.Fatalf("missing required v4 tag %q", name)
		}
	}
	for _, name := range []string{"desc", "cprt"} {
		if string(tags[name][:4]) != "mluc" {
			t.Errorf("tag %q type = %q, want mluc", name, tags[name][:4])
		}
	}
	for _, name := range []string{"rTRC", "gTRC", "bTRC"} {
		para := tags[name]
		if len(para) != 32 || string(para[:4]) != "para" || binary.BigEndian.Uint16(para[8:10]) != 3 {
			t.Fatalf("tag %q = %d bytes type %q function %d, want 32-byte para function 3", name, len(para), para[:4], binary.BigEndian.Uint16(para[8:10]))
		}
	}
	// Bradford D50-adapted Display P3 colorants (ICC Display P3 reference values).
	want := map[string][3]float64{
		"rXYZ": {0.5151, 0.2412, -0.0011},
		"gXYZ": {0.2920, 0.6922, 0.0419},
		"bXYZ": {0.1571, 0.0666, 0.7841},
	}
	for name, xyz := range want {
		data := tags[name]
		if string(data[:4]) != "XYZ " || len(data) != 20 {
			t.Fatalf("tag %q = %q (%d bytes)", name, data[:4], len(data))
		}
		for i, wantValue := range xyz {
			if got := s15(data[8+i*4:]); math.Abs(got-wantValue) > 0.0015 {
				t.Errorf("%s[%d] = %.5f, want %.4f", name, i, got, wantValue)
			}
		}
	}
	if got := s15(tags["rXYZ"][16:]); got >= 0 {
		t.Errorf("rXYZ Z = %v, want the negative value that needs signed s15Fixed16 encoding", got)
	}
	// The adapted primaries must sum to the D50 white in the PCS.
	var sum [3]float64
	for _, name := range []string{"rXYZ", "gXYZ", "bXYZ"} {
		for i := range sum {
			sum[i] += s15(tags[name][8+i*4:])
		}
	}
	for i, wantValue := range whiteD50 {
		if math.Abs(sum[i]-wantValue) > 0.002 {
			t.Errorf("primaries sum[%d] = %.5f, want D50 white %.5f", i, sum[i], wantValue)
		}
	}
}

func TestFourColorJPEGQuadrants(t *testing.T) {
	data, err := fourColorJPEG(1)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 64 || b.Dy() != 32 {
		t.Fatalf("bounds = %v, want 64x32", b)
	}
	points := [4][2]int{{16, 8}, {48, 8}, {16, 24}, {48, 24}}
	want := [4]struct{ r, g, b uint32 }{{255, 0, 0}, {0, 255, 0}, {0, 0, 255}, {255, 255, 0}}
	for i, pt := range points {
		r, g, b, _ := img.At(pt[0], pt[1]).RGBA()
		got := struct{ r, g, b uint32 }{r >> 8, g >> 8, b >> 8}
		if math.Abs(float64(got.r)-float64(want[i].r)) > 40 || math.Abs(float64(got.g)-float64(want[i].g)) > 40 || math.Abs(float64(got.b)-float64(want[i].b)) > 40 {
			t.Errorf("quadrant %d = %+v, want %+v", i, got, want[i])
		}
	}
	// The eight orientation layouts must all differ.
	seen := map[[4]uint32]uint16{}
	colorID := func(c [4]uint8) uint32 { return uint32(c[0])<<16 | uint32(c[1])<<8 | uint32(c[2]) }
	for orientation := uint16(1); orientation <= 8; orientation++ {
		var key [4]uint32
		for i, c := range jpegQuadrants[orientation] {
			key[i] = colorID([4]uint8{c.R, c.G, c.B, c.A})
		}
		if prev, dup := seen[key]; dup {
			t.Fatalf("orientation %d layout equals orientation %d", orientation, prev)
		}
		seen[key] = orientation
	}
}
