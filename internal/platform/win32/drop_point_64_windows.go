//go:build windows && (amd64 || arm64)

package win32

func dropPointFromArg(arg uintptr) point {
	return point{x: int32(arg), y: int32(arg >> 32)}
}

func dropTargetDragEnter(this, pDataObj, _ uintptr, ptArg, pdwEffect uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		return dropTargetAt(this).dragEnter(pDataObj, dropPointFromArg(ptArg), pdwEffect)
	})
}

func dropTargetDragOver(this, _ uintptr, ptArg, pdwEffect uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		return dropTargetAt(this).dragOver(dropPointFromArg(ptArg), pdwEffect)
	})
}

func dropTargetDrop(this, pDataObj, _ uintptr, ptArg, pdwEffect uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		return dropTargetAt(this).drop(pDataObj, dropPointFromArg(ptArg), pdwEffect)
	})
}
