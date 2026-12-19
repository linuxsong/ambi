package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
)

// ErrImageTooLarge indicates that an encoded input or its pixel dimensions
// exceed the image loader's limits.
var ErrImageTooLarge = errors.New("ui: image exceeds resource limits")

// ImageHTTPError reports a non-200 HTTP status received while loading an image.
type ImageHTTPError struct {
	StatusCode int
	Status     string
}

func (e *ImageHTTPError) Error() string {
	if e == nil {
		return "ui: image HTTP error"
	}
	if e.Status != "" {
		return fmt.Sprintf("ui: image HTTP status %s", e.Status)
	}
	return fmt.Sprintf("ui: image HTTP status %d", e.StatusCode)
}

// ImageFetcher loads encoded image bytes for ImageFetch sources.
// Implementations must support concurrent background calls and honor ctx cancellation.
// Comparable implementations establish cache identity by (fetcher, key).
type ImageFetcher interface {
	FetchImage(ctx context.Context, key string) (io.ReadCloser, error)
}

const maxImageEncodedBytes = 32 << 20

var imageSourceIDs atomic.Uint64

// ImageLoad describes a loaded image. Dimensions are in pixels after
// applying the selected orientation, independent of the source's scale.
type ImageLoad struct {
	PixelWidth  int
	PixelHeight int
}

// ImageSource describes an encoded image and its loading options.
// The zero value is an invalid source.
type ImageSource struct {
	key     imageRequestKey
	input   *imageSourceInput
	scale   float32 // zero uses default density; negative is invalid
	problem imageSourceProblem
}

type imageSourceKind uint8

const (
	imageSourceFile imageSourceKind = iota + 1
	imageSourceResource
	imageSourceBytes
	imageSourceURL
	imageSourceFetch
)

type imageSourceProblem uint8

const (
	imageSourceInvalid imageSourceProblem = iota + 1
	imageSourceOversized
)

// imageRequestKey contains only comparable fields. The numeric identity
// lets cached results outlive their encoded input without retaining it.
type imageRequestKey struct {
	name              string
	version           string
	filesystem        fs.FS
	fetcher           ImageFetcher
	identity          uint64
	kind              imageSourceKind
	ignoreOrientation bool
}

type imageSourceInput struct {
	filesystem fs.FS
	fetcher    ImageFetcher
	data       []byte
}

func isSafelyComparable(value any) (ok bool) {
	if value == nil {
		return true
	}
	if !reflect.ValueOf(value).Comparable() {
		return false
	}
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return value == value //nolint:gocritic // dupSubExpr: probes dynamic interface comparability and reflexivity
}

// ImageFile describes an image stored in an ordinary file. Relative paths
// resolve from the application's startup working directory.
func ImageFile(path string) ImageSource {
	source := ImageSource{key: imageRequestKey{kind: imageSourceFile, name: path}}
	if path == "" {
		source.problem = imageSourceInvalid
	}
	return source
}

// ImageResource describes an image in filesystem. The filesystem must
// permit concurrent background reads. Construct the source outside Render
// and reuse it if the filesystem value is not comparable.
func ImageResource(filesystem fs.FS, name string) ImageSource {
	source := ImageSource{key: imageRequestKey{kind: imageSourceResource, name: name}}
	if filesystem == nil || !fs.ValidPath(name) {
		source.problem = imageSourceInvalid
	} else if isSafelyComparable(filesystem) {
		source.key.filesystem = filesystem
	} else {
		source.key.identity = imageSourceIDs.Add(1)
		source.input = &imageSourceInput{filesystem: filesystem}
	}
	return source
}

// ImageBytes copies an encoded image into a source with its own identity.
// Construct it outside Render and reuse the returned value.
func ImageBytes(data []byte) ImageSource {
	source := ImageSource{key: imageRequestKey{kind: imageSourceBytes, identity: imageSourceIDs.Add(1)}}
	switch {
	case len(data) > maxImageEncodedBytes:
		source.problem = imageSourceOversized
	case len(data) == 0:
		source.problem = imageSourceInvalid
	default:
		source.input = &imageSourceInput{data: bytes.Clone(data)}
	}
	return source
}

// ImageURL describes an image loaded over HTTP or HTTPS without credentials.
// The URL must use http or https, specify a host, and omit userinfo.
func ImageURL(rawURL string) ImageSource {
	canonical, ok := canonicalImageURL(rawURL)
	source := ImageSource{key: imageRequestKey{kind: imageSourceURL, name: canonical}}
	if !ok {
		source.problem = imageSourceInvalid
	}
	return source
}

// ImageFetch describes an image loaded through a custom asynchronous fetcher.
// Construct the source outside Render and reuse it if fetcher is not comparable.
func ImageFetch(fetcher ImageFetcher, key string) ImageSource {
	source := ImageSource{key: imageRequestKey{kind: imageSourceFetch, name: key}}
	if fetcher == nil || key == "" {
		source.problem = imageSourceInvalid
	} else if isSafelyComparable(fetcher) {
		source.key.fetcher = fetcher
	} else {
		source.key.identity = imageSourceIDs.Add(1)
		source.input = &imageSourceInput{fetcher: fetcher}
	}
	return source
}

func canonicalImageURL(rawURL string) (string, bool) {
	if rawURL == "" || strings.TrimSpace(rawURL) != rawURL {
		return "", false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Opaque != "" || parsed.User != nil || parsed.Hostname() == "" {
		return "", false
	}
	parsed.Scheme = scheme
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String(), true
}

func imageURLOrigin(canonicalURL string) string {
	schemeEnd := strings.Index(canonicalURL, "://")
	if schemeEnd < 0 {
		return ""
	}
	rest := canonicalURL[schemeEnd+3:]
	if slash := strings.IndexAny(rest, "/?"); slash >= 0 {
		return canonicalURL[:schemeEnd+3+slash]
	}
	return canonicalURL
}

// WithVersion returns a source whose version participates in shared loading.
// Use a new version to read a changed file or resource again.
func (source ImageSource) WithVersion(version string) ImageSource {
	source.key.version = version
	return source
}

// WithEmbeddedOrientation sets whether JPEG EXIF orientation is applied.
// The default is true.
func (source ImageSource) WithEmbeddedOrientation(enabled bool) ImageSource {
	source.key.ignoreOrientation = !enabled
	return source
}

// WithScale sets the density of the source in image pixels per logical
// pixel. The default is one. Scale must be positive and finite.
func (source ImageSource) WithScale(scale float32) ImageSource {
	switch {
	case !(scale > 0) || math.IsInf(float64(scale), 0):
		source.scale = -1
	case scale == 1:
		source.scale = 0
	default:
		source.scale = scale
	}
	return source
}

func (source ImageSource) validationError() error {
	if source.problem == imageSourceOversized {
		return ErrImageTooLarge
	}
	if source.key.kind == 0 || source.problem == imageSourceInvalid || source.scale < 0 {
		return fmt.Errorf("ui: image source: %w", fs.ErrInvalid)
	}
	return nil
}
