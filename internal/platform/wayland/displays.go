package wayland

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

type wlCoreOutputState struct {
	name         string
	description  string
	makeName     string
	model        string
	transform    int32
	modeW, modeH int32
	refresh      int32 // mHz
	scale        int32
}

type xdgOutputState struct {
	logicalW    int32
	logicalH    int32
	name        string
	description string
}

// wlOutputEntry tracks wl_output and zxdg_output_v1 double-buffered state
// separately so partial updates and protocol version differences never leak.
type wlOutputEntry struct {
	id, version    uint32
	xdgVersion     uint32
	gen            uint64
	wlStaged       wlCoreOutputState
	wlCommitted    wlCoreOutputState
	hasWLCommit    bool
	xdgStaged      xdgOutputState
	xdgCommitted   xdgOutputState
	hasXDGCommit   bool
	colorCommitted wlOutputColorState
}

func newWLOutputEntry(id, version uint32, gen uint64) wlOutputEntry {
	init := wlCoreOutputState{scale: 1}
	return wlOutputEntry{
		id:             id,
		version:        version,
		gen:            gen,
		wlStaged:       init,
		wlCommitted:    init,
		colorCommitted: defaultWLOutputColorState(),
	}
}

func (e *wlOutputEntry) applyGeometry(makeName, model string, transform int32) bool {
	next := e.wlStaged
	next.makeName = makeName
	next.model = model
	next.transform = transform
	if next == e.wlStaged {
		return false
	}
	e.wlStaged = next
	return true
}

func (e *wlOutputEntry) applyMode(flags uint32, width, height, refresh int32) bool {
	if flags&1 == 0 {
		return false
	}
	next := e.wlStaged
	next.modeW = width
	next.modeH = height
	next.refresh = refresh
	if next == e.wlStaged {
		return false
	}
	e.wlStaged = next
	return true
}

func (e *wlOutputEntry) applyScale(factor int32) bool {
	if factor < 1 {
		factor = 1
	}
	if e.wlStaged.scale == factor {
		return false
	}
	e.wlStaged.scale = factor
	return true
}

func (e *wlOutputEntry) applyName(name string) {
	e.wlStaged.name = name
}

func (e *wlOutputEntry) applyDescription(desc string) {
	e.wlStaged.description = desc
}

func (e *wlOutputEntry) applyXDGLogicalSize(width, height int32) bool {
	if e.xdgStaged.logicalW == width && e.xdgStaged.logicalH == height {
		return false
	}
	e.xdgStaged.logicalW = width
	e.xdgStaged.logicalH = height
	return true
}

func (e *wlOutputEntry) applyXDGName(name string) bool {
	if e.xdgStaged.name == name {
		return false
	}
	e.xdgStaged.name = name
	return true
}

func (e *wlOutputEntry) applyXDGDescription(desc string) bool {
	if e.xdgStaged.description == desc {
		return false
	}
	e.xdgStaged.description = desc
	return true
}

func (e *wlOutputEntry) commitWL() bool {
	changed := !e.hasWLCommit || e.wlCommitted != e.wlStaged
	e.wlCommitted = e.wlStaged
	e.hasWLCommit = true
	return changed
}

func (e *wlOutputEntry) commitXDG() bool {
	changed := !e.hasXDGCommit || e.xdgCommitted != e.xdgStaged
	e.xdgCommitted = e.xdgStaged
	e.hasXDGCommit = true
	return changed
}

func (e *wlOutputEntry) commitColor(next wlOutputColorState) bool {
	if next == e.colorCommitted {
		return false
	}
	e.colorCommitted = next
	return true
}

func (e *wlOutputEntry) canonicalID() string {
	if e.wlCommitted.name != "" {
		return e.wlCommitted.name
	}
	if e.xdgCommitted.name != "" {
		return e.xdgCommitted.name
	}
	return "wl:" + strconv.FormatUint(uint64(e.id), 10)
}

func (e *wlOutputEntry) displayName(id string) string {
	if e.wlCommitted.description != "" {
		return e.wlCommitted.description
	}
	if e.xdgCommitted.description != "" {
		return e.xdgCommitted.description
	}
	makeModel := strings.TrimSpace(e.wlCommitted.makeName + " " + e.wlCommitted.model)
	if makeModel != "" {
		return makeModel
	}
	return id
}

