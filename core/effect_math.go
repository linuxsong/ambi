package core

// nodeVisualEffect returns the effective (scale, rotation, active) visual
// transform of n, honoring active Phase 2 dynamic transition overrides first.
func nodeVisualEffect(n *RenderNode) (scale, rotation float32, active bool) {
	scale = 1
	if n == nil {
		return 1, 0, false
	}
	if n.hasResolvedDynStyle() && n.cold.dynStyle.hasEffOverride {
		scale = n.cold.dynStyle.effScale
		rotation = n.cold.dynStyle.effRotation
		return scale, rotation, scale != 1 || rotation != 0
	}
	rs, _ := n.effectiveResolvedStyle()
	if rs != nil && rs.set[0]&(sScaleEffect|sRotationEffect) != 0 {
		eff := rs.effects()
		if rs.set[0]&sScaleEffect != 0 {
			scale = eff.scale
		}
		if rs.set[0]&sRotationEffect != 0 {
			rotation = eff.rotation
		}
	}
	return scale, rotation, scale != 1 || rotation != 0
}
