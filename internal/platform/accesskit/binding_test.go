//go:build !wasm && !android && !ios

package accesskit

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func requireTestLibrary(t testing.TB) *Library {
	t.Helper()
	lib, err := Load()
	if err == nil {
		return lib
	}
	if os.Getenv(libraryEnv) != "" {
		t.Fatal(err)
	}
	name, platformErr := libraryName(runtime.GOOS, runtime.GOARCH)
	if platformErr == nil {
		exe, _ := os.Executable()
		cwd, _ := os.Getwd()
		for _, path := range searchPaths(exe, cwd, runtime.GOOS, runtime.GOARCH, name) {
			if _, statErr := os.Stat(path); statErr == nil {
				t.Fatal(err)
			}
		}
	}
	t.Skipf("no installed AccessKit library: %v", err)
	return nil
}

func TestBindingSmoke(t *testing.T) {
	lib := requireTestLibrary(t)

	// Probe the pinned library's round trips without starting any adapter.
	// These extra symbols are used by the test only.
	type optionalRect struct {
		hasValue bool
		value    rect
	}
	type optionalSelection struct {
		hasValue bool
		value    textSelection
	}
	type optionalDouble struct {
		hasValue bool
		value    float64
	}
	type optionalID struct {
		hasValue bool
		value    uint64
	}
	var (
		activeDescendant func(uintptr) optionalID
		readValue        func(uintptr) *byte
		freeString       func(*byte)
		nodeFree         func(uintptr)
		updateFree       func(uintptr)
		bounds           func(uintptr) optionalRect
		transform        func(uintptr) *affine
		selection        func(uintptr) optionalSelection
		numeric          func(uintptr) optionalDouble
		minNumeric       func(uintptr) optionalDouble
		maxNumeric       func(uintptr) optionalDouble
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_free", &nodeFree},
		{"accesskit_node_active_descendant", &activeDescendant},
		{"accesskit_node_value", &readValue},
		{"accesskit_string_free", &freeString},
		{"accesskit_tree_update_free", &updateFree},
		{"accesskit_node_bounds", &bounds},
		{"accesskit_node_transform", &transform},
		{"accesskit_node_text_selection", &selection},
		{"accesskit_node_numeric_value", &numeric},
		{"accesskit_node_min_numeric_value", &minNumeric},
		{"accesskit_node_max_numeric_value", &maxNumeric},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatalf("bind %s: %v", binding.name, err)
		}
	}

	wantBounds := rect{1.125, -2.5, 202.625, 104.875}
	wantTransform := affine{2.25, -0.125, 0.625, 1.75, -3.5, 10.875}
	wantSelection := textSelection{
		anchor: textPosition{11, 7},
		focus:  textPosition{4294967313, 23},
	}
	value, minimum, maximum := 0.125, -2.25, 10.875
	const localizedValue = "八分之一"
	p := &lib.common
	native := p.makeNode(node{
		role: roleTextInput, bounds: wantBounds, selection: &wantSelection,
		value: localizedValue, numericValue: &value, minNumericValue: &minimum, maxNumericValue: &maximum,
	})
	defer nodeFree(native)
	if got := activeDescendant(native); got.hasValue {
		t.Fatalf("unexpected active descendant %v", got)
	}
	const rowID = uint64(1)<<33 + 7
	list := p.makeNode(node{role: roleGenericContainer, children: []uint64{rowID}, activeDescendant: rowID})
	defer nodeFree(list)
	if got := activeDescendant(list); got != (optionalID{true, rowID}) {
		t.Fatalf("active descendant = %v, want %d", got, rowID)
	}
	p.setTransform(native, wantTransform)
	if got := bounds(native); got != (optionalRect{true, wantBounds}) {
		t.Errorf("bounds = %+v, want %+v", got, wantBounds)
	}
	if got := transform(native); got == nil || *got != wantTransform {
		t.Errorf("transform = %+v, want %+v", got, wantTransform)
	}
	if got := selection(native); got != (optionalSelection{true, wantSelection}) {
		t.Errorf("selection = %+v, want %+v", got, wantSelection)
	}
	for _, tc := range []struct {
		name string
		read func(uintptr) optionalDouble
		want float64
	}{
		{"value", numeric, value},
		{"minimum", minNumeric, minimum},
		{"maximum", maxNumeric, maximum},
	} {
		if got := tc.read(native); got != (optionalDouble{true, tc.want}) {
			t.Errorf("numeric %s = %+v, want %v", tc.name, got, tc.want)
		}
	}

	rawValue := readValue(native)
	if got := copyCString(rawValue); got != localizedValue {
		t.Errorf("string value = %q, want %q alongside numeric value", got, localizedValue)
	}
	if rawValue != nil {
		freeString(rawValue)
	}

	update := p.makeUpdate(treeUpdate{
		root: rootID, focus: 2,
		nodes: []node{
			{id: rootID, role: roleWindow, children: []uint64{2}},
			{id: 2, role: roleTextInput, label: "Test", children: []uint64{3}, actions: []action{actionFocus}},
			{id: 3, role: roleTextRun, value: "e\u0301", text: &textRun{
				lengths: []uint8{3}, words: []uint8{0}, positions: []float32{0}, widths: []float32{9},
			}},
		},
	}, 2)
	updateFree(update)
}

