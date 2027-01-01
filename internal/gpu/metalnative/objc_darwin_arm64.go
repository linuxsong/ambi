//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"fmt"
	"runtime"
	"structs"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

// Metal SDK numeric constants verified against macOS Metal headers.
const (
	nsUTF8StringEncoding uint64 = 4

	mtlPixelFormatInvalid     uint64 = 0
	mtlPixelFormatR8Unorm     uint64 = 10
	mtlPixelFormatRGBA8Unorm  uint64 = 70
	mtlPixelFormatBGRA8Unorm  uint64 = 80
	mtlPixelFormatRGBA16Float uint64 = 115
	mtlPixelFormatRGBA32Float uint64 = 125

	mtlTextureUsageShaderRead   uint64 = 1
	mtlTextureUsageRenderTarget uint64 = 4

	mtlStorageModeShared  uint64 = 0
	mtlStorageModePrivate uint64 = 2

	mtlResourceStorageModeShared  uint64 = 0
	mtlResourceStorageModePrivate uint64 = 32

	mtlVertexFormatFloat4            uint64 = 31
	mtlVertexStepFunctionPerInstance uint64 = 2
	mtlPrimitiveTypeTriangle         uint64 = 3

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

	mtlCommandBufferStatusCompleted    uint64 = 4
	mtlCommandBufferStatusError        uint64 = 5
	mtlCommandBufferErrorAccessRevoked uint64 = 4
	mtlCommandBufferErrorDeviceRemoved uint64 = 11

	mtlGPUFamilyApple3 uint64 = 1003
	appleVendorID      uint32 = 0x106b

	objcBlockHasSignature      uint32 = 1 << 30
	objcBlockHasExtendedLayout uint32 = 1 << 31
)

type completionBlockDescriptor struct {
	_         structs.HostLayout
	reserved  uintptr
	size      uintptr
	signature uintptr
	layout    uintptr
}

type completionBlockLiteral struct {
	_          structs.HostLayout
	isa        uintptr
	flags      uint32
	reserved   uint32
	invoke     uintptr
	descriptor uintptr
	devID      uint64
	epoch      uint64
	seq        uint64
}

type (
	mtlOrigin struct {
		_       structs.HostLayout
		X, Y, Z uint64
	}
	mtlSize struct {
		_                    structs.HostLayout
		Width, Height, Depth uint64
	}
	mtlRegion struct {
		_      structs.HostLayout
		Origin mtlOrigin
		Size   mtlSize
	}
	mtlScissorRect struct {
		_                   structs.HostLayout
		X, Y, Width, Height uint64
	}
	mtlClearColor struct {
		_                       structs.HostLayout
		Red, Green, Blue, Alpha float64
	}
	cgSize struct {
		_             structs.HostLayout
		Width, Height float64
	}
	// metalABIScratch groups pure-value C ABI structs allocated once on the C
	// heap per Device so FFI calls pass C-heap uintptr offsets without ever
	// converting Go-managed pointers into uintptr across purego.SyscallN.
	metalABIScratch struct {
		_               structs.HostLayout
		region          mtlRegion
		scissor         mtlScissorRect
		srcOrig         mtlOrigin
		srcSize         mtlSize
		dstOrig         mtlOrigin
		completionBlock completionBlockLiteral
	}
)

type abiScratchBlock struct {
	ptr  *metalABIScratch // C-heap allocation from libc malloc
	addr uintptr          // C-heap base address; field addresses use addr + unsafe.Offsetof(...)
}

