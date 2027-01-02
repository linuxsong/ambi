package web

import "github.com/linuxsong/ambi/internal/platform"

const (
	webDisplayID   = "web-screen"
	webDisplayName = "Browser Display"
)

// webDisplayState holds the single authoritative Web display capability
// snapshot (updated from MsgDisplay) and its UI-thread watcher.
type webDisplayState struct {
	hdr        bool
	colorGamut platform.ColorGamut
	screenW    float32
	screenH    float32

	displayWatch func()
}

func (s *webDisplayState) displays(scale float32) []platform.DisplayInfo {
	bounds := platform.Rect{W: s.screenW, H: s.screenH}
	return platform.NormalizeDisplays([]platform.DisplayInfo{{
		ID:           webDisplayID,
		Name:         webDisplayName,
		Primary:      true,
		Bounds:       bounds,
		HasBounds:    false,
		WorkArea:     bounds,
		HasWorkArea:  false,
		Scale:        scale,
		HDR:          s.hdr,
		ColorGamut:   s.colorGamut,
		HDRHeadroom:  1.0,
		SDRWhiteNits: 0,
	}})
}

func (s *webDisplayState) applyInitial(packet []byte) {
	if len(packet) == 0 {
		return
	}
	msg, err := DecodeDisplayPacket(packet)
	if err != nil {
		return
	}
	s.applyDisplay(msg)
}

func (s *webDisplayState) applyDisplay(msg ControlMessage) bool {
	if msg.DisplayHDR == s.hdr &&
		msg.DisplayColorGamut == s.colorGamut &&
		msg.DisplayScreenW == s.screenW &&
		msg.DisplayScreenH == s.screenH {
		return false
	}
	s.hdr = msg.DisplayHDR
	s.colorGamut = msg.DisplayColorGamut
	s.screenW = msg.DisplayScreenW
	s.screenH = msg.DisplayScreenH
	return true
}

func (s *webDisplayState) notify(changed bool, isQuitting func() bool) {
	if changed && !isQuitting() && s.displayWatch != nil {
		fn := s.displayWatch
		fn()
	}
}

func (s *webDisplayState) clearWatcher() {
	s.displayWatch = nil
}
