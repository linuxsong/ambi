package gpu

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/d3d11native"
	"github.com/linuxsong/ambi/internal/gpu/vulkannative"
)

func TestD3D11PrecompiledDXBCMatchesWGSLAndSPIRV(t *testing.T) {
	sum := sha256.Sum256([]byte(shaderSource))
	gotWGSL := hex.EncodeToString(sum[:])
	if gotWGSL != d3d11native.ExpectedWGSLSHA256 {
		t.Fatalf("WGSL shaderSource sha256 = %s, want %s; regenerate DXBC assets with internal/gen/wgsl2dxbc",
			gotWGSL, d3d11native.ExpectedWGSLSHA256)
	}
	if d3d11native.ExpectedWGSLSHA256 != vulkannative.ExpectedWGSLSHA256 {
		t.Fatalf("WGSL digest drift: d3d11native=%s vulkannative=%s",
			d3d11native.ExpectedWGSLSHA256, vulkannative.ExpectedWGSLSHA256)
	}
	if d3d11native.ExpectedSPIRVSHA256 != vulkannative.ExpectedSPIRVSHA256 {
		t.Fatalf("SPIR-V digest drift: d3d11native=%s vulkannative=%s",
			d3d11native.ExpectedSPIRVSHA256, vulkannative.ExpectedSPIRVSHA256)
	}

	entries := []struct {
		stage string
		entry string
	}{
		{"fragment", "fs_atlas"},
		{"fragment", "fs_glyph"},
		{"fragment", "fs_grad_mask"},
		{"fragment", "fs_image"},
		{"fragment", "fs_layer"},
		{"fragment", "fs_quad"},
		{"fragment", "fs_shadow"},
		{"vertex", "vs_glyph"},
		{"vertex", "vs_grad_mask"},
		{"vertex", "vs_image"},
		{"vertex", "vs_layer"},
		{"vertex", "vs_quad"},
		{"vertex", "vs_shadow"},
	}
	blobs := make(map[string][]byte, len(entries))
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		path := filepath.Join("d3d11native", "dxbc", e.stage+"_"+e.entry+".dxbc")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if len(data) < 32 || string(data[:4]) != "DXBC" || binary.LittleEndian.Uint32(data[24:28]) != uint32(len(data)) {
			t.Fatalf("invalid DXBC header in %s", path)
		}
		k := e.stage + ":" + e.entry
		blobs[k] = data
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	_, _ = h.Write([]byte("ambi-dxbc-v1\n"))
	for _, k := range keys {
		data := blobs[k]
		_, _ = h.Write([]byte(k + "\n" + strconv.Itoa(len(data)) + "\n"))
		_, _ = h.Write(data)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != d3d11native.ExpectedDXBCSHA256 {
		t.Fatalf("canonical DXBC sha256 = %s, want %s", got, d3d11native.ExpectedDXBCSHA256)
	}
}
