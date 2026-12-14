package linuxdesktop

import (
	"reflect"
	"strings"
	"testing"
)

func TestPortalFileTransferPureHelpers(t *testing.T) {
	if key, err := ParsePortalFileTransferKey([]byte("  portal-key-42\x00trailing\r\n")); err != nil || key != "portal-key-42" {
		t.Fatalf("ParsePortalFileTransferKey = (%q, %v), want %q", key, err, "portal-key-42")
	}
	for _, bad := range [][]byte{
		nil,
		[]byte("  \t\r\n "),
		[]byte("bad\nline"),
		[]byte(strings.Repeat("k", maxFileTransferKeyBytes+1)),
	} {
		if key, err := ParsePortalFileTransferKey(bad); err == nil {
			t.Errorf("ParsePortalFileTransferKey(%q) = (%q, nil), want error", bad, key)
		}
	}

	in := []string{
		"/run/user/1000/doc/abc/../abc/hello.txt",
		"file:///run/user/1000/doc/abc/hello.txt",
		"file:///run/user/1000/doc/def/%E4%B8%AD%E6%96%87.md",
		"file://remote-host/share/ignored.txt",
		"relative/not-allowed.txt",
		"/bad\x01ctrl/path",
		"has\x00nul",
		"   ",
	}
	want := []string{
		"/run/user/1000/doc/abc/hello.txt",
		"/run/user/1000/doc/def/中文.md",
	}
	if got := NormalizePortalTransferredPaths(in); !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizePortalTransferredPaths = %q, want %q", got, want)
	}
}
