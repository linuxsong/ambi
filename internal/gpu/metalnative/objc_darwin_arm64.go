//go:build darwin && arm64 && !ios

package metalnative

import (
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// Metal SDK numeric constants verified against the macOS Metal headers.
const (
	nsUTF8StringEncoding uint64 = 4

	mtlPixelFormatInvalid     uint64 = 0
	mtlPixelFormatR8Unorm     uint64 = 10
	mtlPixelFormatRGBA8Unorm  uint64 = 70
	mtlPixelFormatBGRA8Unorm  uint64 = 80
	mtlPixelFormatRGBA32Float uint64 = 125

	mtlTextureType2D uint64 = 2

	mtlTextureUsageShaderRead   uint64 = 1
	mtlTextureUsageRenderTarget uint64 = 4

	mtlStorageModeShared  uint64 = 0
	mtlStorageModePrivate uint64 = 2

	mtlResourceStorageModeShared  uint64 = 0
	mtlResourceStorageModePrivate uint64 = 32

	mtlVertexFormatInvalid uint64 = 0
	mtlVertexFormatFloat4  uint64 = 31

	mtlVertexStepFunctionPerInstance uint64 = 2

	mtlPrimitiveTypeTriangle uint64 = 3

	mtlLoadActionClear  uint64 = 2
	mtlStoreActionStore uint64 = 1

	mtlBlendOperationAdd              uint64 = 0
	mtlBlendFactorOne                 uint64 = 1
	mtlBlendFactorSourceAlpha         uint64 = 4
	mtlBlendFactorOneMinusSourceAlpha uint64 = 5

	mtlColorWriteMaskAlpha uint64 = 1
	mtlColorWriteMaskBlue  uint64 = 2
	mtlColorWriteMaskGreen uint64 = 4
	mtlColorWriteMaskRed   uint64 = 8
	mtlColorWriteMaskAll   uint64 = 15

	mtlSamplerAddressModeClampToEdge uint64 = 0
	mtlSamplerMinMagFilterNearest    uint64 = 0
	mtlSamplerMinMagFilterLinear     uint64 = 1
	mtlSamplerMipFilterNearest       uint64 = 1

	mtlCommandBufferStatusNotEnqueued uint64 = 0
	mtlCommandBufferStatusEnqueued    uint64 = 1
	mtlCommandBufferStatusCommitted   uint64 = 2
	mtlCommandBufferStatusScheduled   uint64 = 3
	mtlCommandBufferStatusCompleted   uint64 = 4
	mtlCommandBufferStatusError       uint64 = 5

	mtlCommandBufferErrorDeviceRemoved uint64 = 11

	mtlGPUFamilyApple3 uint64 = 1003

	appleVendorID uint32 = 0x106b
)

type mtlOrigin struct {
	X, Y, Z uint64
}

type mtlSize struct {
	Width, Height, Depth uint64
}

type mtlRegion struct {
	Origin mtlOrigin
	Size   mtlSize
}

type mtlScissorRect struct {
	X, Y, Width, Height uint64
}

type mtlClearColor struct {
	Red, Green, Blue, Alpha float64
}

type mtlRuntime struct {
	// C / ObjC runtime primitives
	selRegisterName         func(name string) uintptr
	objcGetClass            func(name string) uintptr
	objcAutoreleasePoolPush func() uintptr
	objcAutoreleasePoolPop  func(pool uintptr)
	mtlCopyAllDevices       func() uintptr

	// Typed zero-boxing objc_msgSend wrappers
	msgID                func(obj, sel uintptr) uintptr
	msgIDU64             func(obj, sel uintptr, a uint64) uintptr
	msgIDPtr             func(obj, sel uintptr, a uintptr) uintptr
	msgIDPtrOutErr       func(obj, sel uintptr, a uintptr, outErr *uintptr) uintptr
	msgID2Ptr            func(obj, sel uintptr, a, b uintptr) uintptr
	msgID2PtrOutErr      func(obj, sel uintptr, a, b uintptr, outErr *uintptr) uintptr
	msgID3Ptr            func(obj, sel uintptr, a, b, c uintptr) uintptr
	msgID2U64            func(obj, sel uintptr, a, b uint64) uintptr
	msgIDBytesLenEnc     func(obj, sel uintptr, b unsafe.Pointer, n, enc uint64) uintptr
	msgIDTexDesc2D       func(cls, sel uintptr, fmt, w, h uint64, mip bool) uintptr
	msgVoid              func(obj, sel uintptr)
	msgVoidU64           func(obj, sel uintptr, a uint64)
	msgVoidBool          func(obj, sel uintptr, a bool)
	msgVoidPtr           func(obj, sel uintptr, a uintptr)
	msgVoidPtrU64        func(obj, sel uintptr, a uintptr, b uint64)
	msgVoidPtrU64U64     func(obj, sel uintptr, a uintptr, b, c uint64)
	msgVoidClearColor    func(obj, sel uintptr, c mtlClearColor)
	msgVoidScissor       func(obj, sel uintptr, r *mtlScissorRect)
	msgVoidReplaceRegion func(obj, sel uintptr, r *mtlRegion, level uint64, bytes unsafe.Pointer, bpr uint64)
	msgVoidDrawInstanced func(obj, sel uintptr, prim, vStart, vCount, instCount, baseInst uint64)
	msgVoidCopyTexToTex  func(obj, sel uintptr, src uintptr, sSlice, sLvl uint64, sOrig *mtlOrigin, sSize *mtlSize, dst uintptr, dSlice, dLvl uint64, dOrig *mtlOrigin)
	msgVoidCopyTexToBuf  func(obj, sel uintptr, src uintptr, sSlice, sLvl uint64, sOrig *mtlOrigin, sSize *mtlSize, dst uintptr, dOff, dBPR, dBPI uint64)
	msgU64               func(obj, sel uintptr) uint64
	msgU64U64            func(obj, sel uintptr, a uint64) uint64
	msgI64               func(obj, sel uintptr) int64
	msgBool              func(obj, sel uintptr) bool
	msgBoolPtr           func(obj, sel uintptr, a uintptr) bool
	msgBoolU64           func(obj, sel uintptr, a uint64) bool
	msgBoolBytesLenEnc   func(obj, sel uintptr, b unsafe.Pointer, n, enc uint64) bool
	msgPtr               func(obj, sel uintptr) unsafe.Pointer

	// Objective-C classes
	clsNSString              uintptr
	clsMTLTextureDescriptor  uintptr
	clsMTLSamplerDescriptor  uintptr
	clsMTLVertexDescriptor   uintptr
	clsMTLRenderPipelineDesc uintptr
	clsMTLRenderPassDesc     uintptr

	// Objective-C selectors
	selAlloc                 uintptr
	selInit                  uintptr
	selRetain                uintptr
	selRelease               uintptr
	selRespondsToSelector    uintptr
	selCount                 uintptr
	selObjectAtIndex         uintptr
	selObjectAtSubscript     uintptr
	selInitWithBytesLenEnc   uintptr
	selLengthOfBytesUsingEnc uintptr
	selGetCStringMaxLenEnc   uintptr
	selLocalizedDescription  uintptr
	selCode                  uintptr

	selName                        uintptr
	selHasUnifiedMemory            uintptr
	selIsLowPower                  uintptr
	selIsHeadless                  uintptr
	selIsRemovable                 uintptr
	selSupportsFamily              uintptr
	selMaxBufferLength             uintptr
	selNewCommandQueue             uintptr
	selNewBufferWithLengthOptions  uintptr
	selNewTextureWithDescriptor    uintptr
	selNewSamplerStateWithDesc     uintptr
	selNewLibraryWithSourceOptErr  uintptr
	selNewFunctionWithName         uintptr
	selNewRenderPipelineWithDescEr uintptr

	selContents                 uintptr
	selLength                   uintptr
	selReplaceRegionMipBytesBPR uintptr
	selTex2DDescWithFmtWHMip    uintptr
	selSetUsage                 uintptr
	selSetStorageMode           uintptr
	selSetMinFilter             uintptr
	selSetMagFilter             uintptr
	selSetMipFilter             uintptr
	selSetSAddressMode          uintptr
	selSetTAddressMode          uintptr
	selSetRAddressMode          uintptr

	selAttributes      uintptr
	selLayouts         uintptr
	selSetFormat       uintptr
	selSetOffset       uintptr
	selSetBufferIndex  uintptr
	selSetStride       uintptr
	selSetStepFunction uintptr
	selSetStepRate     uintptr

	selSetVertexFunction              uintptr
	selSetFragmentFunction            uintptr
	selSetVertexDescriptor            uintptr
	selColorAttachments               uintptr
	selSetPixelFormat                 uintptr
	selSetWriteMask                   uintptr
	selSetBlendingEnabled             uintptr
	selSetRgbBlendOperation           uintptr
	selSetAlphaBlendOperation         uintptr
	selSetSourceRGBBlendFactor        uintptr
	selSetDestinationRGBBlendFactor   uintptr
	selSetSourceAlphaBlendFactor      uintptr
	selSetDestinationAlphaBlendFactor uintptr

	selCommandBuffer                uintptr
	selRenderCommandEncoderWithDesc uintptr
	selBlitCommandEncoder           uintptr
	selCommit                       uintptr
	selWaitUntilCompleted           uintptr
	selStatus                       uintptr
	selError                        uintptr

	selRenderPassDescriptor uintptr
	selSetTexture           uintptr
	selSetLoadAction        uintptr
	selSetStoreAction       uintptr
	selSetClearColor        uintptr

	selSetRenderPipelineState  uintptr
	selSetScissorRect          uintptr
	selSetVertexBufferOffAt    uintptr
	selSetFragmentBufferOffAt  uintptr
	selSetVertexTextureAt      uintptr
	selSetFragmentTextureAt    uintptr
	selSetVertexSamplerAt      uintptr
	selSetFragmentSamplerAt    uintptr
	selDrawPrimitivesInstanced uintptr
	selCopyFromTexToTex        uintptr
	selCopyFromTexToBuf        uintptr
	selEndEncoding             uintptr
}

var (
	mtlOnce sync.Once
	mtlErr  error
	mtlRT   mtlRuntime
)

func loadMetalRuntime() (*mtlRuntime, error) {
	mtlOnce.Do(initMetalRuntime)
	if mtlErr != nil {
		return nil, mtlErr
	}
	return &mtlRT, nil
}

func initMetalRuntime() {
	libObjc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		mtlErr = fmt.Errorf("gpu: load libobjc: %w", err)
		return
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
		mtlErr = fmt.Errorf("gpu: load Foundation: %w", err)
		return
	}
	libMetal, err := purego.Dlopen("/System/Library/Frameworks/Metal.framework/Metal", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		mtlErr = fmt.Errorf("gpu: load Metal framework: %w", err)
		return
	}

	msgSendSym, err := purego.Dlsym(libObjc, "objc_msgSend")
	if err != nil {
		mtlErr = fmt.Errorf("gpu: lookup objc_msgSend: %w", err)
		return
	}

	for _, sym := range []struct {
		lib uintptr
		fn  any
		nm  string
	}{
		{libObjc, &mtlRT.selRegisterName, "sel_registerName"},
		{libObjc, &mtlRT.objcGetClass, "objc_getClass"},
		{libObjc, &mtlRT.objcAutoreleasePoolPush, "objc_autoreleasePoolPush"},
		{libObjc, &mtlRT.objcAutoreleasePoolPop, "objc_autoreleasePoolPop"},
		{libMetal, &mtlRT.mtlCopyAllDevices, "MTLCopyAllDevices"},
	} {
		addr, derr := purego.Dlsym(sym.lib, sym.nm)
		if derr != nil {
			mtlErr = fmt.Errorf("gpu: lookup %s: %w", sym.nm, derr)
			return
		}
		purego.RegisterFunc(sym.fn, addr)
	}

	for _, fn := range []any{
		&mtlRT.msgID,
		&mtlRT.msgIDU64,
		&mtlRT.msgIDPtr,
		&mtlRT.msgIDPtrOutErr,
		&mtlRT.msgID2Ptr,
		&mtlRT.msgID2PtrOutErr,
		&mtlRT.msgID3Ptr,
		&mtlRT.msgID2U64,
		&mtlRT.msgIDBytesLenEnc,
		&mtlRT.msgIDTexDesc2D,
		&mtlRT.msgVoid,
		&mtlRT.msgVoidU64,
		&mtlRT.msgVoidBool,
		&mtlRT.msgVoidPtr,
		&mtlRT.msgVoidPtrU64,
		&mtlRT.msgVoidPtrU64U64,
		&mtlRT.msgVoidClearColor,
		&mtlRT.msgVoidScissor,
		&mtlRT.msgVoidReplaceRegion,
		&mtlRT.msgVoidDrawInstanced,
		&mtlRT.msgVoidCopyTexToTex,
		&mtlRT.msgVoidCopyTexToBuf,
		&mtlRT.msgU64,
		&mtlRT.msgU64U64,
		&mtlRT.msgI64,
		&mtlRT.msgBool,
		&mtlRT.msgBoolPtr,
		&mtlRT.msgBoolU64,
		&mtlRT.msgBoolBytesLenEnc,
		&mtlRT.msgPtr,
	} {
		purego.RegisterFunc(fn, msgSendSym)
	}

	for _, cls := range []struct {
		dst *uintptr
		nm  string
	}{
		{&mtlRT.clsNSString, "NSString"},
		{&mtlRT.clsMTLTextureDescriptor, "MTLTextureDescriptor"},
		{&mtlRT.clsMTLSamplerDescriptor, "MTLSamplerDescriptor"},
		{&mtlRT.clsMTLVertexDescriptor, "MTLVertexDescriptor"},
		{&mtlRT.clsMTLRenderPipelineDesc, "MTLRenderPipelineDescriptor"},
		{&mtlRT.clsMTLRenderPassDesc, "MTLRenderPassDescriptor"},
	} {
		*cls.dst = mtlRT.objcGetClass(cls.nm)
		if *cls.dst == 0 {
			mtlErr = fmt.Errorf("gpu: ObjC class %s not found", cls.nm)
			return
		}
	}

	for _, sel := range []struct {
		dst *uintptr
		nm  string
	}{
		{&mtlRT.selAlloc, "alloc"},
		{&mtlRT.selInit, "init"},
		{&mtlRT.selRetain, "retain"},
		{&mtlRT.selRelease, "release"},
		{&mtlRT.selRespondsToSelector, "respondsToSelector:"},
		{&mtlRT.selCount, "count"},
		{&mtlRT.selObjectAtIndex, "objectAtIndex:"},
		{&mtlRT.selObjectAtSubscript, "objectAtIndexedSubscript:"},
		{&mtlRT.selInitWithBytesLenEnc, "initWithBytes:length:encoding:"},
		{&mtlRT.selLengthOfBytesUsingEnc, "lengthOfBytesUsingEncoding:"},
		{&mtlRT.selGetCStringMaxLenEnc, "getCString:maxLength:encoding:"},
		{&mtlRT.selLocalizedDescription, "localizedDescription"},
		{&mtlRT.selCode, "code"},
		{&mtlRT.selName, "name"},
		{&mtlRT.selHasUnifiedMemory, "hasUnifiedMemory"},
		{&mtlRT.selIsLowPower, "isLowPower"},
		{&mtlRT.selIsHeadless, "isHeadless"},
		{&mtlRT.selIsRemovable, "isRemovable"},
		{&mtlRT.selSupportsFamily, "supportsFamily:"},
		{&mtlRT.selMaxBufferLength, "maxBufferLength"},
		{&mtlRT.selNewCommandQueue, "newCommandQueue"},
		{&mtlRT.selNewBufferWithLengthOptions, "newBufferWithLength:options:"},
		{&mtlRT.selNewTextureWithDescriptor, "newTextureWithDescriptor:"},
		{&mtlRT.selNewSamplerStateWithDesc, "newSamplerStateWithDescriptor:"},
		{&mtlRT.selNewLibraryWithSourceOptErr, "newLibraryWithSource:options:error:"},
		{&mtlRT.selNewFunctionWithName, "newFunctionWithName:"},
		{&mtlRT.selNewRenderPipelineWithDescEr, "newRenderPipelineStateWithDescriptor:error:"},
		{&mtlRT.selContents, "contents"},
		{&mtlRT.selLength, "length"},
		{&mtlRT.selReplaceRegionMipBytesBPR, "replaceRegion:mipmapLevel:withBytes:bytesPerRow:"},
		{&mtlRT.selTex2DDescWithFmtWHMip, "texture2DDescriptorWithPixelFormat:width:height:mipmapped:"},
		{&mtlRT.selSetUsage, "setUsage:"},
		{&mtlRT.selSetStorageMode, "setStorageMode:"},
		{&mtlRT.selSetMinFilter, "setMinFilter:"},
		{&mtlRT.selSetMagFilter, "setMagFilter:"},
		{&mtlRT.selSetMipFilter, "setMipFilter:"},
		{&mtlRT.selSetSAddressMode, "setSAddressMode:"},
		{&mtlRT.selSetTAddressMode, "setTAddressMode:"},
		{&mtlRT.selSetRAddressMode, "setRAddressMode:"},
		{&mtlRT.selAttributes, "attributes"},
		{&mtlRT.selLayouts, "layouts"},
		{&mtlRT.selSetFormat, "setFormat:"},
		{&mtlRT.selSetOffset, "setOffset:"},
		{&mtlRT.selSetBufferIndex, "setBufferIndex:"},
		{&mtlRT.selSetStride, "setStride:"},
		{&mtlRT.selSetStepFunction, "setStepFunction:"},
		{&mtlRT.selSetStepRate, "setStepRate:"},
		{&mtlRT.selSetVertexFunction, "setVertexFunction:"},
		{&mtlRT.selSetFragmentFunction, "setFragmentFunction:"},
		{&mtlRT.selSetVertexDescriptor, "setVertexDescriptor:"},
		{&mtlRT.selColorAttachments, "colorAttachments"},
		{&mtlRT.selSetPixelFormat, "setPixelFormat:"},
		{&mtlRT.selSetWriteMask, "setWriteMask:"},
		{&mtlRT.selSetBlendingEnabled, "setBlendingEnabled:"},
		{&mtlRT.selSetRgbBlendOperation, "setRgbBlendOperation:"},
		{&mtlRT.selSetAlphaBlendOperation, "setAlphaBlendOperation:"},
		{&mtlRT.selSetSourceRGBBlendFactor, "setSourceRGBBlendFactor:"},
		{&mtlRT.selSetDestinationRGBBlendFactor, "setDestinationRGBBlendFactor:"},
		{&mtlRT.selSetSourceAlphaBlendFactor, "setSourceAlphaBlendFactor:"},
		{&mtlRT.selSetDestinationAlphaBlendFactor, "setDestinationAlphaBlendFactor:"},
		{&mtlRT.selCommandBuffer, "commandBuffer"},
		{&mtlRT.selRenderCommandEncoderWithDesc, "renderCommandEncoderWithDescriptor:"},
		{&mtlRT.selBlitCommandEncoder, "blitCommandEncoder"},
		{&mtlRT.selCommit, "commit"},
		{&mtlRT.selWaitUntilCompleted, "waitUntilCompleted"},
		{&mtlRT.selStatus, "status"},
		{&mtlRT.selError, "error"},
		{&mtlRT.selRenderPassDescriptor, "renderPassDescriptor"},
		{&mtlRT.selSetTexture, "setTexture:"},
		{&mtlRT.selSetLoadAction, "setLoadAction:"},
		{&mtlRT.selSetStoreAction, "setStoreAction:"},
		{&mtlRT.selSetClearColor, "setClearColor:"},
		{&mtlRT.selSetRenderPipelineState, "setRenderPipelineState:"},
		{&mtlRT.selSetScissorRect, "setScissorRect:"},
		{&mtlRT.selSetVertexBufferOffAt, "setVertexBuffer:offset:atIndex:"},
		{&mtlRT.selSetFragmentBufferOffAt, "setFragmentBuffer:offset:atIndex:"},
		{&mtlRT.selSetVertexTextureAt, "setVertexTexture:atIndex:"},
		{&mtlRT.selSetFragmentTextureAt, "setFragmentTexture:atIndex:"},
		{&mtlRT.selSetVertexSamplerAt, "setVertexSamplerState:atIndex:"},
		{&mtlRT.selSetFragmentSamplerAt, "setFragmentSamplerState:atIndex:"},
		{&mtlRT.selDrawPrimitivesInstanced, "drawPrimitives:vertexStart:vertexCount:instanceCount:baseInstance:"},
		{&mtlRT.selCopyFromTexToTex, "copyFromTexture:sourceSlice:sourceLevel:sourceOrigin:sourceSize:toTexture:destinationSlice:destinationLevel:destinationOrigin:"},
		{&mtlRT.selCopyFromTexToBuf, "copyFromTexture:sourceSlice:sourceLevel:sourceOrigin:sourceSize:toBuffer:destinationOffset:destinationBytesPerRow:destinationBytesPerImage:"},
		{&mtlRT.selEndEncoding, "endEncoding"},
	} {
		*sel.dst = mtlRT.selRegisterName(sel.nm)
	}
}

