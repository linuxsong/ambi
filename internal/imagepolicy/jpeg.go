package imagepolicy

import (
	"encoding/binary"
	"fmt"
)

const (
	jpegMarkerSOI  = 0xd8
	jpegMarkerEOI  = 0xd9
	jpegMarkerSOS  = 0xda
	jpegMarkerTEM  = 0x01
	jpegMarkerAPP1 = 0xe1
	jpegExifPrefix = "Exif\x00\x00"
	exifTagOrient  = 0x0112
	exifTypeShort  = 3
)

func planJPEGNeutralizeOrientation(data []byte) (PatchPlan, error) {
	if len(data) < 2 || data[0] != 0xff || data[1] != jpegMarkerSOI {
		return PatchPlan{}, fmt.Errorf("%w: jpeg missing SOI", ErrMalformedContainer)
	}
	var ops []ByteOp
	i := 2
	for i < len(data) {
		marker, next, err := readJPEGStrictMarker(data, i)
		if err != nil {
			return PatchPlan{}, err
		}
		if marker == jpegMarkerSOS {
			sosPayload, _, _, err := readJPEGSegment(data, next)
			if err != nil {
				return PatchPlan{}, err
			}
			if err := validateJPEGSOSHeader(sosPayload); err != nil {
				return PatchPlan{}, err
			}
			return NewPatchPlan(uint64(len(data)), ops)
		}
		if isJPEGStandaloneMarker(marker) {
			i = next
			continue
		}
		if marker == 0x00 || marker == jpegMarkerSOI || marker == jpegMarkerEOI {
			return PatchPlan{}, fmt.Errorf("%w: unexpected jpeg marker 0xff%02x before SOS", ErrMalformedContainer, marker)
		}
		payload, segStart, segEnd, err := readJPEGSegment(data, next)
		if err != nil {
			return PatchPlan{}, err
		}
		if marker == jpegMarkerAPP1 && len(payload) >= len(jpegExifPrefix) && string(payload[:len(jpegExifPrefix)]) == jpegExifPrefix {
			ops, err = appendJPEGExifOps(ops, payload, uint64(segStart))
			if err != nil {
				return PatchPlan{}, err
			}
		}
		i = segEnd
	}
	return PatchPlan{}, fmt.Errorf("%w: jpeg missing SOS before EOF", ErrMalformedContainer)
}

func readJPEGStrictMarker(data []byte, pos int) (marker byte, next int, err error) {
	if data[pos] != 0xff {
		return 0, 0, fmt.Errorf("%w: expected jpeg marker prefix at offset %d", ErrMalformedContainer, pos)
	}
	for pos < len(data) && data[pos] == 0xff {
		pos++
	}
	if pos >= len(data) {
		return 0, 0, fmt.Errorf("%w: unexpected EOF after jpeg marker prefix", ErrMalformedContainer)
	}
	return data[pos], pos + 1, nil
}

func isJPEGStandaloneMarker(marker byte) bool {
	return marker == jpegMarkerTEM || (marker >= 0xd0 && marker <= 0xd7)
}

func readJPEGSegment(data []byte, pos int) (payload []byte, payloadStart, segEnd int, err error) {
	if len(data)-pos < 2 {
		return nil, 0, 0, fmt.Errorf("%w: truncated jpeg segment length at offset %d", ErrMalformedContainer, pos)
	}
	segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
	if segLen < 2 || segLen > len(data)-pos {
		return nil, 0, 0, fmt.Errorf("%w: invalid jpeg segment length %d at offset %d", ErrMalformedContainer, segLen, pos)
	}
	payloadStart = pos + 2
	segEnd = pos + segLen
	return data[payloadStart:segEnd], payloadStart, segEnd, nil
}

