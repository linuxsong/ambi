package win32

import (
	"encoding/binary"
	"errors"
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestCFHDROPRoundTripAndBoundaries(t *testing.T) {
	paths := []string{
		`C:\Users\alice\Documents\hello world.txt`,
		`\\server\share\测试 目录\file 😀.md`,
		`D:\single.log`,
	}
	buf := encodeHDROP(paths)
	got, err := parseHDROP(buf)
	if err != nil {
		t.Fatalf("parseHDROP(valid) error: %v", err)
	}
	if !reflect.DeepEqual(got, paths) {
		t.Fatalf("parseHDROP(valid) = %q, want %q", got, paths)
	}

	// Empty or sanitized-to-empty lists return nil without emitting CF_HDROP.
	if emptyBuf := encodeHDROP(nil); emptyBuf != nil {
		t.Fatalf("encodeHDROP(nil) = %x, want nil", emptyBuf)
	}
	if blankBuf := encodeHDROP([]string{"", "\x00"}); blankBuf != nil {
		t.Fatalf("encodeHDROP(blank) = %x, want nil", blankBuf)
	}

	// Well-formed empty DROPFILES payload (double NUL only) decodes to (nil, nil).
	emptyDrop := make([]byte, dropFilesHeaderSize+2)
	binary.LittleEndian.PutUint32(emptyDrop[0:4], dropFilesHeaderSize)
	binary.LittleEndian.PutUint32(emptyDrop[16:20], 1)
	gotEmpty, err := parseHDROP(emptyDrop)
	if err != nil || len(gotEmpty) != 0 {
		t.Fatalf("parseHDROP(empty) = (%v, %v), want (nil, nil)", gotEmpty, err)
	}

	// Non-zero pFiles extra header padding + double-NUL stopping before trailing garbage.
	padded := make([]byte, 8+len(buf))
	copy(padded[0:20], buf[0:20])
	binary.LittleEndian.PutUint32(padded[0:4], 28)
	copy(padded[28:], buf[20:])
	padded = append(padded, 'X', 0, 'Y', 0)
	gotPadded, err := parseHDROP(padded)
	if err != nil || !reflect.DeepEqual(gotPadded, paths) {
		t.Fatalf("parseHDROP(padded+trailing) = (%q, %v)", gotPadded, err)
	}

	// Legacy ANSI mode (fWide == 0).
	ansi := make([]byte, dropFilesHeaderSize)
	binary.LittleEndian.PutUint32(ansi[0:4], dropFilesHeaderSize)
	ansi = append(ansi, []byte("C:\\a.txt\x00D:\\dir\\b c.pdf\x00\x00ignored\x00")...)
	gotANSI, err := parseHDROP(ansi)
	if err != nil || !reflect.DeepEqual(gotANSI, []string{`C:\a.txt`, `D:\dir\b c.pdf`}) {
		t.Fatalf("parseHDROP(ANSI) = (%q, %v)", gotANSI, err)
	}

	// Missing terminating NUL on non-empty entry should still yield clean entry.
	noTailNul := append([]byte(nil), buf[:len(buf)-4]...)
	gotNoTail, err := parseHDROP(noTailNul)
	if err != nil || !reflect.DeepEqual(gotNoTail, paths) {
		t.Fatalf("parseHDROP(noTailNul) = (%q, %v)", gotNoTail, err)
	}

	// Embedded NUL sanitization on encodeHDROP.
	sanitized := encodeHDROP([]string{"C:\\foo\x00bar.txt", "", "D:\\ok.txt"})
	gotSan, err := parseHDROP(sanitized)
	if err != nil || !reflect.DeepEqual(gotSan, []string{`C:\foobar.txt`, `D:\ok.txt`}) {
		t.Fatalf("parseHDROP(sanitized) = (%q, %v)", gotSan, err)
	}

	// Error cases.
	for name, bad := range map[string][]byte{
		"short header": make([]byte, 19),
		"pFiles < 20":  func() []byte { b := make([]byte, 24); binary.LittleEndian.PutUint32(b[0:4], 12); return b }(),
		"pFiles > len": func() []byte { b := make([]byte, 24); binary.LittleEndian.PutUint32(b[0:4], 30); return b }(),
	} {
		if res, err := parseHDROP(bad); err == nil {
			t.Errorf("%s: unexpectedly succeeded with %v", name, res)
		}
	}
}

func TestCFHDROPSizeLimits(t *testing.T) {
	const size = dropFilesHeaderSize + 2*platform.MaxDataPackageBytes + 4
	raw := make([]byte, size+1)
	binary.LittleEndian.PutUint32(raw, dropFilesHeaderSize)
	binary.LittleEndian.PutUint32(raw[16:], 1)
	for i := dropFilesHeaderSize; i < size-4; i += 2 {
		raw[i] = 'a'
	}
	files, err := parseHDROP(raw[:size])
	if err != nil || len(files) != 1 || len(files[0]) != platform.MaxDataPackageBytes {
		t.Fatalf("UTF-16LE at byte limit: %d files, %v", len(files), err)
	}
	if _, err := parseHDROP(raw); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Errorf("raw cap+1: %v", err)
	}
	raw[dropFilesHeaderSize] = 0xe9
	if _, err := parseHDROP(raw[:size]); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Errorf("decoded UTF-8 cap+1: %v", err)
	}
}
