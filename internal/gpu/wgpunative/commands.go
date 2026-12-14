//go:build !wasm && !android && !ios

package wgpunative

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func (d *Device) WriteBuffer(buffer webgpu.Buffer, offset uint64, data []byte) {
	d.fn.queueWriteBuffer(d.queue, uintptr(buffer), offset, unsafe.Pointer(unsafe.SliceData(data)), uintptr(len(data)))
	runtime.KeepAlive(data)
}

func nativeCopy(c webgpu.TextureCopy) texelCopyTextureInfo {
	return texelCopyTextureInfo{texture: uintptr(c.Texture), origin: origin3D{c.Origin.X, c.Origin.Y, c.Origin.Z}, aspect: textureAspectAll}
}

func nativeLayout(l webgpu.TextureDataLayout) texelCopyBufferLayout {
	return texelCopyBufferLayout{offset: l.Offset, bytesPerRow: l.BytesPerRow, rowsPerImage: l.RowsPerImage}
}

func (d *Device) WriteTexture(destination webgpu.TextureCopy, data []byte, layout webgpu.TextureDataLayout, size webgpu.Extent3D) {
	target, rows, extent := nativeCopy(destination), nativeLayout(layout), nativeExtent(size)
	d.fn.queueWriteTexture(d.queue, &target, unsafe.Pointer(unsafe.SliceData(data)), uintptr(len(data)), &rows, &extent)
	runtime.KeepAlive(data)
}

func (d *Device) Submit(command webgpu.CommandBuffer) {
	if command == 0 {
		d.fn.queueSubmit(d.queue, 0, nil)
		return
	}
	d.command = uintptr(command)
	d.fn.queueSubmit(d.queue, 1, &d.command)
}

func (d *Device) CreateCommandEncoder() webgpu.CommandEncoder {
	return webgpu.CommandEncoder(d.fn.deviceCreateEncoder(d.device, nil))
}

func (d *Device) CopyTextureToTexture(encoder webgpu.CommandEncoder, source, destination webgpu.TextureCopy, size webgpu.Extent3D) {
	from, to, extent := nativeCopy(source), nativeCopy(destination), nativeExtent(size)
	d.fn.encoderCopyTexToTex(uintptr(encoder), &from, &to, &extent)
}

func (d *Device) CopyTextureToBuffer(encoder webgpu.CommandEncoder, source webgpu.TextureCopy, destination webgpu.BufferCopy, size webgpu.Extent3D) {
	from, extent := nativeCopy(source), nativeExtent(size)
	to := texelCopyBufferInfo{buffer: uintptr(destination.Buffer), layout: nativeLayout(destination.Layout)}
	d.fn.encoderCopyTexToBuffer(uintptr(encoder), &from, &to, &extent)
}

var loadOperations = [...]uint32{webgpu.LoadOperationClear: loadOpClear}
var storeOperations = [...]uint32{webgpu.StoreOperationStore: storeOpStore}

func (d *Device) BeginRenderPass(encoder webgpu.CommandEncoder, pass webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	a := pass.ColorAttachment
	d.attachment = renderPassColorAttachment{view: uintptr(a.View), depthSlice: depthSliceUndefined,
		loadOp: loadOperations[a.LoadOperation], storeOp: storeOperations[a.StoreOperation], clearValue: wgpuColor{a.ClearValue.Red, a.ClearValue.Green, a.ClearValue.Blue, a.ClearValue.Alpha}}
	d.pass = renderPassDescriptor{label: goString(pass.Label), colorAttachmentCount: 1, colorAttachments: &d.attachment}
	handle := d.fn.encoderBeginRenderPass(uintptr(encoder), &d.pass)
	d.pass.label = stringView{}
	return webgpu.RenderPassEncoder(handle)
}

func (d *Device) Finish(encoder webgpu.CommandEncoder) webgpu.CommandBuffer {
	return webgpu.CommandBuffer(d.fn.encoderFinish(uintptr(encoder), nil))
}

func (d *Device) SetPipeline(pass webgpu.RenderPassEncoder, pipeline webgpu.RenderPipeline) {
	d.fn.passSetPipeline(uintptr(pass), uintptr(pipeline))
}

func (d *Device) SetBindGroup(pass webgpu.RenderPassEncoder, index uint32, group webgpu.BindGroup) {
	d.fn.passSetBindGroup(uintptr(pass), index, uintptr(group), 0, nil)
}

func (d *Device) SetVertexBuffer(pass webgpu.RenderPassEncoder, slot uint32, buffer webgpu.Buffer, offset, size uint64) {
	if size == webgpu.WholeSize {
		size = wholeSize
	}
	d.fn.passSetVertexBuffer(uintptr(pass), slot, uintptr(buffer), offset, size)
}

func (d *Device) SetScissorRect(pass webgpu.RenderPassEncoder, x, y, width, height uint32) {
	d.fn.passSetScissorRect(uintptr(pass), x, y, width, height)
}

func (d *Device) Draw(pass webgpu.RenderPassEncoder, vertexCount, instanceCount, firstVertex, firstInstance uint32) {
	d.fn.passDraw(uintptr(pass), vertexCount, instanceCount, firstVertex, firstInstance)
}

func (d *Device) EndRenderPass(pass webgpu.RenderPassEncoder) {
	d.fn.passEnd(uintptr(pass))
	d.fn.passRelease(uintptr(pass))
}

// mappedRead holds the caller's native reference if done releases the buffer.
// Nested synchronous callbacks unwind in last-in, first-out order.
type mappedRead struct {
	buffer   webgpu.Buffer
	released bool
	previous *mappedRead
}

func (d *Device) ReleaseBuffer(buffer webgpu.Buffer) {
	for read := d.reading; read != nil; read = read.previous {
		if read.buffer == buffer {
			read.released = true
			return
		}
	}
	d.fn.bufferRelease(uintptr(buffer))
}

func (d *Device) readbackError(err error) error {
	if fault := d.Fault(); fault != nil {
		return fmt.Errorf("%v: %w", err, fault)
	}
	return webgpu.WrapStage(webgpu.StageDevice, err)
}

func (d *Device) MapRead(buffer webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	if d.closing {
		done(nil, errors.New("gpu: closed"))
		return
	}
	r := await(func(token uintptr) {
		d.fn.bufferMapAsync(uintptr(buffer), mapModeRead, uintptr(offset), uintptr(size), callbackInfo{mode: callbackModeAllowProcessEvents, callback: callbacks.bufferMap, userdata1: token})
	}, func() { d.WaitIdle(); d.fn.instanceProcessEvents(d.instance) }, 100)
	if !r.done || r.status != requestStatusSuccess {
		done(nil, d.readbackError(fmt.Errorf("gpu: readback map status %d: %s", r.status, r.msg)))
		return
	}
	read := mappedRead{buffer: buffer, previous: d.reading}
	d.reading = &read
	defer func() {
		d.fn.bufferUnmap(uintptr(buffer))
		d.reading = read.previous
		if read.released {
			d.fn.bufferRelease(uintptr(buffer))
		}
		if d.closing && d.reading == nil {
			d.Close()
		}
	}()
	if err := d.Fault(); err != nil {
		done(nil, err)
		return
	}
	data := d.fn.bufferGetConstMapped(uintptr(buffer), uintptr(offset), uintptr(size))
	if data == nil {
		done(nil, d.readbackError(errors.New("gpu: readback mapping returned nil")))
		return
	}
	done(unsafe.Slice((*byte)(data), size), nil)
}
