# Image source fixtures

These synthetic images exercise the source loader's supported formats and
variants. The 3×2 color pattern is red, green, blue on the first row and yellow,
cyan, magenta on the second. The alpha PNG uses 50% opacity. The transparent
BMP and WebP samples were encoded from that PNG. ImageMagick generated the
PNG, JPEG, GIF, BMP and TIFF files, and libwebp generated the WebP files.

- `progressive.jpg` uses progressive JPEG with 4:4:4 sampling. Tests add EXIF
  to this asymmetric JPEG in memory.
- `offset.gif` has a 4×3 logical canvas with a red 2×1 first image at (1, 2)
  and a blue second image that fills the canvas.
- `lossy.webp` uses VP8 with alpha and `lossless.webp` uses VP8L.
  `animated.webp` has two solid-color frames.
- `palette.bmp` uses a 4-bit palette. `alpha.bmp` uses 32-bit BGRA with the
  standard color and alpha bitmasks in a BITMAPV5HEADER.
  `rle.bmp` is an 8-bit RLE image.
- `first.tiff` uses 16-bit RGB and Deflate. `pages.tiff` combines the same
  image with a 1×1 second page using LZW compression. `jpeg-compressed.tiff`
  encodes a 16×16 gradient with JPEG compression.
