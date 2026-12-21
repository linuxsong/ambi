//go:build darwin && !ios && arm64

package main

import (
	"fmt"
	"os"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"
)

const maxCStringLen = 64 << 10

func cStringAt(ptr *byte) string {
	if ptr == nil {
		return ""
	}
	base := unsafe.Pointer(ptr)
	var n int
	for n < maxCStringLen && *(*byte)(unsafe.Add(base, n)) != 0 {
		n++
	}
	return string(unsafe.Slice(ptr, n))
}

func loadedImages() ([]string, error) {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, fmt.Errorf("dlopen libSystem: %w", err)
	}
	countSym, err := purego.Dlsym(lib, "_dyld_image_count")
	if err != nil {
		return nil, fmt.Errorf("dlsym _dyld_image_count: %w", err)
	}
	nameSym, err := purego.Dlsym(lib, "_dyld_get_image_name")
	if err != nil {
		return nil, fmt.Errorf("dlsym _dyld_get_image_name: %w", err)
	}
	var imageCount func() uint32
	var imageName func(uint32) *byte
	purego.RegisterFunc(&imageCount, countSym)
	purego.RegisterFunc(&imageName, nameSym)

	n := imageCount()
	out := make([]string, 0, n)
	for i := range n {
		if p := cStringAt(imageName(i)); p != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

func writeLoadedImages(path string) error {
	imgs, err := loadedImages()
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.Join(imgs, "\n")+"\n"), 0o644)
}
