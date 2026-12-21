// Command icongen converts the Lucide SVGs listed in manifest.go into the
// built-in icon tables: internal/text/icons_gen.go (shape constants and
// shapes) and ui/icon_gen.go (IconName constants and iconInfos). See ADR-068
// §15.5.3.
//
// It runs from internal/text through go generate.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

const defaultUIOut = "../../ui/icon_gen.go"

func main() {
	lucideDir := flag.String("lucide", "../gen/icongen/lucide", "directory of the Lucide inputs")
	textOut := flag.String("text", "icons_gen.go", "output path of the internal/text tables")
	uiOut := flag.String("ui", defaultUIOut, "output path of the ui tables")
	check := flag.Bool("check", false, "fail if the outputs are not up to date instead of writing them")
	flag.Parse()

	uiExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "ui" {
			uiExplicit = true
		}
	})
	if err := run(*lucideDir, *textOut, *uiOut, uiExplicit, *check); err != nil {
		fmt.Fprintln(os.Stderr, "icongen:", err)
		os.Exit(1)
	}
}

func run(lucideDir, textOut, uiOut string, uiExplicit, check bool) error {
	files, err := generate(lucideDir)
	if err != nil {
		return err
	}
	outputs := []struct {
		path string
		data []byte
	}{{textOut, files.text}}
	skipUI, err := shouldSkipDefaultUI(uiOut, uiExplicit)
	if err != nil {
		return err
	}
	if !skipUI {
		outputs = append(outputs, struct {
			path string
			data []byte
		}{uiOut, files.ui})
	}
	for _, f := range outputs {
		if check {
			err = checkFileUpToDate(f.path, f.data)
		} else {
			err = writeFileIfChanged(f.path, f.data)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func shouldSkipDefaultUI(uiOut string, uiExplicit bool) (bool, error) {
	if uiExplicit || uiOut != defaultUIOut {
		return false, nil
	}
	_, err := os.Stat(filepath.Dir(uiOut))
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, nil
}

type outputs struct{ text, ui []byte }

func generate(lucideDir string) (outputs, error) {
	set, err := loadLucide(lucideDir)
	if err != nil {
		return outputs{}, err
	}
	icons, err := build(set)
	if err != nil {
		return outputs{}, err
	}
	var out outputs
	if out.text, err = emitText(icons); err != nil {
		return outputs{}, err
	}
	if out.ui, err = emitUI(icons); err != nil {
		return outputs{}, err
	}
	return out, nil
}

func checkFileUpToDate(path string, want []byte) error {
	got, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("%s is out of date; run go generate ./internal/text", path)
	}
	return nil
}

func writeFileIfChanged(path string, data []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	return os.WriteFile(path, data, 0o644)
}