type mtlRuntime struct {
	selRegisterName func(name string) uintptr
	objcGetClass    func(name string) uintptr

	msgSend                         uintptr
	symAutoreleasePoolPush          uintptr
	symAutoreleasePoolPop           uintptr
	symMTLCopyAllDevices            uintptr
	symMTLCreateSystemDefaultDevice uintptr
	symBlockCopy                    uintptr
	symBlockRelease                 uintptr
	symMalloc                       uintptr
	symFree                         uintptr
	pthreadMainNP                   func() int32
	blockStackISA                   uintptr
	completionInvoke                uintptr
	presentCompletionInvoke         uintptr
	completionDescPtr               uintptr

	// Floating-point HFA arguments/returns (MTLClearColor = 4x float64,
	// CGSize = 2x float64) require RegisterFunc because purego.SyscallN cannot
	// split integer and float registers.
	msgVoidClearColor func(obj, sel uintptr, c mtlClearColor)
	msgVoidCGSize     func(obj, sel uintptr, size cgSize)
	msgCGSize         func(obj, sel uintptr) cgSize

	// Optional white-box test hook invoked on render encoder state bindings.
	traceMsgSend func(sel uintptr)

	clsNSString, clsMTLTextureDescriptor, clsMTLSamplerDescriptor          uintptr
	clsMTLVertexDescriptor, clsMTLRenderPipelineDesc, clsMTLRenderPassDesc uintptr
	clsCAMetalLayer, clsCATransaction                                      uintptr

	selAlloc, selInit, selRetain, selRelease, selRespondsToSelector, selIsKindOfClass uintptr
	selCount, selObjectAtIndex, selObjectAtSubscript                                  uintptr
	selInitWithBytesLenEnc, selLengthOfBytesUsingEnc, selGetCStringMaxLenEnc          uintptr
	selLocalizedDescription, selCode                                                  uintptr

	selName, selRegistryID, selHasUnifiedMemory, selIsHeadless, selSupportsFamily, selMaxBufferLength uintptr
	selNewCommandQueue, selNewBufferWithLengthOptions, selNewTextureWithDescriptor                    uintptr
	selNewSamplerStateWithDesc, selNewLibraryWithSourceOptErr, selNewFunctionWithName                 uintptr
	selNewRenderPipelineWithDescEr                                                                    uintptr

	selContents, selReplaceRegionMipBytesBPR, selTex2DDescWithFmtWHMip uintptr
	selSetUsage, selSetStorageMode                                     uintptr
	selSetMinFilter, selSetMagFilter, selSetMipFilter                  uintptr
	selSetSAddressMode, selSetTAddressMode, selSetRAddressMode         uintptr

	selAttributes, selLayouts, selSetFormat, selSetOffset, selSetBufferIndex uintptr
	selSetStride, selSetStepFunction, selSetStepRate                         uintptr

	selSetVertexFunction, selSetFragmentFunction, selSetVertexDescriptor      uintptr
	selColorAttachments, selSetPixelFormat, selSetWriteMask                   uintptr
	selSetBlendingEnabled, selSetRgbBlendOperation, selSetAlphaBlendOperation uintptr
	selSetSourceRGBBlendFactor, selSetDestinationRGBBlendFactor               uintptr
	selSetSourceAlphaBlendFactor, selSetDestinationAlphaBlendFactor           uintptr

	selCommandBuffer, selRenderCommandEncoderWithDesc, selBlitCommandEncoder uintptr
	selAddCompletedHandler                                                   uintptr
	selCommit, selWaitUntilCompleted, selStatus, selError                    uintptr

	selSetTexture, selSetLoadAction, selSetStoreAction, selSetClearColor uintptr

	selSetRenderPipelineState, selSetScissorRect                                         uintptr
	selSetVertexBufferOffAt, selSetFragmentBufferOffAt                                   uintptr
	selSetVertexTextureAt, selSetFragmentTextureAt                                       uintptr
	selSetVertexSamplerAt, selSetFragmentSamplerAt                                       uintptr
	selDrawPrimitivesInstanced, selCopyFromTexToTex, selCopyFromTexToBuf, selEndEncoding uintptr

	selBegin, selCurrentState, selSetDisableActions, selFlush                   uintptr
	selSetDevice, selSetDrawableSize, selSetMaximumDrawableCount                uintptr
	selSetDisplaySyncEnabled, selSetFramebufferOnly, selSetOpaque               uintptr
	selSetColorspace                                                            uintptr
	selSetWantsExtendedDynamicRangeContent, selWantsExtendedDynamicRangeContent uintptr
	selPresentsWithTransaction, selDelegate, selWindow, selOcclusionState       uintptr
	selNextDrawable, selTexture, selWidth, selHeight, selPixelFormat            uintptr
	selPresentDrawable, selWaitUntilScheduled, selPresent                       uintptr
	cgColorSpaceCreateWithName                                                  func(name uintptr) uintptr
	cgColorSpaceRelease                                                         func(cs uintptr)
	cgColorSpaceSRGB                                                            uintptr
	cgColorSpaceDisplayP3                                                       uintptr
	cgColorSpaceExtendedLinearSRGB                                              uintptr
	hasCurrentState                                                             bool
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
	const flags = purego.RTLD_LAZY | purego.RTLD_GLOBAL
	libObjc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", flags)
	if err != nil {
		mtlErr = fmt.Errorf("gpu: load libobjc: %w", err)
		return
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", flags); err != nil {
		mtlErr = fmt.Errorf("gpu: load Foundation: %w", err)
		return
	}
	libMetal, err := purego.Dlopen("/System/Library/Frameworks/Metal.framework/Metal", flags)
	if err != nil {
		mtlErr = fmt.Errorf("gpu: load Metal framework: %w", err)
		return
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", flags); err != nil {
		mtlErr = fmt.Errorf("gpu: load QuartzCore framework: %w", err)
		return
	}
	libCG, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", flags)
	if err != nil {
		mtlErr = fmt.Errorf("gpu: load CoreGraphics framework: %w", err)
		return
	}
	libSystem, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", flags)
	if err != nil {
		mtlErr = fmt.Errorf("gpu: load libSystem: %w", err)
		return
	}
	var memcpyFn func(dst unsafe.Pointer, src uintptr, n uintptr) uintptr
	for _, s := range []struct {
		lib uintptr
		fn  any
		nm  string
	}{
		{libSystem, &memcpyFn, "memcpy"},
		{libCG, &mtlRT.cgColorSpaceCreateWithName, "CGColorSpaceCreateWithName"},
		{libCG, &mtlRT.cgColorSpaceRelease, "CGColorSpaceRelease"},
	} {
		addr, derr := purego.Dlsym(s.lib, s.nm)
		if derr != nil {
			mtlErr = fmt.Errorf("gpu: lookup %s: %w", s.nm, derr)
			return
		}
		purego.RegisterFunc(s.fn, addr)
	}
	if sym, serr := purego.Dlsym(libCG, "kCGColorSpaceSRGB"); serr == nil && sym != 0 {
		memcpyFn(unsafe.Pointer(&mtlRT.cgColorSpaceSRGB), sym, unsafe.Sizeof(mtlRT.cgColorSpaceSRGB))
	}
	if sym, serr := purego.Dlsym(libCG, "kCGColorSpaceDisplayP3"); serr == nil && sym != 0 {
		memcpyFn(unsafe.Pointer(&mtlRT.cgColorSpaceDisplayP3), sym, unsafe.Sizeof(mtlRT.cgColorSpaceDisplayP3))
	}
	if sym, serr := purego.Dlsym(libCG, "kCGColorSpaceExtendedLinearSRGB"); serr == nil && sym != 0 {
		memcpyFn(unsafe.Pointer(&mtlRT.cgColorSpaceExtendedLinearSRGB), sym, unsafe.Sizeof(mtlRT.cgColorSpaceExtendedLinearSRGB))
	}
	msgSendSym, err := purego.Dlsym(libObjc, "objc_msgSend")
	if err != nil {
		mtlErr = fmt.Errorf("gpu: lookup objc_msgSend: %w", err)
		return
	}
	mtlRT.msgSend = msgSendSym

	for _, s := range []struct {
		lib uintptr
		fn  any
		nm  string
	}{
		{libObjc, &mtlRT.selRegisterName, "sel_registerName"},
		{libObjc, &mtlRT.objcGetClass, "objc_getClass"},
	} {
		addr, derr := purego.Dlsym(s.lib, s.nm)
		if derr != nil {
			mtlErr = fmt.Errorf("gpu: lookup %s: %w", s.nm, derr)
			return
		}
		purego.RegisterFunc(s.fn, addr)
	}

	for _, s := range []struct {
		lib uintptr
		dst *uintptr
		nm  string
	}{
		{libObjc, &mtlRT.symAutoreleasePoolPush, "objc_autoreleasePoolPush"},
		{libObjc, &mtlRT.symAutoreleasePoolPop, "objc_autoreleasePoolPop"},
		{libSystem, &mtlRT.symBlockCopy, "_Block_copy"},
		{libSystem, &mtlRT.symBlockRelease, "_Block_release"},
		{libSystem, &mtlRT.symMalloc, "malloc"},
		{libSystem, &mtlRT.symFree, "free"},
	} {
		addr, derr := purego.Dlsym(s.lib, s.nm)
		if derr != nil {
			mtlErr = fmt.Errorf("gpu: lookup %s: %w", s.nm, derr)
			return
		}
		*s.dst = addr
	}
	// Allow either MTLCopyAllDevices or MTLCreateSystemDefaultDevice to be
	// absent individually; only fail if neither device discovery entry exists.
	var copyErr, defErr error
	mtlRT.symMTLCopyAllDevices, copyErr = purego.Dlsym(libMetal, "MTLCopyAllDevices")
	mtlRT.symMTLCreateSystemDefaultDevice, defErr = purego.Dlsym(libMetal, "MTLCreateSystemDefaultDevice")
	if mtlRT.symMTLCopyAllDevices == 0 && mtlRT.symMTLCreateSystemDefaultDevice == 0 {
		mtlErr = fmt.Errorf("gpu: lookup Metal device entry points failed (MTLCopyAllDevices: %w; MTLCreateSystemDefaultDevice: %w)", copyErr, defErr)
		return
	}
	sym, serr := purego.Dlsym(libSystem, "_NSConcreteStackBlock")
	if serr != nil {
		mtlErr = fmt.Errorf("gpu: lookup _NSConcreteStackBlock: %w", serr)
		return
	}
	mtlRT.blockStackISA = sym
	if err := initCompletionBlockTemplate(&mtlRT); err != nil {
		mtlErr = err
		return
	}
	addr, derr := purego.Dlsym(libSystem, "pthread_main_np")
	if derr != nil {
		mtlErr = fmt.Errorf("gpu: lookup pthread_main_np: %w", derr)
		return
	}
	purego.RegisterFunc(&mtlRT.pthreadMainNP, addr)

	purego.RegisterFunc(&mtlRT.msgVoidClearColor, msgSendSym)
	purego.RegisterFunc(&mtlRT.msgVoidCGSize, msgSendSym)
	purego.RegisterFunc(&mtlRT.msgCGSize, msgSendSym)

	for _, c := range []struct {
		dst *uintptr
		nm  string
	}{
		{&mtlRT.clsNSString, "NSString"},
		{&mtlRT.clsMTLTextureDescriptor, "MTLTextureDescriptor"},
		{&mtlRT.clsMTLSamplerDescriptor, "MTLSamplerDescriptor"},
		{&mtlRT.clsMTLVertexDescriptor, "MTLVertexDescriptor"},
		{&mtlRT.clsMTLRenderPipelineDesc, "MTLRenderPipelineDescriptor"},
		{&mtlRT.clsMTLRenderPassDesc, "MTLRenderPassDescriptor"},
		{&mtlRT.clsCAMetalLayer, "CAMetalLayer"},
		{&mtlRT.clsCATransaction, "CATransaction"},
	} {
		if *c.dst = mtlRT.objcGetClass(c.nm); *c.dst == 0 {
			mtlErr = fmt.Errorf("gpu: ObjC class %s not found", c.nm)
			return
		}
	}

	for _, s := range []struct {
		dst *uintptr
		nm  string
	}{
		{&mtlRT.selAlloc, "alloc"},
		{&mtlRT.selInit, "init"},
		{&mtlRT.selRetain, "retain"},
		{&mtlRT.selRelease, "release"},
		{&mtlRT.selRespondsToSelector, "respondsToSelector:"},
		{&mtlRT.selIsKindOfClass, "isKindOfClass:"},
		{&mtlRT.selCount, "count"},
		{&mtlRT.selObjectAtIndex, "objectAtIndex:"},
		{&mtlRT.selObjectAtSubscript, "objectAtIndexedSubscript:"},
		{&mtlRT.selInitWithBytesLenEnc, "initWithBytes:length:encoding:"},
		{&mtlRT.selLengthOfBytesUsingEnc, "lengthOfBytesUsingEncoding:"},
		{&mtlRT.selGetCStringMaxLenEnc, "getCString:maxLength:encoding:"},
		{&mtlRT.selLocalizedDescription, "localizedDescription"},
		{&mtlRT.selCode, "code"},
		{&mtlRT.selName, "name"},
		{&mtlRT.selRegistryID, "registryID"},
		{&mtlRT.selHasUnifiedMemory, "hasUnifiedMemory"},
		{&mtlRT.selIsHeadless, "isHeadless"},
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
		{&mtlRT.selAddCompletedHandler, "addCompletedHandler:"},
		{&mtlRT.selCommit, "commit"},
		{&mtlRT.selWaitUntilCompleted, "waitUntilCompleted"},
		{&mtlRT.selStatus, "status"},
		{&mtlRT.selError, "error"},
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
		{&mtlRT.selBegin, "begin"},
		{&mtlRT.selCurrentState, "currentState"},
		{&mtlRT.selSetDisableActions, "setDisableActions:"},
		{&mtlRT.selFlush, "flush"},
		{&mtlRT.selSetDevice, "setDevice:"},
		{&mtlRT.selSetDrawableSize, "setDrawableSize:"},
		{&mtlRT.selSetMaximumDrawableCount, "setMaximumDrawableCount:"},
		{&mtlRT.selSetDisplaySyncEnabled, "setDisplaySyncEnabled:"},
		{&mtlRT.selSetFramebufferOnly, "setFramebufferOnly:"},
		{&mtlRT.selSetOpaque, "setOpaque:"},
		{&mtlRT.selSetColorspace, "setColorspace:"},
		{&mtlRT.selSetWantsExtendedDynamicRangeContent, "setWantsExtendedDynamicRangeContent:"},
		{&mtlRT.selWantsExtendedDynamicRangeContent, "wantsExtendedDynamicRangeContent"},
		{&mtlRT.selPresentsWithTransaction, "presentsWithTransaction"},
		{&mtlRT.selDelegate, "delegate"},
		{&mtlRT.selWindow, "window"},
		{&mtlRT.selOcclusionState, "occlusionState"},
		{&mtlRT.selNextDrawable, "nextDrawable"},
		{&mtlRT.selTexture, "texture"},
		{&mtlRT.selWidth, "width"},
		{&mtlRT.selHeight, "height"},
		{&mtlRT.selPixelFormat, "pixelFormat"},
		{&mtlRT.selPresentDrawable, "presentDrawable:"},
		{&mtlRT.selWaitUntilScheduled, "waitUntilScheduled"},
		{&mtlRT.selPresent, "present"},
	} {
		*s.dst = mtlRT.selRegisterName(s.nm)
	}
	mtlRT.hasCurrentState = mtlRT.msgBoolPtr(mtlRT.clsCATransaction, mtlRT.selRespondsToSelector, mtlRT.selCurrentState)
}

