package core

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

type scopedIDKey struct {
	scope string
	id    string
}

type idIndex struct {
	byScope      map[scopedIDKey][]NodeID
	byBareID     map[string][]NodeID
	byDisambigID map[string]NodeID
	byPath       map[string]NodeID
	pathByNode   map[NodeID]string
	disambigByID map[NodeID]string
	dupErrors    []error
	dirty        bool
}

func newIDIndex() idIndex {
	return idIndex{
		byScope:      make(map[scopedIDKey][]NodeID),
		byBareID:     make(map[string][]NodeID),
		byDisambigID: make(map[string]NodeID),
		byPath:       make(map[string]NodeID),
		pathByNode:   make(map[NodeID]string),
		disambigByID: make(map[NodeID]string),
		dirty:        true,
	}
}

func (idx *idIndex) clear() {
	clear(idx.byScope)
	clear(idx.byBareID)
	clear(idx.byDisambigID)
	clear(idx.byPath)
	clear(idx.pathByNode)
	clear(idx.disambigByID)
	idx.dupErrors = idx.dupErrors[:0]
}

type treeStore struct {
	arena             nodeArena
	root              NodeID
	layout            *layout.Tree
	layoutScratch     []layout.NodeID
	fonts             *text.FontSystem
	scale             float32
	globalKeys        map[GlobalKey]NodeID
	defaultEnvDeps    map[uint32]*sourceCore
	themeDep          *sourceCore
	ids               idIndex
	allowDuplicateIDs bool
	app               *App
	beforePaintNode   func(sc *scene.Scene, n *RenderNode)
	leafMeasureHook   func(id NodeID, known layout.Size[float32], avail layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool)
	nodeErrors        []error
}

func newTreeStore(app *App, fonts *text.FontSystem, scale float32, allowDupIDs bool) *treeStore {
	if !(scale > 0) || !isFinite(scale) {
		scale = 1
	}
	return &treeStore{
		layout:            layout.NewTree(),
		fonts:             fonts,
		scale:             scale,
		globalKeys:        make(map[GlobalKey]NodeID),
		defaultEnvDeps:    make(map[uint32]*sourceCore),
		themeDep:          &sourceCore{ownerApp: app},
		ids:               newIDIndex(),
		allowDuplicateIDs: allowDupIDs,
		app:               app,
	}
}

func (t *treeStore) allocNode(kind nodeKind) *RenderNode {
	n := t.arena.alloc()
	n.kind = kind
	return n
}

func (t *treeStore) resolve(id NodeID) *RenderNode {
	return t.arena.resolve(id)
}

func (t *treeStore) rootNode() *RenderNode {
	return t.arena.resolve(t.root)
}

func (t *treeStore) markDirty(n *RenderNode, flags dirtyFlags) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.dirty |= flags
	var sub dirtyFlags
	if flags&(dirtyReconcile|subDirtyReconcile) != 0 {
		sub |= subDirtyReconcile
	}
	if flags&(dirtyStyle|subDirtyStyle) != 0 {
		sub |= subDirtyStyle
	}
	if flags&(dirtyLayout|subDirtyLayout) != 0 {
		sub |= subDirtyLayout
	}
	if flags&(dirtyPaint|subDirtyPaint) != 0 {
		sub |= subDirtyPaint
	}
	if flags&(dirtySemantics|subDirtySemantics) != 0 {
		sub |= subDirtySemantics
	}
	if flags&(dirtySummary|subDirtySummary) != 0 {
		sub |= subDirtySummary
	}
	if sub == 0 {
		return
	}
	for p := n.parentPtr; p != nil; p = p.parentPtr {
		if p.dirty&sub == sub {
			return
		}
		p.dirty |= sub
	}
}

func (t *treeStore) markSubtreeDirtyInh(n *RenderNode, mask inheritedDirtyMask) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.addInhDirtyMask(mask)
	t.markDirty(n, dirtyStyle)
}

func (t *treeStore) markDepSubscribersInSubtree(dep *sourceCore, ancestor *RenderNode) {
	if dep == nil || ancestor == nil {
		return
	}
	dep.subs.forEach(func(sub subscriber) {
		ns, ok := sub.(*nodeSubscriber)
		if !ok || ns.tree != t {
			return
		}
		target := t.resolve(ns.id)
		if target == nil || !isDescendantOrSelf(target, ancestor) {
			return
		}
		ns.state = computedDirty
		if ns.kind == subPaint {
			t.markDirty(target, dirtyStyle)
			return
		}
		t.markDirty(target, dirtyReconcile)
	})
}

