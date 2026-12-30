package gpu

import (
	"image"
	"math"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

type zeroAllocRecordDevice struct {
	*webgputest.Device
	callCount uint64
}

func (d *zeroAllocRecordDevice) WriteBuffer(buffer webgpu.Buffer, offset uint64, data []byte) {
	d.callCount++
	if !d.DiscardCalls {
		d.Device.WriteBuffer(buffer, offset, data)
	}
}

func (d *zeroAllocRecordDevice) CreateCommandEncoder() webgpu.CommandEncoder {
	d.callCount++
	if d.DiscardCalls {
		return 1
	}
	return d.Device.CreateCommandEncoder()
}

func (d *zeroAllocRecordDevice) ReleaseCommandEncoder(encoder webgpu.CommandEncoder) {
	d.callCount++
	if !d.DiscardCalls {
		d.Device.ReleaseCommandEncoder(encoder)
	}
}

func (d *zeroAllocRecordDevice) BeginRenderPass(encoder webgpu.CommandEncoder, pass webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	d.callCount++
	if d.DiscardCalls {
		return 1
	}
	return d.Device.BeginRenderPass(encoder, pass)
}

func (d *zeroAllocRecordDevice) SetPipeline(pass webgpu.RenderPassEncoder, pipeline webgpu.RenderPipeline) {
	d.callCount++
	if !d.DiscardCalls {
		d.Device.SetPipeline(pass, pipeline)
	}
}

func (d *zeroAllocRecordDevice) SetBindGroup(pass webgpu.RenderPassEncoder, index uint32, group webgpu.BindGroup) {
	d.callCount++
	if !d.DiscardCalls {
		d.Device.SetBindGroup(pass, index, group)
	}
}

func (d *zeroAllocRecordDevice) SetVertexBuffer(pass webgpu.RenderPassEncoder, slot uint32, buffer webgpu.Buffer, offset, size uint64) {
	d.callCount++
	if !d.DiscardCalls {
		d.Device.SetVertexBuffer(pass, slot, buffer, offset, size)
	}
}

func (d *zeroAllocRecordDevice) SetScissorRect(pass webgpu.RenderPassEncoder, x, y, width, height uint32) {
	d.callCount++
	if !d.DiscardCalls {
		d.Device.SetScissorRect(pass, x, y, width, height)
	}
}

func (d *zeroAllocRecordDevice) Draw(pass webgpu.RenderPassEncoder, vertexCount, instanceCount, firstVertex, firstInstance uint32) {
	d.callCount++
	if !d.DiscardCalls {
		d.Device.Draw(pass, vertexCount, instanceCount, firstVertex, firstInstance)
	}
}

func (d *zeroAllocRecordDevice) EndRenderPass(pass webgpu.RenderPassEncoder) {
	d.callCount++
	if !d.DiscardCalls {
		d.Device.EndRenderPass(pass)
	}
}

func (d *zeroAllocRecordDevice) Finish(encoder webgpu.CommandEncoder) webgpu.CommandBuffer {
	d.callCount++
	if d.DiscardCalls {
		return 1
	}
	return d.Device.Finish(encoder)
}

func (d *zeroAllocRecordDevice) Submit(command webgpu.CommandBuffer) {
	d.callCount++
	if !d.DiscardCalls {
		d.Device.Submit(command)
	}
}

func (d *zeroAllocRecordDevice) ReleaseCommandBuffer(command webgpu.CommandBuffer) {
	d.callCount++
	if !d.DiscardCalls {
		d.Device.ReleaseCommandBuffer(command)
	}
}

func TestBatchSortedBufferShrink(t *testing.T) {
	const peak = 4 * minSortedInstances
	c := &Context{quadData: make([]quadInstance, peak+1)}
	b := &c.batch
	b.sortedQuadData = make([]quadInstance, 0, peak)
	c.quadData[0].rect[0] = 7
	compact := func(frames int, count uint32) {
		t.Helper()
		for range frames {
			b.resetRaw(1)
			b.orderedRuns = append(b.orderedRuns, instanceRun{end: count})
			b.drawBatches = append(b.drawBatches, drawBatch{kind: batchQuad, runEnd: 1})
			b.compact(c)
		}
	}
	original := &b.sortedQuadData[:1][0]
	compact(instanceShrinkFrames-1, peak/4)
	compact(1, peak/4+1)
	compact(instanceShrinkFrames-1, peak/4)
	if &b.sortedQuadData[0] != original {
		t.Fatal("short or interrupted window replaced sorted data")
	}
	compact(1, peak/4)
	if cap(b.sortedQuadData) != peak/2 || len(b.sortedQuadData) != peak/4 || b.sortedQuadData[0].rect[0] != 7 {
		t.Fatal("shrink did not keep the compacted instances")
	}

	// Zero-copy uploads count as no use of sorted storage.
	compact(instanceShrinkFrames+1, peak+1)
	if b.usedSorted[batchQuad] || cap(b.sortedQuadData) != minSortedInstances {
		t.Fatal("zero-copy frames did not age sorted storage")
	}
	for _, capacity := range []int{minSortedInstances, minSortedInstances + 1} {
		b.sortedQuadData = make([]quadInstance, 0, capacity)
		before := &b.sortedQuadData[:1][0]
		compact(instanceShrinkFrames, 1)
		if cap(b.sortedQuadData) != minSortedInstances || (&b.sortedQuadData[0] == before) != (capacity == minSortedInstances) {
			t.Fatalf("unexpected retention at capacity %d", capacity)
		}
	}
	compact(1, peak)
	if cap(b.sortedQuadData) < peak || len(b.sortedQuadData) != peak {
		t.Fatal("sorted storage could not grow again")
	}
}

func TestBatchSpatial16Vs18CellsLargeList(t *testing.T) {
	c, _ := recordingContext(t)

	// Target 256x256 -> cellSize = 16.
	// Quad at [18,18,60,60] expands to [17,17,79,79], covering cells [1..4]x[1..4] = 16 cells (normal buckets).
	var fit16 scene.Scene
	fit16.Reset(256, 256, black)
	fit16.AddQuad(scene.Quad{Bounds: scene.Rect{X: 18, Y: 18, W: 60, H: 60}, Fill: white})
	if err := c.prepare(&fit16, nil, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.batch.largeNodes) != 0 || len(c.batch.spatialPool) != 16 {
		t.Fatalf("16-cell item: largeNodes=%d spatialPool=%d, want 0 and 16", len(c.batch.largeNodes), len(c.batch.spatialPool))
	}

	// Quad at [18,18,44,92] expands to [17,17,63,111], covering cells [1..3]x[1..6] = 18 cells (>16 -> largeNodes).
	var over18 scene.Scene
	over18.Reset(256, 256, black)
	over18.AddQuad(scene.Quad{Bounds: scene.Rect{X: 18, Y: 18, W: 44, H: 92}, Fill: white})
	if err := c.prepare(&over18, nil, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.batch.largeNodes) != 1 || len(c.batch.spatialPool) != 0 {
		t.Fatalf("18-cell item: largeNodes=%d spatialPool=%d, want 1 and 0", len(c.batch.largeNodes), len(c.batch.spatialPool))
	}

	// Bidirectional lookup between normal cells and largeNodes:
	// large-before-small, small-before-large, and large-before-large,
	// with a non-contiguous quad order that triggers the compaction slow path.
	f := newFakeRaster()
	f.solid('A', 8, 8, 255)
	var bidir scene.Scene
	bidir.Reset(256, 256, black)
	bidir.AddQuad(scene.Quad{Bounds: scene.Rect{X: 18, Y: 18, W: 44, H: 92}, Fill: red})    // quad 0: large (18 cells), order 0
	bidir.AddGlyph(scene.Glyph{Key: key('A'), X: 24, Y: 36, Color: white})                  // glyph 0: small overlapping large -> order 1
	bidir.AddQuad(scene.Quad{Bounds: scene.Rect{X: 18, Y: 18, W: 44, H: 92}, Fill: green})  // quad 1: large overlapping glyph 0 (order 1) -> order 2
	bidir.AddQuad(scene.Quad{Bounds: scene.Rect{X: 200, Y: 200, W: 10, H: 10}, Fill: blue}) // quad 2: disjoint small -> order 0 (merges with quad 0)
	bidir.AddGlyph(scene.Glyph{Key: key('A'), X: 30, Y: 50, Color: white})                  // glyph 1: small overlapping quad 1 (order 2) -> order 3
	if err := c.prepare(&bidir, f, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.batch.drawBatches) != 4 {
		t.Fatalf("bidirectional drawBatches = %d, want 4: %+v", len(c.batch.drawBatches), c.batch.drawBatches)
	}
	if !c.batch.usedSorted[batchQuad] {
		t.Fatal("expected quad compaction when large/small interleaving splits quad runs")
	}
	if c.batch.sortedQuadData[0].fill != [4]float32{red.R, red.G, red.B, red.A} ||
		c.batch.sortedQuadData[1].fill != [4]float32{blue.R, blue.G, blue.B, blue.A} ||
		c.batch.sortedQuadData[2].fill != [4]float32{green.R, green.G, green.B, green.A} {
		t.Fatalf("unexpected sorted quad order: %+v", c.batch.sortedQuadData)
	}
}

func TestBatchCellCapacity64GlobalBarrier(t *testing.T) {
	c, _ := recordingContext(t)
	f := newFakeRaster()
	f.solid('A', 6, 6, 255)

	// Fill cell (0,0) to exactly 64 without triggering overflow.
	var atCap scene.Scene
	atCap.Reset(256, 256, black)
	for i := range maxSpatialPerCell {
		atCap.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 2, W: 6, H: 6}, Fill: scene.Color{R: float32(i+1) / 64, A: 1}})
	}
	atCap.AddGlyph(scene.Glyph{Key: key('A'), X: 130, Y: 140, Color: white})
	if err := c.prepare(&atCap, f, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if c.batch.spatialCellLens[0] != maxSpatialPerCell || len(c.batch.spatialPool) != maxSpatialPerCell+1 {
		t.Fatalf("atCap: cell[0]=%d pool=%d, want %d/%d", c.batch.spatialCellLens[0], len(c.batch.spatialPool), maxSpatialPerCell, maxSpatialPerCell+1)
	}
	if len(c.batch.drawBatches) != 2 {
		t.Fatalf("atCap drawBatches = %d, want 2", len(c.batch.drawBatches))
	}

	// Empty cell (0,0) before full cell (1,0):
	// Fill cell (1,0) to 64, add a disjoint item in cell (5,5), then insert a 65th item spanning
	// empty cell (0,0) -> full cell (1,0). Pre-insertion overflow check must trigger global epoch
	// barrier BEFORE writing to (0,0), leaving no partial node in (0,0) and resetting (5,5) to 0.
	var crossEmptyFirst scene.Scene
	crossEmptyFirst.Reset(256, 256, black)
	crossEmptyFirst.AddQuad(scene.Quad{Bounds: scene.Rect{X: 82, Y: 82, W: 6, H: 6}, Fill: blue}) // cell (5,5)
	for range maxSpatialPerCell {
		crossEmptyFirst.AddQuad(scene.Quad{Bounds: scene.Rect{X: 18, Y: 2, W: 6, H: 6}, Fill: white}) // cell (1,0) only
	}
	crossEmptyFirst.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 2, W: 20, H: 6}, Fill: green}) // spans empty (0,0) and full (1,0)
	if err := c.prepare(&crossEmptyFirst, f, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if c.batch.spatialCellLens[0] != 1 || c.batch.spatialCellLens[1] != 1 ||
		c.batch.spatialCellLens[5*spatialGridDim+5] != 0 || len(c.batch.spatialPool) != 2 {
		t.Fatalf("crossEmptyFirst after barrier: cell(0,0)=%d cell(1,0)=%d cell(5,5)=%d pool=%d, want 1/1/0/2",
			c.batch.spatialCellLens[0], c.batch.spatialCellLens[1], c.batch.spatialCellLens[5*spatialGridDim+5], len(c.batch.spatialPool))
	}

	// Double-overflow multi-wave check with distant glyphs separated by epoch barrier.
	var overCap scene.Scene
	overCap.Reset(256, 256, black)
	for i := range maxSpatialPerCell {
		overCap.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 2, W: 6, H: 6}, Fill: scene.Color{R: float32(i+1) / 64, A: 1}})
	}
	overCap.AddGlyph(scene.Glyph{Key: key('A'), X: 130, Y: 140, Color: white})
	overCap.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 2, W: 20, H: 6}, Fill: green})
	overCap.AddGlyph(scene.Glyph{Key: key('A'), X: 150, Y: 140, Color: white})
	for range maxSpatialPerCell {
		overCap.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 2, W: 6, H: 6}, Fill: red})
	}
	if err := c.prepare(&overCap, f, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if c.batch.spatialCellLens[0] != 1 || len(c.batch.spatialPool) != 1 {
		t.Fatalf("after second overflow: cell[0]=%d pool=%d, want 1/1", c.batch.spatialCellLens[0], len(c.batch.spatialPool))
	}
	glyphBatches := 0
	for _, db := range c.batch.drawBatches {
		if db.kind == batchGlyph {
			glyphBatches++
		}
	}
	if glyphBatches != 2 {
		t.Fatalf("glyphBatches = %d, want 2 separated by global epoch barrier", glyphBatches)
	}
}

