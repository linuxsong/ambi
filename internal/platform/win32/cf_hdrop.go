package win32

import (
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	dropFilesHeaderSize = 20
	// Allow UTF-16LE expansion of ASCII paths plus the double NUL terminator.
	maxHDROPBytes = platform.MaxDataPackageBytes*2 + dropFilesHeaderSize + 4
)

// parseHDROP decodes a Windows DROPFILES (CF_HDROP) memory block into file paths.
// It supports both Unicode (fWide != 0, UTF-16LE double-NUL list) and legacy
// ANSI/UTF-8 byte-per-character double-NUL lists (fWide == 0).
func parseHDROP(raw []byte) ([]string, error) {
	if len(raw) < dropFilesHeaderSize {
		return nil, errors.New("win32: truncated DROPFILES header")
	}
	if len(raw) > maxHDROPBytes {
		return nil, platform.ErrDataTooLarge
	}
	offset := binary.LittleEndian.Uint32(raw[0:4])
	fWide := binary.LittleEndian.Uint32(raw[16:20]) != 0
	if int(offset) < dropFilesHeaderSize || int(offset) > len(raw) {
		return nil, errors.New("win32: invalid DROPFILES pFiles offset")
	}
	files := decodeHDROPPaths(raw[offset:], fWide)
	if err := platform.ValidateReadableClipboardData(platform.ClipboardData{Files: files}); err != nil {
		return nil, err
	}
	return files, nil
}

func decodeHDROPPaths(body []byte, fWide bool) []string {
	if fWide {
		var files []string
		var cur []uint16
		for i := 0; i+1 < len(body); i += 2 {
			u := binary.LittleEndian.Uint16(body[i : i+2])
			if u == 0 {
				if len(cur) == 0 {
					break
				}
				files = append(files, string(utf16.Decode(cur)))
				cur = cur[:0]
				continue
			}
			cur = append(cur, u)
		}
		if len(cur) > 0 {
			files = append(files, string(utf16.Decode(cur)))
		}
		return files
	}
	var files []string
	start := 0
	terminated := false
	for i, b := range body {
		if b != 0 {
			continue
		}
		if i == start {
			terminated = true
			break
		}
		files = append(files, string(body[start:i]))
		start = i + 1
	}
	if !terminated && start < len(body) {
		if s := string(body[start:]); s != "" {
			files = append(files, s)
		}
	}
	return files
}

// encodeHDROP builds a Unicode (fWide = 1) DROPFILES buffer for paths.
// It returns nil when paths contains no non-empty path entries.
func encodeHDROP(paths []string) []byte {
	var units []uint16
	for _, p := range paths {
		p = strings.ReplaceAll(p, "\x00", "")
		if p == "" {
			continue
		}
		units = append(units, utf16.Encode([]rune(p))...)
		units = append(units, 0)
	}
	if len(units) == 0 {
		return nil
	}
	units = append(units, 0)
	out := make([]byte, dropFilesHeaderSize+len(units)*2)
	binary.LittleEndian.PutUint32(out[0:4], dropFilesHeaderSize)
	binary.LittleEndian.PutUint32(out[16:20], 1) // fWide = TRUE
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[dropFilesHeaderSize+i*2:], u)
	}
	return out
}
