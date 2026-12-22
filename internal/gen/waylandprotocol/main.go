// Command waylandprotocol emits the libwayland-client ABI descriptions used by the backend.
package main

import (
	"bytes"
	"encoding/xml"
	"flag"
	"fmt"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type argument struct {
	Type      string `xml:"type,attr"`
	Interface string `xml:"interface,attr"`
	Nullable  bool   `xml:"allow-null,attr"`
}

type message struct {
	Name  string     `xml:"name,attr"`
	Since int        `xml:"since,attr"`
	Args  []argument `xml:"arg"`
}

type iface struct {
	Name     string    `xml:"name,attr"`
	Version  int       `xml:"version,attr"`
	Requests []message `xml:"request"`
	Events   []message `xml:"event"`
}

type specTarget struct {
	pattern  string
	output   string
	variable string
	buildTag string
	source   string
}

var waylandArgCodes = map[string]string{
	"int":    "i",
	"uint":   "u",
	"fixed":  "f",
	"string": "s",
	"object": "o",
	"new_id": "n",
	"array":  "a",
	"fd":     "h",
}

var defaultTargets = []specTarget{
	{
		pattern:  "protocol/*.xml",
		output:   "protocol_gen_linux.go",
		variable: "protocolSpecs",
		buildTag: "linux && !android && (amd64 || arm64)",
		source: `// Core XML read 2026-11-21 from wayland/wayland@736d12ac67c20c60dc406dc49bb06be878501f86
// and wayland/wayland-protocols@0091197f5c1b1f2c131f1410e99f9c95d50646be.
// Stage 2 XML read 2026-11-22 from wayland/wayland-protocols@3eab2dccf4bfdd85c16d312a6c8c8fbc2a6e73a8.`,
	},
	{
		pattern:  "protocol/test/*.xml",
		output:   "protocol_gen_linux_test.go",
		variable: "testProtocolSpecs",
		buildTag: "linux && !android && (amd64 || arm64) && ambi_wayland_test",
		source:   `// Test XML read 2026-11-22 from swaywm/wlroots@0855cdacb2eeeff35849e2e9c4db0aa996d78d10.`,
	},
}

func main() {
	if err := run(os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "waylandprotocol:", err)
		os.Exit(1)
	}
}

func run(args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("waylandprotocol", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "verify generated files are up to date without writing")
	dir := fs.String("dir", ".", "directory containing protocol/ XML files and generated outputs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	for _, target := range defaultTargets {
		data, err := generateSpecs(target, *dir)
		if err != nil {
			return err
		}
		outPath := filepath.Join(*dir, target.output)
		if *check {
			existing, err := os.ReadFile(outPath)
			if err != nil {
				return fmt.Errorf("read %s: %w", outPath, err)
			}
			if !bytes.Equal(existing, data) {
				return fmt.Errorf("%s is out of date; regenerate with go generate", outPath)
			}
			continue
		}
		if err := writeFileAtomic(outPath, data); err != nil {
			return err
		}
	}
	return nil
}

func loadProtocolInterfaces(pattern string) ([]iface, error) {
	files, err := filepath.Glob(pattern)
	if err != nil {
		return nil, fmt.Errorf("glob %q: %w", pattern, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("missing protocol XML files for %q", pattern)
	}
	slices.Sort(files)
	seen := make(map[string]string)
	var interfaces []iface
	for _, file := range files {
		parsed, err := parseProtocolFile(file, seen)
		if err != nil {
			return nil, err
		}
		interfaces = append(interfaces, parsed...)
	}
	return interfaces, nil
}

func parseProtocolFile(file string, seen map[string]string) ([]iface, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	var doc struct {
		Interfaces []iface `xml:"interface"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", file, err)
	}
	if len(doc.Interfaces) == 0 {
		return nil, fmt.Errorf("%s contains no <interface> definitions", file)
	}
	for _, it := range doc.Interfaces {
		if it.Name == "" {
			return nil, fmt.Errorf("%s contains an interface with an empty name", file)
		}
		if it.Version <= 0 {
			return nil, fmt.Errorf("%s interface %q has invalid version %d", file, it.Name, it.Version)
		}
		if prev, dup := seen[it.Name]; dup {
			return nil, fmt.Errorf("duplicate interface %q in %s (already defined in %s)", it.Name, file, prev)
		}
		seen[it.Name] = file
	}
	return doc.Interfaces, nil
}

func formatMessageSpec(ifaceName string, m message) (string, error) {
	if m.Name == "" {
		return "", fmt.Errorf("interface %q contains a message with an empty name", ifaceName)
	}
	if m.Since < 0 {
		return "", fmt.Errorf("interface %q message %q has invalid since %d", ifaceName, m.Name, m.Since)
	}
	var sig strings.Builder
	var types []string
	if m.Since > 1 {
		fmt.Fprint(&sig, m.Since)
	}
	for _, a := range m.Args {
		if a.Nullable {
			if a.Type != "string" && a.Type != "object" {
				return "", fmt.Errorf("interface %q message %q: allow-null is invalid on argument type %q", ifaceName, m.Name, a.Type)
			}
			sig.WriteByte('?')
		}
		code, ok := waylandArgCodes[a.Type]
		if !ok {
			return "", fmt.Errorf("interface %q message %q: unknown argument type %q", ifaceName, m.Name, a.Type)
		}
		if a.Type == "new_id" && a.Interface == "" {
			sig.WriteString("su")
			types = append(types, "-", "-")
		}
		sig.WriteString(code)
		name := a.Interface
		if name == "" {
			name = "-"
		}
		types = append(types, name)
	}
	return fmt.Sprintf("{%q,%q,%q},\n", m.Name, sig.String(), strings.Join(types, " ")), nil
}

func writeMessagesBlock(b *bytes.Buffer, ifaceName string, msgs []message) error {
	b.WriteString("[]messageSpec{\n")
	for _, m := range msgs {
		line, err := formatMessageSpec(ifaceName, m)
		if err != nil {
			return err
		}
		b.WriteString(line)
	}
	b.WriteString("},")
	return nil
}

func generateSpecs(target specTarget, dir string) ([]byte, error) {
	interfaces, err := loadProtocolInterfaces(filepath.Join(dir, target.pattern))
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, `// Code generated by go generate. DO NOT EDIT.
%s
// The vendored XML files include their upstream licenses.

//go:build %s

package wayland

var %s = []interfaceSpec{
`, target.source, target.buildTag, target.variable)
	for _, it := range interfaces {
		fmt.Fprintf(&b, "{%q,%d,", it.Name, it.Version)
		if err := writeMessagesBlock(&b, it.Name, it.Requests); err != nil {
			return nil, err
		}
		if err := writeMessagesBlock(&b, it.Name, it.Events); err != nil {
			return nil, err
		}
		b.WriteString("},\n")
	}
	b.WriteString("}\n")
	data, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("format generated %s: %w", target.output, err)
	}
	return data, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".wayland-gen-*")
	if err != nil {
		return fmt.Errorf("create temp for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename %s: %w", path, err)
	}
	return nil
}