func TestBatchLargeListCapacity32GlobalBarrier(t *testing.T) {
	c, _ := recordingContext(t)
	f := newFakeRaster()
	f.solid('A', 6, 6, 255)

	// 32 large (18-cell) items fit without resetting largeNodes.
	var atCap scene.Scene
	atCap.Reset(256, 256, black)
	for range maxLargeItems {
		atCap.AddQuad(scene.Quad{Bounds: scene.Rect{X: 18, Y: 18, W: 44, H: 92}, Fill: white})
	}
	atCap.AddGlyph(scene.Glyph{Key: key('A'), X: 210, Y: 200, Color: white})
	if err := c.prepare(&atCap, f, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.batch.largeNodes) != maxLargeItems {
		t.Fatalf("len(largeNodes) = %d, want %d", len(c.batch.largeNodes), maxLargeItems)
	}

	// 33rd large item triggers global epoch barrier, resetting largeNodes and spatialPool together.
	var overCap scene.Scene
	overCap.Reset(256, 256, black)
	overCap.AddGlyph(scene.Glyph{Key: key('A'), X: 194, Y: 200, Color: white})
	for range maxLargeItems {
		overCap.AddQuad(scene.Quad{Bounds: scene.Rect{X: 18, Y: 18, W: 44, H: 92}, Fill: white})
	}
	overCap.AddQuad(scene.Quad{Bounds: scene.Rect{X: 18, Y: 18, W: 44, H: 92}, Fill: red})
	overCap.AddGlyph(scene.Glyph{Key: key('A'), X: 210, Y: 200, Color: white})
	if err := c.prepare(&overCap, f, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.batch.largeNodes) != 1 || len(c.batch.spatialPool) != 1 {
		t.Fatalf("after 33rd large item: largeNodes=%d spatialPool=%d, want 1/1", len(c.batch.largeNodes), len(c.batch.spatialPool))
	}
	glyphBatches := 0
	for _, db := range c.batch.drawBatches {
		if db.kind == batchGlyph {
			glyphBatches++
		}
	}
	if glyphBatches != 2 {
		t.Fatalf("glyphBatches across large-list barrier = %d, want 2", glyphBatches)
	}
}

