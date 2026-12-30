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
	fonts := []struct {
		fam    *family
		name   string
		data   []byte
		weight Weight
	}{
		{&fs.goSans, "Go", goregular.TTF, WeightRegular},
		{&fs.goSans, "Go Bold", gobold.TTF, WeightBold},
		{&fs.goSansI, "Go Italic", goitalic.TTF, WeightRegular},
		{&fs.goSansI, "Go Bold Italic", gobolditalic.TTF, WeightBold},
		{&fs.goMono, "Go Mono", gomono.TTF, WeightRegular},
		{&fs.goMono, "Go Mono Bold", gomonobold.TTF, WeightBold},
		{&fs.goMonoI, "Go Mono Italic", gomonoitalic.TTF, WeightRegular},
		{&fs.goMonoI, "Go Mono Bold Italic", gomonobolditalic.TTF, WeightBold},
	}
	for _, f := range fonts {
		if err := fs.addGoFont(f.fam, f.name, f.data, f.weight); err != nil {
			return err
		}
	}
	return fs.loadGoFonts()
}
