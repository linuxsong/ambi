package wayland

import (
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// wlOutputState holds double-buffered metadata for one wl_output global.
type wlOutputState struct {
	name           string
	description    string
	makeName       string
	model          string
	transform      int32
	modeW, modeH   int32
	refresh        int32 // mHz
	scale          int32
	xdgLogicalW    int32
	xdgLogicalH    int32
	xdgName        string
	xdgDescription string
}

type wlOutputEntry struct {
	id, version uint32
	gen         uint64
	staged      wlOutputState
	committed   wlOutputState
	hasCommit   bool
}

func newWLOutputEntry(id, version uint32, gen uint64) wlOutputEntry {
	init := wlOutputState{scale: 1}
	return wlOutputEntry{
		id:        id,
		version:   version,
		gen:       gen,
		staged:    init,
		committed: init,
		hasCommit: version <= 1,
	}
}

func (e *wlOutputEntry) applyGeometry(makeName, model string, transform int32) {
	e.staged.makeName = makeName
	e.staged.model = model
	e.staged.transform = transform
	if e.version <= 1 {
		e.commit()
	}
}

func (e *wlOutputEntry) applyMode(flags uint32, width, height, refresh int32) {
	if flags&1 == 0 {
		return
	}
	e.staged.modeW = width
	e.staged.modeH = height
	e.staged.refresh = refresh
	if e.version <= 1 {
		e.commit()
	}
}

func (e *wlOutputEntry) applyScale(factor int32) {
	if factor < 1 {
		factor = 1
	}
	e.staged.scale = factor
	if e.version <= 1 {
		e.commit()
	}
}

func (e *wlOutputEntry) applyName(name string) {
	e.staged.name = name
}

func (e *wlOutputEntry) applyDescription(desc string) {
	e.staged.description = desc
}

func (e *wlOutputEntry) applyXDGLogicalSize(width, height int32) {
	e.staged.xdgLogicalW = width
	e.staged.xdgLogicalH = height
}

func (e *wlOutputEntry) applyXDGName(name string) {
	e.staged.xdgName = name
}

func (e *wlOutputEntry) applyXDGDescription(desc string) {
	e.staged.xdgDescription = desc
}

func (e *wlOutputEntry) commit() bool {
	changed := !e.hasCommit || e.committed != e.staged
	e.committed = e.staged
	e.hasCommit = true
	return changed
}

func (e *wlOutputEntry) canonicalID() string {
	if e.committed.name != "" {
		return e.committed.name
	}
	if e.committed.xdgName != "" {
		return e.committed.xdgName
	}
	return "wl:" + strconv.FormatUint(uint64(e.id), 10)
}

func (e *wlOutputEntry) displayName(id string) string {
	if e.committed.description != "" {
		return e.committed.description
	}
	if e.committed.xdgDescription != "" {
		return e.committed.xdgDescription
	}
	makeModel := strings.TrimSpace(e.committed.makeName + " " + e.committed.model)
	if makeModel != "" {
		return makeModel
	}
	return id
}

func (e *wlOutputEntry) logicalSize() (float32, float32) {
	if e.committed.xdgLogicalW > 0 && e.committed.xdgLogicalH > 0 {
		return float32(e.committed.xdgLogicalW), float32(e.committed.xdgLogicalH)
	}
	w, h := e.committed.modeW, e.committed.modeH
	// Odd wl_output.transform values (90, 270, flipped-90, flipped-270) swap axes.
	if e.committed.transform == 1 || e.committed.transform == 3 || e.committed.transform == 5 || e.committed.transform == 7 {
		w, h = h, w
	}
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	scale := max(int32(1), e.committed.scale)
	return float32(w) / float32(scale), float32(h) / float32(scale)
}

func (e *wlOutputEntry) displayInfo() (platform.DisplayInfo, bool) {
	if !e.hasCommit {
		return platform.DisplayInfo{}, false
	}
	id := e.canonicalID()
	lw, lh := e.logicalSize()
	scale := float32(max(int32(1), e.committed.scale))
	var hz float32
	if e.committed.refresh > 0 {
		hz = float32(e.committed.refresh) / 1000.0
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
		HDR:           false,
	})
}

// wlSelectOutputDisplayID picks a window's canonical display ID among entered
// committed outputs: highest scale, then retaining prevID if still present,
// then lexicographical canonical ID order.
func wlSelectOutputDisplayID(entries []wlOutputEntry, prevID string) string {
	var bestID string
	var bestScale int32
	var bestIsPrev bool
	hasBest := false
	for i := range entries {
		e := &entries[i]
		if !e.hasCommit {
			continue
		}
		id := e.canonicalID()
		scale := max(int32(1), e.committed.scale)
		isPrev := prevID != "" && id == prevID
		if !hasBest || wlBetterOutput(scale, isPrev, id, bestScale, bestIsPrev, bestID) {
			bestID, bestScale, bestIsPrev, hasBest = id, scale, isPrev, true
		}
	}
	return bestID
}

func wlBetterOutput(scale int32, isPrev bool, id string, bestScale int32, bestIsPrev bool, bestID string) bool {
	if scale != bestScale {
		return scale > bestScale
	}
	if isPrev != bestIsPrev {
		return isPrev
	}
	return id < bestID
}
