package core

// FocusFirstInvalid queues a programmatic focus request (with focusVisible=true)
// for the first invalid focus target found in document order inside the subtree
// rooted at the node bound to r, and reports whether such a request was queued.
//
// r is the search scope, not necessarily the node that receives focus: the scope
// root itself participates in the search, but a nested [RoleForm] subtree and any
// nested overlay subtree are never entered, so an outer form never steals focus
// into an inner form or a floating layer. A scope that is itself a [RoleForm] or
// an active overlay host is searched normally.
//
// The search reads only the committed presentation tree as of the call. An
// Invalid declaration produced earlier in the same callback becomes visible after
// the next commit, not before. A node is invalid when its merged semantics carry
// Invalid(true); the physical focus rules then decide whether it can receive
// focus: dead, hidden, physically disabled and focus-excluded nodes are skipped
// (a SemanticsBuilder.Disabled declaration alone does not prune a node).
//
// An invalid composite root that cannot take focus itself resolves as follows:
//   - If it declares a [DivElement.FocusDelegate], it follows the focus-delegate
//     chain instead of scanning arbitrary descendants. A pruned root, a dangling
//     or unfocusable delegate target, or a delegated target that crosses out of
//     the scope, into a nested [RoleForm] or into a nested overlay counts as a
//     miss without falling back to unrelated plain children, and the search
//     continues with the root's following siblings.
//   - Otherwise it resolves, in order, to its first invalid descendant that
//     resolves to a legal target, then to the first legal plain target inside it
//     (focusable nodes before merely focus-eligible ones such as selectable
//     text). A composite root without any legal target counts as a miss and the
//     search continues with its following siblings.
//
// Targets that live in a roving group resolve to the group's current stop, but
// only inside the invalid root's own boundary: an invalid target (the root
// itself or an invalid delegated target) is replaced only by the stop of its
// nearest roving group when that group and stop are invalid as well, and a
// non-invalid descendant candidate (non-invalid delegated target or plain
// fallback) is replaced only by the stop of a nearest group inside the invalid
// root. A stop that would leave the scope, enter a nested overlay or enter a
// nested [RoleForm] is rejected and the original target is kept.
//
// A true result only means that a legal target was queued; it does not mean that
// focus has settled, and a later focus request may still supersede it. The
// queued request carries only the NodeID and is re-validated by the regular focus
// commit, so a target that is hidden, disabled or unmounted before settlement
// keeps the previous focus without retry.
//
// A false result means the current tree has no legal target. Every false path
// leaves the committed focus, focusVisible and the pending request untouched and
// records no diagnostics, including a nil, unbound, stale, closed or foreign
// scope on an active window. As with [Ref.Focus], a Cx without a window records
// the existing no-window diagnostic and returns false, and protected phases and
// VerifyReadOnly keep their existing panic contract.
func (r *Ref) FocusFirstInvalid(cx *Cx) bool {
	w := resolveFocusWriteWindow(cx, "Ref.FocusFirstInvalid")
	if w == nil || w.pipeline == nil || w.pipeline.tree == nil || r == nil {
		return false
	}
	t := w.pipeline.tree
	scope := t.arena.resolve(t.refs[r])
	if scope == nil || nodeBlockedByOverlay(t, scope) {
		return false
	}
	target := findFormFocusTarget(t, scope, scope)
	if target == nil {
		return false
	}
	w.requestFocusNode(target.id)
	return true
}

// formFocusFallback holds the plain fallback candidates of the single invalid
// composite root that is currently being resolved. It is a stack-local value and
// never outlives that root.
type formFocusFallback struct {
	focusable *RenderNode
	eligible  *RenderNode
}

func (f *formFocusFallback) note(n *RenderNode) {
	if nodeFocusPruned(n) {
		return
	}
	switch {
	case n.flags&flagFocusable != 0:
		if f.focusable == nil {
			f.focusable = n
		}
	case isFocusEligibleNode(n):
		if f.eligible == nil {
			f.eligible = n
		}
	}
}

func (f *formFocusFallback) first() *RenderNode {
	if f.focusable != nil {
		return f.focusable
	}
	return f.eligible
}

func nodeSemanticInvalid(n *RenderNode) bool {
	return n != nil && n.cold != nil && n.cold.semantics != nil && n.cold.semantics.spec.invalid
}

