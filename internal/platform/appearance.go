package platform

// WindowAppearance is the native appearance requested by the application.
type WindowAppearance uint8

const (
	WindowAppearanceSystem WindowAppearance = iota
	WindowAppearanceLight
	WindowAppearanceDark
)

// AppearanceWindow is optionally implemented by windows whose native
// appearance can be changed after creation.
type AppearanceWindow interface {
	SetAppearance(WindowAppearance)
}
