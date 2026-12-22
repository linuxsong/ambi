//go:build windows && 386

package win32

func dropTargetDragEnter(this, pDataObj, _, ptX, ptY, pdwEffect uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		return dropTargetAt(this).dragEnter(pDataObj, point{x: int32(ptX), y: int32(ptY)}, pdwEffect)
	})
}

func dropTargetDragOver(this, _, ptX, ptY, pdwEffect uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		return dropTargetAt(this).dragOver(point{x: int32(ptX), y: int32(ptY)}, pdwEffect)
	})
}

func dropTargetDrop(this, pDataObj, _, ptX, ptY, pdwEffect uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		return dropTargetAt(this).drop(pDataObj, point{x: int32(ptX), y: int32(ptY)}, pdwEffect)
	})
}
