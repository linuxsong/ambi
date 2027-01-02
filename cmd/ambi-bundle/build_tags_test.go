package main

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestQuotedSplit(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
			want []string
		}{
			{"empty", "", nil},
			{"whitespace_only", " \t\r\n ", nil},
			{"plain_fields", "  -mod=readonly\t-tags=foo,bar\n-v\r ", []string{"-mod=readonly", "-tags=foo,bar", "-v"}},
			{"double_quoted_with_spaces", `"-tags=foo bar" -v`, []string{"-tags=foo bar", "-v"}},
			{"single_quoted_with_spaces", `'-tags=foo bar' -v`, []string{"-tags=foo bar", "-v"}},
			{"quotes_inside_quotes", `"-tags='a,b' c" '-ldflags="-s -w"'`, []string{"-tags='a,b' c", `-ldflags="-s -w"`}},
			{"internal_quote_unquoted_token", `-tags="foo"`, []string{`-tags="foo"`}},
			{"adjacent_after_closing_quote", `'a'b`, []string{"a", "b"}},
			{"empty_quotes", `"" ''`, []string{"", ""}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := quotedSplit(tc.in)
				if err != nil {
					t.Fatalf("quotedSplit(%q) unexpected err: %v", tc.in, err)
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("quotedSplit(%q) = %#v, want %#v", tc.in, got, tc.want)
				}
			})
		}
	})

	t.Run("unterminated", func(t *testing.T) {
		for _, in := range []string{`"-tags=foo`, `'-tags=foo`, `-v "unterminated`} {
			if _, err := quotedSplit(in); err == nil || !strings.Contains(err.Error(), "unterminated") {
				t.Errorf("quotedSplit(%q) = %v, want unterminated error", in, err)
			}
		}
	})
}

func TestParseTagsFlagValue(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
			want []string
		}{
			{"empty", "", nil},
			{"comma_list_skips_empty", ",a,,b,c,", []string{"a", "b", "c"}},
			{"space_list", "a b  c", []string{"a", "b", "c"}},
			{"single_quoted_comma_tag", `'a,b'`, []string{"a,b"}},
			{"quoted_and_plain", `'a,b' "c d" e`, []string{"a,b", "c d", "e"}},
			{"trailing_space_triggers_quoted_split", "a,b ", []string{"a,b"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := parseTagsFlagValue(tc.in)
				if err != nil {
					t.Fatalf("parseTagsFlagValue(%q) err: %v", tc.in, err)
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("parseTagsFlagValue(%q) = %#v, want %#v", tc.in, got, tc.want)
				}
			})
		}
	})

	t.Run("unterminated_quote", func(t *testing.T) {
		if _, err := parseTagsFlagValue(`'a,b`); err == nil {
			t.Fatal("expected error for unterminated quote in tags value")
		}
	})
}