func TestBatchSegmentSort4096And4097(t *testing.T) {
	c, _ := recordingContext(t)
	buildGrid := func(count int) *scene.Scene {
		var sc scene.Scene
		sc.Reset(4096, 4096, black)
		for i := range count {
			col, row := float32((i%128)*32), float32(((i/128)%128)*32)
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: col + 4, Y: row + 4, W: 10, H: 10}, Fill: white})
		}
		return &sc
	}

	// 4096 items fit in one segment sort -> 1 batch.
	if err := c.prepare(buildGrid(maxBatchItemsPerPass), nil, 4096, 4096, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.batch.drawBatches) != 1 || c.batch.uploaded[batchQuad] != maxBatchItemsPerPass {
		t.Fatalf("4096 items: batches=%d uploaded=%d, want 1/%d", len(c.batch.drawBatches), c.batch.uploaded[batchQuad], maxBatchItemsPerPass)
	}

	// 4097 items flush at 4096 and start a second segment -> 2 batches, all 4097 uploaded.
	if err := c.prepare(buildGrid(maxBatchItemsPerPass+1), nil, 4096, 4096, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.batch.drawBatches) != 2 || c.batch.uploaded[batchQuad] != maxBatchItemsPerPass+1 {
		t.Fatalf("4097 items: batches=%d uploaded=%d, want 2/%d", len(c.batch.drawBatches), c.batch.uploaded[batchQuad], maxBatchItemsPerPass+1)
	}
	if c.batch.drawBatches[0].end-c.batch.drawBatches[0].start != maxBatchItemsPerPass ||
		c.batch.drawBatches[1].end-c.batch.drawBatches[1].start != 1 {
		t.Fatalf("4097 batch split = %+v", c.batch.drawBatches)
	}

	// 8193 items with 8193 distinct 1x1 scissor keys: verify per-segment key tables stay bounded <= 4096.
	var multiKey scene.Scene
	multiKey.Reset(4096, 4096, black)
	for i := range 2*maxBatchItemsPerPass + 1 {
		sx, sy := float32(i%4096), float32(i/4096)
		multiKey.PushClip(scene.Rect{X: sx, Y: sy, W: 1, H: 1})
		multiKey.AddQuad(scene.Quad{Bounds: scene.Rect{X: sx - 1, Y: sy - 1, W: 4, H: 4}, Fill: white})
		multiKey.PopClip()
	}
	if err := c.prepare(&multiKey, nil, 4096, 4096, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.batch.keys) > maxBatchItemsPerPass || len(c.batch.scissorTable) > maxBatchItemsPerPass+1 {
		t.Fatalf("segment tables grew unbounded: keys=%d scissors=%d", len(c.batch.keys), len(c.batch.scissorTable))
	}
	if c.batch.uploaded[batchQuad] != 2*maxBatchItemsPerPass+1 || len(c.batch.drawBatches) != 2*maxBatchItemsPerPass+1 {
		t.Fatalf("8193 distinct-key items: batches=%d uploaded=%d", len(c.batch.drawBatches), c.batch.uploaded[batchQuad])
	}

	// Segment boundary followed immediately by a conservative barrier item at index 4096.
	scBarrier := buildGrid(maxBatchItemsPerPass)
	scBarrier.AddQuad(scene.Quad{Bounds: scene.Rect{X: -1e10, Y: -1e10, W: 2e10, H: 2e10}, Fill: red})
	if err := c.prepare(scBarrier, nil, 4096, 4096, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.batch.drawBatches) != 2 || c.batch.uploaded[batchQuad] != maxBatchItemsPerPass+1 {
		t.Fatalf("4096 + barrier: batches=%d uploaded=%d, want 2/%d", len(c.batch.drawBatches), c.batch.uploaded[batchQuad], maxBatchItemsPerPass+1)
	}
}

