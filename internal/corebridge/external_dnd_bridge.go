package corebridge

// ExternalDnDBridge exposes headless bidirectional external drag-and-drop hooks.
type ExternalDnDBridge interface {
	DragExternalAt(x, y float32, formats uint16, allowed uint8, hasAllowed bool) uint8
	DropExternalAt(x, y float32, pkg any, allowed uint8, hasAllowed bool) uint8
	LeaveExternalDrag()
	TriggerExternalDragNode(nodeID uint64, chosen uint8) (pkg any, allowed uint8, err error)
}
