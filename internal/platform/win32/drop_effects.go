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

func winDropHasNonFile(data platform.ClipboardData) bool {
	return data.HasText || data.Text != "" || data.HTML != "" || len(data.ImageBytes) > 0 || len(data.URLs) > 0 || len(data.Custom) > 0 || len(data.Files) == 0
}

func winDropEffectForData(op, allowed platform.DragOperation, data platform.ClipboardData) uint32 {
	if !winDropHasNonFile(data) && len(data.Files) > 0 {
		return platformFileDragOperationToWinEffect(op, allowed)
	}
	return platformDragOperationToWinEffect(op, allowed)
}

func newWinDropMoveEvent(x, y float32, formats platform.ClipboardFormat, allowed platform.DragOperation) platform.ExternalDragEvent {
	return platform.ExternalDragEvent{
		Kind:       platform.ExternalDragMove,
		X:          x,
		Y:          y,
		Formats:    formats,
		Allowed:    allowed,
		AllowedSet: true,
	}
}

func newWinDropEvent(x, y float32, formats platform.ClipboardFormat, allowed platform.DragOperation, data platform.ClipboardData) platform.ExternalDragEvent {
	return platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          x,
		Y:          y,
		Formats:    formats,
		Allowed:    allowed,
		AllowedSet: true,
		Data:       data,
	}
}
