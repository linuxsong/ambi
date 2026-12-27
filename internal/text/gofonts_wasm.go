//go:build js && !ambi_web_no_gofont

package text

import (
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

func (fs *FontSystem) registerGoFonts() error {
	fs.addGoFont(&fs.goSans, "Go", goregular.TTF, WeightRegular)
	fs.addGoFont(&fs.goMono, "Go Mono", gomono.TTF, WeightRegular)
	return fs.loadGoFonts()
}
