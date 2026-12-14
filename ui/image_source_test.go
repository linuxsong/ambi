package ui

import (
	"context"
	"errors"
	"image"
	"io"
	"io/fs"
	"strings"
	"testing"
)

type comparableTestFetcher struct {
	account string
}

func (comparableTestFetcher) FetchImage(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

type nonComparableTestFetcher struct {
	fn func()
}

func (nonComparableTestFetcher) FetchImage(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

type interfaceSliceTestFetcher struct {
	extra any
}

func (interfaceSliceTestFetcher) FetchImage(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

func TestImageURLCanonicalization(t *testing.T) {
	for _, raw := range []string{
		"",
		" https://example.com/a.png",
		"https://example.com/a.png ",
		"ftp://example.com/a.png",
		"file:///tmp/a.png",
		"http:opaque",
		"https:///missing-host.png",
		"https://:8080/missing-host.png",
		"https://user:pass@example.com/a.png",
		"https://@example.com/a.png",
		"://bad",
	} {
		src := ImageURL(raw)
		if err := src.validationError(); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("ImageURL(%q).validationError() = %v, want fs.ErrInvalid", raw, err)
		}
	}

	a := ImageURL("HTTPS://Example.COM:8443/Path/Img.png?token=AbC#sec1")
	b := ImageURL("https://example.com:8443/Path/Img.png?token=AbC#sec2")
	if err := a.validationError(); err != nil {
		t.Fatalf("valid URL failed validation: %v", err)
	}
	if a.key != b.key {
		t.Fatalf("canonical keys differ: %+v vs %+v", a.key, b.key)
	}
	if a.key.name != "https://example.com:8443/Path/Img.png?token=AbC" {
		t.Fatalf("canonical URL = %q", a.key.name)
	}
	if origin := imageURLOrigin(a.key.name); origin != "https://example.com:8443" {
		t.Fatalf("origin = %q", origin)
	}

	q := ImageURL("https://example.com:8443/Path/Img.png?token=OTHER")
	if a.key == q.key {
		t.Fatal("query difference collapsed into same key")
	}
}

func TestImageFetchIdentity(t *testing.T) {
	if err := ImageFetch(nil, "a").validationError(); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("nil fetcher = %v, want fs.ErrInvalid", err)
	}
	if err := ImageFetch(comparableTestFetcher{account: "a"}, "").validationError(); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("empty key = %v, want fs.ErrInvalid", err)
	}

	a1 := ImageFetch(comparableTestFetcher{account: "alice"}, "avatar")
	a2 := ImageFetch(comparableTestFetcher{account: "alice"}, "avatar")
	b1 := ImageFetch(comparableTestFetcher{account: "bob"}, "avatar")
	if a1.key != a2.key {
		t.Fatal("comparable fetchers with same value did not share identity")
	}
	if a1.key == b1.key {
		t.Fatal("distinct accounts aliased")
	}

	nc1 := ImageFetch(nonComparableTestFetcher{}, "avatar")
	nc2 := ImageFetch(nonComparableTestFetcher{}, "avatar")
	if nc1.key == nc2.key || nc1.key.identity == 0 || nc1.key.fetcher != nil {
		t.Fatalf("non-comparable fetcher identity incorrect: %+v vs %+v", nc1.key, nc2.key)
	}

	// Struct containing an interface holding an uncomparable dynamic value must
	// not panic during construction or key comparison.
	is1 := ImageFetch(interfaceSliceTestFetcher{extra: []int{1, 2}}, "avatar")
	is2 := ImageFetch(interfaceSliceTestFetcher{extra: []int{1, 2}}, "avatar")
	if is1.key == is2.key || is1.key.identity == 0 || is1.key.fetcher != nil {
		t.Fatalf("interface-wrapped slice fetcher aliased or panicked: %+v", is1.key)
	}
}

func TestImageHTTPErrorFormatting(t *testing.T) {
	err := &ImageHTTPError{StatusCode: 404, Status: "404 Not Found"}
	var target *ImageHTTPError
	if !errors.As(err, &target) || target.StatusCode != 404 {
		t.Fatalf("errors.As failed: %v", err)
	}
	if !strings.Contains(err.Error(), "404 Not Found") {
		t.Fatalf("unexpected Error(): %q", err.Error())
	}
	bare := &ImageHTTPError{StatusCode: 503}
	if !strings.Contains(bare.Error(), "503") {
		t.Fatalf("unexpected bare Error(): %q", bare.Error())
	}
}

type chunkedTestReader struct {
	chunks [][]byte
	reads  int
}

func (r *chunkedTestReader) Read(p []byte) (int, error) {
	if r.reads >= len(r.chunks) {
		return 0, io.EOF
	}
	n := copy(p, r.chunks[r.reads])
	r.reads++
	return n, nil
}

func TestImageStreamEarlySniff(t *testing.T) {
	html := &chunkedTestReader{
		chunks: [][]byte{
			[]byte("<html><body>hello"),
			[]byte(" world!</body></html>"),
			make([]byte, 1<<20),
		},
	}
	if _, err := readBoundedImageStream(context.Background(), html, -1, 512<<10); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("HTML stream err = %v, want image.ErrFormat", err)
	}
	if html.reads > 2 {
		t.Fatalf("early sniff read %d chunks, expected <= 2", html.reads)
	}

	animWebP := readImageSourceFixture(t, "animated.webp")
	animReader := &chunkedTestReader{
		chunks: [][]byte{animWebP, make([]byte, 4096)},
	}
	if _, err := readBoundedImageStream(context.Background(), animReader, -1, 512<<10); !errors.Is(err, image.ErrFormat) {
		t.Fatalf("animated WebP err = %v, want image.ErrFormat", err)
	}
	if animReader.reads > 1 {
		t.Fatalf("animated WebP read %d chunks", animReader.reads)
	}

	// Truncated PNG prefix (<= 21 bytes) should pass sniff so the decoder reports
	// a decoding/truncation error rather than image.ErrFormat.
	truncatedPNG := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	got, err := readBoundedImageStream(context.Background(), strings.NewReader(string(truncatedPNG)), int64(len(truncatedPNG)), 512<<10)
	if err != nil || string(got) != string(truncatedPNG) {
		t.Fatalf("truncated PNG stream = (%d bytes, %v)", len(got), err)
	}
	if _, err := decodeSourceImage(context.Background(), got, false, 1); err == nil || errors.Is(err, image.ErrFormat) {
		t.Fatalf("truncated PNG decode error = %v, want non-ErrFormat decode failure", err)
	}
}
