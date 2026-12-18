//go:build (linux && !android && (amd64 || arm64)) || (windows && (amd64 || arm64))

package accesskit

func (m *mapper) clearAnnouncements() {
	clear(m.announce.queue)
	m.announce.queue = nil
}

func (m *mapper) canUpdateAnnounceOnly() bool {
	root := m.byID[rootID]
	return root != nil && root.source != nil
}

func (m *mapper) resetUnpublishedTree() {
	next, queue := m.next, m.announce.queue
	*m = mapper{next: next}
	m.announce.queue = queue
}
