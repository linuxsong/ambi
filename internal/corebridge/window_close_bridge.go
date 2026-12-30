package corebridge

// WindowCloseBridge exposes a simulated user window close request.
type WindowCloseBridge interface {
	RequestClose()
}