// objcCaller holds a reusable argument buffer for purego.SyscallN calls.
// Because purego.SyscallN carries //go:uintptrescapes, passing inline variadic
// arguments escapes the implicit backing array on every call; slicing a
// heap-resident objcCaller avoids that per-call allocation.
type objcCaller struct {
	args [11]uintptr
}

var freeObjcCallers = sync.Pool{
	New: func() any { return new(objcCaller) },
}

func acquireObjcCaller() *objcCaller {
	if c, ok := freeObjcCallers.Get().(*objcCaller); ok && c != nil {
		return c
	}
	return new(objcCaller)
}

func releaseObjcCaller(c *objcCaller) {
	freeObjcCallers.Put(c)
}

func (c *objcCaller) call1(fn, a0 uintptr) uintptr {
	c.args[0] = a0
	r1, _, _ := purego.SyscallN(fn, c.args[:1]...)
	return r1
}

func (c *objcCaller) call2(fn, a0, a1 uintptr) uintptr {
	c.args[0], c.args[1] = a0, a1
	r1, _, _ := purego.SyscallN(fn, c.args[:2]...)
	return r1
}

func (c *objcCaller) call3(fn, a0, a1, a2 uintptr) uintptr {
	c.args[0], c.args[1], c.args[2] = a0, a1, a2
	r1, _, _ := purego.SyscallN(fn, c.args[:3]...)
	return r1
}

