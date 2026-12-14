package win32

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	cfHTMLPrefix        = "<!DOCTYPE html>\r\n<html>\r\n<body>\r\n<!--StartFragment-->"
	cfHTMLSuffix        = "<!--EndFragment-->\r\n</body>\r\n</html>"
	cfHTMLHeaderFormat  = "Version:0.9\r\nStartHTML:%010d\r\nEndHTML:%010d\r\nStartFragment:%010d\r\nEndFragment:%010d\r\n"
	maxCFHTMLEnvelope   = 64 << 10
	cfHTMLHeaderMaxScan = maxCFHTMLEnvelope
)

// encodeCFHTML wraps an HTML fragment into a Windows CF_HTML 0.9 clipboard
// buffer using UTF-8 byte offsets and a trailing NUL byte.
func encodeCFHTML(fragment string) ([]byte, error) {
	clean := strings.ToValidUTF8(strings.ReplaceAll(fragment, "\x00", ""), "\uFFFD")
	if len(clean) > platform.MaxDataPackageBytes {
		return nil, platform.ErrDataTooLarge
	}
	headerLen := len(fmt.Sprintf(cfHTMLHeaderFormat, 0, 0, 0, 0))
	startHTML := headerLen
	startFrag := startHTML + len(cfHTMLPrefix)
	endFrag := startFrag + len(clean)
	endHTML := endFrag + len(cfHTMLSuffix)

	var b bytes.Buffer
	b.Grow(endHTML + 1)
	fmt.Fprintf(&b, cfHTMLHeaderFormat, startHTML, endHTML, startFrag, endFrag)
	b.WriteString(cfHTMLPrefix)
	b.WriteString(clean)
	b.WriteString(cfHTMLSuffix)
	b.WriteByte(0)
	return b.Bytes(), nil
}

// parseCFHTML decodes a Windows CF_HTML clipboard payload into its UTF-8 HTML
// fragment, validating all byte offsets and enforcing MaxDataPackageBytes.
func parseCFHTML(raw []byte) (string, error) {
	if i := bytes.IndexByte(raw, 0); i >= 0 {
		raw = raw[:i]
	}
	if len(raw) == 0 {
		return "", errors.New("win32: empty CF_HTML payload")
	}
	if len(raw) > platform.MaxDataPackageBytes+maxCFHTMLEnvelope {
		return "", platform.ErrDataTooLarge
	}

	rawLen := int64(len(raw))
	scanLimit := min(len(raw), cfHTMLHeaderMaxScan)
	headerEnd, minBody := int64(0), rawLen
	fields := make(map[string]int64)

	// A plain-text body may itself start with a header key. Only consume
	// recognized lines that begin before the earliest known body offset.
scan:
	for headerEnd < int64(scanLimit) && headerEnd < minBody {
		line, _, newline := bytes.Cut(raw[headerEnd:scanLimit], []byte{'\n'})
		name, value, ok := bytes.Cut(line, []byte{':'})
		if !ok {
			break
		}
		key := strings.ToLower(strings.TrimSpace(string(name)))
		if _, seen := fields[key]; seen {
			return "", fmt.Errorf("win32: duplicate CF_HTML field %s", key)
		}
		switch key {
		case "version", "startselection", "endselection", "sourceurl":
			fields[key] = 0 // Only track presence for metadata.
		case "starthtml", "endhtml", "startfragment", "endfragment":
			minOffset := int64(0)
			if key == "starthtml" || key == "endhtml" {
				minOffset = -1
			}
			n, err := strconv.ParseInt(strings.TrimSpace(string(value)), 10, 64)
			if err != nil || n < minOffset {
				return "", fmt.Errorf("win32: invalid CF_HTML %s offset", key)
			}
			fields[key] = n
			if n > 0 && (key == "starthtml" || key == "startfragment") {
				minBody = min(minBody, n)
			}
		default:
			break scan
		}
		headerEnd += int64(len(line))
		if newline {
			headerEnd++
		}
	}

	_, hasVersion := fields["version"]
	startHTML, hasStartHTML := fields["starthtml"]
	endHTML, hasEndHTML := fields["endhtml"]
	startFrag, hasStartFrag := fields["startfragment"]
	endFrag, hasEndFrag := fields["endfragment"]
	if hasStartHTML && startHTML >= 0 && startHTML < headerEnd {
		return "", errors.New("win32: CF_HTML HTML overlaps header")
	}
	if hasStartFrag && startFrag < headerEnd {
		return "", errors.New("win32: CF_HTML fragment overlaps header")
	}
	if hasStartHTML || hasEndHTML {
		if !hasStartHTML || !hasEndHTML {
			return "", errors.New("win32: incomplete CF_HTML HTML offsets")
		}
		if (startHTML == -1) != (endHTML == -1) {
			return "", errors.New("win32: mismatched CF_HTML -1 HTML offsets")
		}
		if startHTML >= 0 && (startHTML > endHTML || endHTML > rawLen) {
			return "", errors.New("win32: CF_HTML HTML offsets out of bounds")
		}
	}

	var frag []byte
	switch {
	case hasStartFrag && hasEndFrag:
		if startFrag > endFrag || endFrag > rawLen {
			return "", errors.New("win32: CF_HTML fragment offsets out of bounds")
		}
		if hasStartHTML && startHTML >= 0 && (startFrag < startHTML || endFrag > endHTML) {
			return "", errors.New("win32: CF_HTML fragment outside HTML bounds")
		}
		frag = raw[startFrag:endFrag]
	case hasStartFrag || hasEndFrag:
		return "", errors.New("win32: incomplete CF_HTML fragment offsets")
	case hasStartHTML && hasEndHTML && startHTML >= 0:
		htmlSlice := raw[startHTML:endHTML]
		const startTag = "<!--StartFragment-->"
		const endTag = "<!--EndFragment-->"
		if si := bytes.Index(htmlSlice, []byte(startTag)); si >= 0 {
			rest := htmlSlice[si+len(startTag):]
			if ei := bytes.Index(rest, []byte(endTag)); ei >= 0 {
				frag = rest[:ei]
				break
			}
		}
		frag = htmlSlice
	case hasVersion:
		return "", errors.New("win32: CF_HTML missing offsets")
	default:
		return "", errors.New("win32: missing CF_HTML header")
	}

	if len(frag) > platform.MaxDataPackageBytes {
		return "", platform.ErrDataTooLarge
	}
	out := strings.ToValidUTF8(string(frag), "\uFFFD")
	if len(out) > platform.MaxDataPackageBytes {
		return "", platform.ErrDataTooLarge
	}
	return out, nil
}
