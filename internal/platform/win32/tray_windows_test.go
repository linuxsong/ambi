//go:build windows

package win32

import (
	"image"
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

func TestWin32TrayMenuOpeningUpdateStillSelects(t *testing.T) {
	prevTrack, prevPost := trackPopupMenuFn, postTrayNullFn
	defer func() { trackPopupMenuFn, postTrayNullFn = prevTrack, prevPost }()
	postTrayNullFn = func(uintptr) {}

	var tr *tray
	spy := &win32TrayMenuSpy{}
	spy.onOpening = func() {
		tr.setSpec(platform.TraySpec{Menu: []platform.MenuItem{{ID: "new", Title: "New"}}})
	}
	tr = &tray{p: &plat{}, h: spy}
	tr.setSpec(platform.TraySpec{Menu: []platform.MenuItem{{ID: "old", Title: "Old"}}})
	genBefore := tr.menuGen

	trackPopupMenuFn = func(_, _ uintptr, _, _ int32, _ uintptr) uintptr { return 1 }
	tr.showMenu(10, 20)
	if tr.menuGen != genBefore+1 {
		t.Fatalf("menuGen = %d, want %d", tr.menuGen, genBefore+1)
	}
	if !slices.Equal(spy.selected, []string{"new"}) {
		t.Fatalf("selections = %v, want [new]", spy.selected)
	}
}

func TestWin32TraySelectionTrackPopupUpdates(t *testing.T) {
	prevTrack, prevPost := trackPopupMenuFn, postTrayNullFn
	defer func() { trackPopupMenuFn, postTrayNullFn = prevTrack, prevPost }()
	postTrayNullFn = func(uintptr) {}

	cases := []struct {
		name     string
		update   func(*tray)
		wantGen  uint64
		wantSels []string
	}{
		{
			name: "same menu tooltip and icon updated",
			update: func(tr *tray) {
				tr.setSpec(platform.TraySpec{
					Icon:    image.NewNRGBA(image.Rect(0, 0, 1, 1)),
					Tooltip: "updated",
					Menu:    []platform.MenuItem{{ID: "a", Title: "A"}},
				})
			},
			wantGen:  1,
			wantSels: []string{"a"},
		},
		{
			name: "menu replaced",
			update: func(tr *tray) {
				tr.setSpec(platform.TraySpec{Menu: []platform.MenuItem{{ID: "b", Title: "B"}}})
			},
			wantGen: 2,
		},
		{
			name: "action converted to empty submenu",
			update: func(tr *tray) {
				tr.setSpec(platform.TraySpec{Menu: []platform.MenuItem{{ID: "a", Title: "A", Items: []platform.MenuItem{}}}})
			},
			wantGen: 2,
		},
		{
			name: "menu replaced and reverted",
			update: func(tr *tray) {
				tr.setSpec(platform.TraySpec{Menu: []platform.MenuItem{{ID: "b", Title: "B"}}})
				tr.setSpec(platform.TraySpec{Menu: []platform.MenuItem{{ID: "a", Title: "A"}}})
			},
			wantGen: 3,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spy := &win32TrayMenuSpy{onOpening: func() {}}
			tr := &tray{p: &plat{}, h: spy}
			tr.setSpec(platform.TraySpec{Menu: []platform.MenuItem{{ID: "a", Title: "A"}}})
			trackPopupMenuFn = func(_, _ uintptr, _, _ int32, _ uintptr) uintptr {
				tc.update(tr)
				return 1
			}
			tr.showMenu(10, 20)
			if tr.menuGen != tc.wantGen || !slices.Equal(spy.selected, tc.wantSels) {
				t.Fatalf("menuGen = %d (want %d), selections = %v (want %v)",
					tr.menuGen, tc.wantGen, spy.selected, tc.wantSels)
			}
		})
	}
}

func TestWin32TraySetSpecEqualMenuKeepsInternalCopy(t *testing.T) {
	tr := &tray{p: &plat{}, h: &win32TrayMenuSpy{}}
	tr.setSpec(platform.TraySpec{Menu: make([]platform.MenuItem, 0, 2)})
	if tr.menuGen != 0 || tr.spec.Menu != nil {
		t.Fatalf("empty menu on fresh tray: menuGen=%d, menu=%#v; want 0 and nil", tr.menuGen, tr.spec.Menu)
	}

	initial := []platform.MenuItem{{
		ID:    "parent",
		Title: "Parent",
		Items: []platform.MenuItem{{ID: "child", Title: "Child"}},
	}}
	tr.setSpec(platform.TraySpec{Menu: initial})
	gen := tr.menuGen

	external := []platform.MenuItem{{
		ID:    "parent",
		Title: "Parent",
		Items: []platform.MenuItem{{ID: "child", Title: "Child"}},
	}}
	tr.setSpec(platform.TraySpec{Menu: external, Tooltip: "updated"})
	if tr.menuGen != gen {
		t.Fatalf("menuGen changed on equal menu: got %d, want %d", tr.menuGen, gen)
	}

	external[0].Title = "MutatedParent"
	external[0].Items[0].Title = "MutatedChild"
	if tr.spec.Menu[0].Title != "Parent" || tr.spec.Menu[0].Items[0].Title != "Child" {
		t.Fatalf("external mutation leaked into internal menu: %#v", tr.spec.Menu)
	}

	tr.setSpec(platform.TraySpec{Menu: initial})
	if tr.menuGen != gen {
		t.Fatalf("menuGen changed after external mutation: got %d, want %d", tr.menuGen, gen)
	}
}