func TestBatchNumericSafetyAndScissorNormalization(t *testing.T) {
	// 1. clampBoxToPixels aligns with ADR-107 §5.2.2: expand by slack, clamp in float64,
	// then floor/ceil outward (preserving sub-pixel boxes inside the target), and never overflow int32.
	if box, inside, ok := clampBoxToPixels([4]float64{-1e10, -1e10, 1e10, 1e10}, 0, [4]uint32{0, 0, 200, 150}, 200, 150); !ok || inside || box != [4]int32{0, 0, 200, 150} {
		t.Fatalf("extreme clamp = %v inside=%v ok=%v, want [0 0 200 150]/false/true", box, inside, ok)
	}
	if box, inside, ok := clampBoxToPixels([4]float64{10.1, 10.1, 10.2, 10.2}, 0, [4]uint32{0, 0, 200, 150}, 200, 150); !ok || !inside || box != [4]int32{10, 10, 11, 11} {
		t.Fatalf("sub-pixel clamp = %v inside=%v ok=%v, want [10 10 11 11]/true/true", box, inside, ok)
	}
	if _, _, ok := clampBoxToPixels([4]float64{-20, 10, -5, 20}, 0, [4]uint32{0, 0, 200, 150}, 200, 150); ok {
		t.Fatal("off-target box should be culled")
	}

	// 2. NaN primitives are dropped, +/-1e10 & perspective layers trigger conservative barriers,
	// and all primitive kinds hit compaction slow path cleanly.
	c, d := recordingContext(t)
	s := recordingSurface(t, c, 256, 256)
	f := newFakeRaster()
	f.solid('A', 6, 6, 255)
	imgA := solidImage(4, 4, rgba(red))
	maskA := coverageMask(4, 4)
	nan := float32(math.NaN())

	var sc scene.Scene
	sc.Reset(256, 256, black)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: nan, Y: 10, W: 10, H: 10}, Fill: white})
	sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 10, Y: nan, W: 10, H: 10}, Blur: 4, Color: black})
	sc.AddGlyph(scene.Glyph{Key: key('A'), X: nan, Y: 20, Color: white})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: nan, Y: 10, W: 10, H: 10}, Src: imgA, Key: 1, Opacity: 1})
	sc.AddMask(scene.Mask{X: nan, Y: 10, Src: maskA, Key: 2, Color: white})
	sc.AddGradMask(scene.GradMask{X: nan, Y: 10, Src: maskA, Key: 2, Opacity: 1, C0: white, C1: red})

	sc.PushClip(scene.Rect{X: 10, Y: 10, W: 230, H: 230})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: -1e10, Y: -1e10, W: 2e10, H: 2e10}, Fill: red})
	sc.PopClip()

	emitRow := func(y float32) {
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: y, W: 12, H: 12}, Fill: white})
		sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 34, Y: y, W: 12, H: 12}, Blur: 2, Color: black})
		sc.AddGlyph(scene.Glyph{Key: key('A'), X: 64, Y: y + 10, Color: white})
		sc.AddMask(scene.Mask{X: 84, Y: y, Src: maskA, Key: 2, Color: white})
		sc.AddGradMask(scene.GradMask{X: 158, Y: y, Src: maskA, Key: 2, T0: 0, GX: 0.25, Opacity: 1, C0: white, C1: red})
		sc.AddImage(scene.Image{Bounds: scene.Rect{X: 104, Y: y, W: 12, H: 12}, Src: imgA, Key: 1, Opacity: 1})
		sc.PushLayer(plainLayer(scene.Rect{X: 130, Y: y, W: 16, H: 16}, 0.8))
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 132, Y: y + 2, W: 8, H: 8}, Fill: green})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 136, Y: y + 4, W: 8, H: 8}, Fill: blue})
		sc.PopLayer()
	}

	emitRow(10)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 8, Y: 50, W: 150, H: 30}, Fill: black})
	emitRow(54)
	emitRow(100)

	const dPersp = 400.0
	sRot, cRot := math.Sincos(25 * math.Pi / 180)
	lt := scene.NewLayerTransform([16]float64{
		cRot, 0, sRot, 0,
		0, 1, 0, 0,
		-sRot, 0, cRot, 0,
		sRot / dPersp, 0, -cRot / dPersp, 1,
	}, true)
	sc.PushTransformedLayer(scene.Layer{Bounds: scene.Rect{X: 180, Y: 10, W: 32, H: 32}, Opacity: 0.9, Scale: 1, Origin: scene.Point{X: 196, Y: 26}}, lt)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 182, Y: 12, W: 16, H: 16}, Fill: white})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 184, Y: 14, W: 16, H: 16}, Fill: red})
	sc.PopLayer()

	d.Calls = nil
	if err := s.Render(&sc, f); err != nil {
		t.Fatal(err)
	}
	if len(d.Violations) > 0 {
		t.Fatalf("strict violations: %v", d.Violations)
	}
	for k := range batchKindCount {
		if !c.batch.usedSorted[k] {
			t.Errorf("kind %d did not exercise compaction slow path", k)
		}
	}

	// Zero-copy fast path: pure ordered quads without culling or reordering.
	var zc scene.Scene
	zc.Reset(128, 128, black)
	zc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 10, W: 16, H: 16}, Fill: white})
	zc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 40, Y: 10, W: 16, H: 16}, Fill: red})
	if err := c.prepare(&zc, nil, 128, 128, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if c.batch.usedSorted[batchQuad] {
		t.Fatal("ordered unculled quads unexpectedly used slow compaction copy")
	}

	// Precheck failure after batching must not issue WriteBuffer and must flush queued texture writes.
	limit := maxInstanceBufferSize
	maxInstanceBufferSize = 4096
	t.Cleanup(func() { maxInstanceBufferSize = limit })
	var over scene.Scene
	over.Reset(256, 256, black)
	over.AddImage(scene.Image{Bounds: scene.Rect{W: 16, H: 16}, Src: imgA, Key: 99, Opacity: 1})
	for i := range 60 {
		over.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(i%10) * 20, Y: float32(i/10) * 20, W: 12, H: 12}, Fill: white})
	}
	d.Calls = nil
	flushes := c.Stats().WriteFlushes
	if err := c.prepare(&over, nil, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err == nil || !strings.Contains(err.Error(), "buffer limit") {
		t.Fatalf("over-limit prepare = %v, want buffer limit error", err)
	}
	for _, call := range d.Calls {
		if call.Method == "WriteBuffer" {
			t.Fatal("WriteBuffer called despite precheck failure")
		}
	}
	if c.Stats().WriteFlushes != flushes+1 {
		t.Fatalf("WriteFlushes = %d, want %d", c.Stats().WriteFlushes, flushes+1)
	}
}

