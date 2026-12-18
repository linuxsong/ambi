package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

const vsFFPrerelease uint32 = 0x00000002

func hasPrereleaseTag(version string) bool {
	core := version
	if i := strings.IndexByte(core, '+'); i >= 0 {
		core = core[:i]
	}
	return strings.ContainsAny(core, "-~")
}

// versionQuads parses a version string like "1.2.3", "1.2.3-rc.1+build.7", or
// "1.2.3~beta.1" into four 16-bit Windows PE version components, incorporating
// buildNumber into the fourth slot when > 0 and reporting whether a prerelease
// tag is present.
func versionQuads(version string, buildNumber int) (quads [4]uint16, prerelease bool, err error) {
	if buildNumber < 0 || buildNumber > 65535 {
		return quads, false, fmt.Errorf("invalid -build-number %d: want 0..65535", buildNumber)
	}
	prerelease = hasPrereleaseTag(version)
	number := version
	if i := strings.IndexAny(version, "-+~"); i >= 0 {
		number = version[:i]
	}
	parts := strings.Split(number, ".")
	if len(parts) > len(quads) {
		return quads, false, fmt.Errorf("invalid Windows -version %q: want one to four decimal numbers in 0..65535, optionally followed by -label or +metadata", version)
	}
	for i, part := range parts {
		n, parseErr := strconv.ParseUint(part, 10, 16)
		if parseErr != nil {
			return quads, false, fmt.Errorf("invalid Windows -version %q: want one to four decimal numbers in 0..65535, optionally followed by -label or +metadata", version)
		}
		quads[i] = uint16(n)
	}
	if buildNumber > 0 {
		if len(parts) == 4 && int(quads[3]) != buildNumber {
			return quads, false, fmt.Errorf("-build-number %d conflicts with four-part -version %q", buildNumber, version)
		}
		quads[3] = uint16(buildNumber)
	}
	return quads, prerelease, nil
}

// fixedVersion packs up to four decimal components into the two DWORDs of
// VS_FIXEDFILEINFO. Release labels and build metadata are text only.
func fixedVersion(version string) (ms, ls uint32, err error) {
	quads, _, err := versionQuads(version, 0)
	if err != nil {
		return 0, 0, err
	}
	return uint32(quads[0])<<16 | uint32(quads[1]), uint32(quads[2])<<16 | uint32(quads[3]), nil
}

func versionResource(s spec) ([]byte, error) {
	quads, prerelease, err := versionQuads(s.Version, s.BuildNumber)
	if err != nil {
		return nil, err
	}
	ms := uint32(quads[0])<<16 | uint32(quads[1])
	ls := uint32(quads[2])<<16 | uint32(quads[3])
	var flags uint32
	if prerelease {
		flags |= vsFFPrerelease
	}
	var fixed []byte
	for _, word := range [...]uint32{
		0xfeef04bd, 0x00010000, // signature, structure version
		ms, ls, ms, ls, // file version, product version
		0x3f, flags, 0x00040004, 1, 0, 0, 0, // flags mask, flags, NT/Win32, app, subtype, date
	} {
		fixed = littleEndian.AppendUint32(fixed, word)
	}
	internalName := s.Exe
	if s.ID != "" {
		internalName = s.ID
	}
	var originalFilename string
	if s.Exe != "" {
		originalFilename = s.Exe + ".exe"
	}
	var fields [][]byte
	for _, field := range [][2]string{
		{"CompanyName", ""}, {"FileDescription", s.Description}, {"FileVersion", s.Version},
		{"InternalName", internalName}, {"LegalCopyright", ""}, {"OriginalFilename", originalFilename},
		{"ProductName", s.Name}, {"ProductVersion", s.Version},
	} {
		fields = append(fields, versionBlock(field[0], 1, utf16Value(field[1])))
	}
	// The translation pair identifies the English/Unicode string table.
	stringInfo := versionBlock("StringFileInfo", 1, nil, versionBlock("040904B0", 1, nil, fields...))
	varInfo := versionBlock("VarFileInfo", 1, nil, versionBlock("Translation", 0, []byte{0x09, 0x04, 0xb0, 0x04}))
	root := versionBlock("VS_VERSION_INFO", 0, fixed, stringInfo, varInfo)
	if len(root) > math.MaxUint16 {
		return nil, fmt.Errorf("Windows version information exceeds %d bytes", math.MaxUint16)
	}
	return root, nil
}

func utf16Value(s string) []byte {
	var result []byte
	for _, unit := range utf16.Encode([]rune(s)) {
		result = littleEndian.AppendUint16(result, unit)
	}
	return littleEndian.AppendUint16(result, 0)
}

// Every version block starts with its byte length, value length, value
// type and UTF-16 key. The value and each child start on a DWORD boundary.
func versionBlock(key string, valueType uint16, value []byte, children ...[]byte) []byte {
	length := len(value)
	if valueType == 1 {
		length /= 2 // text length counts UTF-16 units including NUL
	}
	var b []byte
	b = littleEndian.AppendUint16(b, 0) // filled below with total byte length
	b = littleEndian.AppendUint16(b, uint16(length))
	b = littleEndian.AppendUint16(b, valueType)
	b = append(b, utf16Value(key)...)
	if len(value) != 0 {
		b = append(alignDWORD(b), value...)
	}
	for _, child := range children {
		b = append(alignDWORD(b), child...)
	}
	littleEndian.PutUint16(b, uint16(len(b)))
	return b
}
