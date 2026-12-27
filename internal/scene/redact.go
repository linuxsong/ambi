package scene

import "slices"

type cmdPrivacy uint8

const (
	cmdPublic         cmdPrivacy = 0
	cmdPrivateContent cmdPrivacy = 1 << 0 // primitives and non-segment layers inside BeginPrivate..EndPrivate
	cmdPrivateMask    cmdPrivacy = 1 << 1 // exclusive redaction mask quad emitted by AddPrivateMask/AddPrivateRoundedMask
	cmdHostPrivate    cmdPrivacy = 1 << 2 // CmdImages containing Image.HostPrivate == true
)

// BeginPrivate opens a privacy-sensitive recording scope at the current command
// position. Nested calls increment privateDepth. Primitives and non-segment
// layers recorded while privateDepth > 0 are tagged with cmdPrivateContent and
// physically omitted (with visible private-internal layers promoted to Opacity 1)
// by Redacted. Pure structural commands (CmdClip, CmdLayerEnd, automatic segment
// CmdLayer) always remain cmdPublic. Rewound atomically by Mark/Rewind.
// Safe to call on a nil receiver.
func (s *Scene) BeginPrivate() {
	if s == nil {
		return
	}
	s.privateDepth++
}

// EndPrivate closes the innermost active privacy scope opened by BeginPrivate.
// Mismatched calls when privateDepth == 0 or on a nil receiver are safe no-ops.
func (s *Scene) EndPrivate() {
	if s == nil || s.privateDepth == 0 {
		return
	}
	s.privateDepth--
}

// PrivateDepth reports the current active BeginPrivate nesting depth (0 for nil).
func (s *Scene) PrivateDepth() int {
	if s == nil {
		return 0
	}
	return s.privateDepth
}

// AddPrivateMask records an invisible redaction mask quad covering logical
// rect r under the active transform, clip (including Clip.MaskIndex), and layer
// stack, snapped outward to integer physical pixels via floor/ceil. The command
// is tagged exclusively with cmdPrivateMask (never OR'd with cmdPrivateContent).
// Normal rendering skips it (Fill.A == 0); Scene.Redacted materializes it in
// place as an opaque black RGBA(0,0,0,1) quad. Clipped-out, empty, non-finite
// rects, or calls on a nil receiver are skipped.
func (s *Scene) AddPrivateMask(r Rect) {
	if s == nil {
		return
	}
	s.addRawPrivateMask(s.Transform().Rect(r), [4]float32{})
}

// AddPrivateRoundedMask records an invisible rounded redaction mask quad
// covering logical rect r with corner radii under the active transform, clip
// (including Clip.MaskIndex), and layer stack. Bounds are snapped outward to
// integer physical pixels via floor/ceil and radii are scaled by the active
// transform scale. Clipped-out, empty, non-finite rects, or calls on a nil
// receiver are skipped.
func (s *Scene) AddPrivateRoundedMask(r Rect, radii [4]float32) {
	if s == nil {
		return
	}
	t := s.Transform()
	s.addRawPrivateMask(t.Rect(r), ScaleRadii(radii, t.Scale))
}

func (s *Scene) addRawPrivateMask(phys Rect, physRadii [4]float32) {
	if !rectFinite(phys) || phys.Empty() || s.clippedOut(phys) {
		return
	}
	physRadii = NormalizeRadii(phys, physRadii)
	snapped := pixelFootprint(phys)
	s.Quads = append(s.Quads, Quad{
		Bounds: snapped,
		Radii:  physRadii,
		Fill:   Color{0, 0, 0, 0},
	})
	s.extendRangeWithPrivacy(CmdQuads, len(s.Quads)-1, len(s.Quads), cmdPrivateMask)
}

func (s *Scene) copyPrivateMasks(qs []Quad, move func(Rect) Rect) {
	for _, q := range qs {
		s.addRawPrivateMask(move(q.Bounds), q.Radii)
	}
}

func (s *Scene) currentContentPrivacy() cmdPrivacy {
	if s.privateDepth > 0 {
		return cmdPrivateContent
	}
	return cmdPublic
}

func (s *Scene) cmdPrivacyAt(i int) cmdPrivacy {
	if len(s.cmdPrivacy) == 0 {
		return cmdPublic
	}
	return s.cmdPrivacy[i]
}

