package core

// DivElement describes a flex or grid container node produced by Div, Row, Column, or Grid.
type DivElement struct {
	children  []Element
	style     styleChain
	paint     *PaintBindings
	ref       *Ref
	id        string
	scopeID   string
	key       string
	hasKey    bool
	globalKey GlobalKey
	private   bool
}

func (*DivElement) isElement() {}

func (d *DivElement) isNilElem() bool { return d == nil }

// Div constructs a container element preserving all logical child slots including nil entries.
func Div(children ...Element) *DivElement {
	return &DivElement{children: children}
}

// Row constructs a horizontal flex container centered on the cross axis.
func Row(children ...Element) *DivElement {
	return &DivElement{
		children: children,
		style:    styleChain{s0: rowSpec},
	}
}

// Column constructs a vertical flex container stretched on the cross axis.
func Column(children ...Element) *DivElement {
	return &DivElement{
		children: children,
		style:    styleChain{s0: colSpec},
	}
}

// Grid constructs a CSS Grid container element.
func Grid(children ...Element) *DivElement {
	return &DivElement{
		children: children,
		style:    styleChain{s0: gridSpec},
	}
}

// Style appends immutable styles left-to-right onto d, skipping zero styles.
func (d *DivElement) Style(styles ...Style) *DivElement {
	if d == nil {
		return nil
	}
	for _, s := range styles {
		d.style.appendStyle(s)
	}
	return d
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (d *DivElement) Paint(b PaintBindings) *DivElement {
	if d == nil {
		return nil
	}
	if b.isEmpty() {
		d.paint = nil
		return d
	}
	cp := b
	d.paint = &cp
	return d
}

// Ref binds r to the reconciled NodeID of this container.
func (d *DivElement) Ref(r *Ref) *DivElement {
	if d == nil {
		return nil
	}
	d.ref = r
	return d
}

// Private marks this container and its descendants as privacy-sensitive.
func (d *DivElement) Private() *DivElement {
	if d == nil {
		return nil
	}
	d.private = true
	return d
}

// ID sets the explicit external node ID of this container.
func (d *DivElement) ID(id string) *DivElement {
	if d == nil {
		return nil
	}
	d.id = id
	return d
}

// ScopeID establishes a descendant semantic path namespace on this container.
func (d *DivElement) ScopeID(scope string) *DivElement {
	if d == nil {
		return nil
	}
	d.scopeID = scope
	return d
}

// Key sets the explicit reconciliation key (allowing '/') of this container.
func (d *DivElement) Key(key string) *DivElement {
	if d == nil {
		return nil
	}
	d.key = key
	d.hasKey = true
	return d
}

// GlobalKey sets the cross-parent migration key of this container.
func (d *DivElement) GlobalKey(key GlobalKey) *DivElement {
	if d == nil {
		return nil
	}
	d.globalKey = key
	return d
}

// Child appends el to d while preserving nil and emptySlotSingleton logical slots.
func (d *DivElement) Child(el Element) *DivElement {
	if d == nil {
		return nil
	}
	d.children = append(d.children, el)
	return d
}

// Children appends children to d while preserving nil and emptySlotSingleton logical slots.
func (d *DivElement) Children(children ...Element) *DivElement {
	if d == nil {
		return nil
	}
	d.children = append(d.children, children...)
	return d
}

var (
	_ Element      = (*DivElement)(nil)
	_ nilCheckable = (*DivElement)(nil)
)
