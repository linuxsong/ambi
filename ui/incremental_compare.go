package ui

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/text"
)

// compareFrames checks observable frame data, not node identity or layout
// handles. Named nodes use their complete ID; anonymous nodes use their
// position in the tree. Application-owned Refs retain their identity.
func compareFrames(got, want *frame) error {
	paths := func(f *frame) (map[string]*node, map[*node]string, []string) {
		byPath, byNode := map[string]*node{}, map[*node]string{}
		var order []string
		var walk func(*node, string)
		walk = func(n *node, path string) {
			key := path
			if n.id != "" {
				// A literal "#0" ID must not alias an anonymous first child.
				key = "id:" + strings.ReplaceAll(n.id, "#", "##")
			}
			byPath[key], byNode[n] = n, key
			order = append(order, key)
			for i, c := range n.children {
				walk(c, key+"/#"+strconv.Itoa(i))
			}
		}
		if f != nil && f.root != nil {
			walk(f.root, "window")
		}
		return byPath, byNode, order
	}
	if got == nil || want == nil {
		if got != want {
			return fmt.Errorf("ui: incremental verification: window.frame: nil mismatch")
		}
		return nil
	}
	gn, gp, order := paths(got)
	wn, wp, wantOrder := paths(want)
	diff := func(path, field string, a, b any) error {
		if d := firstFrameDifference(reflect.ValueOf(a), reflect.ValueOf(b), field); d != "" {
			return fmt.Errorf("ui: incremental verification: %s.%s", path, d)
		}
		return nil
	}
	if err := diff("window", "nodeCount", len(gn), len(wn)); err != nil {
		return err
	}
	if !maps.Equal(got.mountedActions, want.mountedActions) {
		return fmt.Errorf("ui: incremental verification: window.mountedActions: differs")
	}
	for _, path := range order {
		a, b := gn[path], wn[path]
		if b == nil {
			return fmt.Errorf("ui: incremental verification: %s.node: missing in full rebuild", path)
		}
		x, hasX := got.sourceImages.lookup(a.slot)
		y, hasY := want.sourceImages.lookup(b.slot)
		if hasX != hasY || hasX && (x.source != y.source || x.result.data != y.result.data ||
			fmt.Sprint(x.result.err) != fmt.Sprint(y.result.err) ||
			(x.onLoad != nil) != (y.onLoad != nil) || (x.onError != nil) != (y.onError != nil)) {
			return fmt.Errorf("ui: incremental verification: %s.imageSource: differs", path)
		}
		vx, hasVX := got.vectorIcons.lookup(a.slot)
		vy, hasVY := want.vectorIcons.lookup(b.slot)
		if hasVX != hasVY || hasVX && (vx.key != vy.key || vx.problem != vy.problem ||
			vx.handle != vy.handle || vx.result.vector != vy.result.vector ||
			fmt.Sprint(vx.result.err) != fmt.Sprint(vy.result.err) ||
			(vx.onError != nil) != (vy.onError != nil)) {
			return fmt.Errorf("ui: incremental verification: %s.vectorIcon: differs", path)
		}
		if a.ref != b.ref {
			return fmt.Errorf("ui: incremental verification: %s.ref: identity differs", path)
		}
		if got.tabIndicators[a.nodeBuild] != want.tabIndicators[b.nodeBuild] || a.decoration != b.decoration {
			return fmt.Errorf("ui: incremental verification: %s.decoration: differs", path)
		}
		if got.tabReorders != nil || want.tabReorders != nil {
			if !got.tabReorders[a.nodeBuild].equalValues(want.tabReorders[b.nodeBuild]) {
				return fmt.Errorf("ui: incremental verification: %s.tabReorder: differs", path)
			}
		}
		if got.tablePins != nil || want.tablePins != nil {
			if !got.tablePins[a.nodeBuild].equalValues(want.tablePins[b.nodeBuild]) {
				return fmt.Errorf("ui: incremental verification: %s.tablePin: differs", path)
			}
		}
		// Text color is paint-only, including for offscreen consumers that
		// contribute no primitive to the scene in this frame.
		if a.kind == kindText || a.kind == kindIcon || a.kind == kindCaptionIcon || a.kind == kindTextField {
			if err := diff(path, "textColor", got.effectiveTextColor(a), want.effectiveTextColor(b)); err != nil {
				return err
			}
		}
		if (len(got.themeScopes) > 0 || len(want.themeScopes) > 0) &&
			!themesEqual(got.effectiveTheme(a, got.rootTheme), want.effectiveTheme(b, want.rootTheme)) {
			return fmt.Errorf("ui: incremental verification: %s.effectiveTheme: differs", path)
		}
		ac, acSet := verifyFrameCursor(got, a)
		bc, bcSet := verifyFrameCursor(want, b)
		if a.styleReads != 0 {
			// A reused style reader keeps its built style under an overlay
			// entry for its current state (ADR-095).
			if err := diff(path, "style", got.effectiveStyle(a), want.effectiveStyle(b)); err != nil {
				return err
			}
		}
		if a.kind == kindText {
			au, aSet := verifyFrameUnderline(got, a)
			bu, bSet := verifyFrameUnderline(want, b)
			if au != bu {
				return diff(path, "underline", au, bu)
			}
			if aSet != bSet {
				return diff(path, "underlineSet", aSet, bSet)
			}
			if err := compareTextNode(diff, path, a, b); err != nil {
				return err
			}
		}
		for _, field := range []struct {
			name string
			a, b any
		}{
			{"movesWindow", a.movesWindow, b.movesWindow}, {"windowControl", a.windowControl, b.windowControl},
			{"hoverStyle", a.hoverStyle(), b.hoverStyle()},
			{"hoverFullFrame", a.hoverFullFrame(), b.hoverFullFrame()},
			{"pressStyle", a.pressStyle(), b.pressStyle()},
			{"dragIgnore", a.dragIgnore(), b.dragIgnore()},
			{"controlGroup", a.controlGroup, b.controlGroup}, {"menuOpener", a.menuOpener, b.menuOpener},
			{"radioFlags", a.radioFlags(), b.radioFlags()},
			{"roving", a.rovingMode(), b.rovingMode()},
			{"stickyPin", a.stickyPinMode(), b.stickyPinMode()},
			{"layoutDirection", a.ts.layoutDirection, b.ts.layoutDirection},
			{"kind", a.kind, b.kind}, {"bounds", a.bounds, b.bounds}, {"zoom", a.zoom, b.zoom},
			{"clip", a.clip, b.clip}, {"hidden", a.hidden, b.hidden}, {"collapsed", a.collapsed, b.collapsed},
			// Hits use the resolved contours even for nodes that draw no
			// primitives. A nil list hits the box, an empty list hits nothing.
			{"hitsNil", a.hits == nil, b.hits == nil}, {"hits", a.hits, b.hits},
			{"radii", a.style.radii, b.style.radii}, {"borderW", a.style.borderW, b.style.borderW},
			{"overflowX", a.style.overflowX, b.style.overflowX}, {"overflowY", a.style.overflowY, b.style.overflowY},
			{"plainScroller", a.plainScroller(), b.plainScroller()},
			{"hasVis", a.observer.hasVis(), b.observer.hasVis()},
			{"visOpts", visibilityOptsOf(a), visibilityOptsOf(b)},
			{"passThrough", a.layer != nil && a.layer.passThrough, b.layer != nil && b.layer.passThrough},
			{"summary", a.sub, b.sub}, {"below", a.below, b.below}, {"extent", a.extent, b.extent},
			{"cursorSet", acSet, bcSet}, {"cursor", ac, bc},
			{"scroll", a.scroll, b.scroll}, {"scrollMin", a.scrollMin, b.scrollMin},
			{"scrollMax", a.scrollMax, b.scrollMax}, {"contentSize", a.contentSize, b.contentSize},
			{"parent", gp[got.parent(a)], wp[want.parent(b)]}, {"children", len(a.children), len(b.children)},
		} {
			if err := diff(path, field.name, field.a, field.b); err != nil {
				return err
			}
		}
	}
	if got.sourceImages.count() != want.sourceImages.count() {
		return fmt.Errorf("ui: incremental verification: window.imageSources: unexpected bindings")
	}
	if got.vectorIcons.count() != want.vectorIcons.count() {
		return fmt.Errorf("ui: incremental verification: window.vectorIcons: unexpected bindings")
	}
	keys := func(f *frame) []string {
		out := make([]string, 0, f.byID.len())
		f.byID.each(func(id string, _ *node) { out = append(out, id) })
		slices.Sort(out)
		return out
	}
	names := func(nodes []*node, p map[*node]string) []string {
		out := make([]string, len(nodes))
		for i, n := range nodes {
			out[i] = p[n]
		}
		return out
	}
	type liveSource struct {
		node                    string
		imageKey, imageVersion  uint64
		imageWidth, imageHeight int
	}
	liveSources := func(sources []paintLiveSource, p map[*node]string) []liveSource {
		out := make([]liveSource, len(sources))
		for i, s := range sources {
			out[i] = liveSource{p[s.n], s.imageKey, s.imageVersion, s.imageWidth, s.imageHeight}
		}
		return out
	}
	type motionEntry struct {
		node string
		fx   motionFx
	}
	motion := func(f *frame, p map[*node]string) []motionEntry {
		out := make([]motionEntry, 0, len(f.motion))
		for n, fx := range f.motion {
			out = append(out, motionEntry{p[n], fx})
		}
		slices.SortFunc(out, func(a, b motionEntry) int { return strings.Compare(a.node, b.node) })
		return out
	}
	radioErrTexts := func(errs []error) []string {
		if len(errs) == 0 {
			return nil
		}
		out := make([]string, len(errs))
		for i, err := range errs {
			out[i] = err.Error()
		}
		return out
	}
	for _, field := range []struct {
		name string
		a, b any
	}{
		{"radioErrors", radioErrTexts(got.radioErrors), radioErrTexts(want.radioErrors)},
		{"byID", keys(got), keys(want)}, {"modal", gp[got.modal], wp[want.modal]},
		{"focusOrder", names(got.focusOrder(), gp), names(want.focusOrder(), wp)},
		// Hit testing walks this order backwards. Compare the tree traversal
		// directly, independent of focusability, summaries and ink searches.
		{"hitOrder", order, wantOrder},
		{"scrollers", names(got.scrollers, gp), names(want.scrollers, wp)},
		{"sizeWatch", names(got.sizeWatch, gp), names(want.sizeWatch, wp)},
		{"paintLiveSources", liveSources(got.paintLiveSources, gp), liveSources(want.paintLiveSources, wp)},
		{"colorUnsafe", got.colorUnsafe, want.colorUnsafe},
		{"hosts", names(got.hosts, gp), names(want.hosts, wp)}, {"hostSpecs", got.hostSpecs, want.hostSpecs},
		{"titleBarHeight", got.titleBarHeight, want.titleBarHeight},
		{"standardTitleBar", got.standardTitleBar, want.standardTitleBar},
		{"focus", got.focus, want.focus}, {"private", got.private, want.private},
		{"dragPreview", got.dragPreview, want.dragPreview}, {"animating", got.animating, want.animating},
		{"indicatorAnimating", got.indicatorAnimating, want.indicatorAnimating},
		{"motionAnimating", got.motionAnimating, want.motionAnimating},
		{"paintAnimating", got.paintAnimating, want.paintAnimating},
		{"delayWakeAt", got.delayWakeAt, want.delayWakeAt},
		{"hasBuildStyleAnim", got.hasBuildStyleAnim, want.hasBuildStyleAnim},
		{"delayRepaintable", got.delayRepaintable, want.delayRepaintable},
		{"motion", motion(got, gp), motion(want, wp)},
		{"semHash", got.semHash, want.semHash}, {"axHash", got.axHash, want.axHash},
		{"sem", got.sem, want.sem}, {"ax", got.ax, want.ax}, {"scene", got.scene, want.scene},
	} {
		if err := diff("window", field.name, field.a, field.b); err != nil {
			return err
		}
	}
	if !maps.Equal(got.controlMotions, want.controlMotions) || got.focusRings.shown != want.focusRings.shown {
		return fmt.Errorf("ui: incremental verification: window decorations differ")
	}
	if err := compareScrollbars(got.scrollbars, want.scrollbars); err != nil {
		return err
	}
	a, b := got.focusRings.fading, want.focusRings.fading
	if (a == nil) != (b == nil) || a != nil && *a != *b {
		return fmt.Errorf("ui: incremental verification: window focus fade differs")
	}
	if len(got.refs) != len(want.refs) {
		return fmt.Errorf("ui: incremental verification: window.refs.length: %d != %d", len(got.refs), len(want.refs))
	}
	for ref, a := range got.refs {
		b, ok := want.refs[ref]
		if !ok {
			return fmt.Errorf("ui: incremental verification: window.refs: reference missing in full rebuild")
		}
		ap, aFound := gp[a]
		bp, bFound := wp[b]
		if a == nil && b == nil {
			continue
		}
		if !aFound || !bFound || ap != bp {
			return fmt.Errorf("ui: incremental verification: window.refs.node: %q != %q", ap, bp)
		}
	}
	return nil
}

