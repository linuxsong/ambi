//go:build !js

package text

import (
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/gomonobolditalic"
	"golang.org/x/image/font/gofont/gomonoitalic"
	"golang.org/x/image/font/gofont/goregular"
)

func (fs *FontSystem) registerGoFonts() error {
	fs.addGoFont(&fs.goSans, "Go", goregular.TTF, WeightRegular)
	fs.addGoFont(&fs.goSans, "Go Bold", gobold.TTF, WeightBold)
	fs.addGoFont(&fs.goSansI, "Go Italic", goitalic.TTF, WeightRegular)
	fs.addGoFont(&fs.goSansI, "Go Bold Italic", gobolditalic.TTF, WeightBold)
	fs.addGoFont(&fs.goMono, "Go Mono", gomono.TTF, WeightRegular)
	fs.addGoFont(&fs.goMono, "Go Mono Bold", gomonobold.TTF, WeightBold)
	fs.addGoFont(&fs.goMonoI, "Go Mono Italic", gomonoitalic.TTF, WeightRegular)
	fs.addGoFont(&fs.goMonoI, "Go Mono Bold Italic", gomonobolditalic.TTF, WeightBold)
	return fs.loadGoFonts()
}
