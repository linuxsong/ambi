package netimage

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	"golang.org/x/image/webp"
)

const (
	maxEncodedBytes       = 32 << 20 // 32 MiB
	initialReadCap        = 512 << 10
	readChunkSize         = 32 << 10
	maxEmptyReads         = 100
	sniffHeaderBytes      = 21
	maxImageDimension     = 8192
	maxImagePixels        = 32_000_000
	maxDecodeWorksetBytes = 256 << 20 // 256 MiB
	pngDecodeFixedMargin  = 128 << 10 // 128 KiB (covers Go 1.27 zlib/flate 84,240 B ceiling)
	goPageSize            = 8192
	tiffMaxChunkSize      = 10 << 20
)

// TIFF tag and constant definitions matching golang.org/x/image@v0.48.0/tiff.
const (
	tiffTagImageWidth                = 256
	tiffTagImageLength               = 257
	tiffTagBitsPerSample             = 258
	tiffTagCompression               = 259
	tiffTagPhotometricInterpretation = 262
	tiffTagRowsPerStrip              = 278
	tiffTagTileWidth                 = 322
	tiffTagTileLength                = 323
	tiffTagExtraSamples              = 338
	tiffTagSampleFormat              = 339

	tiffCompNone       = 1
	tiffCompG3         = 3
	tiffCompG4         = 4
	tiffCompLZW        = 5
	tiffCompDeflate    = 8
	tiffCompPackBits   = 32773
	tiffCompDeflateOld = 32946

	tiffPhotoWhiteIsZero = 0
	tiffPhotoBlackIsZero = 1
	tiffPhotoRGB         = 2
	tiffPhotoPaletted    = 3
)

var tiffTypeSizes = [...]uint32{0, 1, 1, 2, 4, 8}

func sniffSupportedImageFormat(hdr []byte) (string, bool) {
	if len(hdr) >= 8 && string(hdr[:8]) == "\x89PNG\r\n\x1a\n" {
		return "png", true
	}
	if len(hdr) >= 3 && hdr[0] == 0xff && hdr[1] == 0xd8 && hdr[2] == 0xff {
		return "jpeg", true
	}
	if len(hdr) >= 6 && (string(hdr[:6]) == "GIF87a" || string(hdr[:6]) == "GIF89a") {
		return "gif", true
	}
	if len(hdr) >= 2 && hdr[0] == 'B' && hdr[1] == 'M' {
		return "bmp", true
	}
	if len(hdr) >= 4 && (string(hdr[:4]) == "II\x2a\x00" || string(hdr[:4]) == "MM\x00\x2a") {
		return "tiff", true
	}
	return sniffStaticWebP(hdr)
}

func sniffStaticWebP(hdr []byte) (string, bool) {
	if len(hdr) < 16 || string(hdr[:4]) != "RIFF" || string(hdr[8:12]) != "WEBP" {
		return "", false
	}
	switch string(hdr[12:16]) {
	case "VP8 ", "VP8L":
		return "webp", true
	case "VP8X":
		if len(hdr) < sniffHeaderBytes {
			return "", false
		}
		if hdr[20]&0x02 != 0 {
			return "", false
		}
		return "webp", true
	default:
		return "", false
	}
}