func (t *treeStore) detachLayoutSubtree(n *RenderNode) {
	if n == nil {
		return
	}
	for _, ch := range n.children {
		t.detachLayoutSubtree(ch)
	}
	if n.layoutID != invalidLayoutID {
		t.layout.Remove(n.layoutID)
		n.layoutID = invalidLayoutID
	}
}

func (t *treeStore) clearNodeRefs(n *RenderNode) {
	if n.cold == nil {
		return
	}
	if n.cold.ref != nil && n.cold.ref.boundNode == n.id {
		n.cold.ref.unbind()
	}
	if n.cold.buildSub != nil {
		n.cold.buildSub.clearDeps()
		n.cold.buildSub = nil
	}
	if n.cold.paintSub != nil {
		n.cold.paintSub.clearDeps()
		n.cold.paintSub = nil
	}
	if n.cold.globalKey.Valid() {
		if cur, ok := t.globalKeys[n.cold.globalKey]; ok && cur == n.id {
			delete(t.globalKeys, n.cold.globalKey)
		}
	}
}

func (t *treeStore) rebuildIDIndex() {
	t.ids.clear()
	root := t.rootNode()
	if root == nil {
		t.ids.dirty = false
		return
	}
	t.indexSubtree(root, "", "", false)
	if !t.allowDuplicateIDs {
		for key, list := range t.ids.byScope {
			if len(list) > 1 {
				t.ids.dupErrors = append(t.ids.dupErrors,
					fmt.Errorf("core: duplicate explicit ID %q in scope %q (%d active nodes)", key.id, key.scope, len(list)))
			}
		}
	}
	t.ids.dirty = false
}

func (t *treeStore) indexSubtree(n *RenderNode, parentPath, scopePath string, inheritedHidden bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	hidden := inheritedHidden || n.flags&flagHidden != 0
	if hidden {
		return
	}
	nextScope := scopePath
	if n.cold != nil {
		if n.cold.isEachRow && n.cold.eachScope != "" {
			nextScope = joinEscapedPath(nextScope, n.cold.eachScope)
		}
		if n.cold.scopeID != "" {
			nextScope = joinEscapedPath(nextScope, n.cold.scopeID)
		}
	}
	expID := n.explicitID()
	seg := t.assignNodeSegment(n, scopePath, expID)
	fullPath := joinEscapedPath(parentPath, seg)
	if n.cold != nil && n.cold.isEachRow && n.cold.eachScope != "" {
		escRow := EscapePathSegment(n.cold.eachScope)
		if !strings.HasSuffix(parentPath, escRow) {
			fullPath = joinEscapedPath(joinEscapedPath(parentPath, n.cold.eachScope), seg)
		}
	}
	t.ids.byPath[fullPath] = n.id
	t.ids.pathByNode[n.id] = fullPath

	var siblingCounts [kindErrorBoundary + 1]int
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 || ch.flags&flagHidden != 0 {
			continue
		}
		t.indexChild(ch, fullPath, nextScope, &siblingCounts)
	}
}

func (t *treeStore) indexChild(ch *RenderNode, parentPath, scopePath string, counts *[kindErrorBoundary + 1]int) {
	if ch.cold != nil && ch.cold.isEachRow && ch.cold.eachScope != "" {
		rowScope := joinEscapedPath(scopePath, ch.cold.eachScope)
		rowPath := joinEscapedPath(parentPath, ch.cold.eachScope)
		t.indexSubtreeWithRowBase(ch, rowPath, rowScope, counts)
		return
	}
	chScope := scopePath
	if ch.cold != nil && ch.cold.scopeID != "" {
		chScope = joinEscapedPath(chScope, ch.cold.scopeID)
	}
	expID := ch.explicitID()
	seg := t.assignAnonOrExplicitSegment(ch, scopePath, expID, counts)
	fullPath := joinEscapedPath(parentPath, seg)
	t.ids.byPath[fullPath] = ch.id
	t.ids.pathByNode[ch.id] = fullPath

	var subCounts [kindErrorBoundary + 1]int
	for _, gc := range ch.children {
		if gc == nil || gc.flags&flagDead != 0 || gc.flags&flagHidden != 0 {
			continue
		}
		t.indexChild(gc, fullPath, chScope, &subCounts)
	}
}

