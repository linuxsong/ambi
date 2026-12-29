//go:build windows

package win32

import (
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	dataObjectEnumFormatEtc = 8
	enumFormatEtcNext       = 3
	datadirGet              = 1
	maxDataObjectFormatEnum = 512
)

func hglobalFormatETC(cf uint32) formatETC {
	return formatETC{
		cfFormat: uint16(cf),
		dwAspect: dvaspectContent,
		lindex:   -1,
		tymed:    tymedHGlobal,
	}
}

func queryDataObjectFormat(dataObj comObject, cf uint32) bool {
	if cf == 0 {
		return false
	}
	fe := hglobalFormatETC(cf)
	return dataObj.call(dataObjectQueryGetData, uintptr(unsafe.Pointer(&fe))) == 0
}

func enumDataObjectFormats(dataObj comObject) ([]formatETC, bool) {
	if dataObj == 0 {
		return nil, false
	}
	var enumObj comObject
	hr := dataObj.call(dataObjectEnumFormatEtc, datadirGet, uintptr(unsafe.Pointer(&enumObj)))
	if failed(hr) || enumObj == 0 {
		return nil, false
	}
	defer enumObj.release()

	var formats []formatETC
	for range maxDataObjectFormatEnum {
		var fe formatETC
		var fetched uint32
		hr = enumObj.call(enumFormatEtcNext, 1, uintptr(unsafe.Pointer(&fe)), uintptr(unsafe.Pointer(&fetched)))
		if hr != 0 || fetched == 0 {
			break
		}
		if fe.ptd != 0 {
			call(procCoTaskMemFree, fe.ptd)
			fe.ptd = 0
		}
		if fe.tymed == 0 || fe.tymed&tymedHGlobal != 0 {
			formats = append(formats, fe)
		}
	}
	return formats, true
}

func classifyDropFormat(cf uint32, fmts *winClipboardFormats) platform.ClipboardFormat {
	switch cf {
	case cfHDrop:
		return platform.ClipboardFiles
	case cfUnicodeText:
		return platform.ClipboardText
	case fmts.html:
		return platform.ClipboardHTML
	case fmts.png, cfDIBV5, cfDIB:
		return platform.ClipboardImage
	case fmts.urlW, fmts.url:
		return platform.ClipboardURLs
	case fmts.uriList:
		return platform.ClipboardFiles | platform.ClipboardURLs
	default:
		if _, ok := winCustomFormatName(cf); ok {
			return platform.ClipboardCustom
		}
		return 0
	}
}

func queryDataObjectFormats(dataObj comObject) platform.ClipboardFormat {
	if dataObj == 0 {
		return 0
	}
	var fmts winClipboardFormats
	fmts.ensure()

	if entries, ok := enumDataObjectFormats(dataObj); ok {
		var f platform.ClipboardFormat
		for _, fe := range entries {
			f |= classifyDropFormat(uint32(fe.cfFormat), &fmts)
		}
		return f
	}

	var f platform.ClipboardFormat
	for _, cf := range []uint32{
		cfHDrop, cfUnicodeText, fmts.html, fmts.png, cfDIBV5, cfDIB,
		fmts.uriList, fmts.urlW, fmts.url,
	} {
		if queryDataObjectFormat(dataObj, cf) {
			f |= classifyDropFormat(cf, &fmts)
		}
	}
	return f
}

func getDataObjectHGlobalBytes(dataObj comObject, cf uint32, maxBytes int) ([]byte, bool, error) {
	if dataObj == 0 || cf == 0 {
		return nil, false, nil
	}
	fe := hglobalFormatETC(cf)
	var medium stgMedium
	if hr := dataObj.call(dataObjectGetData, uintptr(unsafe.Pointer(&fe)), uintptr(unsafe.Pointer(&medium))); failed(hr) {
		return nil, false, nil
	}
	defer func() {
		call(procReleaseStgMedium, uintptr(unsafe.Pointer(&medium)))
	}()
	if medium.tymed != tymedHGlobal || medium.hGlobal == 0 {
		return nil, false, nil
	}
	b, hasData, err := readHGlobalBytesLimited(medium.hGlobal, maxBytes)
	if err != nil {
		return nil, hasData, err
	}
	return b, hasData, nil
}

func readDataObjectDIB(dataObj comObject, cf uint32) ([]byte, error) {
	if dataObj == 0 {
		return nil, nil
	}
	fe := hglobalFormatETC(cf)
	var medium stgMedium
	if hr := dataObj.call(dataObjectGetData, uintptr(unsafe.Pointer(&fe)), uintptr(unsafe.Pointer(&medium))); failed(hr) {
		return nil, nil
	}
	defer func() {
		call(procReleaseStgMedium, uintptr(unsafe.Pointer(&medium)))
	}()
	if medium.tymed != tymedHGlobal || medium.hGlobal == 0 {
		return nil, nil
	}
	return dibHGlobalToBMP(medium.hGlobal)
}

func isWinClipboardDataEmpty(d platform.ClipboardData) bool {
	return !d.HasText &&
		d.Text == "" &&
		d.HTML == "" &&
		len(d.ImageBytes) == 0 &&
		len(d.Files) == 0 &&
		len(d.URLs) == 0 &&
		len(d.Custom) == 0
}

