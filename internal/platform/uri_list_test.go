package platform

import (
	"bytes"
	"errors"
	"reflect"
	"runtime"
	"testing"
)

func TestFileURILocalPathRoundTrip(t *testing.T) {
	for _, path := range []string{`C:\Users\demo\dir a\b.txt`, `d:\中文\#100%.txt`, `Z:\`} {
		uri := FormatFileURI(path)
		if got, ok := decodeFileURIForOS(uri, "windows"); !ok || got != path {
			t.Errorf("decode %q = %q, %v, want %q", uri, got, ok, path)
		}
	}
	for _, tc := range []struct {
		os, uri, want string
	}{
		{"windows", "file://localhost/c%3A/a%20b", `c:\a b`},
		{"windows", "file:///tmp/a%20b", "/tmp/a b"},
		{"windows", "file:///1:/a", "/1:/a"},
		{"windows", "file:///C:relative", "/C:relative"},
		{"windows", "file:///C:/a%00b", ""},
		{"windows", FormatFileURI(`\\server\share\a.txt`), ""},
		{"windows", "file:////host/share/a.txt", ""},
		{"windows", "file:///%2Fhost/share/a.txt", ""},
		{"windows", "file:///%5C%5Chost%5Cshare%5Ca.txt", ""},
		{"windows", "file:///%5C%5C.%5Cpipe%5Cname", ""},
		{"windows", "file:///%5C%5C%3F%5CC:%5Ca", ""},
		{"windows", `file:///C:/a\b`, ""},
		{"windows", "file://user@localhost/a", ""},
		{"linux", "file://@localhost/a", ""},
		{"linux", "file:////host/share/a.txt", ""},
		{"darwin", "file://localhost/%2fhost/share/a.txt", ""},
		{"linux", "file:///tmp/a%5Cb", `/tmp/a\b`},
		{"linux", "file://server/share/a.txt", ""},
		{"linux", "file:///C:/dir%20a/b", "/C:/dir a/b"},
		{"darwin", FormatFileURI("/tmp/目录/a b"), "/tmp/目录/a b"},
	} {
		if got, ok := decodeFileURIForOS(tc.uri, tc.os); got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s decode %q = %q, %v, want %q", tc.os, tc.uri, got, ok, tc.want)
		}
	}
}

func TestParseURIListDrivePath(t *testing.T) {
	files, urls, err := ParseURIList([]byte("file:///C:/Users/demo/dir%20a/b.txt\r\nhttps://example.com/\r\n"))
	want := "/C:/Users/demo/dir a/b.txt"
	if runtime.GOOS == "windows" {
		want = `C:\Users\demo\dir a\b.txt`
	}
	if err != nil || len(files) != 1 || files[0] != want || len(urls) != 1 || urls[0] != "https://example.com/" {
		t.Fatalf("ParseURIList = %q, %q, %v, want file %q and URL", files, urls, err, want)
	}
}

func TestParseURIList(t *testing.T) {
	input := []byte("# comment\r\n" +
		"\r\n" +
		"file:///home/ada/notes%20v2.md\r\n" +
		"file://localhost/tmp/log%231.txt\n" +
		"file://remotehost/share/secret.txt\r\n" +
		"https://example.com/docs?q=1&a=b\r\n" +
		"mailto:user@example.com\n" +
		"not-a-uri\r\n" +
		"C:\\temp\\win.txt\r\n" +
		"file:///tmp/after\x00trailing-garbage")

	files, urls, err := ParseURIList(input)
	if err != nil {
		t.Fatalf("ParseURIList error: %v", err)
	}
	wantFiles := []string{"/home/ada/notes v2.md", "/tmp/log#1.txt", "/tmp/after"}
	if !reflect.DeepEqual(files, wantFiles) {
		t.Fatalf("files = %v, want %v", files, wantFiles)
	}
	wantURLs := []string{"https://example.com/docs?q=1&a=b", "mailto:user@example.com"}
	if !reflect.DeepEqual(urls, wantURLs) {
		t.Fatalf("urls = %v, want %v", urls, wantURLs)
	}
}

func TestParseURIListTooLarge(t *testing.T) {
	big := bytes.Repeat([]byte("a"), MaxDataPackageBytes+1)
	if _, _, err := ParseURIList(big); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("ParseURIList(>16MiB) = %v, want ErrDataTooLarge", err)
	}
}

func TestParseGnomeCopiedFiles(t *testing.T) {
	files, move, err := ParseGnomeCopiedFiles([]byte("cut\nfile:///tmp/a%20b.txt\nfile://remote/x\nfile://localhost/tmp/c.txt\x00"))
	if err != nil {
		t.Fatalf("ParseGnomeCopiedFiles error: %v", err)
	}
	if !move {
		t.Fatal("expected isMove=true for cut")
	}
	want := []string{"/tmp/a b.txt", "/tmp/c.txt"}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("files = %v, want %v", files, want)
	}
}

func FuzzParseURIList(f *testing.F) {
	f.Add([]byte("# header\r\nfile:///tmp/a%20b\r\nhttps://example.com\r\n"))
	f.Add([]byte("file://other/path\nfile:///valid\x00extra"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > MaxDataPackageBytes {
			return
		}
		files, urls, err := ParseURIList(data)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		for _, p := range files {
			if p == "" {
				t.Fatal("decoded empty file path")
			}
		}
		for _, u := range urls {
			if u == "" {
				t.Fatal("decoded empty URL")
			}
		}
	})
}