func (c *objcCaller) call4(fn, a0, a1, a2, a3 uintptr) uintptr {
	c.args[0], c.args[1], c.args[2], c.args[3] = a0, a1, a2, a3
	r1, _, _ := purego.SyscallN(fn, c.args[:4]...)
	return r1
}

func (c *objcCaller) call5(fn, a0, a1, a2, a3, a4 uintptr) uintptr {
	c.args[0], c.args[1], c.args[2], c.args[3], c.args[4] = a0, a1, a2, a3, a4
	r1, _, _ := purego.SyscallN(fn, c.args[:5]...)
	return r1
}

func (c *objcCaller) call7(fn, a0, a1, a2, a3, a4, a5, a6 uintptr) uintptr {
	c.args[0], c.args[1], c.args[2], c.args[3] = a0, a1, a2, a3
	c.args[4], c.args[5], c.args[6] = a4, a5, a6
	r1, _, _ := purego.SyscallN(fn, c.args[:7]...)
	return r1
}

func (c *objcCaller) call11(fn, a0, a1, a2, a3, a4, a5, a6, a7, a8, a9, a10 uintptr) uintptr {
	c.args[0], c.args[1], c.args[2], c.args[3] = a0, a1, a2, a3
	c.args[4], c.args[5], c.args[6], c.args[7] = a4, a5, a6, a7
	c.args[8], c.args[9], c.args[10] = a8, a9, a10
	r1, _, _ := purego.SyscallN(fn, c.args[:11]...)
	return r1
}