func compareScrollbars(a, b *scrollbarFrame) error {
	if (a == nil) != (b == nil) {
		return fmt.Errorf("ui: incremental verification: scrollbar policy differs")
	}
	if a == nil {
		return nil
	}
	if a.hover != b.hover || a.drag != b.drag || a.next != b.next || a.auto != b.auto || a.moving != b.moving || a.epoch != b.epoch || a.flashCount != b.flashCount {
		return fmt.Errorf("ui: incremental verification: scrollbar activity differs")
	}
	if !maps.Equal(a.axes, b.axes) {
		return fmt.Errorf("ui: incremental verification: scrollbar axis samples differ")
	}
	return nil
}

func compareTextNode(diff func(path, field string, a, b any) error, path string, a, b *node) error {
	if a.text != b.text {
		return diff(path, "text", a.text, b.text)
	}
	if len(a.spans) != len(b.spans) {
		return diff(path, "spansLen", len(a.spans), len(b.spans))
	}
	for i := range a.spans {
		if !sameSpan(&a.spans[i], &b.spans[i]) || a.spans[i].isLink() != b.spans[i].isLink() {
			return fmt.Errorf("ui: incremental verification: %s.spans[%d]: differs", path, i)
		}
	}
	if !a.isHidden() && !b.isHidden() && (a.para == nil) != (b.para == nil) {
		return diff(path, "paraNil", a.para == nil, b.para == nil)
	}
	ap, bp := a.para, b.para
	if ap == nil || bp == nil || ap == bp {
		return nil
	}
	if ap.Width != bp.Width || ap.Height != bp.Height || ap.Truncated != bp.Truncated || len(ap.Lines) != len(bp.Lines) {
		return fmt.Errorf("ui: incremental verification: %s.para: differs", path)
	}
	if len(a.spans) == 0 {
		for li := range ap.Lines {
			al, bl := &ap.Lines[li], &bp.Lines[li]
			if al.Start != bl.Start || al.End != bl.End || al.Width != bl.Width || al.Top() != bl.Top() || al.Height != bl.Height {
				return fmt.Errorf("ui: incremental verification: %s.para.Lines[%d]: differs", path, li)
			}
		}
		return nil
	}
	var aSegs, bSegs []text.RunSegment
	for li := range ap.Lines {
		al, bl := &ap.Lines[li], &bp.Lines[li]
		if al.Start != bl.Start || al.End != bl.End || al.Width != bl.Width ||
			al.Top() != bl.Top() || al.Height != bl.Height || al.RightToLeft != bl.RightToLeft {
			return fmt.Errorf("ui: incremental verification: %s.para.Lines[%d]: differs", path, li)
		}
		aSegs = ap.AppendRunSegments(aSegs[:0], li)
		bSegs = bp.AppendRunSegments(bSegs[:0], li)
		if !slices.Equal(aSegs, bSegs) {
			return fmt.Errorf("ui: incremental verification: %s.para.Lines[%d].RunSegments: %+v != %+v", path, li, aSegs, bSegs)
		}
		if !slices.Equal(al.RangeExtents(al.Start, al.End), bl.RangeExtents(bl.Start, bl.End)) {
			return fmt.Errorf("ui: incremental verification: %s.para.Lines[%d].RangeExtents: differs", path, li)
		}
		for _, off := range []int{al.Start, (al.Start + al.End) / 2, al.End} {
			for _, aff := range []text.Affinity{text.AffinityStrong, text.AffinityBefore, text.AffinityAfter} {
				if al.CaretXAffinity(off, aff) != bl.CaretXAffinity(off, aff) {
					return fmt.Errorf("ui: incremental verification: %s.para.Lines[%d].CaretX(%d, %d): differs", path, li, off, aff)
				}
			}
		}
		for _, seg := range aSegs {
			for _, off := range []int{seg.MinCluster, seg.MaxCluster} {
				for _, aff := range []text.Affinity{text.AffinityBefore, text.AffinityAfter} {
					if al.CaretXAffinity(off, aff) != bl.CaretXAffinity(off, aff) {
						return fmt.Errorf("ui: incremental verification: %s.para.Lines[%d].segCaret(%d, %d): differs", path, li, off, aff)
					}
				}
			}
			for _, x := range []float32{seg.Left, seg.Left + 1, (seg.Left + seg.Right) / 2, seg.Right - 1, seg.Right} {
				ai, aa := al.IndexAtX(x)
				bi, ba := bl.IndexAtX(x)
				if ai != bi || aa != ba {
					return fmt.Errorf("ui: incremental verification: %s.para.Lines[%d].IndexAtX(%v): (%d,%d) != (%d,%d)", path, li, x, ai, aa, bi, ba)
				}
			}
		}
	}
	return nil
}