// validateJPEGSOSHeader checks the ITU-T T.81 Table B.3 SOS header length
// invariant (Ls == 6 + 2*Ns, i.e., len(payload) == 4 + 2*Ns with 1 <= Ns <= 4)
// without scanning entropy-coded scan data after the header.
func validateJPEGSOSHeader(payload []byte) error {
	if len(payload) < 6 {
		return fmt.Errorf("%w: truncated jpeg SOS header payload len %d", ErrMalformedContainer, len(payload))
	}
	ns := int(payload[0])
	if ns < 1 || ns > 4 || len(payload) != 4+2*ns {
		return fmt.Errorf("%w: invalid jpeg SOS header Ns=%d payload len=%d", ErrMalformedContainer, ns, len(payload))
	}
	return nil
}

func appendJPEGExifOps(ops []ByteOp, payload []byte, payloadStart uint64) ([]ByteOp, error) {
	tiffData := payload[len(jpegExifPrefix):]
	tiffStart := payloadStart + uint64(len(jpegExifPrefix))
	bo, normalBytes, err := parseTIFFByteOrder(tiffData)
	if err != nil {
		return nil, err
	}
	ifd0 := uint64(bo.Uint32(tiffData[4:8]))
	if ifd0 < 8 || ifd0 > uint64(len(tiffData))-2 {
		return nil, fmt.Errorf("%w: exif IFD0 offset %d out of range", ErrMalformedContainer, ifd0)
	}
	numEntries := uint64(bo.Uint16(tiffData[ifd0 : ifd0+2]))
	entriesStart := ifd0 + 2
	// Require room for all 12-byte entries plus the trailing 4-byte next-IFD link.
	tableEnd := entriesStart + numEntries*12
	if tableEnd+4 > uint64(len(tiffData)) {
		return nil, fmt.Errorf("%w: exif IFD0 table exceeds APP1 bounds", ErrMalformedContainer)
	}
	op, hasOp, err := findIFD0OrientationOp(bo, normalBytes, tiffData, tiffStart, entriesStart, numEntries)
	if err != nil {
		return nil, err
	}
	if hasOp {
		ops = append(ops, op)
	}
	return ops, nil
}

func parseTIFFByteOrder(tiffData []byte) (binary.ByteOrder, [2]byte, error) {
	if len(tiffData) < 8 {
		return nil, [2]byte{}, fmt.Errorf("%w: truncated exif TIFF header", ErrMalformedContainer)
	}
	switch string(tiffData[:4]) {
	case "II\x2a\x00":
		return binary.LittleEndian, [2]byte{0x01, 0x00}, nil
	case "MM\x00\x2a":
		return binary.BigEndian, [2]byte{0x00, 0x01}, nil
	default:
		return nil, [2]byte{}, fmt.Errorf("%w: invalid exif TIFF byte order", ErrMalformedContainer)
	}
}

func findIFD0OrientationOp(
	bo binary.ByteOrder,
	normalBytes [2]byte,
	tiffData []byte,
	tiffStart, entriesStart, numEntries uint64,
) (ByteOp, bool, error) {
	found := false
	var op ByteOp
	hasOp := false
	for idx := range numEntries {
		entryOff := entriesStart + idx*12
		entry := tiffData[entryOff : entryOff+12]
		if bo.Uint16(entry[0:2]) != exifTagOrient {
			continue
		}
		if found {
			return ByteOp{}, false, fmt.Errorf("%w: duplicate exif orientation tag", ErrMalformedContainer)
		}
		found = true
		if bo.Uint16(entry[2:4]) != exifTypeShort || bo.Uint32(entry[4:8]) != 1 {
			return ByteOp{}, false, fmt.Errorf("%w: invalid exif orientation type or count", ErrMalformedContainer)
		}
		val := bo.Uint16(entry[8:10])
		if val < 1 || val > 8 {
			return ByteOp{}, false, fmt.Errorf("%w: exif orientation value %d out of range", ErrMalformedContainer, val)
		}
		if val != 1 {
			absOff := tiffStart + entryOff + 8
			op = ByteOp{
				Start:       absOff,
				End:         absOff + 2,
				Replacement: []byte{normalBytes[0], normalBytes[1]},
			}
			hasOp = true
		}
	}
	return op, hasOp, nil
}
