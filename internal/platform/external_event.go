package platform

// ExternalEventKind classifies an OS-delivered external notification observed
// inside a platform backend before it is filtered or forwarded to ui.
type ExternalEventKind uint8

const (
	ExternalEventSystemPref ExternalEventKind = iota + 1
	ExternalEventAppLifecycle
	ExternalEventVisibility
	ExternalEventAccessibility
)