func (e *wlOutputEntry) logicalSize() (float32, float32) {
	if e.xdgCommitted.logicalW > 0 && e.xdgCommitted.logicalH > 0 {
		return float32(e.xdgCommitted.logicalW), float32(e.xdgCommitted.logicalH)
	}
	w, h := e.wlCommitted.modeW, e.wlCommitted.modeH
	// Odd wl_output.transform values (90, 270, flipped-90, flipped-270) swap axes.
	if e.wlCommitted.transform == 1 || e.wlCommitted.transform == 3 || e.wlCommitted.transform == 5 || e.wlCommitted.transform == 7 {
		w, h = h, w
	}
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	scale := max(int32(1), e.wlCommitted.scale)
	return float32(w) / float32(scale), float32(h) / float32(scale)
}

func (e *wlOutputEntry) displayInfo() (platform.DisplayInfo, bool) {
	if !e.hasWLCommit {
		return platform.DisplayInfo{}, false
	}
	id := e.canonicalID()
	lw, lh := e.logicalSize()
	scale := float32(max(int32(1), e.wlCommitted.scale))
	var hz float32
	if e.wlCommitted.refresh > 0 {
		hz = float32(e.wlCommitted.refresh) / 1000.0
	}
	bounds := platform.Rect{W: lw, H: lh}
	return platform.NormalizeDisplayInfo(platform.DisplayInfo{
		ID:            id,
		Name:          e.displayName(id),
		Primary:       false,
		Bounds:        bounds,
		HasBounds:     false,
		WorkArea:      bounds,
		HasWorkArea:   false,
		Scale:         scale,
		RefreshRateHz: hz,
		HDR:           e.colorCommitted.hdr,
		ColorGamut:    e.colorCommitted.gamut,
		HDRHeadroom:   e.colorCommitted.hdrHeadroom,
		SDRWhiteNits:  e.colorCommitted.sdrWhiteNits,
	})
}

type wlDisplaySortItem struct {
	info platform.DisplayInfo
	gen  uint64
	id   uint32
}

// wlNormalizeOutputDisplays orders committed outputs deterministically by
// (canonical ID ascending, gen descending, global ID descending) before
// deduplication so a recreated output with the same name always wins.
func wlNormalizeOutputDisplays(entries []wlOutputEntry) []platform.DisplayInfo {
	if len(entries) == 0 {
		return nil
	}
	items := make([]wlDisplaySortItem, 0, len(entries))
	for i := range entries {
		info, ok := entries[i].displayInfo()
		if !ok {
			continue
		}
		items = append(items, wlDisplaySortItem{
			info: info,
			gen:  entries[i].gen,
			id:   entries[i].id,
		})
	}
	if len(items) == 0 {
		return nil
	}
	slices.SortFunc(items, func(a, b wlDisplaySortItem) int {
		if c := cmp.Compare(a.info.ID, b.info.ID); c != 0 {
			return c
		}
		if c := cmp.Compare(b.gen, a.gen); c != 0 {
			return c
		}
		return cmp.Compare(b.id, a.id)
	})
	raw := make([]platform.DisplayInfo, len(items))
	for i := range items {
		raw[i] = items[i].info
	}
	return platform.NormalizeDisplays(raw)
}

// wlSelectOutputDisplayID picks a window's canonical display ID among entered
// committed outputs: highest scale, retaining prevID if still present,
// canonical ID ascending, generation descending, global ID descending.
func wlSelectOutputDisplayID(entries []wlOutputEntry, prevID string) string {
	var bestID string
	var bestScale int32
	var bestIsPrev bool
	var bestGen uint64
	var bestGlobal uint32
	hasBest := false
	for i := range entries {
		e := &entries[i]
		if !e.hasWLCommit {
			continue
		}
		id := e.canonicalID()
		scale := max(int32(1), e.wlCommitted.scale)
		isPrev := prevID != "" && id == prevID
		if !hasBest || wlBetterOutput(scale, isPrev, id, e.gen, e.id, bestScale, bestIsPrev, bestID, bestGen, bestGlobal) {
			bestID, bestScale, bestIsPrev, bestGen, bestGlobal, hasBest = id, scale, isPrev, e.gen, e.id, true
		}
	}
	return bestID
}

func wlBetterOutput(scale int32, isPrev bool, id string, gen uint64, global uint32, bestScale int32, bestIsPrev bool, bestID string, bestGen uint64, bestGlobal uint32) bool {
	if scale != bestScale {
		return scale > bestScale
	}
	if isPrev != bestIsPrev {
		return isPrev
	}
	if id != bestID {
		return id < bestID
	}
	if gen != bestGen {
		return gen > bestGen
	}
	return global > bestGlobal
}