func readBoundedImageStream(ctx context.Context, r io.Reader, contentLength int64) ([]byte, error) {
	if contentLength > maxEncodedBytes {
		return nil, ErrImageTooLarge
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prefix, eof, err := readSniffPrefix(ctx, r)
	if err != nil {
		return nil, err
	}
	if _, ok := sniffSupportedImageFormat(prefix); !ok {
		return nil, image.ErrFormat
	}
	if eof {
		out := make([]byte, len(prefix))
		copy(out, prefix)
		return out, nil
	}

	buf := allocInitialReadBuf(prefix, contentLength)
	buf, eof, err = readUpToLimit(ctx, r, buf)
	if err != nil {
		return nil, err
	}
	if eof {
		return buf, nil
	}
	if err := probeExceedsLimit(ctx, r); err != nil {
		return nil, err
	}
	return buf, nil
}

func readSniffPrefix(ctx context.Context, r io.Reader) ([]byte, bool, error) {
	var sniff [sniffHeaderBytes]byte
	filled := 0
	emptyReads := 0
	for filled < sniffHeaderBytes {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		n, err := r.Read(sniff[filled:])
		if n > 0 {
			filled += n
			emptyReads = 0
		}
		if err == io.EOF {
			return sniff[:filled], true, nil
		}
		if err != nil {
			return nil, false, err
		}
		if n == 0 {
			emptyReads++
			if emptyReads >= maxEmptyReads {
				return nil, false, io.ErrNoProgress
			}
		}
	}
	return sniff[:filled], false, nil
}

func allocInitialReadBuf(prefix []byte, contentLength int64) []byte {
	initCap := readChunkSize
	if contentLength > 0 {
		initCap = min(int(contentLength), initialReadCap)
	}
	if initCap < len(prefix) {
		initCap = len(prefix)
	}
	buf := make([]byte, len(prefix), initCap)
	copy(buf, prefix)
	return buf
}

func readUpToLimit(ctx context.Context, r io.Reader, buf []byte) ([]byte, bool, error) {
	emptyReads := 0
	for len(buf) < maxEncodedBytes {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if len(buf) == cap(buf) {
			nextCap := min(maxEncodedBytes, max(cap(buf)*2, len(buf)+readChunkSize))
			grown := make([]byte, len(buf), nextCap)
			copy(grown, buf)
			buf = grown
		}
		end := min(cap(buf), len(buf)+readChunkSize)
		n, err := r.Read(buf[len(buf):end])
		if n > 0 {
			buf = buf[:len(buf)+n]
			emptyReads = 0
		}
		if err == io.EOF {
			return buf, true, nil
		}
		if err != nil {
			return nil, false, err
		}
		if n == 0 {
			emptyReads++
			if emptyReads >= maxEmptyReads {
				return nil, false, io.ErrNoProgress
			}
		}
	}
	return buf, false, nil
}

func probeExceedsLimit(ctx context.Context, r io.Reader) error {
	var probe [1]byte
	emptyReads := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := r.Read(probe[:])
		if n > 0 {
			return ErrImageTooLarge
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		emptyReads++
		if emptyReads >= maxEmptyReads {
			return io.ErrNoProgress
		}
	}
}

// decodeReader wraps encoded bytes with context cancellation checks while
// implementing io.Reader, io.ByteReader, and io.ReaderAt so x/image/tiff reads
// directly in place without copying the full encoded buffer.
type decodeReader struct {
	ctx       context.Context
	data      []byte
	off       int64
	byteReads uint32
}

var (
	_ io.Reader     = (*decodeReader)(nil)
	_ io.ByteReader = (*decodeReader)(nil)
	_ io.ReaderAt   = (*decodeReader)(nil)
)

func newDecodeReader(ctx context.Context, data []byte) *decodeReader {
	if ctx == nil {
		ctx = context.Background()
	}
	return &decodeReader{ctx: ctx, data: data}
}

func (r *decodeReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.off >= int64(len(r.data)) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.off:])
	r.off += int64(n)
	return n, nil
}

func (r *decodeReader) ReadByte() (byte, error) {
	if r.byteReads&4095 == 0 {
		if err := r.ctx.Err(); err != nil {
			return 0, err
		}
	}
	r.byteReads++
	if r.off >= int64(len(r.data)) {
		return 0, io.EOF
	}
	b := r.data[r.off]
	r.off++
	return b, nil
}

