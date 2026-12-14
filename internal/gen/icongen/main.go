// Command icongen converts the Lucide SVGs listed in manifest.go into the
// built-in icon tables: internal/text/icons_gen.go (shape constants and
// shapes) and ui/icon_gen.go (IconName constants and iconInfos). See ADR-068
// §15.5.3.
//
// It runs from internal/text through go generate.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
)

func main() {
	lucideDir := flag.String("lucide", "../gen/icongen/lucide", "directory of the Lucide inputs")
	textOut := flag.String("text", "icons_gen.go", "output path of the internal/text tables")
	uiOut := flag.String("ui", "../../ui/icon_gen.go", "output path of the ui tables")
	check := flag.Bool("check", false, "fail if the outputs are not up to date instead of writing them")
	flag.Parse()

	files, err := generate(*lucideDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "icongen:", err)
		os.Exit(1)
	}
	for _, f := range []struct {
		path string
		data []byte
	}{{*textOut, files.text}, {*uiOut, files.ui}} {
		if *check {
			err = checkFileUpToDate(f.path, f.data)
		} else {
			err = writeFileIfChanged(f.path, f.data)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "icongen:", err)
			os.Exit(1)
		}
	}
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