func TestBatchLargeOriginLayerNotCulledByClipFor(t *testing.T) {
	c, _ := recordingContext(t)
	var sc scene.Scene
	sc.Reset(64, 32, black)
	sc.PushRoundedClip(scene.Rect{X: 0, Y: 0, W: 60, H: 32}, scene.UniformRadii(4))
	lt := scene.NewLayerTransform([16]float64{
		1, 0, 0, 21,
		0, 1, 0, 0,
		0, 0, 1, 0,
		0, 0, 0, 1,
	}, false)
	sc.PushTransformedLayer(scene.Layer{
		Bounds:  scene.Rect{X: 3, Y: 8, W: 12, H: 16},
		Opacity: 1,
		Scale:   1,
		Origin:  scene.Point{X: 33554456, Y: 16},
	}, lt)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 3, Y: 8, W: 12, H: 16}, Fill: red})
	sc.PopLayer()
	sc.PopClip()

	if err := c.prepare(&sc, nil, 23, 32, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.layerData) != 1 || c.batch.uploaded[batchLayer] != 1 {
		t.Fatalf("large-origin layer culled: layerData=%d uploaded=%d, want 1/1", len(c.layerData), c.batch.uploaded[batchLayer])
	}
	if c.layerData[0].params[3] < 0 {
		t.Fatalf("large-origin layer lost clip mask chain: clipIndex=%v", c.layerData[0].params[3])
	}
}

