//go:build js && wasm

package browser

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strings"
	"syscall/js"
	"testing"
)

func loadWebGL2ShadersModule(t *testing.T) js.Value {
	t.Helper()
	b64 := base64.StdEncoding.EncodeToString([]byte(WebGL2ShadersJS))
	script := `
(function(b64) {
  globalThis.__ambiLoadWebGL2Shaders = async function() {
    globalThis.__ambiWebGL2ShadersMod = await import('data:text/javascript;base64,' + b64);
  };
})(` + "'" + b64 + "'" + `);
`
	js.Global().Call("eval", script)
	done := make(chan string, 1)
	thenFn := js.FuncOf(func(_ js.Value, _ []js.Value) any {
		done <- ""
		return nil
	})
	catchFn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			done <- args[0].String()
		} else {
			done <- "module import rejected"
		}
		return nil
	})
	defer thenFn.Release()
	defer catchFn.Release()
	js.Global().Call("__ambiLoadWebGL2Shaders").Call("then", thenFn, catchFn)
	if errMsg := <-done; errMsg != "" {
		t.Fatalf("dynamic import of WebGL2ShadersJS failed: %s", errMsg)
	}
	mod := js.Global().Get("__ambiWebGL2ShadersMod")
	if mod.IsUndefined() || mod.IsNull() {
		t.Fatal("failed to dynamically import WebGL2ShadersJS")
	}
	return mod
}

func TestWebGL2ShadersJSModuleAndSHA256Vectors(t *testing.T) {
	mod := loadWebGL2ShadersModule(t)
	keysVal := js.Global().Get("Object").Call("keys", mod)
	gotExports := make([]string, keysVal.Length())
	for i := range keysVal.Length() {
		gotExports[i] = keysVal.Index(i).String()
	}
	slices.Sort(gotExports)
	wantExports := []string{"EXPECTED_WGSL_SHA256", "PROGRAMS", "sha256Hex"}
	if !slices.Equal(gotExports, wantExports) {
		t.Fatalf("module exports = %v, want %v", gotExports, wantExports)
	}
	if got := mod.Get("EXPECTED_WGSL_SHA256").String(); got != ExpectedWGSLSHA256 {
		t.Fatalf("EXPECTED_WGSL_SHA256 = %q, want %q", got, ExpectedWGSLSHA256)
	}

	// FIPS 180-4 NIST vectors plus UTF-8 multibyte, block boundaries, self-hash, and 1 MiB.
	cases := []struct {
		input string
		want  string
	}{
		{"", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{"abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq", "248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1"},
		{"你好，WebGL2🚀", ""},
		{strings.Repeat("a", 55), ""},
		{strings.Repeat("a", 56), ""},
		{strings.Repeat("a", 63), ""},
		{strings.Repeat("a", 64), ""},
		{strings.Repeat("a", 65), ""},
		{strings.Repeat("a", 119), ""},
		{strings.Repeat("a", 120), ""},
		{strings.Repeat("a", 128), ""},
		{strings.Repeat("a", 1<<20), ""},
		{WebGL2ShadersJS, ExpectedWebGL2ShadersJSSHA256},
	}
	for _, tc := range cases {
		want := tc.want
		if want == "" {
			sum := sha256.Sum256([]byte(tc.input))
			want = hex.EncodeToString(sum[:])
		}
		got := mod.Call("sha256Hex", tc.input).String()
		if got != want {
			t.Fatalf("sha256Hex(len=%d) = %s, want %s", len(tc.input), got, want)
		}
	}

	programs := mod.Get("PROGRAMS")
	if !js.Global().Get("Object").Call("isFrozen", programs).Bool() {
		t.Fatal("PROGRAMS must be frozen")
	}
	wantKeys := []string{
		"vs_quad:fs_quad",
		"vs_glyph:fs_glyph",
		"vs_grad_mask:fs_grad_mask",
		"vs_shadow:fs_shadow",
		"vs_image:fs_image",
		"vs_layer:fs_layer",
		"vs_glyph:fs_atlas",
	}
	for _, key := range wantKeys {
		p := programs.Get(key)
		if p.IsUndefined() {
			t.Fatalf("missing program %s", key)
		}
		if !js.Global().Get("Object").Call("isFrozen", p).Bool() {
			t.Fatalf("program %s must be frozen", key)
		}
		if !strings.HasPrefix(p.Get("vertexGLSL").String(), "#version 300 es\n") {
			t.Fatalf("program %s vertexGLSL missing #version 300 es header", key)
		}
		if !strings.HasPrefix(p.Get("fragmentGLSL").String(), "#version 300 es\n") {
			t.Fatalf("program %s fragmentGLSL missing #version 300 es header", key)
		}
		if p.Get("fbFlipUniform").String() != "u_fb_flip" {
			t.Fatalf("program %s fbFlipUniform = %q, want u_fb_flip", key, p.Get("fbFlipUniform").String())
		}
		if !p.Get("usesFragCoord").IsUndefined() {
			t.Fatalf("program %s must not export removed usesFragCoord field", key)
		}
		for _, field := range []string{"vertexAttribs", "uniformBlocks", "fragmentOutputs"} {
			arr := p.Get(field)
			if arr.IsUndefined() || arr.Length() == 0 {
				t.Fatalf("program %s %s must be non-empty", key, field)
			}
			if !js.Global().Get("Object").Call("isFrozen", arr).Bool() {
				t.Fatalf("program %s %s must be frozen", key, field)
			}
		}
		attribs := p.Get("vertexAttribs")
		for i := range attribs.Length() {
			a := attribs.Index(i)
			if !a.Get("usedInFragment").IsUndefined() {
				t.Fatalf("program %s vertexAttribs[%d] must not export removed usedInFragment field", key, i)
			}
		}
	}
}