func (t *treeStore) indexSubtreeWithRowBase(ch *RenderNode, rowPath, rowScope string, counts *[kindErrorBoundary + 1]int) {
	chScope := rowScope
	if ch.cold != nil && ch.cold.scopeID != "" {
		chScope = joinEscapedPath(chScope, ch.cold.scopeID)
	}
	expID := ch.explicitID()
	seg := t.assignAnonOrExplicitSegment(ch, rowScope, expID, counts)
	fullPath := joinEscapedPath(rowPath, seg)
	t.ids.byPath[fullPath] = ch.id
	t.ids.pathByNode[ch.id] = fullPath

	var subCounts [kindErrorBoundary + 1]int
	for _, gc := range ch.children {
		if gc == nil || gc.flags&flagDead != 0 || gc.flags&flagHidden != 0 {
			continue
		}
		t.indexChild(gc, fullPath, chScope, &subCounts)
	}
}

func (t *treeStore) assignNodeSegment(n *RenderNode, scopePath, expID string) string {
	if expID == "" {
		return "~" + kindTagName(n.kind) + "[0]"
	}
	return t.registerExplicitID(n.id, scopePath, expID)
}

func (t *treeStore) assignAnonOrExplicitSegment(n *RenderNode, scopePath, expID string, counts *[kindErrorBoundary + 1]int) string {
	if expID != "" {
		return t.registerExplicitID(n.id, scopePath, expID)
	}
	k := n.kind
	idx := 0
	if int(k) < len(counts) {
		idx = counts[k]
		counts[k]++
	}
	return "~" + kindTagName(k) + "[" + strconv.Itoa(idx) + "]"
}

func (t *treeStore) registerExplicitID(id NodeID, scopePath, expID string) string {
	sk := scopedIDKey{scope: scopePath, id: expID}
	t.ids.byScope[sk] = append(t.ids.byScope[sk], id)
	list := t.ids.byScope[sk]
	t.ids.byBareID[expID] = append(t.ids.byBareID[expID], id)
	displayID := expID
	if t.allowDuplicateIDs && len(list) > 1 {
		displayID = expID + "#" + strconv.Itoa(len(list))
	}
	t.ids.disambigByID[id] = displayID
	if _, exists := t.ids.byDisambigID[displayID]; !exists {
		t.ids.byDisambigID[displayID] = id
	}
	return displayID
}

func (t *treeStore) lookupByID(id string) (NodeID, error) {
	if t.ids.dirty {
		t.rebuildIDIndex()
	}
	if id == "" {
		return 0, errors.New("core: empty ID")
	}
	if matches := t.ids.byBareID[id]; len(matches) > 0 {
		if len(matches) == 1 {
			return matches[0], nil
		}
		if t.allowDuplicateIDs {
			return matches[0], nil
		}
		return 0, fmt.Errorf("core: ambiguous duplicate ID %q (%d active nodes); use InspectPath", id, len(matches))
	}
	if t.allowDuplicateIDs {
		if nid, ok := t.ids.byDisambigID[id]; ok {
			return nid, nil
		}
	}
	return 0, fmt.Errorf("core: node with ID %q not found", id)
}

func (t *treeStore) lookupByPath(path string) (NodeID, error) {
	if t.ids.dirty {
		t.rebuildIDIndex()
	}
	nid, ok := t.ids.byPath[path]
	if !ok {
		return 0, fmt.Errorf("core: node at path %q not found", path)
	}
	return nid, nil
}

func joinEscapedPath(base, seg string) string {
	if seg == "" {
		return base
	}
	esc := EscapePathSegment(seg)
	if base == "" {
		return esc
	}
	return base + "/" + esc
}

func (t *treeStore) canonicalPathForNode(n *RenderNode) string {
	if n == nil {
		return ""
	}
	if t.ids.dirty {
		t.rebuildIDIndex()
	}
	return t.ids.pathByNode[n.id]
}

// buildStructuralPath builds an ID-independent canonical structural path used by
// the incremental equivalence oracle (ADR-127 §8).
func buildStructuralPath(parentPath string, slotIndex int32, flowPath uint64, key string, kind nodeKind) string {
	var b strings.Builder
	if parentPath != "" {
		b.WriteString(parentPath)
		b.WriteByte('/')
	}
	b.WriteString(kindTagName(kind))
	b.WriteByte('@')
	b.WriteString(strconv.FormatInt(int64(slotIndex), 10))
	if flowPath != 0 {
		b.WriteString(":f")
		b.WriteString(strconv.FormatUint(flowPath, 16))
	}
	if key != "" {
		b.WriteString(":k=")
		writeEscapedSegment(&b, key)
	}
	return b.String()
}
