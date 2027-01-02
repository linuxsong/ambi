package corebridge

// WindowGeometryDTO is the last confirmed restorable window geometry.
// State is the restore state and is never WindowStateMinimized.
type WindowGeometryDTO struct {
	Placement    string
	NormalWidth  float32
	NormalHeight float32
	State        uint8
}

// GeometryBridge reads window geometry on the UI thread.
type GeometryBridge interface {
	WindowGeometry(window any) (WindowGeometryDTO, bool)
}