func (rt *mtlRuntime) pushAutoreleasePool() uintptr {
	runtime.LockOSThread()
	pool, _, _ := purego.SyscallN(rt.symAutoreleasePoolPush)
	return pool
}

func (rt *mtlRuntime) popAutoreleasePoolWith(c *objcCaller, pool uintptr) {
	c.call1(rt.symAutoreleasePoolPop, pool)
	runtime.UnlockOSThread()
}

func (rt *mtlRuntime) popAutoreleasePool(pool uintptr) {
	c := acquireObjcCaller()
	rt.popAutoreleasePoolWith(c, pool)
	releaseObjcCaller(c)
}

func (rt *mtlRuntime) withAutoreleasePool(fn func()) {
	pool := rt.pushAutoreleasePool()
	defer rt.popAutoreleasePool(pool)
	fn()
}

func (rt *mtlRuntime) copyAllDevices() uintptr {
	if rt.symMTLCopyAllDevices == 0 {
		return 0
	}
	r1, _, _ := purego.SyscallN(rt.symMTLCopyAllDevices)
	return r1
}

// createSystemDefaultDevice invokes MTLCreateSystemDefaultDevice(), returning an
// owned (+1) id<MTLDevice> reference per the Metal Create Rule.
func (rt *mtlRuntime) createSystemDefaultDevice() uintptr {
	if rt.symMTLCreateSystemDefaultDevice == 0 {
		return 0
	}
	r1, _, _ := purego.SyscallN(rt.symMTLCreateSystemDefaultDevice)
	return r1
}

func (rt *mtlRuntime) cMalloc(size uintptr) unsafe.Pointer {
	c := acquireObjcCaller()
	r1 := c.call1(rt.symMalloc, size)
	releaseObjcCaller(c)
	return *(*unsafe.Pointer)(unsafe.Pointer(&r1))
}

func (rt *mtlRuntime) cFreeAddr(addr uintptr) {
	if addr == 0 || rt.symFree == 0 {
		return
	}
	c := acquireObjcCaller()
	c.call1(rt.symFree, addr)
	releaseObjcCaller(c)
}

func (rt *mtlRuntime) allocABIScratch() (abiScratchBlock, error) {
	c := acquireObjcCaller()
	addr := c.call1(rt.symMalloc, unsafe.Sizeof(metalABIScratch{}))
	releaseObjcCaller(c)
	if addr == 0 {
		return abiScratchBlock{}, errors.New("gpu: allocate Metal ABI scratch failed")
	}
	ptr := (*metalABIScratch)(*(*unsafe.Pointer)(unsafe.Pointer(&addr)))
	*ptr = metalABIScratch{}
	return abiScratchBlock{ptr: ptr, addr: addr}, nil
}

func (rt *mtlRuntime) freeABIScratch(s *abiScratchBlock) {
	if s == nil || s.addr == 0 {
		return
	}
	rt.cFreeAddr(s.addr)
	*s = abiScratchBlock{}
}

func (rt *mtlRuntime) msgIDWith(c *objcCaller, obj, sel uintptr) uintptr {
	return c.call2(rt.msgSend, obj, sel)
}

func (rt *mtlRuntime) msgID(obj, sel uintptr) uintptr {
	c := acquireObjcCaller()
	r1 := c.call2(rt.msgSend, obj, sel)
	releaseObjcCaller(c)
	return r1
}

func (rt *mtlRuntime) msgIDU64With(c *objcCaller, obj, sel uintptr, a uint64) uintptr {
	return c.call3(rt.msgSend, obj, sel, uintptr(a))
}

func (rt *mtlRuntime) msgIDU64(obj, sel uintptr, a uint64) uintptr {
	c := acquireObjcCaller()
	r1 := c.call3(rt.msgSend, obj, sel, uintptr(a))
	releaseObjcCaller(c)
	return r1
}