func (rt *mtlRuntime) withAutoreleasePool(fn func()) {
	runtime.LockOSThread()
	pool := rt.objcAutoreleasePoolPush()
	defer func() {
		rt.objcAutoreleasePoolPop(pool)
		runtime.UnlockOSThread()
	}()
	fn()
}

func (rt *mtlRuntime) retain(obj uintptr) uintptr {
	if obj == 0 {
		return 0
	}
	return rt.msgID(obj, rt.selRetain)
}

func (rt *mtlRuntime) release(obj uintptr) {
	if obj == 0 {
		return
	}
	rt.msgVoid(obj, rt.selRelease)
}

func (rt *mtlRuntime) newNSString(s string) uintptr {
	alloc := rt.msgID(rt.clsNSString, rt.selAlloc)
	if len(s) == 0 {
		return rt.msgID(alloc, rt.selInit)
	}
	ns := rt.msgIDBytesLenEnc(alloc, rt.selInitWithBytesLenEnc, unsafe.Pointer(unsafe.StringData(s)), uint64(len(s)), nsUTF8StringEncoding)
	runtime.KeepAlive(s)
	return ns
}

func (rt *mtlRuntime) nsStringToGo(ns uintptr) string {
	if ns == 0 {
		return ""
	}
	n := rt.msgU64U64(ns, rt.selLengthOfBytesUsingEnc, nsUTF8StringEncoding)
	if n == 0 {
		return ""
	}
	buf := make([]byte, n+1)
	if !rt.msgBoolBytesLenEnc(ns, rt.selGetCStringMaxLenEnc, unsafe.Pointer(unsafe.SliceData(buf)), n+1, nsUTF8StringEncoding) {
		return ""
	}
	runtime.KeepAlive(buf)
	return string(buf[:n])
}

