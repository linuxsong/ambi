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
	ExpectedWGSLSHA256 = "7f0acc09d9926d4d523c44ee2a547bb4a6f4f867ed240b48084a2d8174f964ea"

	// ExpectedMSLSHA256 is the exact SHA-256 digest of the embedded shader_ambi.metal.
	ExpectedMSLSHA256 = "45085d810befc0d49004aa649aa47149c5eead7df243286d315fc287e1362514"
)

// EmbeddedMSLSHA256 returns the lowercase hex SHA-256 digest of the embedded MSL source.
func EmbeddedMSLSHA256() string {
	sum := sha256.Sum256([]byte(ambiMSLSource))
	return hex.EncodeToString(sum[:])
}
