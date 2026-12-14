package main

import (
	"context"
	"embed"
	"io"
	"io/fs"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/ui"
)

const (
	galleryTilesImage   = "assets/image-sources/tiles@2x.png"
	galleryStripesImage = "assets/image-sources/stripes@2x.png"
)

//go:embed assets/image-sources/*.png
var galleryImageAssets embed.FS

//go:embed assets/image-sources/stripes@2x.png
var galleryImageBytes []byte

var galleryEncodedImage = ui.ImageBytes(galleryImageBytes).WithScale(2)

type imageSourcesPage struct {
	preview  imagePreview
	filePath string
	urlInput string
}

func newImageSourcesPage() *imageSourcesPage {
	return &imageSourcesPage{
		preview:  imagePreview{source: ui.ImageResource(galleryImageAssets, galleryTilesImage).WithScale(2), label: "Embedded tiles"},
		filePath: "examples/gallery/" + galleryTilesImage,
		urlInput: "http://127.0.0.1:8080/image.png",
	}
}

func (p *imageSourcesPage) Render(cx *ui.Cx) ui.Element {
	theme := cx.Theme()
	return ui.Div().ID("image-sources").Column().Gap(10).Padding(12).Background(theme.Surface).
		Border(1, theme.Border).Radius(8).
		Child(ui.Text("Image sources").TextRole(ui.TextRoleHeadline)).
		Child(ui.Div().Row().Gap(8).Child(
			ui.TextField("path", p.filePath).OnChange(func(_ *ui.Cx, s string) { p.filePath = s }).Label("Local image path").Placeholder("Local image path").Grow(1).MinWidth(0),
			ui.Button("file", "Load file").OnClick(func(*ui.Cx) {
				p.preview.show(ui.ImageFile(p.filePath), "Local image")
			}),
		)).
		Child(ui.Div().Row().Gap(8).Child(
			ui.TextField("url", p.urlInput).OnChange(func(_ *ui.Cx, s string) { p.urlInput = s }).Label("Remote image URL").Placeholder("http(s)://...").Grow(1).MinWidth(0),
			ui.Button("load-url", "Load URL").OnClick(func(*ui.Cx) {
				p.preview.show(ui.ImageURL(p.urlInput), "Remote image")
			}),
		)).
		Child(ui.Div().Row().FlexWrap().Gap(8).Child(
			ui.Button("embedded", "Embedded PNG").OnClick(func(*ui.Cx) {
				p.preview.show(ui.ImageResource(galleryImageAssets, galleryTilesImage).WithScale(2), "Embedded tiles")
			}),
			ui.Button("bytes", "Encoded bytes").OnClick(func(*ui.Cx) {
				p.preview.show(galleryEncodedImage, "Encoded stripes")
			}),
			ui.Button("fetcher", "Custom fetcher").OnClick(func(*ui.Cx) {
				fetcher := galleryCustomFetcher{assets: galleryImageAssets}
				p.preview.show(ui.ImageFetch(fetcher, galleryStripesImage).WithScale(2), "Custom fetched stripes")
			}),
			ui.Button("fail", "Simulate read error").OnClick(func(*ui.Cx) {
				unavailable := &galleryImageFS{}
				unavailable.failOnce.Store(true)
				p.preview.show(ui.ImageResource(unavailable, galleryTilesImage).WithScale(2), "Retry demo image")
			}),
			ui.Button("open-preview", "Open switch test").OnClick(p.openSwitchTest),
		)).
		Child(ui.Div().Row().FlexWrap().AlignItems(ui.Start).Gap(16).Child(
			p.preview.element(cx),
			ui.Div().Column().AlignItems(ui.Start).Gap(6).Child(
				ui.Text("2× density · 96 × 64 logical px").TextRole(ui.TextRoleCaption),
				ui.ImageFromSource(ui.ImageResource(galleryImageAssets, galleryTilesImage).WithScale(2)).
					ID("density").Label("2× calibration tiles").Shrink(0),
			),
		))
}

type imagePreview struct {
	source  ui.ImageSource
	label   string
	version uint64
}

func (p *imagePreview) show(source ui.ImageSource, label string) {
	p.source, p.label = source, label
}

func (p *imagePreview) element(cx *ui.Cx) *ui.ImageElement {
	return ui.ImageFromSource(p.source).ID("preview").Label(p.label).
		Width(192).Height(128).Shrink(0).Fit(ui.FitContain).Radius(10).OverflowHidden().
		Background(cx.Theme().SurfaceHover).Column().AlignItems(ui.Center).JustifyContent(ui.Center).
		Placeholder(ui.Spinner().ID("loading").Label("Loading image")).
		Fallback(ui.Div().Column().AlignItems(ui.Center).Gap(6).Child(
			ui.Text("Image unavailable"),
			ui.Button("retry", "Retry").OnClick(func(*ui.Cx) {
				p.version++
				p.source = p.source.WithVersion(strconv.FormatUint(p.version, 10))
			}),
		))
}

type galleryCustomFetcher struct {
	assets fs.FS
	delay  time.Duration
}

func (f galleryCustomFetcher) FetchImage(ctx context.Context, key string) (io.ReadCloser, error) {
	if f.delay > 0 {
		timer := time.NewTimer(f.delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.assets.Open(key)
}

// galleryImageFS gives the manual tests repeatable loading and retry states.
type galleryImageFS struct {
	delay    time.Duration
	failOnce atomic.Bool
}

func (f *galleryImageFS) Open(name string) (fs.File, error) {
	if f.failOnce.Swap(false) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	return galleryImageAssets.Open(name)
}

func (p *imageSourcesPage) openSwitchTest(cx *ui.Cx) {
	assets := &galleryImageFS{delay: time.Second}
	test := &imageSwitchTest{assets: assets}
	test.preview.show(ui.ImageResource(assets, galleryTilesImage).WithScale(2), "Slow tiles")
	cx.App().OpenWindow(ui.WindowOptions{Title: "Image switch test", Width: 360, Height: 250}, test)
}

type imageSwitchTest struct {
	assets  *galleryImageFS
	preview imagePreview
}

func (p *imageSwitchTest) Render(cx *ui.Cx) ui.Element {
	return ui.Div().ID("image-switch").Column().AlignItems(ui.Start).Padding(16).Gap(12).
		Child(ui.Div().Row().Gap(8).Child(
			ui.Button("tiles", "Tiles").OnClick(func(*ui.Cx) {
				p.preview.show(ui.ImageResource(p.assets, galleryTilesImage).WithScale(2), "Slow tiles")
			}),
			ui.Button("stripes", "Stripes").OnClick(func(*ui.Cx) {
				p.preview.show(ui.ImageResource(p.assets, galleryStripesImage).WithScale(2), "Slow stripes")
			}),
			ui.Button("close", "Close").OnClick(func(cx *ui.Cx) { cx.Window().Close() }),
		)).
		Child(p.preview.element(cx))
}
