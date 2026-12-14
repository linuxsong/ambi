//go:build windows

package win32

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32TraySelectionDuringUpdate(t *testing.T) {
	prevTrack, prevPost := trackPopupMenuFn, postTrayNullFn
	defer func() { trackPopupMenuFn, postTrayNullFn = prevTrack, prevPost }()
	postTrayNullFn = func(uintptr) {}
	spy := &win32TrayMenuSpy{onOpening: func() {}}
	tr := &tray{p: &plat{}, h: spy}
	tr.setSpec(platform.TraySpec{Menu: []platform.MenuItem{{ID: "1/item0", Title: "Pick"}}})
	tracks := 0
	trackPopupMenuFn = func(_, _ uintptr, _, _ int32, _ uintptr) uintptr {
		tracks++
		spec := tr.spec
		if tracks == 1 {
			spec.Menu = []platform.MenuItem{{ID: "2/item0", Title: "Pick"}}
		} else {
			spec.Tooltip = "updated"
		}
		tr.setSpec(spec)
		return 1
	}
	tr.showMenu(10, 20)
	tr.showMenu(10, 20)
	if tracks != 2 || !slices.Equal(spy.selected, []string{"2/item0"}) {
		t.Fatalf("tracks = %d, selections = %v", tracks, spy.selected)
	}
}
