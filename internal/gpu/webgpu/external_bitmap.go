package webgpu

// ExternalBitmap identifies a backend-owned decoded image bitmap.
type ExternalBitmap uint64

// ExternalBitmapInfo describes a decoded bitmap and its pixel dimensions.
type ExternalBitmapInfo struct {
	Bitmap        ExternalBitmap
	Width, Height uint32
}

// ExternalBitmapCopy selects a source rectangle and its upload interpretation.
type ExternalBitmapCopy struct {
	Bitmap      ExternalBitmap
	Origin      Origin3D
	FlipY       bool
	ColorSpace  SurfaceColorSpace
	Premultiply bool
}

// ExternalBitmapUploader is an optional backend extension for direct decoded
// image uploads without an intermediate Go pixel buffer.
type ExternalBitmapUploader interface {
	UploadExternalBitmap(src ExternalBitmapCopy, dst Texture, dstOrigin Origin3D, size Extent3D) error
	ReleaseExternalBitmap(bitmap ExternalBitmap)
}
