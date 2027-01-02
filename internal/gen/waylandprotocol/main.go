// Command waylandprotocol emits the libwayland-client ABI descriptions used by the backend.
package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type argument struct {
	Type      string
	Interface string
	Nullable  bool
}

type message struct {
	Name  string
	Since int
	Args  []argument
}

type iface struct {
	Name     string
	Version  int
	Requests []message
	Events   []message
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
// Stage 2 XML read 2026-11-22 from wayland/wayland-protocols@3eab2dccf4bfdd85c16d312a6c8c8fbc2a6e73a8.
// Color management XML read 2027-01-02 from wayland-protocols 1.49 (staging/color-management/color-management-v1.xml).`,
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

func loadProtocolInterfaces(dir, pattern string) ([]iface, error) {
	files, err := fs.Glob(os.DirFS(dir), pattern)
	if err != nil {
		return nil, fmt.Errorf("glob %q in %q: %w", pattern, dir, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("missing protocol XML files for %q in %q", pattern, dir)
	}
	slices.Sort(files)
	seen := make(map[string]string)
	var interfaces []iface
	for _, rel := range files {
		fullPath := filepath.Join(dir, filepath.FromSlash(rel))
		parsed, err := parseProtocolFile(fullPath, seen)
		if err != nil {
			return nil, err
		}
		interfaces = append(interfaces, parsed...)
	}
	return interfaces, nil
}

func checkStartElementNamespaces(se xml.StartElement) error {
	if se.Name.Space != "" {
		return fmt.Errorf("unexpected XML namespace %q on element <%s>", se.Name.Space, se.Name.Local)
	}
	for _, attr := range se.Attr {
		if attr.Name.Space != "" {
			return fmt.Errorf("unexpected XML namespace %q on attribute %q of <%s>", attr.Name.Space, attr.Name.Local, se.Name.Local)
		}
	}
	return nil
}

func checkWhitespaceOnly(data xml.CharData, context string) error {
	if len(bytes.TrimSpace(data)) != 0 {
		return fmt.Errorf("unexpected text %q %s", string(bytes.TrimSpace(data)), context)
	}
	return nil
}

func parseProtocolFile(file string, seen map[string]string) ([]iface, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var interfaces []iface
	sawProtocol := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}
		switch t := tok.(type) {
		case xml.ProcInst, xml.Comment:
		case xml.CharData:
			if err := checkWhitespaceOnly(t, "at document root"); err != nil {
				return nil, fmt.Errorf("parse %s: %w", file, err)
			}
		case xml.StartElement:
			if sawProtocol || t.Name.Local != "protocol" {
				return nil, fmt.Errorf("parse %s: unexpected root element <%s>", file, t.Name.Local)
			}
			if err := checkStartElementNamespaces(t); err != nil {
				return nil, fmt.Errorf("parse %s: %w", file, err)
			}
			sawProtocol = true
			interfaces, err = parseProtocolElement(dec, file, seen)
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("parse %s: unexpected XML token %T at document root", file, tok)
		}
	}
	if !sawProtocol {
		return nil, fmt.Errorf("parse %s: missing <protocol> root element", file)
	}
	if len(interfaces) == 0 {
		return nil, fmt.Errorf("%s contains no <interface> definitions", file)
	}
	return interfaces, nil
}

func parseProtocolChild(dec *xml.Decoder, t xml.StartElement, file string, seen map[string]string) (*iface, error) {
	if err := checkStartElementNamespaces(t); err != nil {
		return nil, fmt.Errorf("parse %s: %w", file, err)
	}
	switch t.Name.Local {
	case "copyright", "description":
		if err := dec.Skip(); err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}
		return nil, nil
	case "interface":
		it, err := parseInterfaceElement(dec, t, file, seen)
		if err != nil {
			return nil, err
		}
		return &it, nil
	default:
		return nil, fmt.Errorf("parse %s: unexpected element <%s> inside <protocol>", file, t.Name.Local)
	}
}