func (rt *mtlRuntime) msgIDPtrWith(c *objcCaller, obj, sel, a uintptr) uintptr {
	return c.call3(rt.msgSend, obj, sel, a)
}

func (rt *mtlRuntime) msgIDPtr(obj, sel, a uintptr) uintptr {
	c := acquireObjcCaller()
	r1 := c.call3(rt.msgSend, obj, sel, a)
	releaseObjcCaller(c)
	return r1
}

func (rt *mtlRuntime) newBufferWithLength(dev uintptr, length, opts uint64) uintptr {
	c := acquireObjcCaller()
	r1 := c.call4(rt.msgSend, dev, rt.selNewBufferWithLengthOptions, uintptr(length), uintptr(opts))
	releaseObjcCaller(c)
	return r1
}

func (rt *mtlRuntime) bufferContents(buf uintptr) unsafe.Pointer {
	c := acquireObjcCaller()
	r1 := c.call2(rt.msgSend, buf, rt.selContents)
	releaseObjcCaller(c)
	return *(*unsafe.Pointer)(unsafe.Pointer(&r1))
}

func (rt *mtlRuntime) newTexture2DDescriptor(pixelFmt, w, h uint64) uintptr {
	r1, _, _ := purego.SyscallN(rt.msgSend, rt.clsMTLTextureDescriptor, rt.selTex2DDescWithFmtWHMip,
		uintptr(pixelFmt), uintptr(w), uintptr(h), 0)
	return r1
}

func (rt *mtlRuntime) newLibraryWithSource(dev, nsSrc uintptr, outErr *uintptr) uintptr {
	r1, _, _ := purego.SyscallN(rt.msgSend, dev, rt.selNewLibraryWithSourceOptErr, nsSrc, 0, uintptr(unsafe.Pointer(outErr)))
	return r1
}

func (rt *mtlRuntime) newRenderPipelineState(dev, rpd uintptr, outErr *uintptr) uintptr {
	r1, _, _ := purego.SyscallN(rt.msgSend, dev, rt.selNewRenderPipelineWithDescEr, rpd, uintptr(unsafe.Pointer(outErr)))
	return r1
}

func (rt *mtlRuntime) msgVoidWith(c *objcCaller, obj, sel uintptr) {
	c.call2(rt.msgSend, obj, sel)
}

func (rt *mtlRuntime) msgVoid(obj, sel uintptr) {
	c := acquireObjcCaller()
	c.call2(rt.msgSend, obj, sel)
	releaseObjcCaller(c)
}

func (rt *mtlRuntime) msgVoidBool(obj, sel uintptr, v bool) {
	var b uintptr
	if v {
		b = 1
	}
	c := acquireObjcCaller()
	c.call3(rt.msgSend, obj, sel, b)
	releaseObjcCaller(c)
}

func (rt *mtlRuntime) isMainThread() bool {
	return rt.pthreadMainNP != nil && rt.pthreadMainNP() != 0
}

func (rt *mtlRuntime) msgVoidU64With(c *objcCaller, obj, sel uintptr, a uint64) {
	c.call3(rt.msgSend, obj, sel, uintptr(a))
}

func (rt *mtlRuntime) msgVoidU64(obj, sel uintptr, a uint64) {
	c := acquireObjcCaller()
	c.call3(rt.msgSend, obj, sel, uintptr(a))
	releaseObjcCaller(c)
}

func (rt *mtlRuntime) enableBlending(colorAttachment uintptr) {
	c := acquireObjcCaller()
	c.call3(rt.msgSend, colorAttachment, rt.selSetBlendingEnabled, 1)
	releaseObjcCaller(c)
}

func (rt *mtlRuntime) msgVoidPtrWith(c *objcCaller, obj, sel, a uintptr) {
	c.call3(rt.msgSend, obj, sel, a)
}

func (rt *mtlRuntime) msgVoidPtr(obj, sel, a uintptr) {
	c := acquireObjcCaller()
	c.call3(rt.msgSend, obj, sel, a)
	releaseObjcCaller(c)
}

func (rt *mtlRuntime) msgVoidPtrU64With(c *objcCaller, obj, sel, a uintptr, b uint64) {
	if rt.traceMsgSend != nil {
		rt.traceMsgSend(sel)
	}
	c.call4(rt.msgSend, obj, sel, a, uintptr(b))
}

func (rt *mtlRuntime) msgVoidPtrU64U64With(c *objcCaller, obj, sel, a uintptr, b, cVal uint64) {
	if rt.traceMsgSend != nil {
		rt.traceMsgSend(sel)
	}
	c.call5(rt.msgSend, obj, sel, a, uintptr(b), uintptr(cVal))
}

// Darwin arm64 passes composite structs >16 bytes (MTLScissorRect, MTLRegion,
// MTLOrigin, MTLSize) indirectly via a pointer to a caller-owned copy. All
// scratch structs live on the C heap inside abiScratchBlock so only C-heap
// uintptr addresses cross purego.SyscallN.
func (rt *mtlRuntime) setScissorRectWith(c *objcCaller, enc uintptr, s *abiScratchBlock) {
	if rt.traceMsgSend != nil {
		rt.traceMsgSend(rt.selSetScissorRect)
	}
	c.call3(rt.msgSend, enc, rt.selSetScissorRect, s.addr+unsafe.Offsetof(s.ptr.scissor))
}

