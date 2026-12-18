//go:build !ambi_metrics

package platform

// RegisterExternalEventObserver is a no-op outside -tags ambi_metrics builds.
func RegisterExternalEventObserver(func(ExternalEventKind)) {}

// NoteExternalEvent is a no-op outside -tags ambi_metrics builds.
func NoteExternalEvent(ExternalEventKind) {}
