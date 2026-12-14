package ui

import (
	"fmt"
	"os"
)

type resourceImageElement struct {
	source                ImageSource
	placeholder, fallback Element
	onLoad                func(*Cx, ImageLoad)
	onError               func(*Cx, error)
}

// ImageFromSource shows a file, packaged resource, or encoded byte source.
// The application loads the source in the background while it is mounted.
func ImageFromSource(source ImageSource) *ImageElement {
	return &ImageElement{resource: &resourceImageElement{source: source}}
}

// OnLoad calls handler after the image's successful result frame is committed.
func (e *ImageElement) OnLoad(handler func(cx *Cx, load ImageLoad)) *ImageElement {
	if e.resource != nil {
		e.resource.onLoad = handler
	}
	return e
}

// OnError calls handler after the image's failed result frame is committed.
func (e *ImageElement) OnError(handler func(cx *Cx, err error)) *ImageElement {
	if e.resource != nil {
		e.resource.onError = handler
	}
	return e
}

// Placeholder displays content while the source is loading. A nil content
// clears the placeholder.
func (e *ImageElement) Placeholder(content Element) *ImageElement {
	if e.resource != nil {
		e.resource.placeholder = content
	}
	return e
}

// Fallback displays content if loading the source fails. A nil content
// clears the fallback.
func (e *ImageElement) Fallback(content Element) *ImageElement {
	if e.resource != nil {
		e.resource.fallback = content
	}
	return e
}

// imageBinding is the immutable state read by a complete frame. It contains
// no mutable loader state. The description can be kept with a view's nodes.
type imageBinding struct {
	source  ImageSource
	result  imageSnapshot
	slot    *nodeSlot
	owner   View
	onLoad  func(*Cx, ImageLoad)
	onError func(*Cx, error)
}

// frameImageBindings preserves discovery order for deterministic enqueue and
// callback publication. The index covers only resource-backed images.
type frameImageBindings struct {
	entries []imageBinding
	index   map[*nodeSlot]int
}

func (v *frameImageBindings) lookup(slot *nodeSlot) (imageBinding, bool) {
	if v != nil {
		if i, ok := v.index[slot]; ok {
			return v.entries[i], true
		}
	}
	return imageBinding{}, false
}

func (v *frameImageBindings) count() int {
	if v == nil {
		return 0
	}
	return len(v.entries)
}

func (b *builder) snapshotImage(e *resourceImageElement, owner View) imageBinding {
	source := e.source
	err := source.validationError()
	if err == nil && source.key.kind == imageSourceFile && !imageFileUnsupported() {
		if path, ok := b.w.app.imagePaths.resolve(source.key.name); ok {
			source.key.name = path
		} else {
			source.problem = imageSourceInvalid
			err = source.validationError()
		}
	}
	result := imageSnapshot{err: err}
	if err == nil {
		result = b.w.app.images.snapshotFor(source.key, source.scale)
	}
	return imageBinding{source: source, result: result, owner: owner, onLoad: e.onLoad, onError: e.onError}
}

func (b *builder) recordImage(n *node, binding imageBinding) {
	if n.isHidden() {
		return
	}
	binding.slot = b.slotOf(n)
	b.f.addImageBinding(binding)
	if k := len(b.viewBuilds); k != 0 {
		c := b.viewBuilds[k-1]
		c.sourceImages = append(c.sourceImages, binding)
		b.markSourceImages()
	}
}

func (b *builder) markSourceImages() {
	for i := len(b.viewBuilds) - 1; i >= 0 && !b.viewBuilds[i].hasSourceImages; i-- {
		b.viewBuilds[i].hasSourceImages = true
	}
}

func (f *frame) addImageBinding(binding imageBinding) {
	if f.sourceImages == nil {
		f.sourceImages = &frameImageBindings{index: make(map[*nodeSlot]int)}
	}
	v := f.sourceImages
	if _, ok := v.index[binding.slot]; !ok {
		v.index[binding.slot] = len(v.entries)
		v.entries = append(v.entries, binding)
	}
}

// shareSourceImages is for a view shared without inheriting the presented
// index (for example after a pass had to repeat).
func (b *builder) shareSourceImages(c *viewBuildCache) {
	if !c.hasSourceImages {
		return
	}
	for _, binding := range c.sourceImages {
		b.f.addImageBinding(binding)
	}
	for _, child := range c.views {
		b.shareSourceImages(child)
	}
}