func (rt *mtlRuntime) replaceTextureRegion(tex uintptr, s *abiScratchBlock, bytes unsafe.Pointer, bpr uint64) {
	_, _, _ = purego.SyscallN(rt.msgSend, tex, rt.selReplaceRegionMipBytesBPR,
		s.addr+unsafe.Offsetof(s.ptr.region), 0, uintptr(bytes), uintptr(bpr))
}

func (rt *mtlRuntime) drawPrimitivesInstancedWith(c *objcCaller, enc uintptr, vStart, vCount, instCount, baseInst uint64) {
	c.call7(rt.msgSend, enc, rt.selDrawPrimitivesInstanced,
		uintptr(mtlPrimitiveTypeTriangle), uintptr(vStart), uintptr(vCount), uintptr(instCount), uintptr(baseInst))
}

func (rt *mtlRuntime) copyTextureToTextureWith(c *objcCaller, blit, src uintptr, s *abiScratchBlock, dst uintptr) {
	c.call11(rt.msgSend, blit, rt.selCopyFromTexToTex,
		src, 0, 0, s.addr+unsafe.Offsetof(s.ptr.srcOrig), s.addr+unsafe.Offsetof(s.ptr.srcSize),
		dst, 0, 0, s.addr+unsafe.Offsetof(s.ptr.dstOrig))
}

func (rt *mtlRuntime) copyTextureToBufferWith(c *objcCaller, blit, src uintptr, s *abiScratchBlock, dst uintptr, dOff, dBPR uint64) {
	c.call11(rt.msgSend, blit, rt.selCopyFromTexToBuf,
		src, 0, 0, s.addr+unsafe.Offsetof(s.ptr.srcOrig), s.addr+unsafe.Offsetof(s.ptr.srcSize),
		dst, uintptr(dOff), uintptr(dBPR), 0)
}

func (rt *mtlRuntime) msgU64(obj, sel uintptr) uint64 {
	c := acquireObjcCaller()
	r1 := c.call2(rt.msgSend, obj, sel)
	releaseObjcCaller(c)
	return uint64(r1)
}

func (rt *mtlRuntime) errorCode(nsErr uintptr) int64 {
	c := acquireObjcCaller()
	r1 := c.call2(rt.msgSend, nsErr, rt.selCode)
	releaseObjcCaller(c)
	return int64(r1)
}

// ObjC BOOL on darwin/arm64 is an 8-bit value returned in the low byte of x0.
func (rt *mtlRuntime) msgBool(obj, sel uintptr) bool {
	c := acquireObjcCaller()
	r1 := c.call2(rt.msgSend, obj, sel)
	releaseObjcCaller(c)
	return byte(r1) != 0
}

func (rt *mtlRuntime) msgBoolPtr(obj, sel, a uintptr) bool {
	c := acquireObjcCaller()
	r1 := c.call3(rt.msgSend, obj, sel, a)
	releaseObjcCaller(c)
	return byte(r1) != 0
}

func (rt *mtlRuntime) msgBoolU64(obj, sel uintptr, a uint64) bool {
	c := acquireObjcCaller()
	r1 := c.call3(rt.msgSend, obj, sel, uintptr(a))
	releaseObjcCaller(c)
	return byte(r1) != 0
}

func (rt *mtlRuntime) allocInit(cls uintptr) uintptr {
	c := acquireObjcCaller()
	r1 := c.call2(rt.msgSend, c.call2(rt.msgSend, cls, rt.selAlloc), rt.selInit)
	releaseObjcCaller(c)
	return r1
}

func (rt *mtlRuntime) retainWith(c *objcCaller, obj uintptr) uintptr {
	if obj == 0 {
		return 0
	}
	return c.call2(rt.msgSend, obj, rt.selRetain)
}

func (rt *mtlRuntime) retain(obj uintptr) uintptr {
	if obj == 0 {
		return 0
	}
	c := acquireObjcCaller()
	r1 := c.call2(rt.msgSend, obj, rt.selRetain)
	releaseObjcCaller(c)
	return r1
}

func (rt *mtlRuntime) releaseWith(c *objcCaller, obj uintptr) {
	if obj != 0 {
		if rt.traceMsgSend != nil {
			rt.traceMsgSend(rt.selRelease)
		}
		c.call2(rt.msgSend, obj, rt.selRelease)
	}
}

func (rt *mtlRuntime) release(obj uintptr) {
	if obj == 0 {
		return
	}
	if rt.traceMsgSend != nil {
		rt.traceMsgSend(rt.selRelease)
	}
	c := acquireObjcCaller()
	c.call2(rt.msgSend, obj, rt.selRelease)
	releaseObjcCaller(c)
}

func (rt *mtlRuntime) releaseBatch(objs []uintptr) {
	if len(objs) == 0 {
		return
	}
	c := acquireObjcCaller()
	for _, obj := range objs {
		if obj != 0 {
			if rt.traceMsgSend != nil {
				rt.traceMsgSend(rt.selRelease)
			}
			c.call2(rt.msgSend, obj, rt.selRelease)
		}
	}
	releaseObjcCaller(c)
}

