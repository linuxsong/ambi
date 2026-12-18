package gpu

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/metalnative"
)

func TestMetalPrecompiledShaderMatchesWGSLSource(t *testing.T) {
	sum := sha256.Sum256([]byte(shaderSource))
	gotWGSL := hex.EncodeToString(sum[:])
	if gotWGSL != metalnative.ExpectedWGSLSHA256 {
		t.Fatalf("WGSL shaderSource sha256 = %s, want %s; regenerate internal/gpu/metalnative/shader_ambi.metal from shaderSource and update digests in shader_digest.go",
			gotWGSL, metalnative.ExpectedWGSLSHA256)
	}
	if gotMSL := metalnative.EmbeddedMSLSHA256(); gotMSL != metalnative.ExpectedMSLSHA256 {
		t.Fatalf("embedded MSL sha256 = %s, want %s; update ExpectedMSLSHA256 in shader_digest.go",
			gotMSL, metalnative.ExpectedMSLSHA256)
	}
}