// Kept views and path copies inherit the old descriptors through the same
// dropped-node list as IDs. Place can copy a node without changing its
// descriptor. Fresh registrations win over inherited ones.
func (b *builder) inheritSourceImages(p *frame, dropped []*node) {
	old := p.sourceImages
	if old == nil {
		return
	}
	var removed map[*nodeSlot]bool
	for _, n := range dropped {
		if _, ok := old.index[n.slot]; !ok {
			continue
		}
		if b.pathCopies[n] != nil {
			continue
		}
		if next := b.f.version(n.slot); n.slot.seen == b.w.passSeq && next != nil && next.nodeBuild == n.nodeBuild {
			continue
		}
		if removed == nil {
			removed = make(map[*nodeSlot]bool)
		}
		removed[n.slot] = true
	}
	if b.f.sourceImages == nil && len(removed) == 0 {
		b.f.sourceImages = old
		return
	}
	for _, binding := range old.entries {
		if !removed[binding.slot] {
			b.f.addImageBinding(binding)
		}
	}
}

type imageSubscription struct {
	key      imageRequestKey
	scale    float32
	problem  imageSourceProblem
	owner    View
	active   bool // registered with the loader
	waiting  bool
	terminal bool // published or had no handler when published
	replaced int  // consecutive discarded constructed-identity results
}

type imageSlotSet struct {
	inline [2]*nodeSlot
	many   map[*nodeSlot]struct{}
	count  uint8
}