func readDataObject(dataObj comObject, formats platform.ClipboardFormat) (platform.ClipboardData, error) {
	var d platform.ClipboardData
	if dataObj == 0 {
		return d, nil
	}
	var fmts winClipboardFormats
	fmts.ensure()

	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if formats&platform.ClipboardFiles != 0 {
		if b, ok, err := getDataObjectHGlobalBytes(dataObj, cfHDrop, maxHDROPBytes); err != nil {
			recordErr(err)
		} else if ok && len(b) > 0 {
			if files, err := parseHDROP(b); err != nil {
				recordErr(err)
			} else {
				d.Files = files
			}
		}
	}
	if formats&platform.ClipboardText != 0 {
		if b, ok, err := getDataObjectHGlobalBytes(dataObj, cfUnicodeText, platform.MaxDataPackageBytes*2+2+4096); err != nil {
			recordErr(err)
		} else if ok {
			s := decodeUTF16LEBytes(b)
			if len(s) > platform.MaxDataPackageBytes {
				recordErr(platform.ErrDataTooLarge)
			} else {
				d.Text = s
				d.HasText = true
			}
		}
	}
	if formats&platform.ClipboardHTML != 0 {
		if b, ok, err := getDataObjectHGlobalBytes(dataObj, fmts.html, platform.MaxDataPackageBytes+maxCFHTMLEnvelope); err != nil {
			recordErr(err)
		} else if ok && len(b) > 0 {
			if html, err := parseCFHTML(b); err != nil {
				recordErr(err)
			} else {
				d.HTML = html
			}
		}
	}
	if formats&platform.ClipboardImage != 0 {
		b, ok, err := getDataObjectHGlobalBytes(dataObj, fmts.png, platform.MaxClipboardImageBytes)
		if err != nil {
			recordErr(err)
		} else if ok && len(b) > 0 {
			d.ImageBytes, d.ImageType = b, "image/png"
		} else {
			for _, cf := range []uint32{cfDIBV5, cfDIB} {
				bmpBytes, dibErr := readDataObjectDIB(dataObj, cf)
				if dibErr != nil {
					recordErr(dibErr)
					continue
				}
				if len(bmpBytes) > 0 {
					d.ImageBytes, d.ImageType = bmpBytes, "image/bmp"
					break
				}
			}
		}
	}
	if formats&(platform.ClipboardURLs|platform.ClipboardFiles) != 0 {
		if b, ok, err := getDataObjectHGlobalBytes(dataObj, fmts.uriList, platform.MaxDataPackageBytes); err != nil {
			recordErr(err)
		} else if ok && len(b) > 0 {
			if uriFiles, uriURLs, err := platform.ParseURIList(b); err != nil {
				recordErr(err)
			} else {
				if formats&platform.ClipboardURLs != 0 && len(uriURLs) > 0 {
					d.URLs = uriURLs
				}
				if formats&platform.ClipboardFiles != 0 && len(d.Files) == 0 && len(uriFiles) > 0 {
					d.Files = uriFiles
				}
			}
		}
		if formats&platform.ClipboardURLs != 0 && len(d.URLs) == 0 {
			if b, ok, err := getDataObjectHGlobalBytes(dataObj, fmts.urlW, platform.MaxDataPackageBytes*2+2+4096); err != nil {
				recordErr(err)
			} else if ok && len(b) > 0 {
				if u, uerr := decodeURLWBytesChecked(b); uerr != nil {
					recordErr(uerr)
				} else if u != "" {
					d.URLs = []string{u}
				}
			}
			if len(d.URLs) == 0 {
				if b, ok, err := getDataObjectHGlobalBytes(dataObj, fmts.url, platform.MaxDataPackageBytes); err != nil {
					recordErr(err)
				} else if ok && len(b) > 0 {
					if u, uerr := decodeURLABytesChecked(b); uerr != nil {
						recordErr(uerr)
					} else if u != "" {
						d.URLs = []string{u}
					}
				}
			}
		}
	}
	if formats&platform.ClipboardCustom != 0 {
		if entries, ok := enumDataObjectFormats(dataObj); ok {
			seen := make(map[uint32]bool)
			totalCustom := 0
			for _, fe := range entries {
				id := uint32(fe.cfFormat)
				if seen[id] {
					continue
				}
				seen[id] = true
				name, isCustom := winCustomFormatName(id)
				if !isCustom {
					continue
				}
				if len(d.Custom) >= platform.MaxCustomFormatsPerPackage {
					recordErr(platform.ErrDataTooLarge)
					break
				}
				remaining := platform.MaxDataPackageBytes - totalCustom
				b, hasData, err := getDataObjectHGlobalBytes(dataObj, id, remaining)
				if err != nil {
					recordErr(err)
					continue
				}
				if !hasData || len(b) == 0 {
					continue
				}
				totalCustom += len(b)
				if d.Custom == nil {
					d.Custom = make(map[string][]byte)
				}
				d.Custom[name] = b
			}
		}
	}
	if isWinClipboardDataEmpty(d) && firstErr != nil {
		return d, firstErr
	}
	return d, nil
}
