//go:build ambi_metrics

package platform

import "time"

// MeasureInputTime enables native input timestamps on event structs.
const MeasureInputTime = true

type inputTimeNoter interface{ NoteInputTime(time.Time) }

// NoteInputTime passes h the native time of the event whose callback delivers
// Text, Preedit, ReplaceText or SelectText, which carry no event struct, and
// Key events synthesized without one. The backend clears it with the zero
// time after the native callback returns.
func NoteInputTime(h Handler, t time.Time) {
	if n, ok := h.(inputTimeNoter); ok {
		n.NoteInputTime(t)
	}
}
