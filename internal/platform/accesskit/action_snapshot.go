package accesskit

import (
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/platform"
)

// Native worker threads may only load the published snapshot. The UI can
// already be building the next tree, including mutating mappedLine in place.
// AXNode trees and the runs allocated by splitLine are immutable.
type actionSnapshot struct {
	root                  *platform.AXNode
	last, field, revision uint64
	text                  string
	runs                  []*textSegment
}

func (m *mapper) buildActionSnapshot(old *actionSnapshot) *actionSnapshot {
	root := m.byID[rootID]
	if root == nil {
		return nil
	}
	e := &m.editor
	s := actionSnapshot{root: root.source, last: m.next, field: e.field, revision: e.revision, text: e.text}
	if old != nil && old.field == e.field && old.revision == e.revision && old.last == m.next {
		if old.root == s.root {
			return nil
		}
		s.runs = old.runs
	} else if e.field != 0 {
		s.runs = make([]*textSegment, 0, len(e.children))
		for _, line := range e.lines {
			for i := range line.runs {
				s.runs = append(s.runs, &line.runs[i])
			}
		}
	}
	return &s
}

func (m *mapper) publishActions(dst *atomic.Pointer[actionSnapshot]) {
	if s := m.buildActionSnapshot(dst.Load()); s != nil {
		dst.Store(s)
	}
}

func (s *actionSnapshot) offset(p textPosition) (int, bool) {
	start := 0
	for _, run := range s.runs {
		if run.node.id == p.node {
			return run.offset(start, p.index)
		}
		start += run.end - run.start
	}
	return 0, false
}

func actionNode(root *platform.AXNode, id string) *platform.AXNode {
	if root == nil || root.Role == "webview" {
		return nil
	}
	if root.ID == id {
		return root
	}
	for _, child := range root.Children {
		if n := actionNode(child, id); n != nil {
			return n
		}
	}
	return nil
}
