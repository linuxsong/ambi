//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	libcLibraryName       = "libc.so.6"
	scratchAlign          = 16
	defaultScratchCap     = 64 * 1024
	errScratchOutOfMemory = "vulkannative: C heap calloc failed (out of memory)"
)

type libcAllocSyms struct {
	callocSym uintptr
	freeSym   uintptr
}

var (
	libcOnce    sync.Once
	libcSyms    libcAllocSyms
	libcLoadErr error
)

func defaultLibcAlloc() (libcAllocSyms, error) {
	libcOnce.Do(func() {
		lib, err := purego.Dlopen(libcLibraryName, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			libcLoadErr = fmt.Errorf("vulkannative: load %s: %w", libcLibraryName, err)
			return
		}
		callocSym, err := purego.Dlsym(lib, "calloc")
		if err != nil {
			libcLoadErr = fmt.Errorf("vulkannative: resolve calloc: %w", err)
			return
		}
		freeSym, err := purego.Dlsym(lib, "free")
		if err != nil {
			libcLoadErr = fmt.Errorf("vulkannative: resolve free: %w", err)
			return
		}
		libcSyms = libcAllocSyms{callocSym: callocSym, freeSym: freeSym}
	})
	return libcSyms, libcLoadErr
}

type cHeapOps struct {
	calloc func(nmemb, size uintptr) uintptr
	free   func(ptr uintptr)
}

func (s libcAllocSyms) ops() cHeapOps {
	return cHeapOps{
		calloc: func(nmemb, size uintptr) uintptr {
			ptr, _, _ := purego.SyscallN(s.callocSym, nmemb, size)
			return ptr
		},
		free: func(ptr uintptr) {
			_, _, _ = purego.SyscallN(s.freeSym, ptr)
		},
	}
}

type cHeapBlock struct {
	base unsafe.Pointer
	addr uintptr
	size int
}

// vkABIScratch owns a zero-initialized C heap buffer plus stable overflow blocks.
// It never calls realloc so pointers written into pNext chains stay valid until
// reset or free. Go field writes use base via unsafe.Add; purego.SyscallN calls
// pass addr offsets.
type vkABIScratch struct {
	base     unsafe.Pointer
	addr     uintptr
	cap      int
	used     int
	overflow []cHeapBlock
	ops      cHeapOps
}

func newVKABIScratch(capacity int) (*vkABIScratch, error) {
	syms, err := defaultLibcAlloc()
	if err != nil {
		return nil, err
	}
	return newVKABIScratchWith(capacity, syms.ops())
}

func newVKABIScratchWith(capacity int, ops cHeapOps) (*vkABIScratch, error) {
	aligned, err := align16Checked(capacity)
	if err != nil {
		return nil, err
	}
	addr := ops.calloc(1, uintptr(aligned))
	if addr == 0 {
		return nil, errors.New(errScratchOutOfMemory)
	}
	return &vkABIScratch{
		base: addrToUnsafePtr(addr),
		addr: addr,
		cap:  aligned,
		ops:  ops,
	}, nil
}

func align16Checked(n int) (int, error) {
	if n < 0 {
		return 0, fmt.Errorf("vulkannative: negative scratch allocation size %d", n)
	}
	if n == 0 {
		return scratchAlign, nil
	}
	if n > math.MaxInt-(scratchAlign-1) {
		return 0, fmt.Errorf("vulkannative: scratch allocation size overflow %d", n)
	}
	return (n + (scratchAlign - 1)) &^ (scratchAlign - 1), nil
}

// addrToUnsafePtr performs the single-point conversion of a non-Go C heap
// address into an unsafe.Pointer without tripping govet's unsafeptr check.
func addrToUnsafePtr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

func (s *vkABIScratch) alloc(n int) (unsafe.Pointer, uintptr, error) {
	if s == nil || s.addr == 0 {
		return nil, 0, errors.New("vulkannative: scratch is not allocated")
	}
	aligned, err := align16Checked(n)
	if err != nil {
		return nil, 0, err
	}
	if s.used <= s.cap-aligned {
		off := s.used
		s.used += aligned
		return unsafe.Add(s.base, off), s.addr + uintptr(off), nil
	}
	blkAddr := s.ops.calloc(1, uintptr(aligned))
	if blkAddr == 0 {
		return nil, 0, errors.New(errScratchOutOfMemory)
	}
	blk := cHeapBlock{
		base: addrToUnsafePtr(blkAddr),
		addr: blkAddr,
		size: aligned,
	}
	s.overflow = append(s.overflow, blk)
	return blk.base, blk.addr, nil
}

func (s *vkABIScratch) writeCString(str string) (uintptr, error) {
	base, addr, err := s.alloc(len(str) + 1)
	if err != nil {
		return 0, err
	}
	dst := unsafe.Slice((*byte)(base), len(str)+1)
	copy(dst, str)
	dst[len(str)] = 0
	return addr, nil
}

func (s *vkABIScratch) reset() {
	if s == nil {
		return
	}
	if s.base != nil && s.used > 0 {
		clear(unsafe.Slice((*byte)(s.base), s.used))
	}
	for _, blk := range s.overflow {
		if blk.addr != 0 {
			s.ops.free(blk.addr)
		}
	}
	s.overflow = s.overflow[:0]
	s.used = 0
}

func (s *vkABIScratch) free() {
	if s == nil {
		return
	}
	for _, blk := range s.overflow {
		if blk.addr != 0 {
			s.ops.free(blk.addr)
		}
	}
	s.overflow = nil
	if s.addr != 0 {
		s.ops.free(s.addr)
	}
	s.base = nil
	s.addr = 0
	s.cap = 0
	s.used = 0
}

func allocStruct[T any](s *vkABIScratch) (*T, uintptr, error) {
	var zero T
	base, addr, err := s.alloc(int(unsafe.Sizeof(zero)))
	if err != nil {
		return nil, 0, err
	}
	return (*T)(base), addr, nil
}

func allocSlice[T any](s *vkABIScratch, count int) ([]T, uintptr, error) {
	if count <= 0 {
		return nil, 0, nil
	}
	var zero T
	elemSize := int(unsafe.Sizeof(zero))
	if elemSize > 0 && count > math.MaxInt/elemSize {
		return nil, 0, fmt.Errorf("vulkannative: scratch slice overflow (%d * %d)", count, elemSize)
	}
	base, addr, err := s.alloc(count * elemSize)
	if err != nil {
		return nil, 0, err
	}
	return unsafe.Slice((*T)(base), count), addr, nil
}
