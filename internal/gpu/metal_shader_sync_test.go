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
		t.Fatalf("WGSL shaderSource sha256 = %s, want %s; run go generate ./internal/gpu/metalnative to regenerate shader_ambi.metal and shader_digest.go",
			gotWGSL, metalnative.ExpectedWGSLSHA256)
	}
	if gotMSL := metalnative.EmbeddedMSLSHA256(); gotMSL != metalnative.ExpectedMSLSHA256 {
		t.Fatalf("embedded MSL sha256 = %s, want %s; run go generate ./internal/gpu/metalnative to regenerate shader_ambi.metal and shader_digest.go",
			gotMSL, metalnative.ExpectedMSLSHA256)
	}
}