func TestParseGOFLAGSTags(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
			want []string
		}{
			{"empty", "", nil},
			{"unrelated_flags_and_ldflags_ignored", `-mod=readonly -trimpath -ldflags=-tags=ignored "-gcflags=all=-N -l"`, nil},
			{"single_dash_comma", `-tags=foo,bar`, []string{"foo", "bar"}},
			{"double_dash_comma", `--tags=foo,bar`, []string{"foo", "bar"}},
			{"quoted_space_separated", `"-tags=foo bar"`, []string{"foo", "bar"}},
			{"single_quoted_tag_with_comma", `"-tags='a,b' c"`, []string{"a,b", "c"}},
			{"tag_value_with_equals", `-tags=a=b`, []string{"a=b"}},
			{"last_wins_override", `-tags=first --tags=second,third`, []string{"second", "third"}},
			{"last_wins_clears_when_empty", `-tags=first -tags=`, nil},
			{"coexists_with_mod_and_ldflags", `-mod=readonly -ldflags=-tags=ignored -tags=custom_caller_tag -v`, []string{"custom_caller_tag"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := parseGOFLAGSTags(tc.in)
				if err != nil {
					t.Fatalf("parseGOFLAGSTags(%q) unexpected err: %v", tc.in, err)
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("parseGOFLAGSTags(%q) = %#v, want %#v", tc.in, got, tc.want)
				}
			})
		}
	})

	t.Run("malformed_fail_closed", func(t *testing.T) {
		malformed := []struct {
			name string
			in   string
		}{
			{"space_separated_arg", `-tags foo,bar`},
			{"double_quoted_value_with_space", `-tags="foo bar"`},
			{"single_quoted_value_with_space", `-tags='foo bar'`},
			{"bare_single_dash_tags", `-tags`},
			{"bare_double_dash_tags", `--tags`},
			{"bare_tags_before_valid_tags", `-tags -tags=ok`},
			{"unterminated_outer_double_quote", `"-tags=foo`},
			{"unterminated_outer_single_quote", `'-tags=foo`},
			{"unterminated_inner_single_quote", `-tags='unterminated`},
			{"empty_double_quotes", `""`},
			{"empty_single_quotes", `''`},
			{"single_dash", `-`},
			{"double_dash", `--`},
			{"triple_dash_tags", `---tags=a`},
			{"dash_equals", `-=a`},
			{"double_dash_equals", `--=a`},
			{"bareword", `bareword`},
			{"trailing_bareword", `-tags=a bareword`},
		}
		for _, tc := range malformed {
			t.Run(tc.name, func(t *testing.T) {
				if got, err := parseGOFLAGSTags(tc.in); err == nil {
					t.Errorf("parseGOFLAGSTags(%q) = %#v, want error", tc.in, got)
				}
			})
		}
	})
}

func TestMergeGOFLAGSTags(t *testing.T) {
	got, err := mergeGOFLAGSTags(`"-tags='' alpha beta alpha"`, []string{"", "beta", "ambi_metal_native", "ambi_metal_native"})
	if err != nil {
		t.Fatalf("mergeGOFLAGSTags err: %v", err)
	}
	want := []string{"alpha", "beta", "ambi_metal_native"}
	if !slices.Equal(got, want) {
		t.Errorf("mergeGOFLAGSTags = %#v, want %#v", got, want)
	}
	if _, err := mergeGOFLAGSTags("-tags", []string{"ambi_metal_native"}); err == nil {
		t.Fatal("expected error propagation on malformed GOFLAGS")
	}
}

func TestFormatBuildTagsRoundTrip(t *testing.T) {
	t.Run("round_trip", func(t *testing.T) {
		cases := []struct {
			name     string
			tags     []string
			wantText string
		}{
			{"empty", nil, ""},
			{"plain_single", []string{"ambi_metal_native"}, "ambi_metal_native"},
			{"plain_multi", []string{"custom", "ambi_metal_native"}, "custom,ambi_metal_native"},
			{"single_with_comma_gets_trailing_space", []string{"a,b"}, "a,b "},
			{"multi_with_comma", []string{"a,b", "ambi_metal_native"}, "a,b ambi_metal_native"},
			{"space_in_tag", []string{"has space", "ambi_vulkan_native"}, "'has space' ambi_vulkan_native"},
			{"tab_in_tag", []string{"has\ttab"}, "'has\ttab'"},
			{"newline_in_tag", []string{"has\nline"}, "'has\nline'"},
			{"leading_double_quote", []string{`"quoted`}, `'"quoted'`},
			{"leading_single_quote", []string{`'quoted`}, `"'quoted"`},
			{"internal_single_and_double_quotes_unquoted", []string{`mid'and"quote`, "x"}, `mid'and"quote x`},
			{"internal_double_quote_single_elem", []string{`mid"quote`}, `mid"quote `},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				encoded, err := formatBuildTags(tc.tags)
				if err != nil {
					t.Fatalf("formatBuildTags(%#v) err: %v", tc.tags, err)
				}
				if encoded != tc.wantText {
					t.Errorf("formatBuildTags(%#v) = %q, want %q", tc.tags, encoded, tc.wantText)
				}
				decoded, err := parseTagsFlagValue(encoded)
				if err != nil {
					t.Fatalf("parseTagsFlagValue(%q) err: %v", encoded, err)
				}
				if !slices.Equal(decoded, tc.tags) {
					t.Errorf("round-trip(%#v) via %q = %#v", tc.tags, encoded, decoded)
				}
			})
		}
	})

	t.Run("unquotable_fail_closed", func(t *testing.T) {
		for _, tags := range [][]string{
			{`has' space"`},
			{`'leading"both`},
			{`"leading'both`},
		} {
			if got, err := formatBuildTags(tags); err == nil {
				t.Errorf("formatBuildTags(%#v) = %q, want error", tags, got)
			}
		}
	})
}