func (s *Scene) appendCmdWithPrivacy(cmd Cmd, priv cmdPrivacy) {
	if priv&(cmdPrivateContent|cmdPrivateMask) != 0 {
		s.hasPrivateCmds = true
	}
	if priv&cmdHostPrivate != 0 {
		s.hasHostPrivate = true
	}
	s.Cmds = append(s.Cmds, cmd)
	if len(s.cmdPrivacy) > 0 {
		s.cmdPrivacy = append(s.cmdPrivacy, priv)
		return
	}
	if priv != cmdPublic {
		n := len(s.Cmds)
		if cap(s.cmdPrivacy) >= n {
			s.cmdPrivacy = s.cmdPrivacy[:n]
			clear(s.cmdPrivacy[:n-1])
		} else {
			s.cmdPrivacy = make([]cmdPrivacy, n)
		}
		s.cmdPrivacy[n-1] = priv
	}
}

func (s *Scene) extendRangeWithPrivacy(kind CmdKind, start, end int, priv cmdPrivacy) {
	if n := len(s.Cmds); n > 0 && s.Cmds[n-1].Kind == kind && s.cmdPrivacyAt(n-1) == priv {
		s.Cmds[n-1].End = end
		return
	}
	s.appendCmdWithPrivacy(Cmd{Kind: kind, Start: start, End: end}, priv)
}

func (s *Scene) truncateCmds(n int) {
	s.Cmds = s.Cmds[:n]
	if len(s.cmdPrivacy) > 0 {
		s.cmdPrivacy = s.cmdPrivacy[:n]
	}
}

func (s *Scene) spliceCmds(dstIdx, srcIdx int) {
	copy(s.Cmds[dstIdx:], s.Cmds[srcIdx:])
	s.Cmds = s.Cmds[:len(s.Cmds)-(srcIdx-dstIdx)]
	if len(s.cmdPrivacy) > 0 {
		copy(s.cmdPrivacy[dstIdx:], s.cmdPrivacy[srcIdx:])
		s.cmdPrivacy = s.cmdPrivacy[:len(s.Cmds)]
	}
}

func (s *Scene) hasNonPublicCmdFrom(start int) bool {
	if len(s.cmdPrivacy) == 0 {
		return false
	}
	for i := start; i < len(s.cmdPrivacy); i++ {
		if s.cmdPrivacy[i] != cmdPublic {
			return true
		}
	}
	return false
}

func (s *Scene) recomputePrivacyFlags() {
	var hasPriv, hasHost bool
	for _, p := range s.cmdPrivacy {
		if p&(cmdPrivateContent|cmdPrivateMask) != 0 {
			hasPriv = true
		}
		if p&cmdHostPrivate != 0 {
			hasHost = true
		}
	}
	s.hasPrivateCmds = hasPriv
	s.hasHostPrivate = hasHost
	if !hasPriv && !hasHost {
		s.cmdPrivacy = nil
	}
}

// HasRedaction reports whether s retains any legacy Quad.Redact placeholder,
// privacy-scoped command, privacy mask, or HostPrivate image (false for nil).
func (s *Scene) HasRedaction() bool {
	return s != nil && (s.hasRedact || s.hasPrivateCmds || s.hasHostPrivate)
}

// HasHostPrivate reports whether s retains at least one Image with
// HostPrivate == true (false for nil).
func (s *Scene) HasHostPrivate() bool {
	return s != nil && s.hasHostPrivate
}

// RedactHostPrivate returns a read-only render snapshot of s in which every
// Image with HostPrivate == true (whether public or inside BeginPrivate) is
// physically removed (stripping Src, Key, Version, and HostPrivate so warm
// renderer caches cannot replay old pixels) and replaced in place by an opaque
// black pixel-snapped Quad (tagged cmdPublic) covering its finite non-empty
// Extent when Opacity > 0. All remaining non-HostPrivate commands keep their
// non-Host privacy tags (cmdPrivateContent / cmdPrivateMask) and retained
// Quad.Redact flags so s.RedactHostPrivate().Redacted() is pixel-identical to
// s.Redacted().
// Returns s unchanged with 0 allocations when s == nil or !s.HasHostPrivate().
func (s *Scene) RedactHostPrivate() *Scene {
	if s == nil || !s.hasHostPrivate {
		return s
	}
	return s.buildRedacted(false)
}

// Redacted returns a read-only render snapshot of s with:
//  1. Every Image with HostPrivate == true (public or nested inside BeginPrivate)
//     physically removed and replaced in place by an opaque black pixel-snapped
//     Quad covering its finite non-empty Extent when Opacity > 0;
//  2. All remaining BeginPrivate..EndPrivate content primitives physically
//     omitted, visible non-segment private-internal layers raised to Opacity 1,
//     and exclusive cmdPrivateMask quads materialized in place as opaque black
//     RGBA(0,0,0,1) under the original CmdClip (including Clip.MaskIndex),
//     Layer transform, and sibling Z-order;
//  3. Legacy public Quad.Redact placeholders materialized in place with
//     Fill.A = 1 while retaining Redact = true (preserving exact existing
//     behavior when no private commands or HostPrivate images exist).
//
// Returns s unchanged with 0 allocations when s == nil or !s.HasRedaction().
func (s *Scene) Redacted() *Scene {
	if s == nil || !s.HasRedaction() {
		return s
	}
	if !s.hasPrivateCmds && !s.hasHostPrivate {
		return s.redactLegacyOnly()
	}
	return s.buildRedacted(true)
}