func TestBindingScrollTransform(t *testing.T) {
	lib := requireTestLibrary(t)
	var (
		free      func(uintptr)
		transform func(uintptr) *affine
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_free", &free},
		{"accesskit_node_transform", &transform},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	// A scroll container's shift maps its content space to its parent's
	// (ADR-096); an unscrolled container has no transform.
	scrolled := lib.common.makeNode(node{role: roleScrollView, scroller: true, shift: [2]float64{-12.5, -47.25}})
	defer free(scrolled)
	if got, want := transform(scrolled), (affine{scaleX: 1, scaleY: 1, translateX: -12.5, translateY: -47.25}); got == nil || *got != want {
		t.Errorf("scrolled transform = %+v, want %+v", got, want)
	}
	unscrolled := lib.common.makeNode(node{role: roleScrollView, scroller: true})
	defer free(unscrolled)
	if got := transform(unscrolled); got != nil {
		t.Errorf("unscrolled transform = %+v, want none", *got)
	}
}

func TestBindingTableCoordinates(t *testing.T) {
	lib := requireTestLibrary(t)
	type optionalIndex struct {
		hasValue bool
		value    uintptr
	}
	var free func(uintptr)
	if err := bindSymbol(lib.handle, symbolBinding{"accesskit_node_free", &free}); err != nil {
		t.Fatal(err)
	}
	var nativeRole func(uintptr) role
	if err := bindSymbol(lib.handle, symbolBinding{"accesskit_node_role", &nativeRole}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		role       role
		properties *tableProperties
		want       uintptr
	}{
		{"row_count", roleTable, &tableProperties{rowCount: new(10000)}, 10000},
		{"column_count", roleTable, &tableProperties{columnCount: new(4)}, 4},
		{"row_count", roleTreeGrid, &tableProperties{rowCount: new(42)}, 42},
		{"column_count", roleTreeGrid, &tableProperties{columnCount: new(5)}, 5},
		{"row_index", roleRow, &tableProperties{rowIndex: new(511)}, 511},
		{"row_index", roleCell, &tableProperties{rowIndex: new(0), columnIndex: new(3)}, 0},
		{"column_index", roleCell, &tableProperties{columnIndex: new(0)}, 0},
	} {
		var read func(uintptr) optionalIndex
		if err := bindSymbol(lib.handle, symbolBinding{"accesskit_node_" + tc.name, &read}); err != nil {
			t.Fatal(err)
		}
		n := lib.common.makeNode(node{role: tc.role, table: tc.properties})
		wantRole := tc.role
		if runtime.GOOS == "darwin" && isTableCollectionRole(wantRole) {
			wantRole = roleGroup
		}
		if got := nativeRole(n); got != wantRole {
			t.Errorf("%s role = %v, want %v", tc.name, got, wantRole)
		}
		got := read(n)
		free(n)
		if got != (optionalIndex{true, tc.want}) {
			t.Errorf("%s = %v, want %d", tc.name, got, tc.want)
		}
	}

	// AccessKit's position_in_set and level are zero-based (0 is a valid first item / root level).
	var readPos, readLevel func(uintptr) optionalIndex
	for _, binding := range []symbolBinding{
		{"accesskit_node_position_in_set", &readPos},
		{"accesskit_node_level", &readLevel},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	unset := lib.common.makeNode(node{role: roleTreeItem})
	if got := readPos(unset); got.hasValue {
		t.Errorf("unset position_in_set = %v", got)
	}
	if got := readLevel(unset); got.hasValue {
		t.Errorf("unset level = %v", got)
	}
	free(unset)

	first := lib.common.makeNode(node{role: roleTreeItem, level: 1, positionInSet: new(0)})
	if got := readPos(first); got != (optionalIndex{true, 0}) {
		t.Errorf("first position_in_set = %v, want 0", got)
	}
	if got := readLevel(first); got != (optionalIndex{true, 0}) {
		t.Errorf("first level = %v, want 0", got)
	}
	free(first)

	// Verify the pinned library accepts roleTreeGrid (130) directly as well as its fallback role.
	rawTreeGrid := lib.common.nodeNew(roleTreeGrid)
	if got := nativeRole(rawTreeGrid); got != roleTreeGrid {
		t.Errorf("native roleTreeGrid = %v, want %v (130)", got, roleTreeGrid)
	}
	free(rawTreeGrid)

	nested := lib.common.makeNode(node{role: roleTreeItem, level: 2, positionInSet: new(5)})
	if got := readPos(nested); got != (optionalIndex{true, 5}) {
		t.Errorf("nested position_in_set = %v, want 5", got)
	}
	if got := readLevel(nested); got != (optionalIndex{true, 1}) {
		t.Errorf("nested level = %v, want 1", got)
	}
	free(nested)
}

func TestBindingMenuItemKinds(t *testing.T) {
	lib := requireTestLibrary(t)
	type optionalToggled struct {
		hasValue bool
		value    uint8
	}
	type optionalIndex struct {
		hasValue bool
		value    uintptr
	}
	var (
		free       func(uintptr)
		readRole   func(uintptr) role
		readToggle func(uintptr) optionalToggled
		readSize   func(uintptr) optionalIndex
		readPos    func(uintptr) optionalIndex
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_free", &free},
		{"accesskit_node_role", &readRole},
		{"accesskit_node_toggled", &readToggle},
		{"accesskit_node_size_of_set", &readSize},
		{"accesskit_node_position_in_set", &readPos},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		role    role
		toggled uint8
		pos     *int
	}{
		{"checkbox-off", roleMenuItemCheckBox, 0, nil},
		{"checkbox-on", roleMenuItemCheckBox, 1, nil},
		{"radio-off", roleMenuItemRadio, 0, new(0)},
		{"radio-on", roleMenuItemRadio, 1, new(1)},
	} {
		n := lib.common.makeNode(node{role: tc.role, toggled: &tc.toggled, positionInSet: tc.pos})
		if got := readRole(n); got != tc.role {
			t.Errorf("%s role = %d, want %d", tc.name, got, tc.role)
		}
		if got := readToggle(n); got != (optionalToggled{true, tc.toggled}) {
			t.Errorf("%s toggled = %+v, want %d", tc.name, got, tc.toggled)
		}
		gotPos := readPos(n)
		if tc.pos == nil && gotPos.hasValue || tc.pos != nil && gotPos != (optionalIndex{true, uintptr(*tc.pos)}) {
			t.Errorf("%s position_in_set = %+v, want %v", tc.name, gotPos, tc.pos)
		}
		free(n)
	}
	grp := lib.common.makeNode(node{role: roleGroup, setSize: new(3)})
	if got := readRole(grp); got != roleGroup {
		t.Errorf("group role = %d, want %d", got, roleGroup)
	}
	if got := readSize(grp); got != (optionalIndex{true, 3}) {
		t.Errorf("group size_of_set = %+v, want 3", got)
	}
	free(grp)
}

func TestBindingGridViewRoles(t *testing.T) {
	lib := requireTestLibrary(t)
	var (
		read func(uintptr) role
		free func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_role", &read},
		{"accesskit_node_free", &free},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		role, darwin role
	}{
		{roleGrid, roleListBox},
		{roleRow, roleGenericContainer},
		{roleGridCell, roleListItem},
	} {
		for _, gridView := range []bool{true, false} {
			want := tc.role
			if gridView && runtime.GOOS == "darwin" {
				want = tc.darwin
			}
			native := lib.common.makeNode(node{role: tc.role, gridView: gridView})
			got := read(native)
			free(native)
			if got != want {
				t.Errorf("role %d / GridView %t: C role = %d, want %d", tc.role, gridView, got, want)
			}
		}
	}
}

func TestBindingLandmarkRoles(t *testing.T) {
	lib := requireTestLibrary(t)
	var (
		read func(uintptr) role
		free func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_role", &read},
		{"accesskit_node_free", &free},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		role role
	}{
		{"banner", roleBanner},
		{"complementary", roleComplementary},
		{"contentinfo", roleContentInfo},
		{"form", roleForm},
		{"main", roleMain},
		{"navigation", roleNavigation},
		{"region", roleRegion},
		{"search", roleSearch},
	} {
		native := lib.common.makeNode(node{role: tc.role, label: tc.name})
		got := read(native)
		free(native)
		if got != tc.role {
			t.Errorf("%s: C role = %d, want %d", tc.name, got, tc.role)
		}
	}
}

func TestBindingMultiselectable(t *testing.T) {
	lib := requireTestLibrary(t)
	var (
		read func(uintptr) bool
		free func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_is_multiselectable", &read},
		{"accesskit_node_free", &free},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	for _, enabled := range []bool{true, false} {
		native := lib.common.makeNode(node{role: roleGrid, multiselectable: enabled})
		got := read(native)
		free(native)
		if got != enabled {
			t.Errorf("C multiselectable = %t, want %t", got, enabled)
		}
	}
}

func TestBusyBinding(t *testing.T) {
	lib := requireTestLibrary(t)
	var (
		read func(uintptr) bool
		free func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_is_busy", &read},
		{"accesskit_node_free", &free},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	for _, enabled := range []bool{true, false} {
		native := lib.common.makeNode(node{role: roleButton, busy: enabled})
		got := read(native)
		free(native)
		if got != enabled {
			t.Errorf("C busy = %t, want %t", got, enabled)
		}
	}
}

func TestActionRequestLayout(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("the trial targets 64-bit ABIs")
	}
	var r nativeActionRequest
	if size := unsafe.Sizeof(r); size != 80 {
		t.Errorf("sizeof(accesskit_action_request) = %d, want 80", size)
	}
	if offset := unsafe.Offsetof(r.target); offset != 24 {
		t.Errorf("offsetof(target_node) = %d, want 24", offset)
	}
	if offset := unsafe.Offsetof(r.data) + unsafe.Offsetof(r.data.value) + unsafe.Offsetof(r.data.value.payload); offset != 48 {
		t.Errorf("offset of union payload = %d, want 48", offset)
	}
	r.action, r.target = actionSetTextSelection, 13
	r.data = nativeOptionalActionData{true, nativeActionData{actionDataSetTextSelection, [4]uint64{11, 3, 12, 2}}}
	got, ok := r.copy()
	if !ok || got.target != 13 || got.action != actionSetTextSelection ||
		got.selection == nil || *got.selection != (textSelection{textPosition{11, 3}, textPosition{12, 2}}) {
		t.Fatalf("selection request = %+v, valid = %v", got, ok)
	}
	r.action = actionSetValue
	r.data.value = nativeActionData{actionDataNumericValue, [4]uint64{math.Float64bits(-79.25)}}
	got, ok = r.copy()
	if !ok || got.numeric == nil || *got.numeric != -79.25 {
		t.Errorf("numeric request = %+v, valid = %v", got, ok)
	}
}

func TestLibraryVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "library")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writeVersion := func(path, version string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(version+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := checkVersion(path); err != nil {
		t.Errorf("raw library: %v", err)
	}
	writeVersion(filepath.Join(dir, "VERSION"), "0.24.0")
	if err := checkVersion(path); err == nil {
		t.Error("accepted a mismatched directory version")
	}
	if runtime.GOOS == "linux" {
		writeVersion(filepath.Join(dir, "VERSION"), upstreamVersion)
		if err := checkVersion(path); err == nil {
			t.Error("accepted an unpatched Linux library")
		}
	}
	writeVersion(path+".VERSION", pinnedVersion())
	if err := checkVersion(path); err != nil {
		t.Errorf("named sidecar should take precedence: %v", err)
	}
	writeVersion(path+".VERSION", "0.24.0")
	if _, err := libraryName(runtime.GOOS, runtime.GOARCH); err != nil {
		return
	}
	t.Setenv(libraryEnv, path)
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "has version \"0.24.0\", need "+pinnedVersion()) {
		t.Fatalf("Load should reject the version before opening the library, got %v", err)
	}
}

type optionalValue[T comparable] struct {
	hasValue bool
	value    T
}

func checkOptionalBinding[T comparable, In any](t *testing.T, getter string, build func(In) node, cases []struct {
	in   In
	want optionalValue[T]
}) {
	t.Helper()
	lib := requireTestLibrary(t)
	var (
		read func(uintptr) optionalValue[T]
		free func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{getter, &read},
		{"accesskit_node_free", &free},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range cases {
		native := lib.common.makeNode(build(tc.in))
		got := read(native)
		free(native)
		if got.hasValue != tc.want.hasValue || got.hasValue && got.value != tc.want.value {
			t.Fatalf("%s(%v) = %+v, want %+v", getter, tc.in, got, tc.want)
		}
	}
}

func TestBindingLive(t *testing.T) {
	checkOptionalBinding(t, "accesskit_node_live",
		func(in *live) node { return node{role: roleHeading, live: in} },
		[]struct {
			in   *live
			want optionalValue[live]
		}{
			{nil, optionalValue[live]{}},
			{new(liveOff), optionalValue[live]{true, liveOff}},
			{new(livePolite), optionalValue[live]{true, livePolite}},
			{new(liveAssertive), optionalValue[live]{true, liveAssertive}},
		},
	)
}

func TestBindingInvalid(t *testing.T) {
	checkOptionalBinding(t, "accesskit_node_invalid",
		func(in bool) node { return node{role: roleTextInput, invalid: in} },
		[]struct {
			in   bool
			want optionalValue[invalidKind]
		}{
			{false, optionalValue[invalidKind]{}},
			{true, optionalValue[invalidKind]{true, invalidTrue}},
		},
	)
}

func TestBindingOrientation(t *testing.T) {
	checkOptionalBinding(t, "accesskit_node_orientation",
		func(in *orientation) node { return node{role: roleSplitter, orientation: in} },
		[]struct {
			in   *orientation
			want optionalValue[orientation]
		}{
			{nil, optionalValue[orientation]{}},
			{new(orientationHorizontal), optionalValue[orientation]{true, orientationHorizontal}},
			{new(orientationVertical), optionalValue[orientation]{true, orientationVertical}},
		},
	)
}

func TestBindingSortDirection(t *testing.T) {
	checkOptionalBinding(t, "accesskit_node_sort_direction",
		func(in *sortDirection) node { return node{role: roleColumnHeader, sortDirection: in} },
		[]struct {
			in   *sortDirection
			want optionalValue[sortDirection]
		}{
			{nil, optionalValue[sortDirection]{}},
			{new(sortDirectionAscending), optionalValue[sortDirection]{true, 0}},
			{new(sortDirectionDescending), optionalValue[sortDirection]{true, 1}},
			{new(sortDirectionOther), optionalValue[sortDirection]{true, 2}},
		},
	)
}

func TestBindingHasPopup(t *testing.T) {
	lib := requireTestLibrary(t)
	type optionalPopup struct {
		hasValue bool
		value    popupKind
	}
	var (
		read func(uintptr) optionalPopup
		free func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_has_popup", &read},
		{"accesskit_node_free", &free},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		popup *popupKind
		want  optionalPopup
	}{
		{nil, optionalPopup{}},
		{new(popupMenu), optionalPopup{true, 0}},
		{new(popupListbox), optionalPopup{true, 1}},
		{new(popupDialog), optionalPopup{true, 4}},
	} {
		native := lib.common.makeNode(node{role: roleButton, hasPopup: tc.popup})
		got := read(native)
		free(native)
		if got.hasValue != tc.want.hasValue || got.hasValue && got.value != tc.want.value {
			t.Errorf("C has_popup = %+v, want %+v", got, tc.want)
		}
	}
}

func TestModalBinding(t *testing.T) {
	lib := requireTestLibrary(t)
	var (
		read func(uintptr) bool
		free func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_is_modal", &read},
		{"accesskit_node_free", &free},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		role  role
		modal bool
	}{
		{"dialog-modal", roleDialog, true},
		{"dialog-nonmodal", roleDialog, false},
		{"navigation-modal", roleNavigation, true},
		{"complementary-nonmodal", roleComplementary, false},
	} {
		native := lib.common.makeNode(node{role: tc.role, modal: tc.modal})
		got := read(native)
		free(native)
		if got != tc.modal {
			t.Errorf("%s: C accesskit_node_is_modal = %t, want %t", tc.name, got, tc.modal)
		}
	}
}

func TestDisabledByBundle(t *testing.T) {
	orig := disabledByBundle
	disabledByBundle = "1"
	t.Cleanup(func() { disabledByBundle = orig })

	if !DisabledByBundle() {
		t.Fatal("DisabledByBundle() = false, want true")
	}
	if _, err := Load(); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Load() error = %v, want ErrDisabled", err)
	}
}

func TestBindingProgressNumericBounds(t *testing.T) {
	lib := requireTestLibrary(t)
	type optionalFloat struct {
		hasValue bool
		value    float64
	}
	var (
		readVal func(uintptr) optionalFloat
		readMin func(uintptr) optionalFloat
		readMax func(uintptr) optionalFloat
		free    func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_numeric_value", &readVal},
		{"accesskit_node_min_numeric_value", &readMin},
		{"accesskit_node_max_numeric_value", &readMax},
		{"accesskit_node_free", &free},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	zero, one, val := 0.0, 1.0, 0.4
	det := lib.common.makeNode(node{
		role:            roleProgressIndicator,
		numericValue:    &val,
		minNumericValue: &zero,
		maxNumericValue: &one,
	})
	gv, gmin, gmax := readVal(det), readMin(det), readMax(det)
	free(det)
	if !gv.hasValue || gv.value != 0.4 || !gmin.hasValue || gmin.value != 0 || !gmax.hasValue || gmax.value != 1 {
		t.Fatalf("determinate C progress = val:%+v min:%+v max:%+v, want 0.4 / 0 / 1", gv, gmin, gmax)
	}
	ind := lib.common.makeNode(node{role: roleProgressIndicator})
	iv, imin, imax := readVal(ind), readMin(ind), readMax(ind)
	free(ind)
	if iv.hasValue || imin.hasValue || imax.hasValue {
		t.Fatalf("indeterminate C progress unexpectedly has bounds: val:%+v min:%+v max:%+v", iv, imin, imax)
	}
}

func TestBindingDocumentRoles(t *testing.T) {
	lib := requireTestLibrary(t)
	var (
		read func(uintptr) role
		free func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_role", &read},
		{"accesskit_node_free", &free},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		role role
	}{
		{"document", roleDocument},
		{"article", roleArticle},
		{"paragraph", roleParagraph},
		{"blockquote", roleBlockquote},
		{"code", roleCode},
		{"list", roleList},
		{"listitem", roleListItem},
		{"separator", roleSplitter},
	} {
		native := lib.common.makeNode(node{role: tc.role})
		got := read(native)
		free(native)
		if got != tc.role {
			t.Errorf("%s: C role = %d, want %d", tc.name, got, tc.role)
		}
	}
}

func TestBindingHeadingLevel(t *testing.T) {
	lib := requireTestLibrary(t)
	type optionalIndex struct {
		hasValue bool
		value    uintptr
	}
	var (
		readRole  func(uintptr) role
		readLevel func(uintptr) optionalIndex
		free      func(uintptr)
		freeUpd   func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_role", &readRole},
		{"accesskit_node_level", &readLevel},
		{"accesskit_node_free", &free},
		{"accesskit_tree_update_free", &freeUpd},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name     string
		oneBased int
		wantZero optionalIndex
	}{
		{"unset", 0, optionalIndex{}},
		{"H1->0", 1, optionalIndex{true, 0}},
		{"H2->1", 2, optionalIndex{true, 1}},
		{"H6->5", 6, optionalIndex{true, 5}},
	} {
		native := lib.common.makeNode(node{role: roleHeading, level: tc.oneBased})
		gotRole := readRole(native)
		gotLevel := readLevel(native)
		free(native)
		if gotRole != roleHeading {
			t.Errorf("%s: C role = %d, want %d", tc.name, gotRole, roleHeading)
		}
		if gotLevel.hasValue != tc.wantZero.hasValue || gotLevel.hasValue && gotLevel.value != tc.wantZero.value {
			t.Errorf("%s: C level = %+v, want %+v", tc.name, gotLevel, tc.wantZero)
		}
	}

	upd := lib.common.makeUpdate(treeUpdate{
		root: rootID, focus: rootID,
		nodes: []node{
			{id: rootID, role: roleWindow, children: []uint64{2}},
			{id: 2, role: roleDocument, children: []uint64{3, 4, 5}},
			{id: 3, role: roleHeading, level: 1, label: "Title"},
			{id: 4, role: roleParagraph, children: []uint64{6}},
			{id: 5, role: roleList, children: []uint64{7}},
			{id: 6, role: roleLabel, label: "Body"},
			{id: 7, role: roleListItem, children: []uint64{8}},
			{id: 8, role: roleSplitter},
		},
	}, 1)
	freeUpd(upd)
}

func TestRoleCodeCABIRoundTripAndContainer(t *testing.T) {
	lib := requireTestLibrary(t)
	var (
		readRole  func(uintptr) role
		readLabel func(uintptr) *byte
		freeStr   func(*byte)
		freeNode  func(uintptr)
		freeUpd   func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_role", &readRole},
		{"accesskit_node_label", &readLabel},
		{"accesskit_string_free", &freeStr},
		{"accesskit_node_free", &freeNode},
		{"accesskit_tree_update_free", &freeUpd},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}

	// Verify pinned AccessKit C ABI roleCode == 54 round-trip.
	native := lib.common.makeNode(node{role: roleCode, children: []uint64{3}})
	if got := readRole(native); got != roleCode || uint8(got) != 54 {
		freeNode(native)
		t.Fatalf("C accesskit_node_role = %d, want roleCode (54)", got)
	}
	if lbl := readLabel(native); lbl != nil {
		got := copyCString(lbl)
		freeStr(lbl)
		freeNode(native)
		t.Fatalf("unlabeled code container unexpectedly got C label %q", got)
	}
	freeNode(native)

	// Verify container traversal update containing roleCode -> roleLabel.
	var m mapper
	ax := windowTree(&platform.AXNode{
		ID: "doc", Role: "document", Checked: -1,
		Children: []*platform.AXNode{
			{
				ID: "code", Role: "code", Checked: -1,
				Children: []*platform.AXNode{
					{Role: "statictext", Label: "go test ./...", Checked: -1},
				},
			},
		},
	})
	tu := m.update(ax, nil)
	codeID := m.id("code")
	codeNode := nodeWithID(t, tu, codeID)
	if codeNode.role != roleCode || len(codeNode.children) != 1 {
		t.Fatalf("mapped code node = %+v, want roleCode with 1 child", codeNode)
	}
	childNode := nodeWithID(t, tu, codeNode.children[0])
	if childNode.role != roleLabel || childNode.label != "go test ./..." {
		t.Fatalf("mapped child node = %+v, want roleLabel", childNode)
	}
	upd := lib.common.makeUpdate(tu, 1)
	if upd == 0 {
		t.Fatal("makeUpdate returned null for roleCode container tree")
	}
	freeUpd(upd)
}

func TestBindingLiveOffAndAtomic(t *testing.T) {
	lib := requireTestLibrary(t)
	var (
		readLive   func(uintptr) optionalValue[live]
		readAtomic func(uintptr) bool
		free       func(uintptr)
	)
	for _, binding := range []symbolBinding{
		{"accesskit_node_live", &readLive},
		{"accesskit_node_is_live_atomic", &readAtomic},
		{"accesskit_node_free", &free},
	} {
		if err := bindSymbol(lib.handle, binding); err != nil {
			t.Fatal(err)
		}
	}

	unset := lib.common.makeNode(describe(2, &platform.AXNode{Role: "group", Checked: -1}, rect{}, collectionContext{}))
	if got := readLive(unset); got.hasValue {
		t.Errorf("unset node accesskit_node_live = %+v, want unset", got)
	}
	if readAtomic(unset) {
		t.Error("unset node accesskit_node_is_live_atomic = true, want false")
	}
	free(unset)

	explicitOff := lib.common.makeNode(describe(3, &platform.AXNode{Role: "status", Live: "off", LiveAtomic: true, Checked: -1}, rect{}, collectionContext{}))
	if got := readLive(explicitOff); !got.hasValue || got.value != liveOff {
		t.Errorf("explicit LiveOff accesskit_node_live = %+v, want {true %d}", got, liveOff)
	}
	if !readAtomic(explicitOff) {
		t.Error("LiveAtomic node accesskit_node_is_live_atomic = false, want true")
	}
	free(explicitOff)

	polite := lib.common.makeNode(describe(4, &platform.AXNode{Role: "group", Live: "polite", Checked: -1}, rect{}, collectionContext{}))
	if got := readLive(polite); !got.hasValue || got.value != livePolite {
		t.Errorf("LivePolite accesskit_node_live = %+v, want {true %d}", got, livePolite)
	}
	if readAtomic(polite) {
		t.Error("non-atomic polite node accesskit_node_is_live_atomic = true, want false")
	}
	free(polite)
}

func TestProceduresTableParity(t *testing.T) {
	var p procedures
	tbl := p.table()
	pt := reflect.TypeOf(p)
	if pt.NumField() != 50 || len(tbl) != 50 {
		t.Fatalf("procedures fields=%d table=%d, want 50/50", pt.NumField(), len(tbl))
	}
	seenPtrs := make(map[uintptr]string, len(tbl))
	seenNames := make(map[string]bool, len(tbl))
	for _, b := range tbl {
		if seenNames[b.name] {
			t.Fatalf("duplicate symbol %q in table()", b.name)
		}
		seenNames[b.name] = true
		ptr := reflect.ValueOf(b.fn).Pointer()
		if prev, dup := seenPtrs[ptr]; dup {
			t.Fatalf("duplicate field pointer for %q and %q", prev, b.name)
		}
		seenPtrs[ptr] = b.name
	}
	if !seenNames["accesskit_node_set_labelled_by"] || !seenNames["accesskit_node_set_described_by"] {
		t.Fatal("missing labelled_by/described_by symbols in table()")
	}
}

func TestBindingLabelledByDescribedBy(t *testing.T) {
	lib := requireTestLibrary(t)
	type idArray struct {
		length uintptr
		values *uint64
	}
	var (
		nodeFree    func(uintptr)
		labelledBy  func(uintptr) idArray
		describedBy func(uintptr) idArray
		readDesc    func(uintptr) *byte
		freeString  func(*byte)
	)
	for _, b := range []symbolBinding{
		{"accesskit_node_free", &nodeFree},
		{"accesskit_node_labelled_by", &labelledBy},
		{"accesskit_node_described_by", &describedBy},
		{"accesskit_node_description", &readDesc},
		{"accesskit_string_free", &freeString},
	} {
		if err := bindSymbol(lib.handle, b); err != nil {
			t.Fatalf("bind %s: %v", b.name, err)
		}
	}
	native := lib.common.makeNode(node{
		role:        roleTextInput,
		description: "Help text",
		labelledBy:  []uint64{11, 22},
		describedBy: []uint64{33},
	})
	defer nodeFree(native)
	lblArr := labelledBy(native)
	lblSlice := unsafe.Slice(lblArr.values, lblArr.length)
	if len(lblSlice) != 2 || lblSlice[0] != 11 || lblSlice[1] != 22 {
		t.Fatalf("labelled_by round-trip = %v, want [11 22]", lblSlice)
	}
	descArr := describedBy(native)
	descSlice := unsafe.Slice(descArr.values, descArr.length)
	if len(descSlice) != 1 || descSlice[0] != 33 {
		t.Fatalf("described_by round-trip = %v, want [33]", descSlice)
	}
	dPtr := readDesc(native)
	if dPtr == nil {
		t.Fatal("described_by suppressed node.description")
	}
	defer freeString(dPtr)
	if got := copyCString(dPtr); got != "Help text" {
		t.Fatalf("node.description = %q, want Help text", got)
	}
}