func (s *imageSlotSet) add(slot *nodeSlot) {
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

func (s *imageSlotSet) remove(slot *nodeSlot) bool {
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

type imageSubscriptions struct {
	listener imageSubscriber
	slots    map[*nodeSlot]imageSubscription
	byKey    map[imageRequestKey]imageSlotSet
	warned   bool
	warn     func(string) // tests may capture the production diagnostic
}

func (w *windowRuntime) imageSubscriptions() *imageSubscriptions {
	if w.sourceSubscriptions == nil {
		w.sourceSubscriptions = &imageSubscriptions{
			slots:    make(map[*nodeSlot]imageSubscription),
			byKey:    make(map[imageRequestKey]imageSlotSet),
			listener: imageSubscriber{ready: w.imageResultReady},
		}
	}
	return w.sourceSubscriptions
}

func (s *imageSubscriptions) setSlot(slot *nodeSlot, next imageSubscription) {
	if old, exists := s.slots[slot]; exists {
		if old.active == next.active && (!next.active || old.key == next.key) {
			s.slots[slot] = next
			return
		}
		if old.active {
			s.removeKeyIndex(old.key, slot)
		}
	}
	if next.active {
		set := s.byKey[next.key]
		set.add(slot)
		s.byKey[next.key] = set
	}
	s.slots[slot] = next
}

func (s *imageSubscriptions) deleteSlot(slot *nodeSlot) {
	if old, exists := s.slots[slot]; exists {
		if old.active {
			s.removeKeyIndex(old.key, slot)
		}
		delete(s.slots, slot)
	}
}

func (s *imageSubscriptions) removeKeyIndex(key imageRequestKey, slot *nodeSlot) {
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

func (w *windowRuntime) imageResultReady(key imageRequestKey) {
	if w.sourceSubscriptions == nil {
		return
	}
	set, ok := w.sourceSubscriptions.byKey[key]
	if !ok {
		return
	}
	var lastOwner View
	if set.many != nil {
		for slot := range set.many {
			sub, ok := w.sourceSubscriptions.slots[slot]
			if !ok || !sub.active {
				continue
			}
			if sub.owner == nil || sub.owner != lastOwner {
				lastOwner = sub.owner
				// Leave busy set until a frame adopts the result or fails.
				w.invalidate(sub.owner)
			}
		}
		return
	}
	for i := range set.count {
		sub, ok := w.sourceSubscriptions.slots[set.inline[i]]
		if !ok || !sub.active {
			continue
		}
		if sub.owner == nil || sub.owner != lastOwner {
			lastOwner = sub.owner
			// Leave busy set until a frame adopts the result or fails.
			w.invalidate(sub.owner)
		}
	}
}

func (w *windowRuntime) commitSourceImages(f, prev *frame) {
	// An earlier commit callback may have closed the window and dropped its
	// subscriptions.
	if w.closed {
		return
	}
	if prev != nil && prev.sourceImages == f.sourceImages || f.sourceImages == nil && w.sourceSubscriptions == nil {
		return
	}
	state := w.imageSubscriptions()
	loader := w.app.images
	type removedImageSub struct {
		key   imageRequestKey
		scale float32
	}
	var removed []removedImageSub
	var callbacks []imageBinding
	var busy int32
	if f.sourceImages != nil {
		for _, binding := range f.sourceImages.entries {
			source := binding.source
			// Invalid density can be corrected without changing the key.
			active := source.key.kind != 0 && source.problem == 0 && source.scale >= 0
			key := source.key
			scale := normalizeImageScale(source.scale)
			old, exists := state.slots[binding.slot]
			next := imageSubscription{key: key, scale: scale, problem: source.problem, owner: binding.owner, active: active}
			if exists && old.key == key && old.active == active && old.problem == source.problem {
				if old.scale == scale {
					next.terminal, next.replaced = old.terminal, old.replaced
					next.waiting = old.waiting
				} else if active {
					// Scale changed on the same request key: subscribe the new scale
					// before releasing the old one so coexisting or swapped slots do
					// not cancel or evict each other.
					loader = w.app.imageLoader()
					loader.subscribe(source, &state.listener)
					removed = append(removed, removedImageSub{key: key, scale: old.scale})
					if binding.result.ready() {
						next.replaced = old.replaced
						if !loader.isSVGJob(key) {
							next.terminal = old.terminal
						}
						next.waiting = old.waiting
					} else {
						next.waiting = true
					}
				}
			} else {
				if active {
					loader = w.app.imageLoader()
					loader.subscribe(source, &state.listener)
					next.waiting = !binding.result.ready()
				}
				if exists && old.active {
					removed = append(removed, removedImageSub{key: old.key, scale: old.scale})
					if active && old.waiting && loader.snapshotFor(old.key, old.scale).ready() && newConstructedImageIdentity(old.key, key) {
						next.replaced = old.replaced + 1
						if next.replaced == 3 && !state.warned {
							state.warnImageIdentity(binding.slot)
						}
					}
				}
			}
			if binding.result.ready() {
				if !next.terminal && (binding.onLoad != nil && binding.result.data != nil || binding.onError != nil && binding.result.err != nil) {
					callbacks = append(callbacks, binding)
				}
				next.terminal, next.waiting, next.replaced = true, false, 0
			}
			if next.waiting {
				busy++
			}
			state.setSlot(binding.slot, next)
		}
	}
	for slot, sub := range state.slots {
		if _, present := f.sourceImages.lookup(slot); present {
			continue
		}
		if sub.active {
			removed = append(removed, removedImageSub{key: sub.key, scale: sub.scale})
		}
		state.deleteSlot(slot)
	}
	// Add first: moving a source to another slot doesn't restart its work
	// or temporarily evict its result.
	for _, item := range removed {
		loader.unsubscribeScale(item.key, item.scale, &state.listener)
	}
	if busy > 0 {
		w.imageBusy.Store(busy)
	}
	if loader != nil {
		loader.advance()
	}
	if w.commitPhase != phaseIdle {
		for i, binding := range callbacks {
			ev := postCommitEvent{
				kind:      postCommitImageCallback,
				owner:     binding.owner,
				clearBusy: busy == 0 && i == len(callbacks)-1,
				frameGen:  f.gen,
			}
			if data := binding.result.data; data != nil {
				width, height := data.Size()
				ev.onImageLoad = binding.onLoad
				ev.imageLoad = ImageLoad{PixelWidth: width, PixelHeight: height}
			} else {
				ev.onErr = binding.onError
				ev.err = binding.result.err
			}
			w.postCommit = append(w.postCommit, ev)
		}
		if len(callbacks) == 0 && busy == 0 && !w.closed {
			w.imageBusy.Store(0)
		}
		return
	}
	for _, binding := range callbacks {
		if w.closed {
			break
		}
		cx := &Cx{w: w, view: binding.owner}
		if data := binding.result.data; data != nil {
			width, height := data.Size()
			binding.onLoad(cx, ImageLoad{PixelWidth: width, PixelHeight: height})
		} else {
			binding.onError(cx, binding.result.err)
		}
	}
	// Settle can read imageBusy while the UI thread runs callbacks above.
	if busy == 0 && !w.closed {
		w.imageBusy.Store(0)
	}
}

func newConstructedImageIdentity(old, next imageRequestKey) bool {
	if old.identity == 0 || next.identity == 0 || old.identity == next.identity {
		return false
	}
	old.identity = next.identity
	return old == next
}

func (s *imageSubscriptions) warnImageIdentity(slot *nodeSlot) {
	s.warned = true
	message := fmt.Sprintf("ambi: image source under %q was repeatedly replaced before its result could be shown; create the source outside Render; see docs/GUIDE.md#image-sources",
		slot.key.id+slot.key.path)
	if s.warn != nil {
		s.warn(message)
	} else {
		fmt.Fprintln(os.Stderr, message)
	}
}

// imageFrameFailed ends the wait for completed work, while the committed
// subscriptions and their cached results remain available for a later frame.
func (w *windowRuntime) imageFrameFailed() {
	if state := w.sourceSubscriptions; state != nil {
		for slot, sub := range state.slots {
			if sub.waiting && w.app.images.snapshotFor(sub.key, sub.scale).ready() {
				sub.waiting = false
				state.slots[slot] = sub
				w.imageBusy.Add(-1)
			}
		}
	}
}

func (w *windowRuntime) dropSourceImages() {
	if state := w.sourceSubscriptions; state != nil {
		if loader := w.app.images; loader != nil {
			for _, sub := range state.slots {
				if sub.active {
					loader.unsubscribeScale(sub.key, sub.scale, &state.listener)
				}
			}
			loader.advance()
		}
		w.sourceSubscriptions = nil
		w.imageBusy.Store(0)
	}
}
