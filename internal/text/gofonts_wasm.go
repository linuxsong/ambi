//go:build js && !ambi_web_no_gofont

package text

import (
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

func (fs *FontSystem) registerGoFonts() error {
	if err := fs.addGoFont(&fs.goSans, "Go", goregular.TTF, WeightRegular); err != nil {
		return err
	}
	if err := fs.addGoFont(&fs.goMono, "Go Mono", gomono.TTF, WeightRegular); err != nil {
		return err
	}
	return fs.loadGoFonts()
}