func (s *Scene) redactLegacyOnly() *Scene {
	c := *s
	c.Quads = slices.Clone(s.Quads)
	c.borderEdges = slices.Clone(s.borderEdges)
	c.Glyphs = slices.Clone(s.Glyphs)
	c.Shadows = slices.Clone(s.Shadows)
	c.Images = slices.Clone(s.Images)
	c.Masks = slices.Clone(s.Masks)
	c.GradMasks = slices.Clone(s.GradMasks)
	c.Clips = slices.Clone(s.Clips)
	c.ClipMasks = slices.Clone(s.ClipMasks)
	c.Layers = slices.Clone(s.Layers)
	c.LayerTransforms = slices.Clone(s.LayerTransforms)
	c.Cmds = slices.Clone(s.Cmds)
	for j := range c.Quads {
		if q := &c.Quads[j]; q.Redact {
			q.Fill.A = 1
		}
	}
	c.privateDepth = 0
	c.layerRanges = nil
	c.clipStack, c.layerStack, c.clipUndo, c.layerUndo = nil, nil, nil, nil
	c.copyMaskMap, c.copyEpoch = nil, 0
	return &c
}

func retainedPrivacy(priv cmdPrivacy, redactPrivate bool) cmdPrivacy {
	if redactPrivate {
		return cmdPublic
	}
	return priv &^ cmdHostPrivate
}

func (s *Scene) buildRedacted(redactPrivate bool) *Scene {
	out := &Scene{
		Width:                     s.Width,
		Height:                    s.Height,
		Clear:                     s.Clear,
		Clips:                     slices.Clone(s.Clips),
		ClipMasks:                 slices.Clone(s.ClipMasks),
		Layers:                    slices.Clone(s.Layers),
		LayerTransforms:           slices.Clone(s.LayerTransforms),
		extractedOuterMaskPlusOne: s.extractedOuterMaskPlusOne,
		xf:                        s.xf,
	}
	borderCur := 0
	for i, cmd := range s.Cmds {
		priv := s.cmdPrivacyAt(i)
		switch cmd.Kind {
		case CmdClip, CmdLayerEnd:
			out.appendCmdWithPrivacy(cmd, cmdPublic)
		case CmdLayer:
			out.appendRedactedLayer(cmd, priv, redactPrivate)
		case CmdImages:
			out.appendRedactedImages(s.Images[cmd.Start:cmd.End], priv, redactPrivate)
		case CmdQuads:
			borderCur = out.appendRedactedQuads(s, cmd, priv, redactPrivate, borderCur)
		case CmdGlyphs:
			out.appendRedactedGlyphs(s.Glyphs[cmd.Start:cmd.End], priv, redactPrivate)
		case CmdShadows:
			out.appendRedactedShadows(s.Shadows[cmd.Start:cmd.End], priv, redactPrivate)
		case CmdMasks:
			out.appendRedactedMasks(s.Masks[cmd.Start:cmd.End], priv, redactPrivate)
		case CmdGradMasks:
			out.appendRedactedGradMasks(s.GradMasks[cmd.Start:cmd.End], priv, redactPrivate)
		}
	}
	return out
}

func (out *Scene) appendRedactedLayer(cmd Cmd, priv cmdPrivacy, redactPrivate bool) {
	if redactPrivate && priv&cmdPrivateContent != 0 {
		l := &out.Layers[cmd.Start]
		if !l.segment && l.Opacity > 0 && l.Opacity < 1 {
			l.Opacity = 1
		}
	}
	out.appendCmdWithPrivacy(cmd, retainedPrivacy(priv, redactPrivate))
}

func (out *Scene) appendRedactedImages(imgs []Image, priv cmdPrivacy, redactPrivate bool) {
	omitNonHost := redactPrivate && priv&cmdPrivateContent != 0
	outPriv := retainedPrivacy(priv, redactPrivate)
	for _, img := range imgs {
		if img.HostPrivate {
			ext := img.Extent()
			if img.Opacity > 0 && rectFinite(ext) && !ext.Empty() {
				out.Quads = append(out.Quads, Quad{
					Bounds: pixelFootprint(ext),
					Fill:   Color{0, 0, 0, 1},
				})
				out.extendRangeWithPrivacy(CmdQuads, len(out.Quads)-1, len(out.Quads), cmdPublic)
			}
			continue
		}
		if omitNonHost {
			continue
		}
		out.Images = append(out.Images, img)
		out.extendRangeWithPrivacy(CmdImages, len(out.Images)-1, len(out.Images), outPriv)
	}
}

