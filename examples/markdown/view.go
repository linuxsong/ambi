package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/linuxsong/ambi/ui"
)

// Actions of the viewer (menus, toolbar and Agents).
var (
	OpenFile   = ui.NewAction("markdown.open_file", ui.Interact)
	OpenPath   = ui.NewActionOf[string]("markdown.open_path", ui.Interact)
	ShowSample = ui.NewAction("markdown.sample", ui.Interact)
	FollowLink = ui.NewActionOf[string]("markdown.follow", ui.Interact)
)

// Viewer shows one Markdown document.
type Viewer struct {
	name   string
	path   string // Empty when there is no local base for relative links.
	doc    []Block
	status string
	ids    int // block ID counter of the current render
}

// NewViewer returns a viewer showing the built-in sample.
func NewViewer() *Viewer {
	return &Viewer{name: "Sample document", doc: Parse(sample)}
}

// Load shows the Markdown file at path.
func (v *Viewer) Load(path string) error {
	f := ui.LocalFile(path)
	defer f.Close()
	return v.load(f)
}

const maxDocumentBytes = 4 << 20

func readDocument(f ui.FileHandle) ([]byte, error) {
	r, err := f.OpenRead()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, maxDocumentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDocumentBytes {
		return nil, fmt.Errorf("%s exceeds the 4 MiB document limit", f.Name())
	}
	return data, nil
}

func (v *Viewer) load(f ui.FileHandle) error {
	data, err := readDocument(f)
	if err != nil {
		v.status = err.Error()
		return err
	}
	v.name, v.path, v.doc, v.status = f.Name(), f.Path(), Parse(string(data)), ""
	return nil
}

// Render describes the window: toolbar, document and status line.
func (v *Viewer) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	v.ids = 0
	page := ui.Div().Column().Gap(14).Padding(28).MaxWidth(760).WidthFull()
	for _, e := range v.blocks(cx, v.doc) {
		page.Child(e)
	}
	return ui.Div().ID("md").Column().
		DragOverStyle(func(s *ui.Style) { s.Background(th.SurfaceHover) }).
		OnExternalDrop(ui.DataFormatFiles, func(cx *ui.Cx, e ui.ExternalDropEvent) bool {
			defer e.Data.Close()
			if len(e.Data.Files) == 0 || v.load(e.Data.Files[0]) != nil {
				return false
			}
			cx.ScrollTo("md/doc", 0, ui.ScrollOptions{})
			return true
		}).
		On(OpenFile.Handle(func(cx *ui.Cx) error {
			h := cx.Handle()
			cx.App().OpenFiles(cx.WindowContext(), ui.OpenFileOptions{Title: "Open Markdown", Suffixes: []string{".md", ".markdown"}},
				func(files []ui.FileHandle, err error) {
					defer ui.FilesPackage(files...).Close()
					if err != nil {
						if !errors.Is(err, ui.ErrCanceled) {
							h.Update(func(*ui.Cx) { v.status = err.Error() })
						}
						return
					}
					if len(files) == 1 {
						// OpenFiles invokes this callback on the UI thread.
						err := v.load(files[0])
						h.Update(func(cx *ui.Cx) {
							if err == nil {
								cx.ScrollTo("md/doc", 0, ui.ScrollOptions{})
							}
						})
					}
				})
			return nil
		})).
		On(OpenPath.Handle(v.open)).
		On(FollowLink.Handle(v.follow)).
		On(ShowSample.Handle(func(cx *ui.Cx) error {
			*v = *NewViewer()
			cx.ScrollTo("md/doc", 0, ui.ScrollOptions{})
			return nil
		})).
		Child(ui.Div().ID("toolbar").Row().AlignItems(ui.Center).Gap(8).Padding(8).Background(th.Surface).Border(1, th.Border).
			Child(ui.Button("open", "Open…").Icon(ui.IconFolder).Action(OpenFile)).
			Child(ui.Button("sample", "Sample").Action(ShowSample)).
			Child(ui.Text(v.name).ID("title").TextRole(ui.TextRoleBodyStrong).Truncate().Grow(1))).
		Child(ui.Div().ID("doc").Column().AlignItems(ui.Center).OverflowYScroll().Grow(1).Child(page)).
		Child(ui.Div().Row().PaddingX(10).PaddingY(4).Background(th.Surface).
			Child(ui.Text(v.status).ID("status").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted).Truncate()))
}

// open shows the file at path; a failure is shown in the status line.
func (v *Viewer) open(cx *ui.Cx, path string) error {
	if err := v.Load(path); err != nil {
		return fmt.Errorf("%w: %v", ui.ErrInvalidInput, err)
	}
	cx.ScrollTo("md/doc", 0, ui.ScrollOptions{})
	return nil
}

func (v *Viewer) nextID() string {
	v.ids++
	return fmt.Sprintf("b%d", v.ids)
}

var headingSizes = [...]float32{0, 28, 22, 18, 16, 15, 14}

const (
	bodySize   = 15
	lineHeight = 1.45
)

