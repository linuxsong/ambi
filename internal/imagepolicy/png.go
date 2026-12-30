package imagepolicy

import (
	"encoding/binary"
	"fmt"
)

const pngSignature = "\x89PNG\r\n\x1a\n"

func planPNGStripEXIF(data []byte) (PatchPlan, error) {
	if len(data) < len(pngSignature) || string(data[:len(pngSignature)]) != pngSignature {
		return PatchPlan{}, fmt.Errorf("%w: invalid png signature", ErrMalformedContainer)
	}
	fileLen := uint64(len(data))
	pos := uint64(len(pngSignature))
	first := true
	var ops []ByteOp
	for pos < fileLen {
		if fileLen-pos < 12 {
			return PatchPlan{}, fmt.Errorf("%w: truncated png chunk header at offset %d", ErrMalformedContainer, pos)
		}
		chunkLen := binary.BigEndian.Uint32(data[pos : pos+4])
		if chunkLen&0x80000000 != 0 {
			return PatchPlan{}, fmt.Errorf("%w: png chunk length exceeds 2^31-1 at offset %d", ErrMalformedContainer, pos)
		}
		if uint64(chunkLen) > fileLen-pos-12 {
			return PatchPlan{}, fmt.Errorf("%w: truncated png chunk at offset %d", ErrMalformedContainer, pos)
		}
		end := pos + 12 + uint64(chunkLen)
		chunkType := string(data[pos+4 : pos+8])
		if first {
			first = false
			if chunkType != "IHDR" || chunkLen != 13 {
				return PatchPlan{}, fmt.Errorf("%w: first png chunk must be 13-byte IHDR", ErrMalformedContainer)
			}
		} else if chunkType == "IHDR" {
			return PatchPlan{}, fmt.Errorf("%w: duplicate png IHDR chunk at offset %d", ErrMalformedContainer, pos)
		}
		if chunkType == "eXIf" {
			ops = append(ops, ByteOp{Start: pos, End: end})
		}
		if chunkType == "IEND" {
			if chunkLen != 0 || end != fileLen {
				return PatchPlan{}, fmt.Errorf("%w: invalid png IEND chunk or trailing bytes", ErrMalformedContainer)
			}
			return NewPatchPlan(fileLen, ops)
		}
		pos = end
	}
	return PatchPlan{}, fmt.Errorf("%w: png missing IEND chunk", ErrMalformedContainer)
}
