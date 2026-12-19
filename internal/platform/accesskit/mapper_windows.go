//go:build windows && (amd64 || arm64)

package accesskit

import "slices"

func (m *mapper) withAttachedSlot(n node) node {
	if n.id == rootID && m.announce.attached && m.announce.id != 0 && !slices.Contains(n.children, m.announce.id) {
		n.children = append(slices.Clone(n.children), m.announce.id)
	}
	return n
}
