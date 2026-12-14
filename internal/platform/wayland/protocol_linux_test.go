//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

// Compile the scanner's tables independently of our generator. Traverse the
// native ABI, including null argument types and cross-protocol references.
func TestProtocolTablesMatchScanner(t *testing.T) {
	for _, tool := range []string{"wayland-scanner", "cc"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("AMBI_WAYLAND_TESTS") != "" {
				t.Fatal(err)
			}
			t.Skip(tool + " unavailable")
		}
	}
	dir := t.TempDir()
	files, err := filepath.Glob("protocol/*.xml")
	if err != nil || len(files) == 0 {
		t.Fatal("protocol XML missing", err)
	}
	if descriptions().interfaces["zwp_input_method_manager_v2"] != nil {
		testFiles, err := filepath.Glob("protocol/test/*.xml")
		if err != nil || len(testFiles) == 0 {
			t.Fatal("test protocol XML missing", err)
		}
		files = append(files, testFiles...)
	}
	args := []string{"-shared", "-fPIC", "-Wl,-Bsymbolic", "-o", filepath.Join(dir, "scanner.so")}
	for _, file := range files {
		out := filepath.Join(dir, filepath.Base(file)+".c")
		if b, err := exec.Command("wayland-scanner", "public-code", file, out).CombinedOutput(); err != nil {
			t.Fatalf("wayland-scanner: %v: %s", err, b)
		}
		args = append(args, out)
	}
	if b, err := exec.Command("cc", args...).CombinedOutput(); err != nil {
		if os.Getenv("AMBI_WAYLAND_TESTS") == "" && !headerAvailable() {
			t.Skip("wayland development headers unavailable")
		}
		t.Fatalf("compile scanner oracle: %v: %s", err, b)
	}
	lib, err := purego.Dlopen(filepath.Join(dir, "scanner.so"), purego.RTLD_LOCAL|purego.RTLD_NOW)
	if err != nil {
		t.Fatal(err)
	}
	defer purego.Dlclose(lib)
	for name, got := range descriptions().interfaces {
		addr, err := purego.Dlsym(lib, name+"_interface")
		if err != nil {
			t.Fatal(err)
		}
		want := (*wlInterface)(address(addr))
		if unix.BytePtrToString(got.name) != unix.BytePtrToString(want.name) || got.version != want.version || got.methodCount != want.methodCount || got.eventCount != want.eventCount {
			t.Fatalf("%s: interface header differs", name)
		}
		checkMessages(t, name, got.methods, want.methods, got.methodCount)
		checkMessages(t, name, got.events, want.events, got.eventCount)
	}
}
func headerAvailable() bool {
	return exec.Command("cc", "-E", "-include", "wayland-util.h", "-x", "c", "/dev/null").Run() == nil
}
func checkMessages(t *testing.T, name string, got, want *wlMessage, count int32) {
	t.Helper()
	if (got == nil) != (want == nil) {
		t.Fatalf("%s: null message table mismatch", name)
	}
	for i, g := range unsafe.Slice(got, count) {
		w := unsafe.Slice(want, count)[i]
		sig := unix.BytePtrToString(w.signature)
		if unix.BytePtrToString(g.name) != unix.BytePtrToString(w.name) || unix.BytePtrToString(g.signature) != sig {
			t.Fatalf("%s opcode %d: name or signature mismatch", name, i)
		}
		n := 0
		for _, c := range sig {
			if c >= 'a' && c <= 'z' {
				n++
			}
		}
		for j, typ := range unsafe.Slice(w.types, n) {
			gotType := unsafe.Slice(g.types, n)[j]
			if (typ == nil) != (gotType == nil) || typ != nil && unix.BytePtrToString(typ.name) != unix.BytePtrToString(gotType.name) {
				t.Fatalf("%s opcode %d: argument %d type differs", name, i, j)
			}
		}
	}
}
