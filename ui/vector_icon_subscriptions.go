package ui

import "io/fs"

type vectorIconBinding struct {
	slot    *nodeSlot
	handle  uint32
	key     vectorIconKey
	fsys    fs.FS
	problem iconSourceProblem
	owner   View
	onError func(cx *Cx, err error)
	syncErr error
	result  vectorIconSnapshot
}

type frameVectorIconBindings struct {
	entries []vectorIconBinding
	index   map[*nodeSlot]int
}

func (b *frameVectorIconBindings) count() int {
	if b == nil {
		return 0
	}
	return len(b.entries)
}

func (b *frameVectorIconBindings) lookup(slot *nodeSlot) (vectorIconBinding, bool) {
	if b == nil || slot == nil {
		return vectorIconBinding{}, false
	}
	if i, ok := b.index[slot]; ok {
		return b.entries[i], true
	}
	return vectorIconBinding{}, false
}

func (b *frameVectorIconBindings) set(binding vectorIconBinding) {
	if i, ok := b.index[binding.slot]; ok {
		b.entries[i] = binding
		return
	}
	b.index[binding.slot] = len(b.entries)
	b.entries = append(b.entries, binding)
}

func (b *builder) snapshotVectorIcon(src IconSource, onError func(*Cx, error), owner View) vectorIconBinding {
	key, svgIn, pathEntry, problem := vectorKeyOf(src)
	loader := b.w.app.iconLoader()
	binding := vectorIconBinding{
		key:     key,
		problem: problem,
		owner:   owner,
		onError: onError,
	}
	if svgIn != nil {
		binding.fsys = svgIn.filesystem
	}
	if problem != iconProblemNone {
		binding.syncErr = iconProblemError(src)
		binding.result.err = binding.syncErr
		return binding
	}
	binding.handle = loader.registerHandle(key, svgIn, pathEntry)
	if key.kind == vectorKeySVGFile || key.kind == vectorKeySVGResource {
		binding.result = loader.snapshot(key)
	}
	return binding
}

func (b *builder) recordVectorIcon(n *node, binding vectorIconBinding) {
	binding.slot = b.slotOf(n)
	b.f.addVectorIconBinding(binding)
	if k := len(b.viewBuilds); k != 0 {
		c := b.viewBuilds[k-1]
		c.vectorIcons = append(c.vectorIcons, binding)
		b.markVectorIcons()
	}
}

func (b *builder) markVectorIcons() {
	for i := len(b.viewBuilds) - 1; i >= 0 && !b.viewBuilds[i].hasVectorIcons; i-- {
		b.viewBuilds[i].hasVectorIcons = true
	}
}

func (f *frame) addVectorIconBinding(binding vectorIconBinding) {
	if f.vectorIcons == nil {
		f.vectorIcons = &frameVectorIconBindings{index: make(map[*nodeSlot]int)}
	}
	f.vectorIcons.set(binding)
}

func (b *builder) shareVectorIcons(c *viewBuildCache) {
	if !c.hasVectorIcons {
		return
	}
	for _, binding := range c.vectorIcons {
		b.f.addVectorIconBinding(binding)
	}
	for _, child := range c.views {
		b.shareVectorIcons(child)
	}
}

func (b *builder) inheritVectorIcons(p *frame, dropped []*node) {
	old := p.vectorIcons
	if old == nil || len(old.entries) == 0 {
		return
	}
	if b.f.vectorIcons == nil && len(dropped) == 0 {
		b.f.vectorIcons = old
		return
	}
	var droppedSlots map[*nodeSlot]struct{}
	if len(dropped) > 0 {
		droppedSlots = make(map[*nodeSlot]struct{}, len(dropped))
		for _, n := range dropped {
			if n.slot != nil {
				droppedSlots[n.slot] = struct{}{}
			}
		}
	}
	if b.f.vectorIcons == nil && len(droppedSlots) == 0 {
		b.f.vectorIcons = old
		return
	}
	// Check if any entry in old was actually dropped when b.f.vectorIcons == nil.
	if b.f.vectorIcons == nil {
		anyDropped := false
		for _, entry := range old.entries {
			if _, dead := droppedSlots[entry.slot]; dead {
				anyDropped = true
				break
			}
		}
		if !anyDropped {
			b.f.vectorIcons = old
			return
		}
	}
	for _, entry := range old.entries {
		if _, dead := droppedSlots[entry.slot]; dead {
			continue
		}
		if _, exists := b.f.vectorIcons.lookup(entry.slot); exists {
			continue
		}
		b.f.addVectorIconBinding(entry)
	}
}

