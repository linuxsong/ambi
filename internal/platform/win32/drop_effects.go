package win32

import "github.com/linuxsong/ambi/internal/platform"

const (
	dropEffectNone uint32 = 0
	dropEffectCopy uint32 = 1
	dropEffectMove uint32 = 2
	dropEffectLink uint32 = 4
)

func winDropEffectsToPlatform(mask uint32) platform.DragOperation {
	var allowed platform.DragOperation
	if mask&dropEffectCopy != 0 {
		allowed |= platform.DragCopy
	}
	if mask&dropEffectMove != 0 {
		allowed |= platform.DragMove
	}
	if mask&dropEffectLink != 0 {
		allowed |= platform.DragLink
	}
	return allowed
}

func platformDragOperationToWinEffect(op, allowed platform.DragOperation) uint32 {
	if allowed == 0 {
		return dropEffectNone
	}
	op &= allowed
	switch {
	case op&platform.DragCopy != 0:
		return dropEffectCopy
	case op&platform.DragLink != 0:
		return dropEffectLink
	case op&platform.DragMove != 0:
		return dropEffectMove
	default:
		return dropEffectNone
	}
}

func platformFileDragOperationToWinEffect(op, allowed platform.DragOperation) uint32 {
	if allowed == 0 || allowed&platform.DragCopy == 0 {
		return dropEffectNone
	}
	if op&platform.DragCopy != 0 {
		return dropEffectCopy
	}
	return dropEffectNone
}