func (v *Viewer) blocks(cx *ui.Cx, bs []Block) []ui.Element {
	th := cx.Theme()
	var out []ui.Element
	for _, b := range bs {
		switch b.Kind {
		case Heading:
			out = append(out, ui.Div().Role(ui.RoleHeading).Label(plain(b.Inlines)).PaddingTop(8).
				Child(v.rich(b.Inlines, headingSizes[b.Level]).ID(v.nextID()).Bold()))
		case Para:
			out = append(out, v.rich(b.Inlines, bodySize).ID(v.nextID()).Selectable())
		case List:
			list := ui.Div().Column().Gap(6)
			for k, item := range b.Items {
				mark := "•"
				if b.Ordered {
					mark = fmt.Sprintf("%d.", b.Start+k)
				}
				body := ui.Div().Column().Gap(6).Grow(1).Shrink(1)
				for _, e := range v.blocks(cx, item) {
					body.Child(e)
				}
				list.Child(ui.Div().Row().Gap(6).
					Child(ui.Text(mark).Width(22).Shrink(0).TextAlign(ui.End).TextColor(th.TextMuted).
						FontSize(bodySize).LineHeight(lineHeight)).
					Child(body))
			}
			out = append(out, list)
		case Quote:
			body := ui.Div().Column().Gap(10).Grow(1).Shrink(1).TextColor(th.TextMuted)
			for _, e := range v.blocks(cx, b.Children) {
				body.Child(e)
			}
			out = append(out, ui.Div().Row().Gap(12).
				Child(ui.Div().Width(4).Shrink(0).Background(th.Border).Radius(2)).Child(body))
		case Code:
			out = append(out, ui.Div().Background(th.SurfaceHover).Border(1, th.Border).Radius(6).Padding(12).
				Child(ui.Text(b.Text).ID(v.nextID()).Mono().FontSize(13).Selectable()))
		case Rule:
			out = append(out, ui.Divider())
		}
	}
	return out
}

// rich renders inline runs at a font size; inline code is a little
// smaller, as in most Markdown styles.
func (v *Viewer) rich(ins []Inline, size float32) *ui.TextElement {
	spans := make([]ui.TextSpan, 0, len(ins))
	for _, in := range ins {
		s := ui.Span(in.Text)
		if in.Bold {
			s = s.Bold()
		}
		if in.Italic {
			s = s.Italic()
		}
		if in.Code {
			s = s.Mono().FontSize(size * 0.88).TextColor(ui.RGB(0xb3384c))
		}
		if in.Link {
			if isExternalURL(in.URL) {
				s = s.Href(in.URL)
			} else {
				s = s.Href(in.URL).LinkAction(FollowLink.With(in.URL))
			}
		}
		spans = append(spans, s)
	}
	return ui.Rich(spans...).FontSize(size).LineHeight(lineHeight)
}

func isExternalURL(url string) bool {
	return strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "mailto:")
}

// follow opens a link: Markdown files next to the current one in the
// viewer, web links via Cx.OpenURL.
func (v *Viewer) follow(cx *ui.Cx, url string) error {
	switch {
	case isExternalURL(url):
		v.status = "Opening " + url
		h := cx.Handle()
		cx.OpenURL(nil, url, func(err error) {
			h.Update(func(*ui.Cx) {
				if err != nil {
					v.status = fmt.Sprintf("Cannot open %s: %v", url, err)
				} else {
					v.status = "Opened " + url
				}
			})
		})
	case v.path != "" && (strings.HasSuffix(url, ".md") || strings.HasSuffix(url, ".markdown")):
		p := url
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(v.path), p)
		}
		return v.open(cx, p)
	default:
		v.status = "Cannot open " + url
	}
	return nil
}

func plain(ins []Inline) string {
	var b strings.Builder
	for _, in := range ins {
		b.WriteString(in.Text)
	}
	return b.String()
}

const sample = "# Markdown viewer\n\n" +
	"A small **ambi** example: a Markdown subset rendered with *rich text* — `ui.Rich` spans with " +
	"**bold**, *italic*, ***both***, `inline code` and [links](https://go.dev) that you can click, " +
	"focus with Tab and activate with Enter.\n\n" +
	"## Lists\n\n" +
	"- Bullet items wrap like paragraphs when they are longer than the window is wide, " +
	"keeping their indentation.\n" +
	"- Items hold *inline* styles and nested lists:\n" +
	"  1. first\n" +
	"  2. second with `code`\n" +
	"- Last item\n\n" +
	"1. Numbered\n" +
	"2. Lists\n" +
	"3. Count\n\n" +
	"## Quotes and code\n\n" +
	"> Block quotes are drawn with a bar on the left.\n" +
	"> They can hold **formatted** text and [links](https://example.com/quote).\n\n" +
	"```go\n" +
	"func (c *Counter) Render(cx *ui.Cx) ui.Element {\n" +
	"\treturn ui.Text(fmt.Sprintf(\"Count: %d\", c.count))\n" +
	"}\n" +
	"```\n\n" +
	"---\n\n" +
	"### Headings with `code` and *emphasis*\n\n" +
	"Open a `.md` file with **Open…** (mod-o) or pass its path on the command line.\n"