type vectorIconSubscription struct {
	key      vectorIconKey
	problem  iconSourceProblem
	owner    View
	async    bool
	sync     bool
	waiting  bool
	terminal bool
}

// iconSlotSet stores subscribers for a key inline up to 2 slots, falling back
// to a map when a third slot shares the same source.
type iconSlotSet struct {
	inline [2]*nodeSlot
	many   map[*nodeSlot]struct{}
	count  uint8
}

func (s *iconSlotSet) add(slot *nodeSlot) {
	if s.many != nil {
		s.many[slot] = struct{}{}
		return
	}
	for i := range s.count {
		if s.inline[i] == slot {
			return
		}
	}
	if int(s.count) < len(s.inline) {
		s.inline[s.count] = slot
		s.count++
		return
	}
	many := make(map[*nodeSlot]struct{}, len(s.inline)+1)
	for _, existing := range s.inline {
		many[existing] = struct{}{}
	}
	many[slot] = struct{}{}
	s.inline = [2]*nodeSlot{}
	s.count = 0
	s.many = many
}

func (s *iconSlotSet) remove(slot *nodeSlot) bool {
	if s.many != nil {
		delete(s.many, slot)
		return len(s.many) == 0
	}
	for i := range s.count {
		if s.inline[i] == slot {
			last := s.count - 1
			s.inline[i] = s.inline[last]
			s.inline[last] = nil
			s.count = last
			break
		}
	}
	return s.count == 0
}

type vectorIconSubscriptions struct {
	listener vectorSubscriber
	slots    map[*nodeSlot]vectorIconSubscription
	byKey    map[vectorIconKey]iconSlotSet
}

func (w *windowRuntime) ensureIconSubscriptions() *vectorIconSubscriptions {
	if w.iconSubscriptions == nil {
		w.iconSubscriptions = &vectorIconSubscriptions{
			slots:    make(map[*nodeSlot]vectorIconSubscription),
			byKey:    make(map[vectorIconKey]iconSlotSet),
			listener: vectorSubscriber{ready: w.vectorIconResultReady},
		}
	}
	return w.iconSubscriptions
}

func (s *vectorIconSubscriptions) setSlot(slot *nodeSlot, next vectorIconSubscription) {
	if old, exists := s.slots[slot]; exists {
		if old.async == next.async && (!next.async || old.key == next.key) {
			s.slots[slot] = next
			return
		}
		if old.async {
			s.removeKeyIndex(old.key, slot)
		}
	}
	if next.async {
		set := s.byKey[next.key]
		set.add(slot)
		s.byKey[next.key] = set
	}
	s.slots[slot] = next
}

func (s *vectorIconSubscriptions) deleteSlot(slot *nodeSlot) {
	if old, exists := s.slots[slot]; exists {
		if old.async {
			s.removeKeyIndex(old.key, slot)
		}
		delete(s.slots, slot)
	}
}

func (s *vectorIconSubscriptions) removeKeyIndex(key vectorIconKey, slot *nodeSlot) {
	set, ok := s.byKey[key]
	if !ok {
		return
	}
	if set.remove(slot) {
		delete(s.byKey, key)
	} else {
		s.byKey[key] = set
	}
}

func (w *windowRuntime) vectorIconResultReady(key vectorIconKey) {
	if w.iconSubscriptions == nil {
		return
	}
	set, ok := w.iconSubscriptions.byKey[key]
	if !ok {
		return
	}
	var lastOwner View
	notifySlot := func(slot *nodeSlot) {
		sub, ok := w.iconSubscriptions.slots[slot]
		if !ok || !sub.async {
			return
		}
		if sub.owner == nil || sub.owner != lastOwner {
			lastOwner = sub.owner
			w.invalidate(sub.owner)
		}
	}
	if set.many != nil {
		for slot := range set.many {
			notifySlot(slot)
		}
		return
	}
	for i := range set.count {
		notifySlot(set.inline[i])
	}
}