// formFocusLegal reports whether n can itself receive programmatic focus.
// Overlay blocking is not evaluated per node: the search never leaves the scope's
// overlay domain, and the scope root is checked once by FocusFirstInvalid.
func formFocusLegal(n *RenderNode) bool {
	return !nodeFocusPruned(n) && (n.flags&flagFocusable != 0 || isFocusEligibleNode(n))
}

// formFocusBarrier reports whether the search must not enter n's subtree.
func formFocusBarrier(n *RenderNode) bool {
	return n.isOverlayHost() || declaredSemanticRole(n) == RoleForm
}

// formFocusReachable reports whether stop lies inside scope without crossing a
// nested overlay host or a nested RoleForm. It rejects a stop that is outside
// scope, inside a nested overlay domain, or behind a nested form barrier.
func formFocusReachable(scope, stop *RenderNode) bool {
	for cur := stop; cur != nil; cur = cur.parentPtr {
		if cur == scope {
			return true
		}
		if formFocusBarrier(cur) {
			return false
		}
	}
	return false
}

func nodeWithinSubtree(n, root *RenderNode) bool {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur == root {
			return true
		}
	}
	return false
}

// findFormFocusTarget walks the subtree of cur in document order and returns the
// resolved target of the first invalid root that yields a legal target.
func findFormFocusTarget(t *treeStore, scope, cur *RenderNode) *RenderNode {
	if cur != scope && formFocusBarrier(cur) {
		return nil
	}
	if nodeSemanticInvalid(cur) {
		return resolveFormFocusRoot(t, scope, cur)
	}
	for _, ch := range cur.children {
		if target := findFormFocusTarget(t, scope, ch); target != nil {
			return target
		}
	}
	return nil
}

// resolveFormFocusRoot resolves one invalid root to its final focus target. All
// candidate state is local to this call, so nested invalid roots resolve
// independently and report their final target to the enclosing root.
func resolveFormFocusRoot(t *treeStore, scope, root *RenderNode) *RenderNode {
	if formFocusLegal(root) {
		return normalizeFormFocusTarget(t, scope, root, root)
	}
	if nodeFocusDelegate(root) != nil {
		if nodeFocusPruned(root) {
			return nil
		}
		target := resolveFocusTargetUnblockedByModal(t, root, nil)
		if target == nil || !formFocusReachable(scope, target) {
			return nil
		}
		return normalizeFormFocusTarget(t, scope, root, target)
	}
	var fallback formFocusFallback
	if target := scanFormFocusRoot(t, scope, root, &fallback); target != nil {
		return target
	}
	cand := fallback.first()
	if cand == nil {
		return nil
	}
	return normalizeFormFocusTarget(t, scope, root, cand)
}

// scanFormFocusRoot scans the descendants of cur inside one invalid root. It
// returns the first nested invalid root that resolves to a target and records the
// plain fallback candidates otherwise.
func scanFormFocusRoot(t *treeStore, scope, cur *RenderNode, fallback *formFocusFallback) *RenderNode {
	for _, ch := range cur.children {
		if formFocusBarrier(ch) {
			continue
		}
		if nodeSemanticInvalid(ch) {
			if target := resolveFormFocusRoot(t, scope, ch); target != nil {
				return target
			}
			continue
		}
		fallback.note(ch)
		if target := scanFormFocusRoot(t, scope, ch, fallback); target != nil {
			return target
		}
	}
	return nil
}

// normalizeFormFocusTarget replaces cand by the current roving stop of its
// nearest roving group when that keeps the result inside the invalid root's
// boundary. An invalid target (the root itself or an invalid delegated target)
// may be replaced only by the invalid stop of an invalid nearest roving group.
// A non-invalid descendant candidate (non-invalid delegated target or plain
// fallback) may be replaced only by the stop of a group located inside root. In
// every other case, and whenever the stop leaves the scope, a nested overlay or
// a nested RoleForm, cand is kept.
func normalizeFormFocusTarget(t *treeStore, scope, root, cand *RenderNode) *RenderNode {
	g := rovingDirectOwner(cand)
	if g == nil {
		return cand
	}
	invalidCand := nodeSemanticInvalid(cand)
	if invalidCand && !nodeSemanticInvalid(g) {
		return cand
	}
	if !invalidCand && !nodeWithinSubtree(g, root) {
		return cand
	}
	stop := rovingStopWithLookup(t, g, nil)
	if stop == nil || (invalidCand && !nodeSemanticInvalid(stop)) || !formFocusReachable(scope, stop) {
		return cand
	}
	return stop
}
