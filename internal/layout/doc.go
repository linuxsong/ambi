// Package layout is a pure-Go port of the flexbox and CSS Grid layout
// algorithms of Taffy (https://github.com/DioxusLabs/taffy, MIT licensed),
// pinned at commit 0064bd54cbe38bf1d8bcd6ec6ab0704d45fb048a. See
// THIRD_PARTY_NOTICES.md at the repository root for the Taffy license.
//
// The package computes CSS flexbox and CSS Grid layout (non-named subset:
// explicit/implicit tracks, fr/minmax/fit-content/auto-fill/auto-fit,
// numeric/span line placement, row/column dense auto-placement, gaps, alignment,
// baseline alignment, out-of-flow grid area resolution, and RTL mirroring) for
// a tree of nodes. Every node with children is a flex or grid container
// according to [Style.Display]; nodes without children are leaves whose size and
// optional baselines may be provided by a [Leaf] (for example, text, or a
// size-only [MeasureFunc]). CSS block layout and
// named grid lines/areas are not implemented.
//
// Typical per-frame use:
//
//	t.Reset()
//	text := t.NewLeaf(textStyle, measureText)
//	root := t.NewNode(rootStyle, text)
//	if err := t.Compute(root, layout.Size[layout.AvailableSpace]{
//		Width: layout.Definite(800), Height: layout.Definite(600),
//	}, layout.Options{RoundingScale: scale}); err != nil {
//		// invalid style input
//	}
//	l := t.Layout(text) // location relative to the parent's border box
//
// Styles should be built from [DefaultStyle]; the zero [Style] is not a valid
// CSS initial style (see the field documentation).
//
// The code mirrors Taffy's structure and function names (in Go style) so that
// upstream fixes can be synced. Files carry a header naming the Taffy source
// file they were ported from.
package layout
