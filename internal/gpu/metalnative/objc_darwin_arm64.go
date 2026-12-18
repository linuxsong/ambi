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
	mtlOrigin struct{ X, Y, Z uint64 }
	mtlSize   struct{ Width, Height, Depth uint64 }
	mtlRegion struct {
		Origin mtlOrigin
		Size   mtlSize
	}
	mtlScissorRect struct{ X, Y, Width, Height uint64 }
	mtlClearColor  struct{ Red, Green, Blue, Alpha float64 }
)

type mtlRuntime struct {
	selRegisterName         func(name string) uintptr
	objcGetClass            func(name string) uintptr
	objcAutoreleasePoolPush func() uintptr
	objcAutoreleasePoolPop  func(pool uintptr)
	mtlCopyAllDevices       func() uintptr
	blockCopy               func(unsafe.Pointer) uintptr
	blockRelease            func(uintptr)
	cMalloc                 func(uintptr) unsafe.Pointer
	blockStackISA           uintptr
	completionInvoke        uintptr
	completionDescPtr       uintptr

	// Typed zero-boxing objc_msgSend wrappers. Composite arguments >16 bytes
	// (mtlOrigin, mtlSize, mtlRegion, mtlScissorRect) are passed by read-only
	// pointer per the Darwin arm64 ABI to avoid stack-bundling misalignment.
	msgID                func(obj, sel uintptr) uintptr
	msgIDU64             func(obj, sel uintptr, a uint64) uintptr
	msgIDPtr             func(obj, sel uintptr, a uintptr) uintptr
	msgIDPtrOutErr       func(obj, sel uintptr, a uintptr, outErr *uintptr) uintptr
	msgID2PtrOutErr      func(obj, sel uintptr, a, b uintptr, outErr *uintptr) uintptr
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

	clsNSString, clsMTLTextureDescriptor, clsMTLSamplerDescriptor          uintptr
	clsMTLVertexDescriptor, clsMTLRenderPipelineDesc, clsMTLRenderPassDesc uintptr

	selAlloc, selInit, selRetain, selRelease, selRespondsToSelector          uintptr
	selCount, selObjectAtIndex, selObjectAtSubscript                         uintptr
	selInitWithBytesLenEnc, selLengthOfBytesUsingEnc, selGetCStringMaxLenEnc uintptr
	selLocalizedDescription, selCode                                         uintptr

	selName, selHasUnifiedMemory, selIsHeadless, selSupportsFamily, selMaxBufferLength uintptr
	selNewCommandQueue, selNewBufferWithLengthOptions, selNewTextureWithDescriptor     uintptr
	selNewSamplerStateWithDesc, selNewLibraryWithSourceOptErr, selNewFunctionWithName  uintptr
	selNewRenderPipelineWithDescEr                                                     uintptr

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

	selRenderPassDescriptor, selSetTexture, selSetLoadAction, selSetStoreAction, selSetClearColor uintptr

	selSetRenderPipelineState, selSetScissorRect                                         uintptr
	selSetVertexBufferOffAt, selSetFragmentBufferOffAt                                   uintptr
	selSetVertexTextureAt, selSetFragmentTextureAt                                       uintptr
	selSetVertexSamplerAt, selSetFragmentSamplerAt                                       uintptr
	selDrawPrimitivesInstanced, selCopyFromTexToTex, selCopyFromTexToBuf, selEndEncoding uintptr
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
	libSystem, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", flags)
	if err != nil {
		mtlErr = fmt.Errorf("gpu: load libSystem: %w", err)
		return
	}
	msgSendSym, err := purego.Dlsym(libObjc, "objc_msgSend")
	if err != nil {
		mtlErr = fmt.Errorf("gpu: lookup objc_msgSend: %w", err)
		return
	}

	for _, s := range []struct {
		lib uintptr
		fn  any
		nm  string
	}{
		{libObjc, &mtlRT.selRegisterName, "sel_registerName"},
		{libObjc, &mtlRT.objcGetClass, "objc_getClass"},
		{libObjc, &mtlRT.objcAutoreleasePoolPush, "objc_autoreleasePoolPush"},
		{libObjc, &mtlRT.objcAutoreleasePoolPop, "objc_autoreleasePoolPop"},
		{libSystem, &mtlRT.blockCopy, "_Block_copy"},
		{libSystem, &mtlRT.blockRelease, "_Block_release"},
		{libSystem, &mtlRT.cMalloc, "malloc"},
		{libMetal, &mtlRT.mtlCopyAllDevices, "MTLCopyAllDevices"},
	} {
		addr, derr := purego.Dlsym(s.lib, s.nm)
		if derr != nil {
			mtlErr = fmt.Errorf("gpu: lookup %s: %w", s.nm, derr)
			return
		}
		purego.RegisterFunc(s.fn, addr)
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

	for _, fn := range []any{
		&mtlRT.msgID, &mtlRT.msgIDU64, &mtlRT.msgIDPtr, &mtlRT.msgIDPtrOutErr, &mtlRT.msgID2PtrOutErr,
		&mtlRT.msgID2U64, &mtlRT.msgIDBytesLenEnc, &mtlRT.msgIDTexDesc2D,
		&mtlRT.msgVoid, &mtlRT.msgVoidU64, &mtlRT.msgVoidBool, &mtlRT.msgVoidPtr,
		&mtlRT.msgVoidPtrU64, &mtlRT.msgVoidPtrU64U64, &mtlRT.msgVoidClearColor,
		&mtlRT.msgVoidScissor, &mtlRT.msgVoidReplaceRegion, &mtlRT.msgVoidDrawInstanced,
		&mtlRT.msgVoidCopyTexToTex, &mtlRT.msgVoidCopyTexToBuf,
		&mtlRT.msgU64, &mtlRT.msgU64U64, &mtlRT.msgI64,
		&mtlRT.msgBool, &mtlRT.msgBoolPtr, &mtlRT.msgBoolU64, &mtlRT.msgBoolBytesLenEnc,
		&mtlRT.msgPtr,
	} {
		purego.RegisterFunc(fn, msgSendSym)
	}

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
		*s.dst = mtlRT.selRegisterName(s.nm)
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

func (rt *mtlRuntime) allocInit(cls uintptr) uintptr {
	return rt.msgID(rt.msgID(cls, rt.selAlloc), rt.selInit)
}

func (rt *mtlRuntime) retain(obj uintptr) uintptr {
	if obj == 0 {
		return 0
	}
	return rt.msgID(obj, rt.selRetain)
}

func (rt *mtlRuntime) release(obj uintptr) {
	if obj != 0 {
		rt.msgVoid(obj, rt.selRelease)
	}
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
	ok := rt.msgBoolBytesLenEnc(ns, rt.selGetCStringMaxLenEnc, unsafe.Pointer(unsafe.SliceData(buf)), n+1, nsUTF8StringEncoding)
	runtime.KeepAlive(buf)
	if !ok {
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
	return nil
}

func (rt *mtlRuntime) attachCompletionHandler(cb uintptr, devID, epoch, seq uint64) bool {
	if cb == 0 || rt.blockCopy == nil || rt.selAddCompletedHandler == 0 {
		return false
	}
	lit := completionBlockLiteral{
		isa:        rt.blockStackISA,
		flags:      objcBlockHasSignature | objcBlockHasExtendedLayout,
		invoke:     rt.completionInvoke,
		descriptor: rt.completionDescPtr,
		devID:      devID,
		epoch:      epoch,
		seq:        seq,
	}
	copied := rt.blockCopy(unsafe.Pointer(&lit))
	runtime.KeepAlive(&lit)
	if copied == 0 {
		return false
	}
	rt.msgVoidPtr(cb, rt.selAddCompletedHandler, copied)
	rt.blockRelease(copied)
	return true
}

func (rt *mtlRuntime) extractCmdBufferError(cb uintptr) (errCode int64, errDesc string) {
	rt.withAutoreleasePool(func() {
		if nsErr := rt.msgID(cb, rt.selError); nsErr != 0 {
			errCode = rt.msgI64(nsErr, rt.selCode)
			errDesc = rt.nsErrorString(nsErr)
		}
	})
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