func (out *Scene) appendRedactedQuads(src *Scene, cmd Cmd, priv cmdPrivacy, redactPrivate bool, borderCur int) int {
	if priv&cmdPrivateMask != 0 {
		start := len(out.Quads)
		for qi := cmd.Start; qi < cmd.End; qi++ {
			q := src.Quads[qi]
			if redactPrivate {
				out.Quads = append(out.Quads, Quad{
					Bounds: q.Bounds,
					Radii:  q.Radii,
					Fill:   Color{0, 0, 0, 1},
				})
			} else {
				out.Quads = append(out.Quads, q)
			}
		}
		if len(out.Quads) > start {
			out.extendRangeWithPrivacy(CmdQuads, start, len(out.Quads), retainedPrivacy(priv, redactPrivate))
		}
		return borderCur
	}
	if redactPrivate && priv&cmdPrivateContent != 0 {
		return borderCur
	}
	outPriv := retainedPrivacy(priv, redactPrivate)
	start := len(out.Quads)
	for qi := cmd.Start; qi < cmd.End; qi++ {
		for borderCur < len(src.borderEdges) && src.borderEdges[borderCur].quad < qi {
			borderCur++
		}
		q := src.Quads[qi]
		if q.Redact {
			out.hasRedact = true
			if redactPrivate {
				q.Fill.A = 1
			}
		}
		dstIdx := len(out.Quads)
		out.Quads = append(out.Quads, q)
		if borderCur < len(src.borderEdges) && src.borderEdges[borderCur].quad == qi {
			out.borderEdges = append(out.borderEdges, borderEdges{
				quad:   dstIdx,
				widths: src.borderEdges[borderCur].widths,
			})
			borderCur++
		}
	}
	if len(out.Quads) > start {
		out.extendRangeWithPrivacy(CmdQuads, start, len(out.Quads), outPriv)
	}
	return borderCur
}

func (out *Scene) appendRedactedGlyphs(gs []Glyph, priv cmdPrivacy, redactPrivate bool) {
	if redactPrivate && priv&cmdPrivateContent != 0 {
		return
	}
	start := len(out.Glyphs)
	out.Glyphs = append(out.Glyphs, gs...)
	if len(out.Glyphs) > start {
		out.extendRangeWithPrivacy(CmdGlyphs, start, len(out.Glyphs), retainedPrivacy(priv, redactPrivate))
	}
}

func (out *Scene) appendRedactedShadows(shs []Shadow, priv cmdPrivacy, redactPrivate bool) {
	if redactPrivate && priv&cmdPrivateContent != 0 {
		return
	}
	start := len(out.Shadows)
	out.Shadows = append(out.Shadows, shs...)
	if len(out.Shadows) > start {
		out.extendRangeWithPrivacy(CmdShadows, start, len(out.Shadows), retainedPrivacy(priv, redactPrivate))
	}
}

func (out *Scene) appendRedactedMasks(ms []Mask, priv cmdPrivacy, redactPrivate bool) {
	if redactPrivate && priv&cmdPrivateContent != 0 {
		return
	}
	start := len(out.Masks)
	out.Masks = append(out.Masks, ms...)
	if len(out.Masks) > start {
		out.extendRangeWithPrivacy(CmdMasks, start, len(out.Masks), retainedPrivacy(priv, redactPrivate))
	}
}

func (out *Scene) appendRedactedGradMasks(ms []GradMask, priv cmdPrivacy, redactPrivate bool) {
	if redactPrivate && priv&cmdPrivateContent != 0 {
		return
	}
	start := len(out.GradMasks)
	out.GradMasks = append(out.GradMasks, ms...)
	if len(out.GradMasks) > start {
		out.extendRangeWithPrivacy(CmdGradMasks, start, len(out.GradMasks), retainedPrivacy(priv, redactPrivate))
	}
}

// CmdPrivacyEqual reports whether s and other have identical per-command
// privacy classifications (used by the incremental frame oracle).
// Safe to call when either or both receivers are nil.
func (s *Scene) CmdPrivacyEqual(other *Scene) bool {
	if s == other {
		return true
	}
	if s == nil || other == nil || len(s.Cmds) != len(other.Cmds) {
		return false
	}
	if len(s.cmdPrivacy) == 0 && len(other.cmdPrivacy) == 0 {
		return true
	}
	for i := range s.Cmds {
		if s.cmdPrivacyAt(i) != other.cmdPrivacyAt(i) {
			return false
		}
	}
	return true
}
