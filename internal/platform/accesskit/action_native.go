//go:build !wasm && !android && !ios

package accesskit

import (
	"math"
	"unsafe"
)

// The action's data is a tagged C union. The largest member is a
// textSelection. targetTree is the UUID of the single tree rooted in
// the adapter, whose value is the all-zero AccessKit root UUID.
type nativeActionRequest struct {
	action     action
	targetTree [16]byte
	target     uint64
	data       nativeOptionalActionData
}

type nativeOptionalActionData struct {
	hasValue bool
	value    nativeActionData
}

type nativeActionData struct {
	tag     uint32
	payload [4]uint64
}

const (
	actionDataValue            = 1
	actionDataNumericValue     = 2
	actionDataSetTextSelection = 7
)

func (r *nativeActionRequest) copy() (actionRequest, bool) {
	copied := actionRequest{target: r.target, action: r.action}
	switch r.action {
	case actionSetValue, actionReplaceSelectedText:
		if !r.data.hasValue {
			return actionRequest{}, false
		}
		switch r.data.value.tag {
		case actionDataValue:
			copied.value = copyCString(*(**byte)(unsafe.Pointer(&r.data.value.payload)))
		case actionDataNumericValue:
			if r.action != actionSetValue {
				return actionRequest{}, false
			}
			number := math.Float64frombits(r.data.value.payload[0])
			copied.numeric = &number
		default:
			return actionRequest{}, false
		}
	case actionSetTextSelection:
		if !r.data.hasValue || r.data.value.tag != actionDataSetTextSelection {
			return actionRequest{}, false
		}
		selection := *(*textSelection)(unsafe.Pointer(&r.data.value.payload))
		copied.selection = &selection
	}
	return copied, r.targetTree == [16]byte{}
}

func copyCString(p *byte) string {
	if p == nil {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}