func TestBatchBarrierAndLinearExtraSlackNotCulledByClipFor(t *testing.T) {
	c, _ := recordingContext(t)
	f := newFakeRaster()
	f.solid('A', 6, 8, 255)
	img := solidImage(8, 8, rgba(red))
	mask := coverageMask(6, 6)

	// 1. P1-A regression: 64x32 scene with rounded clip {0,0,60,32} r=4 and
	// large-width Quad{X:24, W:1<<30} rendered to 23x32. !boxCoordsSafe must mark
	// barrier BEFORE clipForBatch so tightened physScissor (23) does not cull it.
	var p1a scene.Scene
	p1a.Reset(64, 32, black)
	p1a.PushRoundedClip(scene.Rect{X: 0, Y: 0, W: 60, H: 32}, scene.UniformRadii(4))
	p1a.AddQuad(scene.Quad{Bounds: scene.Rect{X: 24, Y: 0, W: 1 << 30, H: 32}, Fill: red})
	p1a.PopClip()
	if err := c.prepare(&p1a, nil, 23, 32, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.quadData) != 1 || c.batch.uploaded[batchQuad] != 1 {
		t.Fatalf("P1-A large quad culled: quadData=%d uploaded=%d, want 1/1", len(c.quadData), c.batch.uploaded[batchQuad])
	}
	if c.quadData[0].params[1] < 0 {
		t.Fatalf("P1-A large quad lost clip mask chain: clipIndex=%v", c.quadData[0].params[1])
	}

	// 2. All 6 non-layer primitive kinds hit clipForBatch barrier branch cleanly,
	// exercising both masked (repeat lastKeep cache hit) and unmasked (t.clip.n == 0) paths,
	// plus empty scissor culling under barrier.
	var barriers scene.Scene
	barriers.Reset(1<<21, 32, black)
	barriers.PushRoundedClip(scene.Rect{X: 0, Y: 0, W: 1<<21 - 4, H: 32}, scene.UniformRadii(4))
	barriers.AddQuad(scene.Quad{Bounds: scene.Rect{X: 24, Y: 0, W: 1 << 30, H: 32}, Fill: red})
	barriers.AddQuad(scene.Quad{Bounds: scene.Rect{X: 26, Y: 0, W: 1 << 30, H: 32}, Fill: blue})
	barriers.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 24, Y: 4, W: 16, H: 16}, Blur: 1 << 24, Color: black})
	barriers.AddImage(scene.Image{Bounds: scene.Rect{X: 24, Y: 0, W: 1 << 30, H: 16}, Src: img, Key: 1, Opacity: 1})
	barriers.AddMask(scene.Mask{X: 1<<20 + 16, Y: 4, Src: mask, Key: 2, Color: white})
	barriers.AddGradMask(scene.GradMask{X: 1<<20 + 24, Y: 4, Src: mask, Key: 2, T0: 0, GX: 0.25, Opacity: 1, C0: white, C1: red})
	barriers.AddGlyph(scene.Glyph{Key: key('A'), X: 1 << 24, Y: 16, Color: white})
	barriers.PushClip(scene.Rect{X: 100, Y: 0, W: 10, H: 10}) // empty physical scissor on 23x32
	barriers.AddQuad(scene.Quad{Bounds: scene.Rect{X: 24, Y: 0, W: 1 << 30, H: 32}, Fill: green})
	barriers.PopClip()
	barriers.PopClip()
	// Also unmasked barrier (t.clip.n == 0) under non-empty physScissor.
	barriers.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 1 << 30, H: 32}, Fill: white})
	if err := c.prepare(&barriers, f, 23, 32, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.quadData) != 3 || len(c.shadowData) != 1 || len(c.imageData) != 1 || len(c.maskData) != 1 || len(c.gradMaskData) != 1 || len(c.glyphData) != 1 {
		t.Fatalf("unexpected barrier retention counts: q=%d s=%d i=%d m=%d gm=%d g=%d",
			len(c.quadData), len(c.shadowData), len(c.imageData), len(c.maskData), len(c.gradMaskData), len(c.glyphData))
	}

	// 3. P1-B regression: linear layer with !barrier and high extraSlack near cs.scissor.x1.
	// Scene is recorded at 640x4400 so unpadded [528..1028] intersects {0,0,600,4400},
	// then rendered to 31x4400 where padded b.x0 (~30.62 > 30.5 + 1/64) would be culled
	// by clipFor without extraSlack in clipForBatch.
	const a = 250.0 + 44.0/65536.0
	const bCoef = -(250.0 + 1.0/65536.0)
	var p1b scene.Scene
	p1b.Reset(640, 4420, black)
	p1b.PushRoundedClip(scene.Rect{X: 25, Y: 4389, W: 600, H: 20}, scene.UniformRadii(12))
	lt := scene.NewLayerTransform([16]float64{
		a, bCoef, 0, 0,
		0, 1, 0, 0,
		0, 0, 1, 0,
		0, 0, 0, 1,
	}, false)
	p1b.PushTransformedLayer(scene.Layer{
		Bounds:  scene.Rect{X: 12639, Y: 4391, W: 1, H: 1},
		Opacity: 1,
		Scale:   1,
		Origin:  scene.Point{X: 8278 + 1.0/1024.0, Y: 0},
	}, lt)
	p1b.AddQuad(scene.Quad{Bounds: scene.Rect{X: 12639, Y: 4391, W: 1, H: 1}, Fill: red})
	p1b.PopLayer()
	p1b.PopClip()
	if err := c.prepare(&p1b, nil, 31, 4420, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.layerData) != 1 || c.batch.uploaded[batchLayer] != 1 {
		t.Fatalf("P1-B linear extraSlack layer culled: layerData=%d uploaded=%d, want 1/1", len(c.layerData), c.batch.uploaded[batchLayer])
	}
	if c.layerData[0].params[3] < 0 {
		t.Fatalf("P1-B layer lost clip mask chain: clipIndex=%v", c.layerData[0].params[3])
	}
	foundLayerItem := false
	for _, it := range c.batch.rawItems {
		if it.kind == batchLayer {
			foundLayerItem = true
			if it.barrier || it.extraSlack <= 1.0 {
				t.Fatalf("P1-B layer batchItem = %+v, want barrier=false and extraSlack>1.0", it)
			}
		}
	}
	if !foundLayerItem {
		t.Fatal("P1-B layer batchItem missing")
	}
}