func parseProtocolElement(dec *xml.Decoder, file string, seen map[string]string) ([]iface, error) {
	var interfaces []iface
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}
		switch t := tok.(type) {
		case xml.Comment:
		case xml.CharData:
			if err := checkWhitespaceOnly(t, "inside <protocol>"); err != nil {
				return nil, fmt.Errorf("parse %s: %w", file, err)
			}
		case xml.StartElement:
			it, err := parseProtocolChild(dec, t, file, seen)
			if err != nil {
				return nil, err
			}
			if it != nil {
				interfaces = append(interfaces, *it)
			}
		case xml.EndElement:
			return interfaces, nil
		default:
			return nil, fmt.Errorf("parse %s: unexpected XML token %T inside <protocol>", file, tok)
		}
	}
}

func parseInterfaceAttrs(file string, attrs []xml.Attr, seen map[string]string) (string, int, error) {
	var name, versionStr string
	for _, attr := range attrs {
		switch attr.Name.Local {
		case "name":
			name = attr.Value
		case "version":
			versionStr = attr.Value
		}
	}
	if name == "" {
		return "", 0, fmt.Errorf("parse %s: contains an interface with an empty name", file)
	}
	version, err := strconv.Atoi(versionStr)
	if err != nil || version <= 0 {
		return "", 0, fmt.Errorf("parse %s: interface %q has invalid version %q", file, name, versionStr)
	}
	if prev, dup := seen[name]; dup {
		return "", 0, fmt.Errorf("parse %s: duplicate interface %q (already defined in %s)", file, name, prev)
	}
	seen[name] = file
	return name, version, nil
}

func parseInterfaceChild(dec *xml.Decoder, t xml.StartElement, file string, it *iface) error {
	if err := checkStartElementNamespaces(t); err != nil {
		return fmt.Errorf("parse %s: %w", file, err)
	}
	switch t.Name.Local {
	case "description", "enum":
		if err := dec.Skip(); err != nil {
			return fmt.Errorf("parse %s: %w", file, err)
		}
		return nil
	case "request", "event":
		msg, err := parseMessageElement(dec, t, file, it.Name)
		if err != nil {
			return err
		}
		if t.Name.Local == "request" {
			it.Requests = append(it.Requests, msg)
		} else {
			it.Events = append(it.Events, msg)
		}
		return nil
	default:
		return fmt.Errorf("parse %s: unexpected element <%s> inside <interface> %q", file, t.Name.Local, it.Name)
	}
}

func parseInterfaceElement(dec *xml.Decoder, se xml.StartElement, file string, seen map[string]string) (iface, error) {
	name, version, err := parseInterfaceAttrs(file, se.Attr, seen)
	if err != nil {
		return iface{}, err
	}
	it := iface{Name: name, Version: version}
	for {
		tok, err := dec.Token()
		if err != nil {
			return iface{}, fmt.Errorf("parse %s: %w", file, err)
		}
		switch t := tok.(type) {
		case xml.Comment:
		case xml.CharData:
			if err := checkWhitespaceOnly(t, "inside <interface>"); err != nil {
				return iface{}, fmt.Errorf("parse %s: %w", file, err)
			}
		case xml.StartElement:
			if err := parseInterfaceChild(dec, t, file, &it); err != nil {
				return iface{}, err
			}
		case xml.EndElement:
			return it, nil
		default:
			return iface{}, fmt.Errorf("parse %s: unexpected XML token %T inside <interface> %q", file, tok, it.Name)
		}
	}
}

func parseMessageAttrs(file, ifaceName string, attrs []xml.Attr) (string, int, error) {
	var name, sinceStr string
	hasSince := false
	for _, attr := range attrs {
		switch attr.Name.Local {
		case "name":
			name = attr.Value
		case "since":
			sinceStr = attr.Value
			hasSince = true
		}
	}
	if name == "" {
		return "", 0, fmt.Errorf("parse %s: interface %q contains a message with an empty name", file, ifaceName)
	}
	if !hasSince {
		return name, 0, nil
	}
	since, err := strconv.Atoi(sinceStr)
	if err != nil || since <= 0 {
		return "", 0, fmt.Errorf("parse %s: interface %q message %q has invalid since %q", file, ifaceName, name, sinceStr)
	}
	return name, since, nil
}