func (rt *mtlRuntime) newNSString(s string) uintptr {
	alloc := rt.msgID(rt.clsNSString, rt.selAlloc)
	if len(s) == 0 {
		return rt.msgID(alloc, rt.selInit)
	}
	ns, _, _ := purego.SyscallN(rt.msgSend, alloc, rt.selInitWithBytesLenEnc,
		uintptr(unsafe.Pointer(unsafe.StringData(s))), uintptr(len(s)), uintptr(nsUTF8StringEncoding))
	runtime.KeepAlive(s)
	return ns
}

func (rt *mtlRuntime) nsStringToGo(ns uintptr) string {
	if ns == 0 {
		return ""
	}
	n, _, _ := purego.SyscallN(rt.msgSend, ns, rt.selLengthOfBytesUsingEnc, uintptr(nsUTF8StringEncoding))
	if n == 0 {
		return ""
	}
	buf := make([]byte, n+1)
	ok, _, _ := purego.SyscallN(rt.msgSend, ns, rt.selGetCStringMaxLenEnc,
		uintptr(unsafe.Pointer(unsafe.SliceData(buf))), n+1, uintptr(nsUTF8StringEncoding))
	runtime.KeepAlive(buf)
	if byte(ok) == 0 {
		return ""
	}
	return string(buf[:n])
}

func (rt *mtlRuntime) nsErrorString(nsErr uintptr) string {
	if nsErr == 0 {
		return ""
	}
	return rt.nsStringToGo(rt.msgID(nsErr, rt.selLocalizedDescription))
}

func initCompletionBlockTemplate(rt *mtlRuntime) error {
	const sig = "v16@?0@8\x00"
	sigPtr := rt.cMalloc(uintptr(len(sig)))
	descMem := rt.cMalloc(unsafe.Sizeof(completionBlockDescriptor{}))
	if sigPtr == nil || descMem == nil {
		return errors.New("gpu: allocate completion block metadata failed")
	}
	copy(unsafe.Slice((*byte)(sigPtr), len(sig)), sig)
	desc := (*completionBlockDescriptor)(descMem)
	*desc = completionBlockDescriptor{
		size:      unsafe.Sizeof(completionBlockLiteral{}),
		signature: uintptr(sigPtr),
		layout:    0,
	}
	rt.completionDescPtr = uintptr(descMem)
	rt.completionInvoke = purego.NewCallback(onCmdBufCompleted)
	rt.presentCompletionInvoke = purego.NewCallback(onPresentCmdBufCompleted)
	return nil
}

func (rt *mtlRuntime) attachBlockHandlerWith(c *objcCaller, cb uintptr, s *abiScratchBlock, invoke uintptr, devID, epoch, seq uint64) bool {
	if cb == 0 || s == nil || s.addr == 0 || invoke == 0 || rt.symBlockCopy == 0 || rt.symBlockRelease == 0 || rt.selAddCompletedHandler == 0 {
		return false
	}
	s.ptr.completionBlock = completionBlockLiteral{
		isa:        rt.blockStackISA,
		flags:      objcBlockHasSignature | objcBlockHasExtendedLayout,
		invoke:     invoke,
		descriptor: rt.completionDescPtr,
		devID:      devID,
		epoch:      epoch,
		seq:        seq,
	}
	copied := c.call1(rt.symBlockCopy, s.addr+unsafe.Offsetof(s.ptr.completionBlock))
	if copied == 0 {
		return false
	}
	c.call3(rt.msgSend, cb, rt.selAddCompletedHandler, copied)
	c.call1(rt.symBlockRelease, copied)
	return true
}

func (rt *mtlRuntime) attachCompletionHandlerWith(c *objcCaller, cb uintptr, s *abiScratchBlock, devID, epoch, seq uint64) bool {
	return rt.attachBlockHandlerWith(c, cb, s, rt.completionInvoke, devID, epoch, seq)
}

func (rt *mtlRuntime) attachPresentHandlerWith(c *objcCaller, cb uintptr, s *abiScratchBlock, devID, epoch, seq uint64) bool {
	return rt.attachBlockHandlerWith(c, cb, s, rt.presentCompletionInvoke, devID, epoch, seq)
}

func (rt *mtlRuntime) extractCmdBufferError(cb uintptr) (errCode int64, errDesc string) {
	pool := rt.pushAutoreleasePool()
	defer rt.popAutoreleasePool(pool)
	if nsErr := rt.msgID(cb, rt.selError); nsErr != 0 {
		errCode = rt.errorCode(nsErr)
		errDesc = rt.nsErrorString(nsErr)
	}
	return errCode, errDesc
}

func toMetalPixelFormat(f webgpu.TextureFormat) (mtlFmt, bpp uint64, ok bool) {
	switch f {
	case webgpu.TextureFormatR8Unorm:
		return mtlPixelFormatR8Unorm, 1, true
	case webgpu.TextureFormatRGBA8Unorm:
		return mtlPixelFormatRGBA8Unorm, 4, true
	case webgpu.TextureFormatBGRA8Unorm:
		return mtlPixelFormatBGRA8Unorm, 4, true
	case webgpu.TextureFormatRGBA16Float:
		return mtlPixelFormatRGBA16Float, 8, true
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