func TestBatchEncodeZeroWritesAndZeroResourceCreationsAfterAcquire(t *testing.T) {
	c, d := recordingContext(t)
	s := recordingSurface(t, c, 256, 256)
	f := newFakeRaster()
	f.solid('A', 6, 8, 255)
	img := solidImage(8, 8, rgba(red))
	mask := coverageMask(6, 6)

	var sc scene.Scene
	sc.Reset(256, 256, black)
	sc.PushRoundedClip(scene.Rect{X: 8, Y: 8, W: 240, H: 240}, scene.UniformRadii(8))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 16, Y: 16, W: 32, H: 32}, Fill: white})
	sc.AddGlyph(scene.Glyph{Key: key('A'), X: 64, Y: 36, Color: white})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 90, Y: 16, W: 16, H: 16}, Src: img, Key: 1, Opacity: 1})
	sc.AddMask(scene.Mask{X: 120, Y: 16, Src: mask, Key: 2, Color: blue})
	sc.AddGradMask(scene.GradMask{X: 140, Y: 16, Src: mask, Key: 2, T0: 0, GX: 0.25, Opacity: 1, C0: white, C1: blue})
	sc.PushLayer(plainLayer(scene.Rect{X: 16, Y: 64, W: 80, H: 64}, 0.8))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 68, W: 30, H: 30}, Fill: green})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 54, Y: 68, W: 16, H: 16}, Key: 1, Opacity: 1})
	sc.PopLayer()
	sc.PopClip()

	for _, batchOff := range []bool{false, true} {
		prevBatch := disableBatching
		disableBatching = batchOff
		func() {
			defer func() { disableBatching = prevBatch }()
			for frameIdx := range 2 {
				d.Calls = nil
				if err := s.Render(&sc, f); err != nil {
					t.Fatal(err)
				}
				seenAcquire := false
				for _, call := range d.Calls {
					if call.Method == "CurrentTexture" {
						seenAcquire = true
						continue
					}
					if !seenAcquire {
						continue
					}
					switch call.Method {
					case "WriteBuffer", "WriteTexture", "CreateTexture", "CreateBuffer", "CreateBindGroup", "CreateBindGroupLayout", "CreatePipelineLayout", "CreateRenderPipeline", "CreateSampler", "CreateShaderModule":
						t.Fatalf("disableBatching=%v frame %d issued %s after CurrentTexture", batchOff, frameIdx, call.Method)
					}
				}
				if !seenAcquire {
					t.Fatalf("disableBatching=%v frame %d never acquired CurrentTexture", batchOff, frameIdx)
				}
			}
		}()
	}
}

func TestBatchGlyphScissorFilterAvoidsFalseDependency(t *testing.T) {
	c, _ := recordingContext(t)
	f := newFakeRaster()
	f.solid('A', 8, 8, 255)

	// 1. Two glyphs straddling opposite sides outside [0,32) in one CmdGlyphs span
	// must be filtered out before segBox merging (0 instances uploaded, 0 draws).
	var offscreen scene.Scene
	offscreen.Reset(256, 256, black)
	offscreen.PushClip(scene.Rect{X: 0, Y: 0, W: 32, H: 32})
	offscreen.AddGlyph(scene.Glyph{Key: key('A'), X: -64, Y: 16, Color: white})
	offscreen.AddGlyph(scene.Glyph{Key: key('A'), X: 64, Y: 16, Color: white})
	offscreen.PopClip()
	if err := c.prepare(&offscreen, f, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.glyphData) != 0 || c.batch.uploaded[batchGlyph] != 0 || len(c.batch.drawBatches) != 0 {
		t.Fatalf("offscreen glyphs were not filtered: glyphData=%d uploaded=%d batches=%d",
			len(c.glyphData), c.batch.uploaded[batchGlyph], len(c.batch.drawBatches))
	}

	// 2. Mixed with one visible glyph at x=20 inside [0,32), the offscreen -64 glyph must not
	// expand segBox over the disjoint quad at x=2, so the quads stay merged in one draw batch.
	var mixed scene.Scene
	mixed.Reset(256, 256, black)
	mixed.PushClip(scene.Rect{X: 0, Y: 0, W: 32, H: 32})
	mixed.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 4, W: 8, H: 8}, Fill: red})
	mixed.AddGlyph(scene.Glyph{Key: key('A'), X: -64, Y: 16, Color: white})
	mixed.AddGlyph(scene.Glyph{Key: key('A'), X: 20, Y: 16, Color: white})
	mixed.AddGlyph(scene.Glyph{Key: key('A'), X: 64, Y: 16, Color: white})
	mixed.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 18, W: 8, H: 8}, Fill: blue})
	mixed.PopClip()
	if err := c.prepare(&mixed, f, 256, 256, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	if len(c.glyphData) != 1 || c.batch.uploaded[batchGlyph] != 1 {
		t.Fatalf("expected only 1 surviving glyph, got glyphData=%d uploaded=%d", len(c.glyphData), c.batch.uploaded[batchGlyph])
	}
	if len(c.batch.drawBatches) != 2 {
		t.Fatalf("drawBatches = %d, want 2 (merged quads + 1 glyph)", len(c.batch.drawBatches))
	}
}

func buildMotionLikeScene(withLayers bool) (*scene.Scene, *fakeRaster) {
	f := newFakeRaster()
	for r := rune('0'); r <= '9'; r++ {
		f.solid(uint32(r), 7, 10, 255)
	}
	var sc scene.Scene
	sc.Reset(1280, 800, black)
	for i, r := range "Motion" {
		f.solid(uint32(r), 8, 12, 255)
		sc.AddGlyph(scene.Glyph{Key: key(uint32(r)), X: float32(16 + i*9), Y: 28, Color: white})
	}
	for i := range 48 {
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(120 + i*6), Y: 16, W: 4, H: 20}, Fill: blue})
	}
	for i := range 200 {
		col, row := i%20, i/20
		x, y := float32(16+col*60), float32(56+row*44)
		layered := withLayers && i < 30
		if layered {
			sc.PushLayer(scene.Layer{
				Bounds:  scene.Rect{X: x, Y: y, W: 56, H: 40},
				Opacity: 0.9, Scale: 0.75,
				Origin: scene.Point{X: x + 28, Y: y + 20},
			})
		}
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: y, W: 56, H: 40}, Radii: scene.UniformRadii(6), Fill: scene.Color{R: 0.3, G: 0.6, B: 0.9, A: 1}})
		sc.AddGlyph(scene.Glyph{Key: key(uint32('0' + i%10)), X: x + 20, Y: y + 25, Color: black})
		sc.AddGlyph(scene.Glyph{Key: key(uint32('0' + (i/10)%10)), X: x + 28, Y: y + 25, Color: black})
		if layered {
			sc.PopLayer()
		}
	}
	return &sc, f
}

