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
	ExpectedWGSLSHA256 = "c54eb004121702d114e527e40edc627eaa281dca7abb83914e46b00a89c644ff"

	// ExpectedMSLSHA256 is the exact SHA-256 digest of the embedded shader_ambi.metal.
	ExpectedMSLSHA256 = "fcc9a2e66cca0525ab8a4c29ca106569ef9ddd574eff504be3c773d9db4ee252"
)

// EmbeddedMSLSHA256 returns the lowercase hex SHA-256 digest of the embedded MSL source.
func EmbeddedMSLSHA256() string {
	sum := sha256.Sum256([]byte(ambiMSLSource))
	return hex.EncodeToString(sum[:])
}