// Cursor changes have no display-list primitive, so verification checks their
// effective style separately, with the same per-frame override precedence.
func verifyFrameCursor(f *frame, n *node) (Cursor, bool) {
	s := n.style
	if override, ok := f.paintOverrides[n]; ok {
		s = override
	}
	return s.cursor, s.set[0]&sCursor != 0
}

func verifyFrameUnderline(f *frame, n *node) (UnderlineStyle, uint64) {
	if f.paintDyn != nil && f.paintDyn.underlines != nil {
		if u, ok := f.paintDyn.underlines[n]; ok {
			return u, sUnderline
		}
	}
	s := n.style
	if override, ok := f.paintOverrides[n]; ok {
		s = override
	}
	return s.underline, s.set[0] & sUnderline
}

// firstFrameDifference reports a field path and uses exact numeric equality.
// Slices are compared entry by entry, with nil and empty representing the
// same empty list. Pixel buffers are compared as data, not image pointers.
func firstFrameDifference(a, b reflect.Value, path string) string {
	if !a.IsValid() || !b.IsValid() {
		if a.IsValid() != b.IsValid() {
			return path + ": missing value"
		}
		return ""
	}
	if a.Type() != b.Type() {
		return path + ": type differs"
	}
	switch a.Kind() {
	case reflect.Pointer, reflect.Interface:
		if a.IsNil() || b.IsNil() {
			if a.IsNil() != b.IsNil() {
				return path + ": nil differs"
			}
			return ""
		}
		return firstFrameDifference(a.Elem(), b.Elem(), path)
	case reflect.Struct:
		for i := 0; i < a.NumField(); i++ {
			if d := firstFrameDifference(a.Field(i), b.Field(i), path+"."+a.Type().Field(i).Name); d != "" {
				return d
			}
		}
	case reflect.Slice, reflect.Array:
		if a.Len() != b.Len() {
			return fmt.Sprintf("%s.length: %d != %d", path, a.Len(), b.Len())
		}
		for i := 0; i < a.Len(); i++ {
			if d := firstFrameDifference(a.Index(i), b.Index(i), fmt.Sprintf("%s[%d]", path, i)); d != "" {
				return d
			}
		}
	case reflect.Float32, reflect.Float64:
		if a.Float() != b.Float() {
			return fmt.Sprintf("%s: %v != %v", path, a.Float(), b.Float())
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if a.Int() != b.Int() {
			return fmt.Sprintf("%s: %d != %d", path, a.Int(), b.Int())
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if a.Uint() != b.Uint() {
			return fmt.Sprintf("%s: %d != %d", path, a.Uint(), b.Uint())
		}
	case reflect.Bool:
		if a.Bool() != b.Bool() {
			return path + ": differs"
		}
	case reflect.String:
		if a.String() != b.String() {
			return fmt.Sprintf("%s: %q != %q", path, a.String(), b.String())
		}
	default:
		panic("unsupported frame comparison: " + path + " (" + a.Kind().String() + ")")
	}
	return ""
}