func (r *decodeReader) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if off < 0 {
		return 0, errors.New("netimage: negative offset")
	}
	if off >= int64(len(r.data)) {
		if len(p) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	n := copy(p, r.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func safeAdd64(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}

func safeMul64(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > math.MaxInt64/b {
		return 0, false
	}
	return a * b, true
}

func safeAlignPage64(n int64) (int64, bool) {
	if n <= 0 {
		return 0, true
	}
	if n > math.MaxInt64-(goPageSize-1) {
		return 0, false
	}
	return (n + (goPageSize - 1)) &^ (goPageSize - 1), true
}

func checkImageDimensions(w, h int) error {
	if w <= 0 || h <= 0 {
		return image.ErrFormat
	}
	if w > maxImageDimension || h > maxImageDimension {
		return ErrImageTooLarge
	}
	if int64(w)*int64(h) > maxImagePixels {
		return ErrImageTooLarge
	}
	return nil
}

// pngGray16HasValidTRNS scans PNG chunks between IHDR and IDAT/IEND for a
// valid 2-byte tRNS chunk on 16-bit grayscale PNGs. Invalid tRNS lengths or
// truncated inputs return false so png.Decode reports its native error before
// pixel allocation.
func pngGray16HasValidTRNS(data []byte) bool {
	const ihdrEnd = 33
	if len(data) < ihdrEnd {
		return false
	}
	off := ihdrEnd
	for off+8 <= len(data) {
		chunkLen := int64(binary.BigEndian.Uint32(data[off : off+4]))
		chunkType := string(data[off+4 : off+8])
		if chunkType == "IDAT" || chunkType == "IEND" {
			return false
		}
		nextOff := int64(off) + 8 + chunkLen + 4
		if nextOff < int64(off) || nextOff > int64(len(data)) {
			return false
		}
		if chunkType == "tRNS" {
			return chunkLen == 2
		}
		off = int(nextOff)
	}
	return false
}

type tiffBudgetInfo struct {
	width            int
	height           int
	bpp              uint
	compression      uint
	photometric      uint
	srcBPP           int64
	directRGBA       bool
	blockWidth       int
	blockHeight      int
	blocksAcross     int
	blocksDown       int
	blockMaxDataSize int64
}

func parseTIFFFirstIFDBudgetInfo(data []byte) (tiffBudgetInfo, error) {
	bo, ifdOffset, err := parseTIFFHeader(data)
	if err != nil {
		return tiffBudgetInfo{}, err
	}
	tags, err := parseTIFFIFDTags(data, bo, ifdOffset)
	if err != nil {
		return tiffBudgetInfo{}, err
	}
	return buildTIFFBudgetInfo(tags)
}

func parseTIFFHeader(data []byte) (binary.ByteOrder, int64, error) {
	if len(data) < 8 {
		return nil, 0, tiff.FormatError("malformed header")
	}
	var bo binary.ByteOrder
	switch string(data[:4]) {
	case "II\x2a\x00":
		bo = binary.LittleEndian
	case "MM\x00\x2a":
		bo = binary.BigEndian
	default:
		return nil, 0, tiff.FormatError("malformed header")
	}
	ifdOffset := int64(bo.Uint32(data[4:8]))
	if ifdOffset < 8 || ifdOffset+2 > int64(len(data)) {
		return nil, 0, tiff.FormatError("IFD offset out of range")
	}
	return bo, ifdOffset, nil
}

type tiffTagMap map[int][]uint

func (m tiffTagMap) first(tag int) uint {
	vals := m[tag]
	if len(vals) == 0 {
		return 0
	}
	return vals[0]
}

func parseTIFFIFDTags(data []byte, bo binary.ByteOrder, ifdOffset int64) (tiffTagMap, error) {
	numItems := int(bo.Uint16(data[ifdOffset : ifdOffset+2]))
	entriesStart := ifdOffset + 2
	entriesEnd := entriesStart + int64(numItems)*12
	if entriesEnd > int64(len(data)) {
		return nil, tiff.FormatError("truncated IFD")
	}
	tags := make(tiffTagMap, 12)
	prevTag := -1
	for i := range numItems {
		off := int(entriesStart) + i*12
		entry := data[off : off+12]
		tag := int(bo.Uint16(entry[0:2]))
		if tag <= prevTag {
			return nil, tiff.FormatError("tags are not sorted in ascending order")
		}
		prevTag = tag
		if !isTrackedTIFFTag(tag) {
			continue
		}
		vals, err := readTIFFEntryUints(data, bo, entry)
		if err != nil {
			return nil, err
		}
		if tag == tiffTagSampleFormat {
			if err := validateTIFFSampleFormat(vals); err != nil {
				return nil, err
			}
			continue
		}
		tags[tag] = vals
	}
	return tags, nil
}

func isTrackedTIFFTag(tag int) bool {
	switch tag {
	case tiffTagImageWidth,
		tiffTagImageLength,
		tiffTagBitsPerSample,
		tiffTagCompression,
		tiffTagPhotometricInterpretation,
		tiffTagRowsPerStrip,
		tiffTagTileWidth,
		tiffTagTileLength,
		tiffTagExtraSamples,
		tiffTagSampleFormat:
		return true
	default:
		return false
	}
}

func validateTIFFSampleFormat(vals []uint) error {
	for _, v := range vals {
		if v != 1 {
			return tiff.UnsupportedError("sample format")
		}
	}
	return nil
}

func readTIFFEntryUints(data []byte, bo binary.ByteOrder, entry []byte) ([]uint, error) {
	const maxSmallCount = 16
	dt := int(bo.Uint16(entry[2:4]))
	if dt <= 0 || dt >= len(tiffTypeSizes) {
		return nil, tiff.UnsupportedError("IFD entry datatype")
	}
	count := bo.Uint32(entry[4:8])
	elemSize := tiffTypeSizes[dt]
	if count > math.MaxInt32/elemSize {
		return nil, tiff.FormatError("IFD data too large")
	}
	truncCount := min(int(count), maxSmallCount)
	dataLen := uint64(elemSize) * uint64(count)
	var raw []byte
	if dataLen > 4 {
		valOff := int64(bo.Uint32(entry[8:12]))
		need := int64(elemSize) * int64(truncCount)
		if valOff < 0 || valOff+need > int64(len(data)) {
			return nil, tiff.FormatError("IFD value out of range")
		}
		raw = data[valOff : valOff+need]
	} else {
		raw = entry[8 : 8+int(elemSize)*truncCount]
	}
	return decodeTIFFUints(bo, dt, raw, truncCount)
}

func decodeTIFFUints(bo binary.ByteOrder, dt int, raw []byte, count int) ([]uint, error) {
	out := make([]uint, count)
	switch dt {
	case 1: // dtByte
		for i := range out {
			out[i] = uint(raw[i])
		}
	case 3: // dtShort
		for i := range out {
			out[i] = uint(bo.Uint16(raw[2*i : 2*i+2]))
		}
	case 4: // dtLong
		for i := range out {
			out[i] = uint(bo.Uint32(raw[4*i : 4*i+4]))
		}
	default:
		return nil, tiff.UnsupportedError("data type")
	}
	return out, nil
}

func buildTIFFBudgetInfo(tags tiffTagMap) (tiffBudgetInfo, error) {
	wVal := tags.first(tiffTagImageWidth)
	hVal := tags.first(tiffTagImageLength)
	if wVal == 0 || hVal == 0 {
		return tiffBudgetInfo{}, tiff.FormatError("zero-size image")
	}
	if wVal > math.MaxInt || hVal > math.MaxInt {
		return tiffBudgetInfo{}, tiff.FormatError("IFD value too large")
	}
	w, h := int(wVal), int(hVal)

	comp := tags.first(tiffTagCompression)
	if !isSupportedTIFFCompression(comp) {
		return tiffBudgetInfo{}, tiff.UnsupportedError(fmt.Sprintf("compression value %d", comp))
	}

	bpsSlice := tags[tiffTagBitsPerSample]
	if len(bpsSlice) == 0 {
		bpsSlice = []uint{1}
	}
	bpp := bpsSlice[0]
	if bpp == 0 {
		return tiffBudgetInfo{}, tiff.FormatError("BitsPerSample must not be 0")
	}
	if bpp != 1 && bpp != 8 && bpp != 16 {
		return tiffBudgetInfo{}, tiff.UnsupportedError(fmt.Sprintf("BitsPerSample of %v", bpp))
	}

	photo := tags.first(tiffTagPhotometricInterpretation)
	srcBPP, directRGBA, err := classifyTIFFColorModel(photo, bpp, bpsSlice, tags.first(tiffTagExtraSamples))
	if err != nil {
		return tiffBudgetInfo{}, err
	}

	if err := checkImageDimensions(w, h); err != nil {
		return tiffBudgetInfo{}, err
	}

	info := tiffBudgetInfo{
		width:       w,
		height:      h,
		bpp:         bpp,
		compression: comp,
		photometric: photo,
		srcBPP:      srcBPP,
		directRGBA:  directRGBA,
	}
	if err := populateTIFFBlockGeometry(&info, tags); err != nil {
		return tiffBudgetInfo{}, err
	}
	return info, nil
}

func isSupportedTIFFCompression(comp uint) bool {
	switch comp {
	case 0, tiffCompNone, tiffCompG3, tiffCompG4, tiffCompLZW, tiffCompDeflate, tiffCompPackBits, tiffCompDeflateOld:
		return true
	default:
		return false
	}
}

func classifyTIFFColorModel(photo, bpp uint, bpsSlice []uint, extraSamples uint) (srcBPP int64, directRGBA bool, err error) {
	switch photo {
	case tiffPhotoRGB:
		return classifyTIFFRGB(bpp, bpsSlice, extraSamples)
	case tiffPhotoPaletted:
		if len(bpsSlice) != 1 {
			return 0, false, tiff.UnsupportedError("extra samples")
		}
		return 1, false, nil
	case tiffPhotoWhiteIsZero, tiffPhotoBlackIsZero:
		if len(bpsSlice) != 1 {
			return 0, false, tiff.UnsupportedError("extra samples")
		}
		if bpp == 16 {
			return 2, false, nil
		}
		return 1, false, nil
	default:
		return 0, false, tiff.UnsupportedError("color model")
	}
}

func classifyTIFFRGB(bpp uint, bpsSlice []uint, extraSamples uint) (int64, bool, error) {
	wantBits := uint(8)
	if bpp == 16 {
		wantBits = 16
	}
	for _, b := range bpsSlice {
		if b != wantBits {
			return 0, false, tiff.FormatError("wrong number of samples for RGB")
		}
	}
	switch len(bpsSlice) {
	case 3:
		if bpp == 16 {
			return 8, false, nil
		}
		return 4, true, nil
	case 4:
		if extraSamples != 1 && extraSamples != 2 {
			return 0, false, tiff.FormatError("wrong number of samples for RGB")
		}
		if bpp == 16 {
			return 8, false, nil
		}
		return 4, extraSamples == 1, nil
	default:
		return 0, false, tiff.FormatError("wrong number of samples for RGB")
	}
}

func populateTIFFBlockGeometry(info *tiffBudgetInfo, tags tiffTagMap) error {
	if twVal := tags.first(tiffTagTileWidth); twVal != 0 {
		return populateTIFFTiledGeometry(info, twVal, tags.first(tiffTagTileLength))
	}
	blockW := info.width
	blockH := info.height
	if rps := tags.first(tiffTagRowsPerStrip); rps > 0 && rps < uint(blockH) {
		blockH = int(rps)
	}
	blocksDown := (info.height + blockH - 1) / blockH
	maxData, ok := safeMul64(int64(blockW), int64(blockH))
	if ok {
		maxData, ok = safeMul64(maxData, 8)
	}
	if !ok {
		return ErrImageTooLarge
	}
	info.blockWidth = blockW
	info.blockHeight = blockH
	info.blocksAcross = 1
	info.blocksDown = blocksDown
	info.blockMaxDataSize = maxData
	return nil
}

func populateTIFFTiledGeometry(info *tiffBudgetInfo, twVal, thVal uint) error {
	if twVal > math.MaxInt || thVal > math.MaxInt {
		return tiff.FormatError("IFD value too large")
	}
	blockW, blockH := int(twVal), int(thVal)
	if blockW < 8 || blockH < 8 {
		return tiff.FormatError("tile size is too small")
	}
	pixels, ok := safeMul64(int64(blockW), int64(blockH))
	maxData := int64(0)
	if ok {
		maxData, ok = safeMul64(pixels, 8)
	}
	if !ok {
		return tiff.FormatError("tile size is too large")
	}
	if (blockW-info.width > 16 || blockH-info.height > 16) && (blockW > 1024 || blockH > 1024) {
		return tiff.FormatError("tile size exceeds image size")
	}
	info.blockWidth = blockW
	info.blockHeight = blockH
	info.blocksAcross = (info.width + blockW - 1) / blockW
	info.blocksDown = (info.height + blockH - 1) / blockH
	info.blockMaxDataSize = maxData
	return nil
}

func tiffDecodeScratchBytes(info tiffBudgetInfo, dataLen int64) (int64, bool) {
	nBlocks, ok := safeMul64(int64(info.blocksAcross), int64(info.blocksDown))
	if !ok {
		return 0, false
	}
	ifdTablesSpan, ok := tiffIFDTablesSpan(nBlocks)
	if !ok {
		return 0, false
	}
	blockScratch, ok := tiffBlockScratchBytes(info.compression, info.blockMaxDataSize, dataLen)
	if !ok {
		return 0, false
	}
	return safeAdd64(ifdTablesSpan, blockScratch)
}

func tiffIFDTablesSpan(nBlocks int64) (int64, bool) {
	u8, ok := safeMul64(8, nBlocks)
	if !ok {
		return 0, false
	}
	u8Aligned, ok := safeAlignPage64(u8)
	if !ok {
		return 0, false
	}
	twoU8, ok := safeMul64(2, u8Aligned)
	if !ok {
		return 0, false
	}
	u4, ok := safeMul64(4, nBlocks)
	if !ok {
		return 0, false
	}
	u4Aligned, ok := safeAlignPage64(u4)
	if !ok {
		return 0, false
	}
	return safeAdd64(twoU8, u4Aligned)
}

func tiffBlockScratchBytes(comp uint, blockMaxDataSize, dataLen int64) (int64, bool) {
	switch comp {
	case tiffCompDeflate, tiffCompDeflateOld, tiffCompLZW, tiffCompG3, tiffCompG4:
		return tiffGrowthScratch(blockMaxDataSize, 512, 256<<10)
	case tiffCompPackBits:
		return tiffGrowthScratch(blockMaxDataSize, 128, 16<<10)
	case 0, tiffCompNone:
		if blockMaxDataSize < tiffMaxChunkSize {
			aligned, ok := safeAlignPage64(blockMaxDataSize)
			if !ok {
				return 0, false
			}
			return safeMul64(2, aligned)
		}
		capped := min(blockMaxDataSize, max(int64(0), dataLen))
		aligned, ok := safeAlignPage64(capped)
		if !ok {
			return 0, false
		}
		fourAligned, ok := safeMul64(4, aligned)
		if !ok {
			return 0, false
		}
		total, ok := safeAdd64(tiffMaxChunkSize, fourAligned)
		if !ok {
			return 0, false
		}
		return max(int64(20<<20), total), true
	default:
		return 0, false
	}
}

func tiffGrowthScratch(blockMaxDataSize, overhead, fixedMargin int64) (int64, bool) {
	plus, ok := safeAdd64(blockMaxDataSize, overhead)
	if !ok {
		return 0, false
	}
	aligned, ok := safeAlignPage64(plus)
	if !ok {
		return 0, false
	}
	fourAligned, ok := safeMul64(4, aligned)
	if !ok {
		return 0, false
	}
	return safeAdd64(fourAligned, fixedMargin)
}

func checkDecodeWorksetBudget(format string, cfg image.Config, data []byte) error {
	if format == "tiff" {
		return checkTIFFWorksetBudget(data)
	}
	if err := checkImageDimensions(cfg.Width, cfg.Height); err != nil {
		return err
	}
	if format == "png" && isPNG16BitColorModel(cfg.ColorModel) {
		return checkPNG16WorksetBudget(cfg, data)
	}
	return nil
}

func isPNG16BitColorModel(cm color.Model) bool {
	return cm == color.Gray16Model || cm == color.RGBA64Model || cm == color.NRGBA64Model
}

func checkPNG16WorksetBudget(cfg image.Config, data []byte) error {
	encodedResident, ok := safeAlignPage64(int64(cap(data)))
	if !ok {
		return ErrImageTooLarge
	}
	w := int64(cfg.Width)
	h := int64(cfg.Height)
	pixels := w * h

	srcBPP := int64(8)
	rowBytes := 1 + 8*w
	if cfg.ColorModel == color.Gray16Model {
		rowBytes = 1 + 2*w
		if !pngGray16HasValidTRNS(data) {
			srcBPP = 2
		}
	}

	decodedSpan, ok := safeAlignPage64(pixels * srcBPP)
	if !ok {
		return ErrImageTooLarge
	}
	rowAligned, ok := safeAlignPage64(rowBytes)
	if !ok {
		return ErrImageTooLarge
	}
	scratch, ok := safeAdd64(rowAligned*2, pngDecodeFixedMargin)
	if !ok {
		return ErrImageTooLarge
	}
	if isPNGAdam7(data) {
		adam7H := (h + 1) / 2
		adam7Raw, ok1 := safeMul64(srcBPP*w, adam7H)
		if !ok1 {
			return ErrImageTooLarge
		}
		adam7Span, ok2 := safeAlignPage64(adam7Raw)
		if !ok2 {
			return ErrImageTooLarge
		}
		scratch, ok = safeAdd64(scratch, adam7Span)
		if !ok {
			return ErrImageTooLarge
		}
	}

	targetRGBASpan, ok := safeAlignPage64(4 * pixels)
	if !ok {
		return ErrImageTooLarge
	}
	return verifyTwoPhaseBudget(encodedResident, decodedSpan, scratch, targetRGBASpan)
}

func isPNGAdam7(data []byte) bool {
	return len(data) >= 33 && string(data[12:16]) == "IHDR" && binary.BigEndian.Uint32(data[8:12]) == 13 && data[28] == 1
}

func checkTIFFWorksetBudget(data []byte) error {
	info, err := parseTIFFFirstIFDBudgetInfo(data)
	if err != nil {
		return err
	}
	encodedResident, ok := safeAlignPage64(int64(cap(data)))
	if !ok {
		return ErrImageTooLarge
	}
	pixels := int64(info.width) * int64(info.height)
	decodedSpan, ok := safeAlignPage64(pixels * info.srcBPP)
	if !ok {
		return ErrImageTooLarge
	}
	scratch, ok := tiffDecodeScratchBytes(info, int64(len(data)))
	if !ok {
		return ErrImageTooLarge
	}
	targetRGBASpan := int64(0)
	if !info.directRGBA {
		targetRGBASpan, ok = safeAlignPage64(4 * pixels)
		if !ok {
			return ErrImageTooLarge
		}
	}
	return verifyTwoPhaseBudget(encodedResident, decodedSpan, scratch, targetRGBASpan)
}

func verifyTwoPhaseBudget(encodedResident, decodedSpan, scratch, targetRGBASpan int64) error {
	base, ok := safeAdd64(encodedResident, decodedSpan)
	if !ok {
		return ErrImageTooLarge
	}
	phaseDecode, ok := safeAdd64(base, scratch)
	if !ok {
		return ErrImageTooLarge
	}
	phaseConvert, ok := safeAdd64(base, targetRGBASpan)
	if !ok {
		return ErrImageTooLarge
	}
	if max(phaseDecode, phaseConvert) > maxDecodeWorksetBytes {
		return ErrImageTooLarge
	}
	return nil
}

func checkPostDecodeWorksetBudget(data []byte, img image.Image) error {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if err := checkImageDimensions(w, h); err != nil {
		return err
	}
	srcBPP := decodedImageBPP(img)
	if srcBPP <= 4 && isCanonicalRGBAImage(img) {
		return nil
	}
	encodedResident, ok := safeAlignPage64(int64(cap(data)))
	if !ok {
		return ErrImageTooLarge
	}
	pixels := int64(w) * int64(h)
	decodedSpan, ok := safeAlignPage64(pixels * srcBPP)
	if !ok {
		return ErrImageTooLarge
	}
	targetRGBASpan, ok := safeAlignPage64(4 * pixels)
	if !ok {
		return ErrImageTooLarge
	}
	return verifyTwoPhaseBudget(encodedResident, decodedSpan, 0, targetRGBASpan)
}

func decodedImageBPP(img image.Image) int64 {
	switch img.(type) {
	case *image.RGBA64, *image.NRGBA64:
		return 8
	case *image.Gray16, *image.Alpha16:
		return 2
	case *image.Gray, *image.Alpha, *image.Paletted:
		return 1
	default:
		return 4
	}
}

func isCanonicalRGBAImage(img image.Image) bool {
	rgba, ok := img.(*image.RGBA)
	return ok && isCanonicalRGBA(rgba)
}

func isCanonicalRGBA(rgba *image.RGBA) bool {
	if rgba == nil || rgba.Rect.Min != (image.Point{}) {
		return false
	}
	w, h := rgba.Rect.Dx(), rgba.Rect.Dy()
	if w <= 0 || h <= 0 || rgba.Stride != w*4 {
		return false
	}
	need := int64(h) * int64(rgba.Stride)
	return int64(len(rgba.Pix)) == need && int64(cap(rgba.Pix)) == need
}

func toCanonicalRGBA(img image.Image) *image.RGBA {
	if rgba, ok := img.(*image.RGBA); ok && isCanonicalRGBA(rgba) {
		return rgba
	}
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}

func decodeConfigByFormat(format string, data []byte) (image.Config, error) {
	r := bytes.NewReader(data)
	switch format {
	case "png":
		return png.DecodeConfig(r)
	case "jpeg":
		return jpeg.DecodeConfig(r)
	case "gif":
		return gif.DecodeConfig(r)
	case "webp":
		return webp.DecodeConfig(r)
	case "bmp":
		return bmp.DecodeConfig(r)
	case "tiff":
		return tiff.DecodeConfig(r)
	default:
		return image.Config{}, image.ErrFormat
	}
}

func decodePixelsByFormat(ctx context.Context, format string, data []byte) (image.Image, error) {
	r := newDecodeReader(ctx, data)
	switch format {
	case "png":
		return png.Decode(r)
	case "jpeg":
		return jpeg.Decode(r)
	case "gif":
		return gif.Decode(r)
	case "webp":
		return webp.Decode(r)
	case "bmp":
		return bmp.Decode(r)
	case "tiff":
		return tiff.Decode(r)
	default:
		return nil, image.ErrFormat
	}
}

func decodeWithRecover(fn func() (*image.RGBA, error)) (img *image.RGBA, err error) {
	defer func() {
		if r := recover(); r != nil {
			img = nil
			err = fmt.Errorf("netimage: decoder panic: %v", r)
		}
	}()
	return fn()
}

func decodeImageBytes(ctx context.Context, data []byte, ignoreOrientation bool) (*image.RGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	format, ok := sniffSupportedImageFormat(data)
	if !ok {
		return nil, image.ErrFormat
	}
	return decodeWithRecover(func() (*image.RGBA, error) {
		var cfg image.Config
		if format != "tiff" {
			var err error
			cfg, err = decodeConfigByFormat(format, data)
			if err != nil {
				return nil, err
			}
		}
		if err := checkDecodeWorksetBudget(format, cfg, data); err != nil {
			return nil, err
		}
		img, err := decodePixelsByFormat(ctx, format, data)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := checkPostDecodeWorksetBudget(data, img); err != nil {
			return nil, err
		}
		if format == "jpeg" && !ignoreOrientation {
			if orient := jpegOrientation(data); orient >= 2 && orient <= 8 {
				return applyJPEGOrientation(img, orient), nil
			}
		}
		return toCanonicalRGBA(img), nil
	})
}
