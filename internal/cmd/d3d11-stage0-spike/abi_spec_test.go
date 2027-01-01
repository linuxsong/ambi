package main

import (
	goparser "go/parser"
	gotoken "go/token"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestCOMInterfaceHierarchyAndWhitelist(t *testing.T) {
	byName := make(map[string]comInterfaceSpec, len(comInterfaces))
	for _, spec := range comInterfaces {
		if _, dup := byName[spec.name]; dup {
			t.Fatalf("duplicate interface spec %s", spec.name)
		}
		if spec.parent == "" {
			if spec.ownMethods != spec.totalSlots {
				t.Fatalf("root interface %s own=%d != total=%d", spec.name, spec.ownMethods, spec.totalSlots)
			}
		} else {
			parent, ok := byName[spec.parent]
			if !ok {
				t.Fatalf("interface %s references unknown parent %s", spec.name, spec.parent)
			}
			if parent.totalSlots+spec.ownMethods != spec.totalSlots {
				t.Fatalf("interface %s slots mismatch: parent(%d)+own(%d) != total(%d)",
					spec.name, parent.totalSlots, spec.ownMethods, spec.totalSlots)
			}
		}
		byName[spec.name] = spec
	}

	seen := make(map[string]bool, len(comABIWhitelist))
	for _, m := range comABIWhitelist {
		if seen[m.key()] {
			t.Fatalf("duplicate whitelist entry %s", m.key())
		}
		seen[m.key()] = true
		iface, ok := byName[m.iface]
		if !ok {
			t.Fatalf("whitelist method %s references unknown interface %s", m.key(), m.iface)
		}
		if m.slot < 0 || m.slot >= iface.totalSlots {
			t.Fatalf("whitelist method %s slot=%d out of range [0,%d)", m.key(), m.slot, iface.totalSlots)
		}
		if m.allowed && (m.hasScalarFloat || m.hasByValStruct) {
			t.Fatalf("allowed method %s violates no-scalar-float / no-byval-struct rule", m.key())
		}
		if m.allowed && !m.oracleVerified {
			t.Fatalf("allowed method %s must be oracleVerified", m.key())
		}
		if (m.method == "SetOffsetX" || m.method == "SetOffsetY") && m.allowed {
			t.Fatalf("scalar-float method %s must stay forbidden", m.key())
		}
	}
	if len(expectedStructs) != 23 {
		t.Fatalf("expectedStructs len=%d, want 23", len(expectedStructs))
	}
}

func TestABIOracleSnapshot(t *testing.T) {
	snap, err := loadEmbeddedABIOracleSnapshot()
	if err != nil {
		t.Fatalf("loadEmbeddedABIOracleSnapshot: %v", err)
	}
	allowPending := os.Getenv("AMBI_ALLOW_PENDING_ABI_ORACLE") == "1"
	if err := validateABIOracleSnapshot(snap, allowPending); err != nil {
		t.Fatalf("validateABIOracleSnapshot(allowPending=%v): %v", allowPending, err)
	}

	// Verify strict mode rejects pending_msvc_ci snapshots unconditionally.
	pendingCopy := *snap
	pendingCopy.OracleStatus = "pending_msvc_ci"
	if err := validateABIOracleSnapshot(&pendingCopy, false); err == nil {
		t.Fatal("expected validateABIOracleSnapshot to reject pending_msvc_ci without opt-in")
	}

	// Verify msvc_verified snapshots require non-empty MSVC and SDK versions.
	noMSVC := *snap
	noMSVC.OracleStatus = "msvc_verified"
	noMSVC.MSVCVersion = ""
	noMSVC.SDKVersion = "10.0.26100.0"
	if err := validateABIOracleSnapshot(&noMSVC, false); err == nil || !strings.Contains(err.Error(), "msvc_version") {
		t.Fatalf("expected msvc_version error, got %v", err)
	}

	noSDK := *snap
	noSDK.OracleStatus = "msvc_verified"
	noSDK.MSVCVersion = "14.52.37025"
	noSDK.SDKVersion = ""
	if err := validateABIOracleSnapshot(&noSDK, false); err == nil || !strings.Contains(err.Error(), "sdk_version") {
		t.Fatalf("expected sdk_version error, got %v", err)
	}
}

func TestDisplayColorABIRequiresCompleteProbeSet(t *testing.T) {
	// Exercise the additive checks independently of MSVC snapshot provenance.
	if err := validateDisplayColorABI(&abiOracleSnapshot{}); err == nil {
		t.Fatal("accepted an empty display color snapshot")
	}
	snap := abiOracleSnapshot{
		Slots: displayColorSlots, IIDs: displayColorIIDs,
		Structs: displayColorStructs, Constants: maps.Clone(displayColorConstants),
	}
	if err := validateDisplayColorABI(&snap); err != nil {
		t.Fatal(err)
	}
	delete(snap.Constants, "DISPLAYCONFIG_ADVANCED_COLOR_MODE_SDR")
	if err := validateDisplayColorABI(&snap); err == nil {
		t.Fatal("accepted a missing zero-valued mode")
	}
	if err := validateDisplayColorABI(&abiOracleSnapshot{Structs: displayColorStructs}); err == nil {
		t.Fatal("accepted a partial display color snapshot")
	}
}

func TestPackageImportBoundaries(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := gotoken.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", name, err)
		}
		isWindowsOnly := strings.HasSuffix(name, "_windows.go") ||
			strings.HasSuffix(name, "_windows_test.go") ||
			strings.Contains(string(src[:min(len(src), 160)]), "//go:build windows")

		file, err := goparser.ParseFile(fset, name, src, goparser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("Unquote(%s): %v", name, err)
			}
			isStdlib := !strings.Contains(path, ".")
			if isWindowsOnly {
				if !isStdlib && path != "golang.org/x/sys/windows" {
					t.Fatalf("%s imports disallowed package %q", name, path)
				}
				continue
			}
			if !isStdlib {
				t.Fatalf("non-Windows file %s imports non-stdlib package %q", name, path)
			}
		}
	}
	// Spot-check that forbidden production packages are absent from whitelist keys.
	if slices.Contains(sortedAlwaysRequiredSlotKeys(), "IDCompositionVisual.SetOffsetX") {
		t.Fatal("SetOffsetX must never be required")
	}
}
