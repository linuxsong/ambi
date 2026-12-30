package imagepolicy

import (
	"encoding/binary"
	"fmt"
	"image"
)

const (
	webpFlagAnimation = 0x02
	webpFlagEXIF      = 0x08
)

func planWebPStripEXIF(data []byte) (PatchPlan, error) {
	fileLen := uint64(len(data))
	riffSize, err := validateWebPRIFFHeader(data, fileLen)
	if err != nil {
		return PatchPlan{}, err
	}
	firstFourCC, firstSize, firstEnd, err := readWebPChunk(data, 12, fileLen)
	if err != nil {
		return PatchPlan{}, err
	}
	switch firstFourCC {
	case "VP8 ", "VP8L":
		if firstEnd != fileLen {
			return PatchPlan{}, fmt.Errorf("%w: simple webp has trailing chunk data", ErrMalformedContainer)
		}
		return NewPatchPlan(fileLen, nil)
	case "VP8X":
		return planWebPVP8XStripEXIF(data, fileLen, riffSize, firstSize, firstEnd)
	default:
		return PatchPlan{}, fmt.Errorf("%w: unsupported webp primary chunk %q", ErrMalformedContainer, firstFourCC)
	}
}

func validateWebPRIFFHeader(data []byte, fileLen uint64) (uint64, error) {
	if fileLen < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, fmt.Errorf("%w: invalid webp RIFF header", ErrMalformedContainer)
	}
	riffSize := uint64(binary.LittleEndian.Uint32(data[4:8]))
	if riffSize < 4 || 8+riffSize != fileLen {
		return 0, fmt.Errorf("%w: webp RIFF size %d does not match file length %d", ErrMalformedContainer, riffSize, fileLen)
	}
	return riffSize, nil
}

func readWebPChunk(data []byte, off, fileLen uint64) (fourCC string, payloadSize, end uint64, err error) {
	if fileLen-off < 8 {
		return "", 0, 0, fmt.Errorf("%w: truncated webp chunk header at offset %d", ErrMalformedContainer, off)
	}
	fourCC = string(data[off : off+4])
	payloadSize = uint64(binary.LittleEndian.Uint32(data[off+4 : off+8]))
	if payloadSize > fileLen-off-8 {
		return "", 0, 0, fmt.Errorf("%w: truncated webp chunk %q at offset %d", ErrMalformedContainer, fourCC, off)
	}
	pad := payloadSize & 1
	if pad > fileLen-off-8-payloadSize {
		return "", 0, 0, fmt.Errorf("%w: missing webp odd-size pad byte for %q at offset %d", ErrMalformedContainer, fourCC, off)
	}
	end = off + 8 + payloadSize + pad
	if pad == 1 && data[end-1] != 0 {
		return "", 0, 0, fmt.Errorf("%w: non-zero webp pad byte for %q at offset %d", ErrMalformedContainer, fourCC, off)
	}
	return fourCC, payloadSize, end, nil
}

func planWebPVP8XStripEXIF(data []byte, fileLen, riffSize, firstSize, pos uint64) (PatchPlan, error) {
	if firstSize != 10 {
		return PatchPlan{}, fmt.Errorf("%w: webp VP8X size %d != 10", ErrMalformedContainer, firstSize)
	}
	origFlags := data[20]
	if origFlags&webpFlagAnimation != 0 {
		return PatchPlan{}, fmt.Errorf("%w: animated webp is not supported", image.ErrFormat)
	}
	var deleteOps []ByteOp
	var removed uint64
	for pos < fileLen {
		fourCC, _, end, err := readWebPChunk(data, pos, fileLen)
		if err != nil {
			return PatchPlan{}, err
		}
		if fourCC == "VP8X" {
			return PatchPlan{}, fmt.Errorf("%w: duplicate webp VP8X chunk at offset %d", ErrMalformedContainer, pos)
		}
		if fourCC == "ANIM" || fourCC == "ANMF" {
			return PatchPlan{}, fmt.Errorf("%w: animated webp chunk %q is not supported", image.ErrFormat, fourCC)
		}
		if fourCC == "EXIF" {
			deleteOps = append(deleteOps, ByteOp{Start: pos, End: end})
			removed += end - pos
		}
		pos = end
	}
	hasFlag := origFlags&webpFlagEXIF != 0
	if len(deleteOps) == 0 && !hasFlag {
		return NewPatchPlan(fileLen, nil)
	}
	if len(deleteOps) == 0 {
		return NewPatchPlan(fileLen, []ByteOp{
			{Start: 20, End: 21, Replacement: []byte{origFlags &^ webpFlagEXIF}},
		})
	}
	if removed > riffSize-4 {
		return PatchPlan{}, fmt.Errorf("%w: webp removed EXIF size %d exceeds RIFF payload %d", ErrMalformedContainer, removed, riffSize-4)
	}
	var sizeBuf [4]byte
	binary.LittleEndian.PutUint32(sizeBuf[:], uint32(riffSize-removed))
	ops := make([]ByteOp, 0, len(deleteOps)+2)
	ops = append(ops, ByteOp{Start: 4, End: 8, Replacement: sizeBuf[:]})
	if hasFlag {
		ops = append(ops, ByteOp{Start: 20, End: 21, Replacement: []byte{origFlags &^ webpFlagEXIF}})
	}
	ops = append(ops, deleteOps...)
	return NewPatchPlan(fileLen, ops)
}
