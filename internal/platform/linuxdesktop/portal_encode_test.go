package linuxdesktop

import (
	"bytes"
	"reflect"
	"testing"
)

func TestPortalRequestPathAndSanitize(t *testing.T) {
	got := portalRequestPath(":1.204", "ambi_1")
	want := "/org/freedesktop/portal/desktop/request/1_204/ambi_1"
	if got != want {
		t.Fatalf("portalRequestPath = %q, want %q", got, want)
	}
	if tok := sanitizeToken("req-1:a/b"); tok != "req_1_a_b" {
		t.Fatalf("sanitizeToken = %q", tok)
	}
	if got := FormatX11ParentWindow(0x2a00001); got != "x11:2a00001" {
		t.Fatalf("FormatX11ParentWindow = %q, want x11:2a00001", got)
	}
	if got := FormatX11ParentWindow(0); got != "" {
		t.Fatalf("FormatX11ParentWindow(0) = %q, want empty", got)
	}
	if got := FormatWaylandParentWindow("abc123"); got != "wayland:abc123" {
		t.Fatalf("FormatWaylandParentWindow = %q, want wayland:abc123", got)
	}
	if got := FormatWaylandParentWindow("wayland:already"); got != "wayland:already" {
		t.Fatalf("FormatWaylandParentWindow prefixed = %q, want wayland:already", got)
	}
	if got := FormatWaylandParentWindow(""); got != "" {
		t.Fatalf("FormatWaylandParentWindow(\"\") = %q, want empty", got)
	}
	if got := FormatWaylandParentWindow("bad\x00id"); got != "" {
		t.Fatalf("FormatWaylandParentWindow(NUL) = %q, want empty", got)
	}
	for _, bad := range []string{"wayland:", "bad\xffid", "wayland:\xff"} {
		if got := FormatWaylandParentWindow(bad); got != "" {
			t.Fatalf("FormatWaylandParentWindow(%q) = %q, want empty", bad, got)
		}
	}
	for _, bad := range []string{"bad\x00parent", "wayland:", "x11:", "wayland:\xff"} {
		if got := sanitizePortalParentWindow(bad); got != "" {
			t.Fatalf("sanitizePortalParentWindow(%q) = %q, want empty", bad, got)
		}
	}
	if got := sanitizePortalParentWindow("wayland:ok"); got != "wayland:ok" {
		t.Fatalf("sanitizePortalParentWindow(valid) = %q, want wayland:ok", got)
	}
}

func TestEncodeFileChooserFiltersAndPath(t *testing.T) {
	filters := encodeFileChooserFilters([]string{".md", "txt", "  *.json ", "", "bad/ext"})
	want := []PortalFileFilter{{
		Label: "*.md, *.txt, *.json",
		Rules: []PortalFilterRule{
			{Kind: 0, Pattern: "*.md"},
			{Kind: 0, Pattern: "*.txt"},
			{Kind: 0, Pattern: "*.json"},
		},
	}}
	if !reflect.DeepEqual(filters, want) {
		t.Fatalf("filters = %+v, want %+v", filters, want)
	}
	if got := encodeFileChooserFilters(nil); got != nil {
		t.Fatalf("nil suffixes gave %+v", got)
	}
	if got := encodePortalPath("/tmp/work/"); !bytes.Equal(got, []byte("/tmp/work\x00")) {
		t.Fatalf("encodePortalPath = %q", got)
	}
	if got := encodePortalPath(""); got != nil {
		t.Fatalf("empty encodePortalPath = %v", got)
	}
}

func TestDecodeFileURIs(t *testing.T) {
	uris := []string{
		"file:///home/ada/notes%20v2.md",
		"file://localhost/tmp/log.txt",
		"https://example.com/ignored",
		"file://remotehost/share/a.txt",
		"not-a-uri",
	}
	got := decodeFileURIs(uris)
	want := []string{"/home/ada/notes v2.md", "/tmp/log.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decodeFileURIs = %v, want %v", got, want)
	}
}
