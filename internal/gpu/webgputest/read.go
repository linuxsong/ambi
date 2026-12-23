package webgputest

import (
	"errors"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

type pendingRead struct {
	resource     *resource
	offset, size uint64
	done         func([]byte, error)
}

// SetReadData copies bytes to serve at offset zero in future maps of buffer.
// Unspecified bytes read as zero.
func (d *Device) SetReadData(buffer webgpu.Buffer, data []byte) {
	if r := d.require(uint64(buffer), "Buffer"); r != nil {
		r.readData = slices.Clone(data)
	}
}

func (d *Device) MapRead(buffer webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	d.record("MapRead", uint64(buffer), offset, size)
	r := d.require(uint64(buffer), "Buffer")
	if r == nil {
		done(nil, d.fault)
		return
	}
	if d.Strict {
		var msg string
		switch {
		case r.bufferUsage&webgpu.BufferUsageMapRead == 0:
			msg = "MapRead buffer lacks BufferUsageMapRead"
		case r.mapped:
			msg = "MapRead buffer is already mapped"
		case offset%8 != 0:
			msg = "MapRead offset must be a multiple of 8"
		case size%4 != 0:
			msg = "MapRead size must be a multiple of 4"
		case offset > r.size || size > r.size-offset:
			msg = "MapRead range exceeds buffer size"
		}
		if msg != "" {
			d.violation("%s (buffer %d, offset %d, size %d, bufSize %d)", msg, buffer, offset, size, r.size)
			done(nil, d.Violations[len(d.Violations)-1])
			return
		}
	} else if r.mapped || offset > r.size || size > r.size-offset {
		done(nil, errors.New("webgputest: invalid map range or already mapped"))
		return
	}
	r.mapped = true
	read := pendingRead{r, offset, size, done}
	if d.DeferredReads && !d.closing && !d.lost && d.fault == nil {
		d.pending = append(d.pending, read)
		return
	}
	d.complete(read)
}

func (d *Device) complete(read pendingRead) {
	defer func() { read.resource.mapped = false }()
	switch {
	case d.closing:
		read.done(nil, errors.New("webgputest: closed during map"))
	case d.fault != nil:
		read.done(nil, d.fault)
	default:
		data := make([]byte, read.size)
		if read.offset < uint64(len(read.resource.readData)) {
			copy(data, read.resource.readData[read.offset:])
		}
		read.done(data, nil)
	}
}

// Flush completes pending reads in request order, including after external
// release of the buffer. Remove each request before calling user code so a
// reentrant loss, close or flush cannot deliver it twice.
func (d *Device) Flush() {
	for len(d.pending) > 0 {
		read := d.pending[0]
		d.pending[0] = pendingRead{}
		d.pending = d.pending[1:]
		d.complete(read)
	}
}