func (w *windowRuntime) commitVectorIcons(f, prev *frame) {
	if w.closed {
		return
	}
	if prev != nil && prev.vectorIcons == f.vectorIcons || f.vectorIcons == nil && w.iconSubscriptions == nil {
		return
	}
	state := w.ensureIconSubscriptions()
	loader := w.app.icons
	var removedAsync []vectorIconKey
	var removedSync []vectorIconKey
	var errorBindings []vectorIconBinding
	var busy int32

	if f.vectorIcons != nil {
		for _, binding := range f.vectorIcons.entries {
			key := binding.key
			async := binding.problem == iconProblemNone && (key.kind == vectorKeySVGFile || key.kind == vectorKeySVGResource)
			sync := binding.problem == iconProblemNone && (key.kind == vectorKeySVGBytes || key.kind == vectorKeyPath)
			old, exists := state.slots[binding.slot]
			next := vectorIconSubscription{
				key:     key,
				problem: binding.problem,
				owner:   binding.owner,
				async:   async,
				sync:    sync,
			}
			if exists && old.key == key && old.async == async && old.sync == sync && old.problem == binding.problem {
				next.terminal = old.terminal
				next.waiting = old.waiting
			} else {
				if async {
					loader = w.app.iconLoader()
					loader.subscribe(key, binding.fsys, &state.listener)
					next.waiting = !binding.result.ready()
				} else if sync {
					loader = w.app.iconLoader()
					loader.retainSync(key)
				}
				if exists {
					if old.async {
						removedAsync = append(removedAsync, old.key)
					} else if old.sync {
						removedSync = append(removedSync, old.key)
					}
				}
			}

			if binding.syncErr != nil {
				if !next.terminal {
					errorBindings = append(errorBindings, binding)
				}
				next.terminal, next.waiting = true, false
			} else if binding.result.ready() {
				if binding.result.err != nil && !next.terminal {
					errorBindings = append(errorBindings, binding)
				}
				next.terminal, next.waiting = true, false
			}
			if next.waiting {
				busy++
			}
			state.setSlot(binding.slot, next)
		}
	}

	for slot, sub := range state.slots {
		if _, present := f.vectorIcons.lookup(slot); present {
			continue
		}
		if sub.async {
			removedAsync = append(removedAsync, sub.key)
		} else if sub.sync {
			removedSync = append(removedSync, sub.key)
		}
		state.deleteSlot(slot)
	}

	for _, key := range removedAsync {
		if loader != nil {
			loader.unsubscribe(key, &state.listener)
		}
	}
	for _, key := range removedSync {
		if loader != nil {
			loader.releaseSync(key)
		}
	}
	if busy > 0 {
		w.iconBusy.Store(busy)
	}
	if loader != nil {
		loader.advance()
	}

	if w.commitPhase != phaseIdle {
		lastIdx := -1
		for _, binding := range errorBindings {
			err := binding.syncErr
			if err == nil {
				err = binding.result.err
			}
			if err == nil {
				continue
			}
			w.postCommit = append(w.postCommit, postCommitEvent{
				kind:     postCommitVectorIconCallback,
				owner:    binding.owner,
				err:      err,
				onErr:    binding.onError,
				frameGen: f.gen,
			})
			lastIdx = len(w.postCommit) - 1
		}
		if busy == 0 {
			if lastIdx >= 0 {
				w.postCommit[lastIdx].clearBusy = true
			} else if !w.closed {
				w.iconBusy.Store(0)
			}
		}
		return
	}

	for _, binding := range errorBindings {
		if w.closed {
			break
		}
		err := binding.syncErr
		if err == nil {
			err = binding.result.err
		}
		if err == nil {
			continue
		}
		if binding.onError != nil {
			binding.onError(&Cx{w: w, view: binding.owner}, err)
		} else {
			w.app.reportError(err)
		}
	}

	if busy == 0 && !w.closed {
		w.iconBusy.Store(0)
	}
}

func (w *windowRuntime) iconFrameFailed() {
	if state := w.iconSubscriptions; state != nil {
		for slot, sub := range state.slots {
			if sub.waiting && w.app.icons.snapshot(sub.key).ready() {
				sub.waiting = false
				state.slots[slot] = sub
				w.iconBusy.Add(-1)
			}
		}
	}
}

func (w *windowRuntime) dropVectorIcons() {
	if state := w.iconSubscriptions; state != nil {
		if loader := w.app.icons; loader != nil {
			for _, sub := range state.slots {
				if sub.async {
					loader.unsubscribe(sub.key, &state.listener)
				} else if sub.sync {
					loader.releaseSync(sub.key)
				}
			}
			loader.advance()
		}
		w.iconSubscriptions = nil
		w.iconBusy.Store(0)
	}
}
