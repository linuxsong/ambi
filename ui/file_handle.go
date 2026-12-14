package ui

import (
	"errors"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
)

// FileHandle represents a host-provided or local file reference that can be
// inspected and streamed without assuming direct unrestricted path access on
// sandboxed, mobile, or web platforms.
type FileHandle interface {
	// Name returns the base display file name.
	Name() string
	// MIMEType returns the inferred or reported MIME content type, or "" if unknown.
	MIMEType() string
	// Size returns the file size in bytes, or -1 if unknown or inaccessible.
	Size() int64
	// Path returns the underlying OS filesystem path when available, or "" on
	// virtual/sandboxed handles.
	Path() string
	// OpenRead opens the handle for sequential reading.
	OpenRead() (io.ReadCloser, error)
	// OpenWrite opens or creates the target for writing.
	OpenWrite() (io.WriteCloser, error)
	// Close releases any handle-level resources held by the FileHandle itself.
	Close() error
}

type localFileHandle struct {
	path string
}

// LocalFile wraps a host filesystem path in a FileHandle. The path is cleaned
// but not trimmed: leading and trailing spaces are valid in file names, and
// trimming them could make TrashFile act on a different file. Paths containing
// NUL bytes are kept as given so that later validation rejects them instead of
// filepath.Clean dropping a NUL-tainted segment.
func LocalFile(path string) FileHandle {
	if path == "" || strings.IndexByte(path, 0) >= 0 {
		return &localFileHandle{path: path}
	}
	return &localFileHandle{path: filepath.Clean(path)}
}

func (f *localFileHandle) Name() string {
	if f.path == "" {
		return ""
	}
	return filepath.Base(f.path)
}

func (f *localFileHandle) MIMEType() string {
	ext := filepath.Ext(f.path)
	if ext == "" {
		return ""
	}
	return mime.TypeByExtension(ext)
}

func (f *localFileHandle) Size() int64 {
	if f.path == "" {
		return -1
	}
	info, err := os.Stat(f.path)
	if err != nil {
		return -1
	}
	return info.Size()
}

func (f *localFileHandle) Path() string { return f.path }

func (f *localFileHandle) OpenRead() (io.ReadCloser, error) {
	if f.path == "" {
		return nil, errors.New("ui: file handle has empty path")
	}
	return os.Open(f.path)
}

func (f *localFileHandle) OpenWrite() (io.WriteCloser, error) {
	if f.path == "" {
		return nil, errors.New("ui: file handle has empty path")
	}
	return os.Create(f.path)
}

func (f *localFileHandle) Close() error { return nil }
