package core

// styleChain holds immutable *styleSpec references in exactly 24 bytes.
// Entries are normalized with no leading holes: s0 -> s1 -> *more.
type styleChain struct {
	s0, s1 *styleSpec
	more   *[]*styleSpec
}

func (c *styleChain) appendStyle(s Style) {
	c.appendSpec(s.spec)
}

func (c *styleChain) appendSpec(spec *styleSpec) {
	if spec == nil {
		return
	}
	if c.s0 == nil {
		c.s0 = spec
		return
	}
	if c.s1 == nil {
		c.s1 = spec
		return
	}
	if c.more == nil {
		s := []*styleSpec{spec}
		c.more = &s
		return
	}
	*c.more = append(*c.more, spec)
}

// foldCore applies every styleSpec core in c left-to-right onto dst with zero allocations.
func (c *styleChain) foldCore(dst *resolvedStyle) {
	if dst == nil || c.s0 == nil {
		return
	}
	dst.apply(&c.s0.core)
	if c.s1 == nil {
		return
	}
	dst.apply(&c.s1.core)
	if c.more == nil {
		return
	}
	for _, sp := range *c.more {
		dst.apply(&sp.core)
	}
}

func (c *styleChain) equal(other styleChain) bool {
	if c.s0 != other.s0 || c.s1 != other.s1 {
		return false
	}
	if c.more == other.more {
		return true
	}
	if c.more == nil || other.more == nil {
		return false
	}
	a, b := *c.more, *other.more
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