func TestBatchMotionGridAndMultilineTextMetrics(t *testing.T) {
	measure := func(sc *scene.Scene, f *fakeRaster, unbatched bool) (draws uint64, calls int) {
		disableBatching = unbatched
		defer func() { disableBatching = false }()
		c, d := recordingContext(t)
		s := recordingSurface(t, c, sc.Width, sc.Height)
		if err := s.Render(sc, f); err != nil {
			t.Fatal(err)
		}
		d.Calls = nil
		before := c.Stats()
		if err := s.Render(sc, f); err != nil {
			t.Fatal(err)
		}
		return c.Stats().Draws - before.Draws, len(d.Calls)
	}

	scFlat, fFlat := buildMotionLikeScene(false)
	flatUnbatchedDraws, flatUnbatchedCalls := measure(scFlat, fFlat, true)
	flatBatchedDraws, flatBatchedCalls := measure(scFlat, fFlat, false)
	t.Logf("motion-like flat (200 tiles): Draws %d -> %d, calls %d -> %d",
		flatUnbatchedDraws, flatBatchedDraws, flatUnbatchedCalls, flatBatchedCalls)
	// Pre-acquire Fault+DeviceLost recheck adds 2 device queries per frame (30 -> 32).
	if flatBatchedDraws > 4 || flatBatchedCalls > 32 {
		t.Fatalf("flat 200-tile batching too weak: draws=%d calls=%d", flatBatchedDraws, flatBatchedCalls)
	}

	scLayered, fLayered := buildMotionLikeScene(true)
	layUnbatchedDraws, layUnbatchedCalls := measure(scLayered, fLayered, true)
	layBatchedDraws, layBatchedCalls := measure(scLayered, fLayered, false)
	t.Logf("motion-like layered (200 tiles + 30 scale layers): Draws %d -> %d, calls %d -> %d",
		layUnbatchedDraws, layBatchedDraws, layUnbatchedCalls, layBatchedCalls)
	if layBatchedDraws >= 40 || layBatchedCalls >= 250 {
		t.Fatalf("layered 200-tile batching too weak: draws=%d calls=%d", layBatchedDraws, layBatchedCalls)
	}

	fText := newFakeRaster()
	fText.solid('M', 8, 12, 255)
	var ml scene.Scene
	ml.Reset(400, 400, black)
	ml.AddQuad(scene.Quad{Bounds: scene.Rect{X: 180, Y: 180, W: 24, H: 24}, Fill: red})
	ml.AddGlyph(scene.Glyph{Key: key('M'), X: 10, Y: 20, Color: white})
	ml.AddGlyph(scene.Glyph{Key: key('M'), X: 360, Y: 360, Color: white})
	ml.AddQuad(scene.Quad{Bounds: scene.Rect{X: 220, Y: 220, W: 24, H: 24}, Fill: green})
	mlUnbatchedDraws, _ := measure(&ml, fText, true)
	mlBatchedDraws, _ := measure(&ml, fText, false)
	t.Logf("multiline dispersed CmdGlyphs (2 corners + 2 middle quads): Draws %d -> %d (conservative overlap preserves correctness)",
		mlUnbatchedDraws, mlBatchedDraws)
	if mlBatchedDraws > mlUnbatchedDraws {
		t.Fatalf("multiline draws regressed: %d > %d", mlBatchedDraws, mlUnbatchedDraws)
	}
}

func TestBatchPrepareZeroAllocsSteadyState(t *testing.T) {
	base := webgputest.New()
	base.Strict = true
	base.DiscardCalls = true
	d := &zeroAllocRecordDevice{Device: base}
	c, err := NewContext(d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Close()
		if len(base.Violations) > 0 {
			t.Errorf("device violations: %v", base.Violations)
		}
	})

	view := webgpu.TextureView(1)
	assertZeroFullFrame := func(name string, sc *scene.Scene, r scene.GlyphRasterizer) {
		t.Helper()
		for range 4 {
			if err := c.prepare(sc, r, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
				t.Fatal(err)
			}
			enc := c.draw.CreateCommandEncoder()
			if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, sc.Width, sc.Height, sc); err != nil {
				t.Fatal(err)
			}
			if err := c.submit(enc); err != nil {
				t.Fatal(err)
			}
			c.draw.ReleaseCommandEncoder(enc)
		}
		if allocs := testing.AllocsPerRun(50, func() {
			if err := c.prepare(sc, r, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
				t.Fatal(err)
			}
			enc := c.draw.CreateCommandEncoder()
			if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, sc.Width, sc.Height, sc); err != nil {
				t.Fatal(err)
			}
			if err := c.submit(enc); err != nil {
				t.Fatal(err)
			}
			c.draw.ReleaseCommandEncoder(enc)
		}); allocs != 0 {
			t.Fatalf("steady-state full frame (%s) allocs = %v, want 0", name, allocs)
		}
	}

	scLayered, fLayered := buildMotionLikeScene(true)
	assertZeroFullFrame("compaction+layers", scLayered, fLayered)

	var scFlat scene.Scene
	scFlat.Reset(400, 400, black)
	for i := range 40 {
		scFlat.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(i%8) * 40, Y: float32(i/8) * 40, W: 20, H: 20}, Fill: white})
	}
	assertZeroFullFrame("zero-copy", &scFlat, nil)

	img := solidImage(4, 4, rgba(red))
	mask := image.NewAlpha(image.Rect(0, 0, 4, 4))
	mask.Pix[0] = 255
	var mixed scene.Scene
	mixed.Reset(256, 256, black)
	mixed.AddImage(scene.Image{Bounds: scene.Rect{X: 10, Y: 10, W: 16, H: 16}, Src: img, Key: 1, Opacity: 1})
	mixed.AddMask(scene.Mask{X: 40, Y: 10, Src: mask, Key: 2, Color: white})
	mixed.AddGradMask(scene.GradMask{X: 100, Y: 10, Src: mask, Key: 2, T0: 0, GX: 0.25, Opacity: 1, C0: white, C1: red})
	mixed.AddQuad(scene.Quad{Bounds: scene.Rect{X: 70, Y: 10, W: 16, H: 16}, Fill: white})
	assertZeroFullFrame("mixed-materials", &mixed, nil)
}
