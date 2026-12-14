// Command wgpunative regenerates the native wgpu bindings and ABI tests.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

const (
	bindingFile = "native_bindings_generated.go"
	layoutFile  = "native_layout_test.go"
)

type headers struct {
	directory string
	version   string
}

func encodeVersion(version string) (uint32, error) {
	parts := strings.Split(strings.TrimPrefix(version, "v"), ".")
	if len(parts) != 4 {
		return 0, fmt.Errorf("expected four wgpu version components, got %q", version)
	}
	var code uint32
	for _, part := range parts {
		number, err := strconv.ParseUint(part, 10, 8)
		if err != nil {
			return 0, fmt.Errorf("invalid wgpu version %q: %w", version, err)
		}
		code = code<<8 | uint32(number)
	}
	return code, nil
}

func installedHeaders(root string) (headers, error) {
	var invalid error
	for _, target := range nativedeps.Targets() {
		pkg, ok := nativedeps.Lookup(nativedeps.ComponentWGPU, target)
		if !ok {
			continue
		}
		directory := nativedeps.InstallDir(root, pkg)
		include := filepath.Join(directory, "include")
		if _, err := os.Stat(include); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return headers{}, err
		}
		var failed error
		for _, file := range pkg.Files {
			if file.Path != "VERSION" && !strings.HasPrefix(file.Path, "include/webgpu/") {
				continue
			}
			if err := nativedeps.VerifyFile(filepath.Join(directory, filepath.FromSlash(file.Path)), file.SHA256); err != nil {
				failed = fmt.Errorf("wgpu %s: verify %s: %w", target, file.Path, err)
				break
			}
		}
		if failed == nil {
			return headers{include, pkg.Version}, nil
		}
		invalid = errors.Join(invalid, failed)
	}
	if invalid != nil {
		return headers{}, invalid
	}
	return headers{}, errors.New("pinned wgpu headers not installed; run scripts/fetch-wgpu.sh")
}

func (h headers) clang(source, target, stub string, args ...string) ([]byte, error) {
	common := []string{"-target", target, "-ffreestanding", "-isystem", stub, "-I", h.directory, "-x", "c"}
	cmd := exec.Command("clang", append(append(common, args...), "-")...)
	cmd.Stdin = strings.NewReader(source)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("clang for %s: %w", target, err)
	}
	return out, nil
}

func run(root, command string) error {
	switch command {
	case "bindings", "layout", "all":
	default:
		return fmt.Errorf("unknown subcommand %q; want bindings, layout or all", command)
	}
	h, err := installedHeaders(root)
	if err != nil {
		return err
	}
	stub, err := os.MkdirTemp("", "ambi-wgpu-headers-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stub)
	// The header includes math.h, which isn't needed for these freestanding probes.
	if err := os.WriteFile(filepath.Join(stub, "math.h"), nil, 0644); err != nil {
		return err
	}
	var bindingsData, layoutData []byte
	if command != "layout" {
		bindingsData, err = generateBindings(h, stub)
		if err != nil {
			return err
		}
	}
	if command != "bindings" {
		layoutData, err = generateLayout(h, stub)
		if err != nil {
			return err
		}
	}
	// Generate both products before replacing either when running all.
	out := filepath.Join(root, "internal", "gpu", "wgpunative")
	if bindingsData != nil {
		if err := writeGenerated(filepath.Join(out, bindingFile), bindingsData); err != nil {
			return err
		}
	}
	if layoutData != nil {
		return writeGenerated(filepath.Join(out, layoutFile), layoutData)
	}
	return nil
}

func writeGenerated(path string, contents []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = file.Chmod(0644)
	if err == nil {
		_, err = file.Write(contents)
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func main() {
	root := flag.String("root", ".", "ambi repository root")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: wgpunative [-root path] {bindings|layout|all}")
		os.Exit(2)
	}
	if err := run(*root, flag.Arg(0)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
