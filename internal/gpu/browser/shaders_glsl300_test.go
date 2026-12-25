package browser

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
)

var (
	lowerHex64RE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	staticImportRE = regexp.MustCompile(`(?m)^\s*import\b`)
)

// TestWebGL2ShadersAssetsAndDigests checks the embedded ES module digests
// against ExpectedWGSLSHA256 and ExpectedWebGL2ShadersJSSHA256 so pure-Go CI
// catches accidental drift without invoking Rust/naga.
func TestWebGL2ShadersAssetsAndDigests(t *testing.T) {
	const wantWGSL = "c54eb004121702d114e527e40edc627eaa281dca7abb83914e46b00a89c644ff"
	if ExpectedWGSLSHA256 != wantWGSL {
		t.Fatalf("ExpectedWGSLSHA256 = %q, want %q", ExpectedWGSLSHA256, wantWGSL)
	}
	if !lowerHex64RE.MatchString(ExpectedWGSLSHA256) {
		t.Fatalf("ExpectedWGSLSHA256 is not 64-char lowercase hex: %q", ExpectedWGSLSHA256)
	}
	if !lowerHex64RE.MatchString(ExpectedWebGL2ShadersJSSHA256) {
		t.Fatalf("ExpectedWebGL2ShadersJSSHA256 is not 64-char lowercase hex: %q", ExpectedWebGL2ShadersJSSHA256)
	}
	sum := sha256.Sum256([]byte(WebGL2ShadersJS))
	gotJS := hex.EncodeToString(sum[:])
	if gotJS != ExpectedWebGL2ShadersJSSHA256 {
		t.Fatalf("sha256(WebGL2ShadersJS) = %s, want %s", gotJS, ExpectedWebGL2ShadersJSSHA256)
	}
	if !strings.Contains(WebGL2ShadersJS, `export const EXPECTED_WGSL_SHA256 = "`+wantWGSL+`";`) {
		t.Fatal("WebGL2ShadersJS missing EXPECTED_WGSL_SHA256 export")
	}
	if !strings.Contains(WebGL2ShadersJS, "export function sha256Hex(") {
		t.Fatal("WebGL2ShadersJS missing sha256Hex export")
	}
	if !strings.Contains(WebGL2ShadersJS, "export const PROGRAMS = Object.freeze(") {
		t.Fatal("WebGL2ShadersJS missing frozen PROGRAMS export")
	}
	if strings.Contains(WebGL2ShadersJS, "EXPECTED_GLSL_SHA256") {
		t.Fatal("WebGL2ShadersJS must not contain EXPECTED_GLSL_SHA256")
	}
	if staticImportRE.MatchString(WebGL2ShadersJS) {
		t.Fatal("WebGL2ShadersJS must contain zero static external imports")
	}
}