func (rt *mtlRuntime) nsErrorString(nsErr uintptr) string {
	if nsErr == 0 {
		return ""
	}
	desc := rt.msgID(nsErr, rt.selLocalizedDescription)
	return rt.nsStringToGo(desc)
}

func toMetalPixelFormat(f webgpu.TextureFormat) (mtlFmt uint64, bpp uint64, ok bool) {
	switch f {
	case webgpu.TextureFormatR8Unorm:
		return mtlPixelFormatR8Unorm, 1, true
	case webgpu.TextureFormatRGBA8Unorm:
		return mtlPixelFormatRGBA8Unorm, 4, true
	case webgpu.TextureFormatBGRA8Unorm:
		return mtlPixelFormatBGRA8Unorm, 4, true
	case webgpu.TextureFormatRGBA32Float:
		return mtlPixelFormatRGBA32Float, 16, true
	default:
		return mtlPixelFormatInvalid, 0, false
	}
}

func toMetalBlendFactor(f webgpu.BlendFactor) (uint64, bool) {
	switch f {
	case webgpu.BlendFactorOne:
		return mtlBlendFactorOne, true
	case webgpu.BlendFactorSourceAlpha:
		return mtlBlendFactorSourceAlpha, true
	case webgpu.BlendFactorOneMinusSourceAlpha:
		return mtlBlendFactorOneMinusSourceAlpha, true
	default:
		return 0, false
	}
}

func toMetalColorWriteMask(m webgpu.ColorWriteMask) uint64 {
	var out uint64
	if m&0x01 != 0 {
		out |= mtlColorWriteMaskRed
	}
	if m&0x02 != 0 {
		out |= mtlColorWriteMaskGreen
	}
	if m&0x04 != 0 {
		out |= mtlColorWriteMaskBlue
	}
	if m&0x08 != 0 {
		out |= mtlColorWriteMaskAlpha
	}
	return out
}