func TestLookupEnvLastAndResolveGOFLAGS(t *testing.T) {
	t.Run("lookup_env_last_case_sensitivity", func(t *testing.T) {
		env := []string{
			"GOFLAGS=-tags=first",
			"OTHER=1",
			"goflags=-tags=lower",
			"GOFLAGS=-tags=second",
			"GoFlags=-tags=mixed",
			"MALFORMED_NO_EQUALS",
		}
		if v, ok := lookupEnvLastCase(env, "GOFLAGS", false); !ok || v != "-tags=second" {
			t.Errorf("case-sensitive lookup = (%q, %v), want (-tags=second, true)", v, ok)
		}
		if v, ok := lookupEnvLastCase(env, "GOFLAGS", true); !ok || v != "-tags=mixed" {
			t.Errorf("case-insensitive lookup = (%q, %v), want (-tags=mixed, true)", v, ok)
		}
		if v, ok := lookupEnvLastCase([]string{"GOFLAGS="}, "GOFLAGS", false); !ok || v != "" {
			t.Errorf("empty value lookup = (%q, %v), want (\"\", true)", v, ok)
		}
		if v, ok := lookupEnvLastCase([]string{"OTHER=1", "MALFORMED_NO_EQUALS"}, "GOFLAGS", false); ok || v != "" {
			t.Errorf("missing key lookup = (%q, %v), want (\"\", false)", v, ok)
		}
		if v, ok := lookupEnvLast([]string{"GOFLAGS=-tags=a", "GOFLAGS=-tags=b"}, "GOFLAGS"); !ok || v != "-tags=b" {
			t.Errorf("lookupEnvLast = (%q, %v), want (-tags=b, true)", v, ok)
		}
	})

	t.Run("resolve_build_tags_arg_branches", func(t *testing.T) {
		// Empty injected returns "" immediately without inspecting GOFLAGS or invoking go.
		got, err := resolveBuildTagsArg([]string{"GOFLAGS=-tags"}, nil)
		if err != nil || got != "" {
			t.Fatalf("empty injected = (%q, %v), want (\"\", nil)", got, err)
		}

		// Non-empty GOFLAGS in env resolves directly without invoking go env.
		got, err = resolveBuildTagsArg([]string{"GOFLAGS=-mod=readonly -tags=caller"}, []string{"ambi_metal_native"})
		if err != nil || got != "caller,ambi_metal_native" {
			t.Fatalf("direct env resolve = (%q, %v), want (caller,ambi_metal_native, nil)", got, err)
		}

		// Malformed GOFLAGS fails closed.
		if _, err := resolveBuildTagsArg([]string{"GOFLAGS=-tags caller"}, []string{"ambi_metal_native"}); err == nil {
			t.Fatal("expected error for malformed GOFLAGS")
		}

		// Unquotable merged tag fails closed via formatBuildTags.
		if _, err := resolveBuildTagsArg([]string{`GOFLAGS="-tags=a"`}, []string{`bad' tag"`}); err == nil {
			t.Fatal("expected error for unquotable tag")
		}

		// Missing go binary in PATH fails closed when GOFLAGS is empty in env.
		t.Run("go_env_exec_failure", func(t *testing.T) {
			t.Setenv("PATH", t.TempDir())
			if _, err := resolveBuildTagsArg([]string{"GOFLAGS="}, []string{"ambi_metal_native"}); err == nil || !strings.Contains(err.Error(), "go env GOFLAGS") {
				t.Fatalf("expected go env GOFLAGS error, got %v", err)
			}
		})

		// GOENV fallback reads GOFLAGS written by go env -w when env GOFLAGS is empty/unset.
		if _, err := exec.LookPath("go"); err == nil {
			goenvPath := filepath.Join(t.TempDir(), "go.env")
			if err := os.WriteFile(goenvPath, []byte("GOFLAGS=-mod=readonly -tags=from_goenv\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			envWithEmpty := append(os.Environ(), "GOENV="+goenvPath, "GOFLAGS=")
			got, err := resolveBuildTagsArg(envWithEmpty, []string{"ambi_vulkan_native"})
			if err != nil || got != "from_goenv,ambi_vulkan_native" {
				t.Fatalf("GOENV fallback = (%q, %v), want (from_goenv,ambi_vulkan_native, nil)", got, err)
			}
		}
	})
}

func TestBundleMergesCallerGOFLAGSTagsEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("needs the host Go toolchain")
	}

	writeFixture := func(t *testing.T) {
		t.Helper()
		dir := t.TempDir()
		t.Chdir(dir)
		t.Setenv("GOWORK", "off")
		t.Setenv("GOFLAGS", "")
		t.Setenv("GOENV", filepath.Join(t.TempDir(), "go.env"))

		files := map[string]string{
			"go.mod": "module github.com/linuxsong/ambi\n\ngo 1.22\n\n" +
				"require (\n\texample.com/nativegpu v0.0.0\n\texample.com/callerext v0.0.0\n)\n\n" +
				"replace (\n\texample.com/nativegpu => ./nativegpu\n\texample.com/callerext => ./callerext\n)\n",
			"main.go": "package main\nfunc main() { println(gpuTag, callerTag) }\n",
			"gpu_default.go": `//go:build !ambi_metal_native && !ambi_vulkan_native && !ambi_d3d11_native
package main
const gpuTag = "default"
`,
			"gpu_native.go": `//go:build ambi_metal_native || ambi_vulkan_native || ambi_d3d11_native
package main
import _ "example.com/nativegpu"
const gpuTag = "native"
`,
			"caller_off.go": `//go:build !custom_caller_tag
package main
const callerTag = "off"
`,
			"caller_on.go": `//go:build custom_caller_tag
package main
import _ "example.com/callerext"
const callerTag = "on"
`,
			"nativegpu/go.mod":       "module example.com/nativegpu\n\ngo 1.22\n",
			"nativegpu/nativegpu.go": "package nativegpu\n",
			"nativegpu/LICENSE":      "nativegpu bundle-injected tag license\n",
			"callerext/go.mod":       "module example.com/callerext\n\ngo 1.22\n",
			"callerext/callerext.go": "package callerext\n",
			"callerext/LICENSE":      "callerext GOFLAGS tag license\n",
			"LICENSE":                "ambi license fixture",
			"THIRD_PARTY_NOTICES.md": "# Third-party notices\n\n## Taffy\n\ntaffy fixture\n\n## Test-only material\n\ntest-only\n",
		}
		for rel, content := range files {
			full := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	assertBothTagLicenses := func(t *testing.T, label string, notices []byte) {
		t.Helper()
		for _, want := range []string{
			"nativegpu bundle-injected tag license",
			"callerext GOFLAGS tag license",
		} {
			if !bytes.Contains(notices, []byte(want)) {
				t.Errorf("%s notices missing %q:\n%s", label, want, notices)
			}
		}
	}

	t.Run("env_goflags_darwin_and_linux_with_mod_readonly_and_ldflags", func(t *testing.T) {
		writeFixture(t)
		t.Setenv("GOFLAGS", "-mod=readonly -ldflags=-tags=ignored -tags=custom_caller_tag")

		sMac := spec{
			Target:      "darwin/arm64",
			Exe:         "demo",
			Name:        "Demo",
			ID:          "com.example.demo",
			Version:     "1.0.0",
			WithoutWGPU: true,
			MinMacOS:    "11.0",
			Out:         t.TempDir(),
		}
		if err := sMac.complete(); err != nil {
			t.Fatal(err)
		}
		macOut, err := buildBundle(sMac, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("darwin buildBundle with GOFLAGS failed: %v", err)
		}
		macNotices, err := os.ReadFile(filepath.Join(macOut[0], "Contents", "Resources", "THIRD-PARTY-NOTICES.txt"))
		if err != nil {
			t.Fatal(err)
		}
		assertBothTagLicenses(t, "darwin", macNotices)

		sLinux := spec{
			Target:           "linux/amd64",
			Exe:              "demo",
			Name:             "Demo",
			Version:          "1.0.0",
			WithoutWGPU:      true,
			WithoutAccessKit: true,
			Out:              t.TempDir(),
		}
		if err := sLinux.complete(); err != nil {
			t.Fatal(err)
		}
		linuxOut, err := buildBundle(sLinux, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("linux buildBundle with GOFLAGS failed: %v", err)
		}
		tgzRaw, err := os.ReadFile(linuxOut[0])
		if err != nil {
			t.Fatal(err)
		}
		linuxNotices := []byte(readTarGz(t, tgzRaw)["demo-1.0.0/share/doc/demo/THIRD-PARTY-NOTICES.txt"])
		assertBothTagLicenses(t, "linux", linuxNotices)

		// Verify non-tag GOFLAGS entries are preserved intact (not stripped from env):
		// -mod=vendor must fail because this fixture has no vendor directory.
		t.Setenv("GOFLAGS", "-mod=vendor -tags=custom_caller_tag")
		sVendorCheck := sLinux
		sVendorCheck.Out = t.TempDir()
		if _, err := buildBundle(sVendorCheck, ".", "-s -w", t.TempDir()); err == nil {
			t.Fatal("expected -mod=vendor in GOFLAGS to remain active and fail without vendor/")
		}
	})

	t.Run("goenv_fallback_and_windows_end_to_end", func(t *testing.T) {
		writeFixture(t)
		goenvPath := filepath.Join(t.TempDir(), "go.env")
		if err := os.WriteFile(goenvPath, []byte("GOFLAGS=-mod=readonly -tags=custom_caller_tag\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GOENV", goenvPath)
		t.Setenv("GOFLAGS", "")

		sWin := spec{
			Target:           "windows/amd64",
			Exe:              "demo",
			Name:             "Demo",
			Version:          "1.0.0",
			WithoutWGPU:      true,
			WithoutAccessKit: true,
			WithoutWebView2:  true,
			Out:              t.TempDir(),
		}
		if err := sWin.complete(); err != nil {
			t.Fatal(err)
		}
		winOut, err := buildBundle(sWin, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("windows buildBundle with GOENV GOFLAGS failed: %v", err)
		}
		z, err := zip.OpenReader(winOut[0])
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		var winNotices []byte
		for _, f := range z.File {
			if f.Name == "demo/THIRD-PARTY-NOTICES.txt" {
				rc, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				winNotices, err = io.ReadAll(rc)
				rc.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		assertBothTagLicenses(t, "windows GOENV", winNotices)
	})

	t.Run("malformed_goflags_fails_before_windows_syso", func(t *testing.T) {
		writeFixture(t)
		for _, bad := range []string{"-tags custom_caller_tag", "-tags", `-tags="a b"`} {
			t.Setenv("GOFLAGS", bad)
			outDir := filepath.Join(t.TempDir(), "dist")
			sWin := spec{
				Target:           "windows/amd64",
				Exe:              "demo",
				Name:             "Demo",
				Version:          "1.0.0",
				WithoutWGPU:      true,
				WithoutAccessKit: true,
				WithoutWebView2:  true,
				Out:              outDir,
			}
			if err := sWin.complete(); err != nil {
				t.Fatal(err)
			}
			if _, err := buildBundle(sWin, ".", "-s -w", t.TempDir()); err == nil || !strings.Contains(err.Error(), "parse GOFLAGS") {
				t.Fatalf("GOFLAGS=%q: got err=%v, want parse GOFLAGS error", bad, err)
			}
			if _, err := os.Stat(windowsObjectName); !os.IsNotExist(err) {
				t.Fatalf("GOFLAGS=%q: left behind %s: %v", bad, windowsObjectName, err)
			}
			if _, err := os.Stat(outDir); !os.IsNotExist(err) {
				t.Fatalf("GOFLAGS=%q: created output dir despite early failure: %v", bad, err)
			}
		}
	})

	t.Run("space_separated_and_comma_fidelity_with_real_go_toolchain", func(t *testing.T) {
		writeFixture(t)

		// Space-separated legacy GOFLAGS -tags merges cleanly with injected tags.
		t.Setenv("GOFLAGS", `"-tags=extra_tag custom_caller_tag"`)
		sLinux := spec{
			Target:           "linux/amd64",
			Exe:              "demo",
			Name:             "Demo",
			Version:          "1.0.0",
			WithoutWGPU:      true,
			WithoutAccessKit: true,
			Out:              t.TempDir(),
		}
		if err := sLinux.complete(); err != nil {
			t.Fatal(err)
		}
		out, err := buildBundle(sLinux, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("space-separated GOFLAGS buildBundle failed: %v", err)
		}
		tgzRaw, err := os.ReadFile(out[0])
		if err != nil {
			t.Fatal(err)
		}
		assertBothTagLicenses(t, "linux space-separated", []byte(readTarGz(t, tgzRaw)["demo-1.0.0/share/doc/demo/THIRD-PARTY-NOTICES.txt"]))

		// Embedded comma inside a quoted caller tag must NOT be silently split into
		// separate tags: formatBuildTags preserves "a,b" verbatim so cmd/go rejects
		// it with the same "space-separated list contains comma" diagnostic as native go build.
		t.Setenv("GOFLAGS", `"-tags='a,b' custom_caller_tag"`)
		env := append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
		tagsArg, err := resolveBuildTagsArg(env, sLinux.buildTags)
		if err != nil {
			t.Fatalf("resolveBuildTagsArg comma tag err: %v", err)
		}
		if tagsArg != "a,b custom_caller_tag ambi_vulkan_native" {
			t.Fatalf("resolveBuildTagsArg comma tag = %q, want %q", tagsArg, "a,b custom_caller_tag ambi_vulkan_native")
		}
		cmd := exec.Command("go", "build", "-tags", tagsArg, "-o", filepath.Join(t.TempDir(), "out"), ".")
		cmd.Env = env
		if cmdOut, cmdErr := cmd.CombinedOutput(); cmdErr == nil || !bytes.Contains(cmdOut, []byte("space-separated list contains comma")) {
			t.Fatalf("go build with preserved comma tag = (%v, %q), want space-separated list contains comma error", cmdErr, cmdOut)
		}
		sComma := sLinux
		sComma.Out = t.TempDir()
		if _, err := buildBundle(sComma, ".", "-s -w", t.TempDir()); err == nil || !strings.Contains(err.Error(), "go build") {
			t.Fatalf("buildBundle with preserved comma tag = %v, want go build error", err)
		}
	})
}
