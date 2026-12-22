package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWaylandProtocolGenUpToDate(t *testing.T) {
	dir := filepath.Join("..", "..", "platform", "wayland")
	for _, target := range defaultTargets {
		got, err := generateSpecs(target, dir)
		if err != nil {
			t.Fatalf("generateSpecs(%s): %v", target.output, err)
		}
		wantPath := filepath.Join(dir, target.output)
		want, err := os.ReadFile(wantPath)
		if err != nil {
			t.Fatalf("read %s: %v", wantPath, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s differs from regenerated output", wantPath)
		}
	}
}

func TestLoadProtocolInterfacesValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		files   map[string]string
		wantErr string
	}{
		{
			name:    "no_matching_files",
			files:   nil,
			wantErr: "missing protocol XML files",
		},
		{
			name:    "invalid_xml",
			files:   map[string]string{"a.xml": `<protocol><interface>`},
			wantErr: "parse",
		},
		{
			name:    "no_interfaces",
			files:   map[string]string{"a.xml": `<protocol name="empty"/>`},
			wantErr: "no <interface>",
		},
		{
			name:    "empty_interface_name",
			files:   map[string]string{"a.xml": `<protocol><interface name="" version="1"/></protocol>`},
			wantErr: "empty name",
		},
		{
			name:    "non_positive_version",
			files:   map[string]string{"a.xml": `<protocol><interface name="wl_foo" version="0"/></protocol>`},
			wantErr: "invalid version",
		},
		{
			name: "duplicate_interface",
			files: map[string]string{
				"a.xml": `<protocol><interface name="wl_foo" version="1"/></protocol>`,
				"b.xml": `<protocol><interface name="wl_foo" version="2"/></protocol>`,
			},
			wantErr: "duplicate interface",
		},
		{
			name:    "wrong_root_element",
			files:   map[string]string{"a.xml": `<wrong><interface name="wl_foo" version="1"/></wrong>`},
			wantErr: "unexpected root element",
		},
		{
			name:    "trailing_top_level_element",
			files:   map[string]string{"a.xml": `<protocol><interface name="wl_foo" version="1"/></protocol><extra/>`},
			wantErr: "unexpected root element",
		},
		{
			name:    "trailing_root_text",
			files:   map[string]string{"a.xml": `<protocol><interface name="wl_foo" version="1"/></protocol>stray`},
			wantErr: "unexpected text",
		},
		{
			name:    "protocol_container_text",
			files:   map[string]string{"a.xml": `<protocol>stray<interface name="wl_foo" version="1"/></protocol>`},
			wantErr: "unexpected text",
		},
		{
			name:    "misspelled_request_element",
			files:   map[string]string{"a.xml": `<protocol><interface name="wl_foo" version="1"><requst name="ping"/></interface></protocol>`},
			wantErr: "unexpected element <requst>",
		},
		{
			name:    "missing_arg_name",
			files:   map[string]string{"a.xml": `<protocol><interface name="wl_foo" version="1"><request name="ping"><arg type="int"/></request></interface></protocol>`},
			wantErr: "empty name",
		},
		{
			name:    "unknown_child_inside_arg",
			files:   map[string]string{"a.xml": `<protocol><interface name="wl_foo" version="1"><request name="ping"><arg name="x" type="int"><bogus/></arg></request></interface></protocol>`},
			wantErr: "unexpected element <bogus>",
		},
		{
			name:    "since_zero",
			files:   map[string]string{"a.xml": `<protocol><interface name="wl_foo" version="1"><request name="ping" since="0"/></interface></protocol>`},
			wantErr: "invalid since",
		},
		{
			name:    "since_negative",
			files:   map[string]string{"a.xml": `<protocol><interface name="wl_foo" version="1"><request name="ping" since="-1"/></interface></protocol>`},
			wantErr: "invalid since",
		},
		{
			name:    "since_non_numeric",
			files:   map[string]string{"a.xml": `<protocol><interface name="wl_foo" version="1"><request name="ping" since="abc"/></interface></protocol>`},
			wantErr: "invalid since",
		},
		{
			name:    "allow_null_yes_rejected",
			files:   map[string]string{"a.xml": `<protocol><interface name="wl_foo" version="1"><request name="ping"><arg name="s" type="string" allow-null="yes"/></request></interface></protocol>`},
			wantErr: "invalid allow-null",
		},
		{
			name:    "element_namespace_rejected",
			files:   map[string]string{"a.xml": `<p:protocol xmlns:p="https://example.invalid/ns"><interface name="wl_foo" version="1"/></p:protocol>`},
			wantErr: "unexpected XML namespace",
		},
		{
			name:    "attribute_namespace_rejected",
			files:   map[string]string{"a.xml": `<protocol xmlns:p="https://example.invalid/ns"><interface name="wl_foo" version="1" p:extra="1"/></protocol>`},
			wantErr: "unexpected XML namespace",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, err := loadProtocolInterfaces(dir, "*.xml")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestFormatMessageSpecValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		msg     message
		want    string
		wantErr string
	}{
		{
			name:    "empty_message_name",
			msg:     message{Name: ""},
			wantErr: "empty name",
		},
		{
			name:    "negative_since",
			msg:     message{Name: "req", Since: -1},
			wantErr: "invalid since",
		},
		{
			name:    "unknown_arg_type",
			msg:     message{Name: "req", Args: []argument{{Type: "bogus"}}},
			wantErr: "unknown argument type",
		},
		{
			name: "allow_null_string_ok",
			msg:  message{Name: "req", Since: 2, Args: []argument{{Type: "string", Nullable: true}}},
			want: `{"req","2?s","-"},` + "\n",
		},
		{
			name: "allow_null_object_ok",
			msg:  message{Name: "req", Args: []argument{{Type: "object", Interface: "wl_surface", Nullable: true}}},
			want: `{"req","?o","wl_surface"},` + "\n",
		},
		{
			name:    "allow_null_int_rejected",
			msg:     message{Name: "req", Args: []argument{{Type: "int", Nullable: true}}},
			wantErr: "allow-null is invalid",
		},
		{
			name:    "allow_null_uint_rejected",
			msg:     message{Name: "req", Args: []argument{{Type: "uint", Nullable: true}}},
			wantErr: "allow-null is invalid",
		},
		{
			name:    "allow_null_fixed_rejected",
			msg:     message{Name: "req", Args: []argument{{Type: "fixed", Nullable: true}}},
			wantErr: "allow-null is invalid",
		},
		{
			name:    "allow_null_new_id_rejected",
			msg:     message{Name: "req", Args: []argument{{Type: "new_id", Nullable: true}}},
			wantErr: "allow-null is invalid",
		},
		{
			name:    "allow_null_array_rejected",
			msg:     message{Name: "req", Args: []argument{{Type: "array", Nullable: true}}},
			wantErr: "allow-null is invalid",
		},
		{
			name:    "allow_null_fd_rejected",
			msg:     message{Name: "req", Args: []argument{{Type: "fd", Nullable: true}}},
			wantErr: "allow-null is invalid",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := formatMessageSpec("wl_test", tc.msg)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRunCheckAndWriteAtomic(t *testing.T) {
	dir := t.TempDir()
	mainXML := `<protocol name="demo"><interface name="wl_demo" version="1"><request name="ping"/></interface></protocol>`
	testXML := `<protocol name="demo_test"><interface name="wl_demo_test" version="1"><event name="pong"/></interface></protocol>`
	if err := os.MkdirAll(filepath.Join(dir, "protocol", "test"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "protocol", "demo.xml"), []byte(mainXML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "protocol", "test", "demo_test.xml"), []byte(testXML), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := run([]string{"-dir", dir}, io.Discard); err != nil {
		t.Fatalf("run write failed: %v", err)
	}
	if err := run([]string{"-check", "-dir", dir}, io.Discard); err != nil {
		t.Fatalf("run -check failed on up-to-date output: %v", err)
	}

	genPath := filepath.Join(dir, "protocol_gen_linux.go")
	fi, err := os.Stat(genPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644 {
		t.Fatalf("generated file perm = %o, want 644", fi.Mode().Perm())
	}

	if err := os.WriteFile(genPath, []byte("package wayland\n// drifted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-check", "-dir", dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "out of date") {
		t.Fatalf("expected out of date error, got %v", err)
	}

	if err := writeFileAtomic(genPath, []byte("package wayland\n// atomic\n")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(genPath)
	if err != nil || string(got) != "package wayland\n// atomic\n" {
		t.Fatalf("atomic write result = (%q, %v)", string(got), err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".wayland-gen-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestRunDirWithGlobMetacharacters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proto[1]")
	mainXML := `<protocol name="demo"><interface name="wl_demo" version="1"><request name="ping"><arg name="s" type="string" allow-null="true"/></request></interface></protocol>`
	testXML := `<protocol name="demo_test"><interface name="wl_demo_test" version="1"><event name="pong"/></interface></protocol>`
	if err := os.MkdirAll(filepath.Join(dir, "protocol", "test"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "protocol", "demo.xml"), []byte(mainXML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "protocol", "test", "demo_test.xml"), []byte(testXML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-dir", dir}, io.Discard); err != nil {
		t.Fatalf("run with [brackets] dir failed: %v", err)
	}
	if err := run([]string{"-check", "-dir", dir}, io.Discard); err != nil {
		t.Fatalf("run -check with [brackets] dir failed: %v", err)
	}
}
