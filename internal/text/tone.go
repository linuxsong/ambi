package text

import "math"

const glyphToneCount = 4

// glyphToneGammas maps the four foreground luminance buckets (0 = dark text on
// light background, 3 = light text on dark background) to asymmetric smoothing
// gammas. Tone 0 stays strictly linear (1.00) to keep dark-on-light text crisp.
var glyphToneGammas = [glyphToneCount]float64{1.00, 1.13, 1.27, 1.40}

var glyphToneLUTs = buildGlyphToneLUTs()

func buildGlyphToneLUTs() [glyphToneCount][256]uint8 {
	var luts [glyphToneCount][256]uint8
	for t, gamma := range glyphToneGammas {
		for a := range 256 {
			if t == 0 || a == 0 || a == 255 {
				luts[t][a] = uint8(a)
				continue
			}
			v := math.Pow(float64(a)/255.0, 1.0/gamma) * 255.0
			luts[t][a] = uint8(math.Round(v))
		}
	}
	return luts
}

// applyGlyphTone remaps linear coverage pixels in place using the luminance
// bucket LUT. Tone 0 is an exact identity and performs no pass over pix.
func applyGlyphTone(pix []byte, tone uint8) {
	if tone == 0 || len(pix) == 0 {
		return
	}
	if tone >= glyphToneCount {
		tone = glyphToneCount - 1
	}
	lut := &glyphToneLUTs[tone]
	for i, a := range pix {
		pix[i] = lut[a]
	}
}
