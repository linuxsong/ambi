package metalnative

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// ambiMSLSource is generated offline from internal/gpu/pipeline.go's WGSL
// shaderSource via Naga 29.0.3 targeting MSL 2.3.
//
//go:embed shader_ambi.metal
var ambiMSLSource string

const (
	// ExpectedWGSLSHA256 is the exact SHA-256 digest of internal/gpu's WGSL
	// shaderSource that matches the embedded ambiMSLSource.
	ExpectedWGSLSHA256 = "780c4572fc0a3060b16038c5d8cc80c141398ac824adcf4efe75b16aac377efe"

	// ExpectedMSLSHA256 is the exact SHA-256 digest of the embedded shader_ambi.metal.
	ExpectedMSLSHA256 = "5f16272426a217284aeac28ffed3053d5c2a5f660a8de67a3411961829a4acac"
)

// EmbeddedMSLSHA256 returns the lowercase hex SHA-256 digest of the embedded MSL source.
func EmbeddedMSLSHA256() string {
	sum := sha256.Sum256([]byte(ambiMSLSource))
	return hex.EncodeToString(sum[:])
}
