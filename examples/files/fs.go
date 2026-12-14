package main

import (
	"bufio"
	"bytes"
	"fmt"
	"image"
	_ "image/gif" // register decoders for the image preview
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/ui"
)

// Entry is one directory entry.
type Entry struct {
	Name  string
	Path  string
	IsDir bool
	Size  int64
	Mod   time.Time
	Mode  os.FileMode
}

// Hidden reports whether the entry is a dot file.
func (e Entry) Hidden() bool { return strings.HasPrefix(e.Name, ".") }

// readDir lists a directory (any goroutine). Entries that vanish or cannot be
// stat'ed while listing are skipped.
func readDir(path string) ([]Entry, error) {
	des, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(des))
	for _, de := range des {
		p := filepath.Join(path, de.Name())
		info, err := os.Stat(p) // follow symlinks so linked folders open
		if err != nil {
			continue
		}
		out = append(out, Entry{Name: de.Name(), Path: p, IsDir: info.IsDir(), Size: info.Size(), Mod: info.ModTime(), Mode: info.Mode()})
	}
	return out, nil
}

// Preview kinds.
const (
	previewNone = iota
	previewLoading
	previewImage
	previewText
	previewInfo
	previewError
)

const (
	maxTextBytes = 256 << 10
	maxTextLines = 200
	maxImageSize = 64 << 20
)

// preview is what the right pane shows for one path.
type preview struct {
	kind      int
	entry     Entry
	img       *ui.ImageData
	imgW      int
	imgH      int
	text      string
	truncated bool
	err       string
}

var imageExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true}

// loadPreview reads the preview of e (any goroutine).
func loadPreview(e Entry) preview {
	p := preview{kind: previewInfo, entry: e}
	if e.IsDir {
		return p
	}
	ext := strings.ToLower(filepath.Ext(e.Name))
	switch {
	case imageExts[ext] && e.Size <= maxImageSize:
		f, err := os.Open(e.Path)
		if err != nil {
			return preview{kind: previewError, entry: e, err: err.Error()}
		}
		defer f.Close()
		img, _, err := image.Decode(f)
		if err != nil {
			return preview{kind: previewError, entry: e, err: "cannot decode image: " + err.Error()}
		}
		b := img.Bounds()
		return preview{kind: previewImage, entry: e, img: ui.NewImage(img), imgW: b.Dx(), imgH: b.Dy()}
	case e.Size <= maxTextBytes:
		if text, truncated, ok := readText(e.Path); ok {
			return preview{kind: previewText, entry: e, text: text, truncated: truncated}
		}
	}
	return p
}

// readText returns the first maxTextLines lines of a UTF-8 text file; ok is
// false for binary content.
func readText(path string) (text string, truncated, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxTextBytes))
	if err != nil || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", false, false
	}
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), maxTextBytes)
	for sc.Scan() {
		if len(lines) == maxTextLines {
			return strings.Join(lines, "\n"), true, true
		}
		lines = append(lines, sc.Text())
	}
	return strings.Join(lines, "\n"), false, true
}

func formatSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func formatTime(t time.Time) string { return t.Format("2006-01-02 15:04") }
