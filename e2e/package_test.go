package e2e

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestPackagedApp packages examples/todo with cmd/ambi-bundle (an .app on
// macOS, the tar.gz on Linux) and runs the packaged executable from a
// directory outside the repository without AMBI_WGPU_LIB, so wgpu-native
// must come from the package (Contents/Frameworks or ../lib).
func TestPackagedApp(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to open real windows")
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("Unix package test; Windows uses TestWindowsPackagedApp")
	}
	out := t.TempDir()
	args := []string{"run", "github.com/linuxsong/ambi/cmd/ambi-bundle",
		"-name", "Todos", "-id", "dev.ambi.e2e.todos", "-version", "1.0.0", "-o", out}
	if runtime.GOOS == "darwin" {
		// This test checks bundled GPU loading without optional test libraries.
		args = append(args, "-without-accesskit")
	}
	bundle := exec.Command("go", append(args, "github.com/linuxsong/ambi/examples/todo")...)
	bundle.Stderr = os.Stderr
	printed, err := bundle.Output()
	if err != nil {
		t.Fatalf("ambi-bundle: %v", err)
	}
	pkg := strings.Fields(string(printed))[0]
	var exe string
	switch runtime.GOOS {
	case "darwin":
		exe = filepath.Join(pkg, "Contents", "MacOS", "todo")
	case "linux":
		root := filepath.Join(out, "root")
		untar(t, pkg, root)
		exe = filepath.Join(root, "todo-1.0.0", "bin", "todo")
	}
	cmd := exec.Command(exe, "-file", "")
	cmd.Dir = t.TempDir()
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AMBI_WGPU_LIB=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "AMBI_AGENT=stdio")
	a := launch(t, cmd)
	a.hello(t)
	if obs := a.observe(t); obs.Tree.Find("todo/new") == nil {
		t.Fatal("packaged app shows no input")
	}
	a.shot(t, "packaged-todo") // a GPU-rendered frame: the library was found
}

// untar extracts a .tar.gz into dir.
func untar(t *testing.T, archive, dir string) {
	t.Helper()
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(dir, filepath.FromSlash(h.Name))
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(name, 0o755)
		case tar.TypeReg:
			if err = os.MkdirAll(filepath.Dir(name), 0o755); err == nil {
				var data []byte
				if data, err = io.ReadAll(tr); err == nil {
					err = os.WriteFile(name, data, os.FileMode(h.Mode)&0o777)
				}
			}
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}
