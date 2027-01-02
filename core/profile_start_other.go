//go:build ambi_metrics && !(darwin && !ios) && !(linux && !android) && !windows

package core

import "time"

func processStartTime() time.Time { return time.Time{} }
