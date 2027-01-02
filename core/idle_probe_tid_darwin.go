//go:build ambi_metrics && darwin && !ios && arm64

package core

import "github.com/linuxsong/ambi/internal/platform/darwin"

func currentOSThreadID() uint64 {
	return darwin.CurrentOSThreadID()
}
