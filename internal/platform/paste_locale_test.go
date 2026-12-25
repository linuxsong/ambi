package platform

import (
	"bytes"
	"slices"
	"testing"
)

func TestPasteDataAndLocaleSnapshotClone(t *testing.T) {
	var emptyPaste PasteData
	if got := emptyPaste.Clone(); got.ImageBytes != nil || got.URLs != nil || got.Files != nil || got.Custom != nil {
		t.Fatalf("empty PasteData.Clone() leaked slices/maps: %+v", got)
	}

	origPaste := PasteData{
		ClipboardData{
			Text:       "hello",
			HTML:       "<b>hello</b>",
			ImageBytes: []byte{1, 2, 3},
			ImageType:  "image/png",
			URLs:       []string{"https://example.com"},
			Files:      []string{"/tmp/a.txt"},
			Custom:     map[string][]byte{"application/x-test": {4, 5}},
			Sensitive:  true,
		},
	}
	clonedPaste := origPaste.Clone()
	origPaste.ImageBytes[0] = 9
	origPaste.URLs[0] = "https://mutated.invalid"
	origPaste.Files[0] = "/tmp/mutated"
	origPaste.Custom["application/x-test"][0] = 99
	origPaste.Custom["application/x-extra"] = []byte{7}

	if !bytes.Equal(clonedPaste.ImageBytes, []byte{1, 2, 3}) {
		t.Fatalf("ImageBytes aliased: %v", clonedPaste.ImageBytes)
	}
	if !slices.Equal(clonedPaste.URLs, []string{"https://example.com"}) {
		t.Fatalf("URLs aliased: %v", clonedPaste.URLs)
	}
	if !slices.Equal(clonedPaste.Files, []string{"/tmp/a.txt"}) {
		t.Fatalf("Files aliased: %v", clonedPaste.Files)
	}
	if !bytes.Equal(clonedPaste.Custom["application/x-test"], []byte{4, 5}) || len(clonedPaste.Custom) != 1 {
		t.Fatalf("Custom aliased: %v", clonedPaste.Custom)
	}
	if !clonedPaste.Sensitive || clonedPaste.Text != "hello" || clonedPaste.HTML != "<b>hello</b>" || clonedPaste.ImageType != "image/png" {
		t.Fatalf("scalar fields lost on clone: %+v", clonedPaste)
	}

	var emptyLocale LocaleSnapshot
	if got := emptyLocale.Clone(); got.Languages != nil || got.RegionalFormat != "" {
		t.Fatalf("empty LocaleSnapshot.Clone() = %+v", got)
	}

	origLocale := LocaleSnapshot{
		Languages:      []string{"zh-CN", "en-US"},
		RegionalFormat: "zh-Hans-CN",
	}
	clonedLocale := origLocale.Clone()
	origLocale.Languages[0] = "fr-FR"
	if !slices.Equal(clonedLocale.Languages, []string{"zh-CN", "en-US"}) || clonedLocale.RegionalFormat != "zh-Hans-CN" {
		t.Fatalf("LocaleSnapshot.Clone() aliased or corrupted: %+v", clonedLocale)
	}
}
