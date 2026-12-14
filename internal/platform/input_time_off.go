//go:build !ambi_metrics

package platform

import "time"

// MeasureInputTime enables native input timestamps on event structs.
const MeasureInputTime = false

// NoteInputTime records native input times only in ambi_metrics builds.
func NoteInputTime(Handler, time.Time) {}
