package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// lucideIcon is one icon copied from Lucide: its SVG and the aliases from its
// JSON metadata.
type lucideIcon struct {
	name    string
	svg     []byte
	aliases []string
}

// lucideSet is the content of the lucide/ input directory.
type lucideSet struct {
	icons   map[string]*lucideIcon // by canonical name
	aliases map[string]string      // old name → canonical name
	used    map[string]bool
}

// loadLucide reads dir, which holds Lucide's LICENSE and, for each icon used,
// <name>.svg and <name>.json copied unchanged from Lucide's icons/ directory.
// Any other file is an error, so stray inputs cannot accumulate.
func loadLucide(dir string) (*lucideSet, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	set := &lucideSet{
		icons:   map[string]*lucideIcon{},
		aliases: map[string]string{},
		used:    map[string]bool{},
	}
	hasLicense := false
	metas := map[string][]byte{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			return nil, fmt.Errorf("%s: unexpected directory", filepath.Join(dir, name))
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		switch base, ext := strings.TrimSuffix(name, filepath.Ext(name)), filepath.Ext(name); {
		case name == "LICENSE":
			hasLicense = true
		case ext == ".svg":
			set.icons[base] = &lucideIcon{name: base, svg: data}
		case ext == ".json":
			metas[base] = data
		default:
			return nil, fmt.Errorf("%s: unexpected file", filepath.Join(dir, name))
		}
	}
	if !hasLicense {
		return nil, fmt.Errorf("%s: missing LICENSE", dir)
	}
	for name, data := range metas {
		icon, ok := set.icons[name]
		if !ok {
			return nil, fmt.Errorf("%s.json: no matching %s.svg", name, name)
		}
		var meta struct {
			Aliases []struct {
				Name string `json:"name"`
			} `json:"aliases"`
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			return nil, fmt.Errorf("%s.json: %w", name, err)
		}
		for _, a := range meta.Aliases {
			icon.aliases = append(icon.aliases, a.Name)
		}
	}
	for name, icon := range set.icons {
		if _, ok := metas[name]; !ok {
			return nil, fmt.Errorf("%s.svg: missing %s.json", name, name)
		}
		for _, a := range icon.aliases {
			if _, ok := set.icons[a]; ok {
				return nil, fmt.Errorf("%s.json: alias %q is also an icon name", name, a)
			}
			if other, ok := set.aliases[a]; ok {
				return nil, fmt.Errorf("%s.json: alias %q is also an alias of %s", name, a, other)
			}
			set.aliases[a] = name
		}
	}
	return set, nil
}

// resolve returns the icon called name, either directly or through an alias
// left behind when Lucide renamed it, and marks it used.
func (set *lucideSet) resolve(name string) (*lucideIcon, error) {
	icon, ok := set.icons[name]
	if !ok {
		canonical, ok := set.aliases[name]
		if !ok {
			return nil, fmt.Errorf("unknown Lucide icon %q", name)
		}
		icon = set.icons[canonical]
	}
	set.used[icon.name] = true
	return icon, nil
}

// unused lists the icons that resolve never returned.
func (set *lucideSet) unused() []string {
	var out []string
	for name := range set.icons {
		if !set.used[name] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
