package main

import (
	"debug/elf"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func makeFakeWPERuntime(t *testing.T, machine elf.Machine) string {
	t.Helper()
	root := t.TempDir()
	libDir := filepath.Join(root, "lib")
	libexecDir := filepath.Join(root, "libexec", "wpe-webkit-2.0")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(libexecDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestELF(t, filepath.Join(libDir, wpePrimarySONAME), elf.ET_DYN, machine)
	writeTestELF(t, filepath.Join(libDir, "libwpe-extra.so.0"), elf.ET_DYN, machine)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(wpePrimarySONAME, filepath.Join(libDir, "libWPEWebKit-2.0.so")); err != nil {
			t.Fatal(err)
		}
	}
	writeTestELF(t, filepath.Join(libexecDir, "WPEWebProcess"), elf.ET_EXEC, machine)
	writeTestELF(t, filepath.Join(libexecDir, "WPENetworkProcess"), elf.ET_EXEC, machine)
	if err := os.WriteFile(filepath.Join(root, "COPYING.LIB"), []byte("GNU LGPL 2.1 fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "PATCHES.md"), []byte("WEBKIT_EXEC_PATH relocation patch fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestCompleteWPEGateDisabled(t *testing.T) {
	wpeDir := makeFakeWPERuntime(t, elf.EM_X86_64)

	for _, s := range []spec{
		{Target: "darwin/arm64", Exe: "todo", ID: "com.example.todo", Version: "1.0.0", WGPU: os.Args[0], WithoutAccessKit: true, WPE: wpeDir},
		{Target: "windows/amd64", Exe: "todo", Version: "1.0.0", WGPU: os.Args[0], WithoutWebView2: true, WithoutAccessKit: true, WPE: wpeDir},
		{Target: "linux/amd64", Exe: "todo", Version: "1.0.0", WGPU: os.Args[0], WithoutAccessKit: true, WPE: wpeDir},
		{Target: "linux/arm64", Exe: "todo", Version: "1.0.0", WGPU: os.Args[0], WithoutAccessKit: true, WPE: wpeDir},
	} {
		err := s.complete()
		if !errors.Is(err, errWPEBundlingDisabled) {
			t.Errorf("%s -wpe complete() = %v, want errWPEBundlingDisabled", s.Target, err)
		}
		if err == nil || !strings.Contains(err.Error(), "alpha.1") || !strings.Contains(err.Error(), "disabled") {
			t.Errorf("%s -wpe err message lacked clear gate explanation: %v", s.Target, err)
		}
	}

	// Fresh machine without any installed runtime deps must still see errWPEBundlingDisabled first.
	t.Chdir(t.TempDir())
	for _, s := range []spec{
		{Target: "linux/amd64", Exe: "todo", Version: "1.0.0", WPE: wpeDir},
		{Target: "windows/amd64", Exe: "todo", Version: "1.0.0", ID: "com.example.todo", WPE: wpeDir},
	} {
		if err := s.complete(); !errors.Is(err, errWPEBundlingDisabled) {
			t.Errorf("%s clean env complete() with -wpe = %v, want errWPEBundlingDisabled before dependency lookup", s.Target, err)
		}
	}

	// End-to-end run() must also reject -wpe before staging or building.
	outDir := filepath.Join(t.TempDir(), "dist")
	s := spec{Target: "linux/amd64", Exe: "todo", Version: "1.0.0", WGPU: os.Args[0], WithoutAccessKit: true, WPE: wpeDir, Out: outDir}
	if _, err := run(s, ".", ""); !errors.Is(err, errWPEBundlingDisabled) {
		t.Fatalf("run() with -wpe = %v, want errWPEBundlingDisabled", err)
	}
	if _, err := os.Stat(outDir); !os.IsNotExist(err) {
		t.Fatalf("run() created output directory despite -wpe gate: %v", err)
	}
}

func TestPackageLinuxRejectsWPE(t *testing.T) {
	for arch, machine := range map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64} {
		t.Run(arch, func(t *testing.T) {
			s, bin := testSpec(t, "linux/"+arch)
			writeTestELF(t, bin, elf.ET_EXEC, machine)
			writeTestELF(t, s.WGPU, elf.ET_DYN, machine)
			s.WithoutAccessKit = true
			s.Deb = true
			s.WPE = makeFakeWPERuntime(t, machine)

			if _, err := packageLinux(s, bin); !errors.Is(err, errWPEBundlingDisabled) {
				t.Fatalf("packageLinux(%s) with -wpe = %v, want errWPEBundlingDisabled", arch, err)
			}
			if _, err := buildBundle(s, ".", "-s -w", t.TempDir()); !errors.Is(err, errWPEBundlingDisabled) {
				t.Fatalf("buildBundle(%s) with -wpe = %v, want errWPEBundlingDisabled", arch, err)
			}
			entries, err := os.ReadDir(s.Out)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("gated -wpe wrote artifacts to %s: %v", s.Out, entries)
			}
		})
	}
}

func TestWPESecurityAndValidationEdgeCases(t *testing.T) {
	t.Run("public_entry_points_block_valid_tree", func(t *testing.T) {
		root := makeFakeWPERuntime(t, elf.EM_X86_64)
		if err := validateWPEDir(root); !errors.Is(err, errWPEBundlingDisabled) {
			t.Fatalf("validateWPEDir(valid) = %v, want errWPEBundlingDisabled", err)
		}
		if _, _, err := collectLinuxWPE(root, elf.EM_X86_64); !errors.Is(err, errWPEBundlingDisabled) {
			t.Fatalf("collectLinuxWPE(valid) = %v, want errWPEBundlingDisabled", err)
		}
	})

	t.Run("rejects_directory_at_required_file_paths", func(t *testing.T) {
		root := makeFakeWPERuntime(t, elf.EM_X86_64)
		helper := filepath.Join(root, "libexec", "wpe-webkit-2.0", "WPENetworkProcess")
		if err := os.Remove(helper); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(helper, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := validateWPEDirLayout(root); err == nil || !strings.Contains(err.Error(), "must be a file") {
			t.Fatalf("directory helper err = %v, want directory rejection", err)
		}
	})

	t.Run("rejects_wrong_arch_elf", func(t *testing.T) {
		root := makeFakeWPERuntime(t, elf.EM_AARCH64)
		if _, _, err := collectLinuxWPETree(root, elf.EM_X86_64); err == nil || !strings.Contains(err.Error(), "ELF machine") {
			t.Fatalf("wrong arch err = %v, want ELF machine mismatch", err)
		}
	})

	t.Run("rejects_core_library_name_collision", func(t *testing.T) {
		for _, conflict := range []string{"libwgpu_native.so", "libaccesskit.so", "libaccesskit.so.VERSION"} {
			root := makeFakeWPERuntime(t, elf.EM_X86_64)
			p := filepath.Join(root, "lib", conflict)
			if err := os.WriteFile(p, []byte("collide"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, _, err := collectLinuxWPETree(root, elf.EM_X86_64); err == nil || !strings.Contains(err.Error(), "conflicts with core runtime library") {
				t.Fatalf("%s collision err = %v", conflict, err)
			}
		}
	})

	if runtime.GOOS == "windows" {
		return
	}

	t.Run("rejects_directory_symlink_root", func(t *testing.T) {
		root := makeFakeWPERuntime(t, elf.EM_X86_64)
		realLib := filepath.Join(root, "real-lib")
		if err := os.Rename(filepath.Join(root, "lib"), realLib); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realLib, filepath.Join(root, "lib")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := collectLinuxWPETree(root, elf.EM_X86_64); err == nil || !strings.Contains(err.Error(), "directory symlink") {
			t.Fatalf("symlink lib dir err = %v", err)
		}
	})

	t.Run("rejects_absolute_and_escaping_symlinks_allows_in_package", func(t *testing.T) {
		// Absolute POSIX symlink rejected.
		rootAbs := makeFakeWPERuntime(t, elf.EM_X86_64)
		if err := os.Symlink("/usr/lib/libfoo.so", filepath.Join(rootAbs, "lib", "libabs.so")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := collectLinuxWPETree(rootAbs, elf.EM_X86_64); err == nil || !strings.Contains(err.Error(), "absolute symlink") {
			t.Fatalf("abs symlink err = %v", err)
		}

		// Relative symlink escaping package root rejected.
		rootEsc := makeFakeWPERuntime(t, elf.EM_X86_64)
		if err := os.Symlink("../../outside.so", filepath.Join(rootEsc, "lib", "libesc.so")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := collectLinuxWPETree(rootEsc, elf.EM_X86_64); err == nil || !strings.Contains(err.Error(), "escapes package root") {
			t.Fatalf("escaping symlink err = %v", err)
		}

		// In-package relative cross-subdir symlink allowed and emitted with slash Link.
		rootOK := makeFakeWPERuntime(t, elf.EM_X86_64)
		if err := os.Symlink("../libexec/wpe-webkit-2.0/WPEWebProcess", filepath.Join(rootOK, "lib", "helper-link")); err != nil {
			t.Fatal(err)
		}
		_, aux, err := collectLinuxWPETree(rootOK, elf.EM_X86_64)
		if err != nil {
			t.Fatalf("in-package symlink rejected: %v", err)
		}
		found := false
		for _, e := range aux {
			if e.Name == "lib/helper-link" && e.Link == "../libexec/wpe-webkit-2.0/WPEWebProcess" {
				found = true
			}
		}
		if !found {
			t.Fatalf("in-package symlink missing from aux entries: %+v", aux)
		}
	})
}