func parseMessageChild(dec *xml.Decoder, t xml.StartElement, file, ifaceName, parentTag string, msg *message) error {
	if err := checkStartElementNamespaces(t); err != nil {
		return fmt.Errorf("parse %s: %w", file, err)
	}
	switch t.Name.Local {
	case "description":
		if err := dec.Skip(); err != nil {
			return fmt.Errorf("parse %s: %w", file, err)
		}
		return nil
	case "arg":
		arg, err := parseArgElement(dec, t, file, ifaceName, msg.Name)
		if err != nil {
			return err
		}
		msg.Args = append(msg.Args, arg)
		return nil
	default:
		return fmt.Errorf("parse %s: unexpected element <%s> inside <%s> %q", file, t.Name.Local, parentTag, msg.Name)
	}
}

func parseMessageElement(dec *xml.Decoder, se xml.StartElement, file, ifaceName string) (message, error) {
	name, since, err := parseMessageAttrs(file, ifaceName, se.Attr)
	if err != nil {
		return message{}, err
	}
	msg := message{Name: name, Since: since}
	for {
		tok, err := dec.Token()
		if err != nil {
			return message{}, fmt.Errorf("parse %s: %w", file, err)
		}
		switch t := tok.(type) {
		case xml.Comment:
		case xml.CharData:
			if err := checkWhitespaceOnly(t, "inside <"+se.Name.Local+">"); err != nil {
				return message{}, fmt.Errorf("parse %s: %w", file, err)
			}
		case xml.StartElement:
			if err := parseMessageChild(dec, t, file, ifaceName, se.Name.Local, &msg); err != nil {
				return message{}, err
			}
		case xml.EndElement:
			return msg, nil
		default:
			return message{}, fmt.Errorf("parse %s: unexpected XML token %T inside <%s> %q", file, tok, se.Name.Local, msg.Name)
		}
	}
}

func parseArgAttrs(file, ifaceName, msgName string, attrs []xml.Attr) (argument, error) {
	var arg argument
	var name, nullableStr string
	hasNullable := false
	for _, attr := range attrs {
		switch attr.Name.Local {
		case "name":
			name = attr.Value
		case "type":
			arg.Type = attr.Value
		case "interface":
			arg.Interface = attr.Value
		case "allow-null":
			nullableStr = attr.Value
			hasNullable = true
		}
	}
	if name == "" {
		return argument{}, fmt.Errorf("parse %s: interface %q message %q contains an arg with an empty name", file, ifaceName, msgName)
	}
	if arg.Type == "" {
		return argument{}, fmt.Errorf("parse %s: interface %q message %q arg %q has an empty type", file, ifaceName, msgName, name)
	}
	if !hasNullable {
		return arg, nil
	}
	nullable, err := strconv.ParseBool(nullableStr)
	if err != nil {
		return argument{}, fmt.Errorf("parse %s: interface %q message %q arg %q has invalid allow-null %q", file, ifaceName, msgName, name, nullableStr)
	}
	arg.Nullable = nullable
	return arg, nil
}

func parseArgElement(dec *xml.Decoder, se xml.StartElement, file, ifaceName, msgName string) (argument, error) {
	arg, err := parseArgAttrs(file, ifaceName, msgName, se.Attr)
	if err != nil {
		return argument{}, err
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			return argument{}, fmt.Errorf("parse %s: %w", file, err)
		}
		switch t := tok.(type) {
		case xml.Comment:
		case xml.CharData:
			if err := checkWhitespaceOnly(t, "inside <arg>"); err != nil {
				return argument{}, fmt.Errorf("parse %s: %w", file, err)
			}
		case xml.StartElement:
			if err := checkStartElementNamespaces(t); err != nil {
				return argument{}, fmt.Errorf("parse %s: %w", file, err)
			}
			if t.Name.Local != "description" {
				return argument{}, fmt.Errorf("parse %s: unexpected element <%s> inside <arg>", file, t.Name.Local)
			}
			if err := dec.Skip(); err != nil {
				return argument{}, fmt.Errorf("parse %s: %w", file, err)
			}
		case xml.EndElement:
			return arg, nil
		default:
			return argument{}, fmt.Errorf("parse %s: unexpected XML token %T inside <arg>", file, tok)
		}
	}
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
	interfaces, err := loadProtocolInterfaces(dir, target.pattern)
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
