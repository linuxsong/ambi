package platform

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"path"
	"slices"
	"strings"
	"unicode/utf16"
)

const (
	// MaxClipboardImageBytes bounds unencoded/compressed clipboard image payloads
	// read before pixel decoding (matching ADR-045 image memory caps).
	MaxClipboardImageBytes = 64 << 20
	// MaxClipboardHTMLBytes allows a UTF-16 BOM and two bytes per ASCII character.
	MaxClipboardHTMLBytes = MaxDataPackageBytes*2 + 2
	// MaxCustomFormatKeyBytes bounds custom MIME/UTI key length across Win32 and X11.
	MaxCustomFormatKeyBytes = 255
	// MaxCustomFormatsPerPackage bounds how many custom representations a single
	// DataPackage read or write may carry, preventing FD/atom exhaustion.
	MaxCustomFormatsPerPackage = 64
)

var reservedClipboardKeys = map[string]struct{}{
	"targets":                             {},
	"incr":                                {},
	"timestamp":                           {},
	"multiple":                            {},
	"save_targets":                        {},
	"delete":                              {},
	"insert_selection":                    {},
	"insert_property":                     {},
	"clipboard":                           {},
	"clipboard_manager":                   {},
	"primary":                             {},
	"secondary":                           {},
	"atom":                                {},
	"atom_pair":                           {},
	"pixmap":                              {},
	"bitmap":                              {},
	"drawable":                            {},
	"colormap":                            {},
	"span":                                {},
	"integer":                             {},
	"utf8_string":                         {},
	"string":                              {},
	"text":                                {},
	"compound_text":                       {},
	"text/plain":                          {},
	"text/html":                           {},
	"text/uri-list":                       {},
	"text/x-moz-url":                      {},
	"image/png":                           {},
	"image/jpeg":                          {},
	"image/bmp":                           {},
	"image/tiff":                          {},
	"image/webp":                          {},
	"image/gif":                           {},
	"image/svg+xml":                       {},
	"x-special/gnome-copied-files":        {},
	"application/vnd.portal.filetransfer": {},
	"x-kde-passwordmanagerhint":           {},
	"png":                                 {},
	"html format":                         {},
	"uniformresourcelocatorw":             {},
	"uniformresourcelocator":              {},
	"cf_unicodetext":                      {},
	"cf_dib":                              {},
	"cf_dibv5":                            {},
	"cf_hdrop":                            {},
	"excludeclipboardcontentfrommonitorprocessing": {},
	"canincludeinclipboardhistory":                 {},
	"canuploadtocloudclipboard":                    {},
	"public.utf8-plain-text":                       {},
	"public.html":                                  {},
	"public.png":                                   {},
	"public.tiff":                                  {},
	"public.url":                                   {},
	"public.file-url":                              {},
	"org.nspasteboard.concealedtype":               {},
	"org.nspasteboard.transienttype":               {},
	"dragimagebits":                                {},
	"dragcontext":                                  {},
	"dragwindow":                                   {},
	"dragsourcehelperflags":                        {},
	"isshowinglayered":                             {},
	"usingdefaultdragimage":                        {},
	"computeddragimage":                            {},
	"disabledragtext":                              {},
	"filename":                                     {},
	"filenamew":                                    {},
	"filegroupdescriptor":                          {},
	"filegroupdescriptorw":                         {},
	"filecontents":                                 {},
	"dataobjectattributes":                         {},
	"dataobjectattributesrequiringelevation":       {},
	"inshelldragloop":                              {},
	"dropdescription":                              {},
	"targetclsid":                                  {},
	"asyncflag":                                    {},
	"untrusteddragdrop":                            {},
	"dataobject":                                   {},
	"enterprisedataprotectionid":                   {},
	"chromium/x-renderer-taint":                    {},
	"chromium/x-internal-source-rfh-token":         {},
	"mssourceurl":                                  {},
	"fileattributes":                               {},
	"nsstringpboardtype":                           {},
	"nsfilenamespboardtype":                        {},
	"nsurlpboardtype":                              {},
	"nshtmlpboardtype":                             {},
	"nsrtfpboardtype":                              {},
	"nsrtfdpboardtype":                             {},
	"nstiffpboardtype":                             {},
	"nspictpboardtype":                             {},
	"nspdfpboardtype":                              {},
	"nscolorpboardtype":                            {},
	"nsfilespromisepboardtype":                     {},
	"nsfontpboardtype":                             {},
	"nsrulerpboardtype":                            {},
	"nsvcardpboardtype":                            {},
	"nsinktextpboardtype":                          {},
	"nsmultipletextselection":                      {},
	"weburlswithtitlespboardtype":                  {},
}

var reservedClipboardKeyPrefixes = [...]string{
	"public.",
	"com.apple.",
	"dyn.",
	"org.nspasteboard.",
}

// ValidateCustomKey reports whether key is a valid custom DataPackage key:
// non-empty, <= 255 bytes, ASCII printable without whitespace, and not shadowing
// a reserved standard clipboard MIME type, ICCCM meta-atom, or native namespace.
func ValidateCustomKey(key string) error {
	if key == "" || len(key) > MaxCustomFormatKeyBytes {
		return fmt.Errorf("platform: custom format key length %d must be in 1..%d", len(key), MaxCustomFormatKeyBytes)
	}
	for i := 0; i < len(key); i++ {
		b := key[i]
		if b < 0x21 || b > 0x7e {
			return fmt.Errorf("platform: custom format key %q must contain only printable ASCII characters without whitespace", key)
		}
	}
	lower := strings.ToLower(key)
	for _, prefix := range reservedClipboardKeyPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return fmt.Errorf("platform: custom format key %q uses reserved namespace prefix %q", key, prefix)
		}
	}
	base, _, _ := strings.Cut(lower, ";")
	if _, reserved := reservedClipboardKeys[base]; reserved {
		return fmt.Errorf("platform: custom format key %q conflicts with reserved standard format", key)
	}
	return nil
}

// ValidateReadableClipboardDataSize enforces MaxDataPackageBytes on html,
// custom representation count, and total custom payload byte sum while tolerating
// zero-byte custom values read from external peers.
func ValidateReadableClipboardDataSize(html string, custom map[string][]byte) error {
	if len(html) > MaxDataPackageBytes {
		return ErrDataTooLarge
	}
	nonEmpty := 0
	total := 0
	for _, v := range custom {
		if len(v) == 0 {
			continue
		}
		nonEmpty++
		if nonEmpty > MaxCustomFormatsPerPackage {
			return fmt.Errorf("%w: >%d custom formats, maximum %d", ErrDataTooLarge, MaxCustomFormatsPerPackage, MaxCustomFormatsPerPackage)
		}
		if len(v) > MaxDataPackageBytes || total > MaxDataPackageBytes-len(v) {
			return ErrDataTooLarge
		}
		total += len(v)
	}
	return nil
}

// ValidateClipboardDataSize enforces write-side MaxDataPackageBytes on html,
// custom representation counts/values, and requires non-empty custom payloads.
func ValidateClipboardDataSize(html string, custom map[string][]byte) error {
	if err := ValidateReadableClipboardDataSize(html, custom); err != nil {
		return err
	}
	for k, v := range custom {
		if len(v) == 0 {
			return fmt.Errorf("platform: custom format %q payload must not be empty", k)
		}
	}
	return nil
}

const allClipboardFormats ClipboardFormat = ClipboardText | ClipboardHTML | ClipboardImage | ClipboardURLs | ClipboardFiles | ClipboardCustom

func validateStringSliceBytes(items []string) error {
	var total int
	for _, item := range items {
		if len(item) > MaxDataPackageBytes || total > MaxDataPackageBytes-len(item) {
			return ErrDataTooLarge
		}
		total += len(item)
	}
	return nil
}

func validateClipboardDataForFormats(d ClipboardData, want ClipboardFormat, requireNonEmptyCustom bool) error {
	if want&ClipboardText != 0 && len(d.Text) > MaxDataPackageBytes {
		return ErrDataTooLarge
	}
	if want&ClipboardImage != 0 && len(d.ImageBytes) > MaxClipboardImageBytes {
		return ErrDataTooLarge
	}
	if want&ClipboardURLs != 0 {
		if err := validateStringSliceBytes(d.URLs); err != nil {
			return err
		}
	}
	if want&ClipboardFiles != 0 {
		if err := validateStringSliceBytes(d.Files); err != nil {
			return err
		}
	}
	var html string
	if want&ClipboardHTML != 0 {
		html = d.HTML
	}
	var custom map[string][]byte
	if want&ClipboardCustom != 0 {
		custom = d.Custom
	}
	validateSize := ValidateReadableClipboardDataSize
	if requireNonEmptyCustom {
		validateSize = ValidateClipboardDataSize
	}
	if err := validateSize(html, custom); err != nil {
		return err
	}
	for key, val := range custom {
		if !requireNonEmptyCustom && len(val) == 0 {
			continue
		}
		if err := ValidateCustomKey(key); err != nil {
			return err
		}
	}
	return nil
}

func validateClipboardData(d ClipboardData, requireNonEmptyCustom bool) error {
	return validateClipboardDataForFormats(d, allClipboardFormats, requireNonEmptyCustom)
}

// ValidateClipboardData validates custom keys, non-empty payloads, and byte limits in d for writing.
func ValidateClipboardData(d ClipboardData) error {
	return validateClipboardData(d, true)
}

// ValidateReadableClipboardData validates custom keys and byte limits for incoming
// clipboard/drag data while permitting empty custom values from external peers
// and enforcing MaxClipboardImageBytes on ImageBytes.
func ValidateReadableClipboardData(d ClipboardData) error {
	return validateClipboardData(d, false)
}

// ValidateReadableClipboardDataForFormats validates only the fields enabled in
// want without cloning payloads, tolerating zero-byte Custom values from external peers
// and enforcing MaxClipboardImageBytes on ImageBytes.
func ValidateReadableClipboardDataForFormats(d ClipboardData, want ClipboardFormat) error {
	return validateClipboardDataForFormats(d, want, false)
}

// CloneCustomMap returns a deep copy of src (nil when src is empty).
func CloneCustomMap(src map[string][]byte) map[string][]byte {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string][]byte, len(src))
	for k, v := range src {
		out[k] = slices.Clone(v)
	}
	return out
}

// ClipboardDataFormats returns the ClipboardFormat bitmask populated in d.
func ClipboardDataFormats(d ClipboardData) ClipboardFormat {
	var f ClipboardFormat
	if d.HasText || d.Text != "" {
		f |= ClipboardText
	}
	if d.Image != nil || len(d.ImageBytes) > 0 {
		f |= ClipboardImage
	}
	if d.HTML != "" {
		f |= ClipboardHTML
	}
	if len(d.URLs) > 0 {
		f |= ClipboardURLs
	}
	if len(d.Files) > 0 {
		f |= ClipboardFiles
	}
	for _, val := range d.Custom {
		if len(val) > 0 {
			f |= ClipboardCustom
			break
		}
	}
	return f
}

// FilterClipboardData returns a copy of d containing only the formats in want.
func FilterClipboardData(d ClipboardData, want ClipboardFormat) ClipboardData {
	var out ClipboardData
	if want&ClipboardText != 0 {
		out.Text = d.Text
		out.HasText = d.HasText || d.Text != ""
	}
	if want&ClipboardHTML != 0 {
		out.HTML = d.HTML
	}
	if want&ClipboardImage != 0 {
		out.Image = d.Image
		out.ImageBytes = slices.Clone(d.ImageBytes)
		out.ImageType = d.ImageType
	}
	if want&ClipboardURLs != 0 && len(d.URLs) > 0 {
		out.URLs = slices.Clone(d.URLs)
	}
	if want&ClipboardFiles != 0 && len(d.Files) > 0 {
		out.Files = slices.Clone(d.Files)
	}
	if want&ClipboardCustom != 0 && len(d.Custom) > 0 {
		filtered := make(map[string][]byte, len(d.Custom))
		for key, val := range d.Custom {
			if len(val) == 0 {
				continue
			}
			filtered[key] = slices.Clone(val)
		}
		if len(filtered) > 0 {
			out.Custom = filtered
		}
	}
	out.Sensitive = d.Sensitive
	return out
}

// ReadLimited reads from r up to limit bytes and probes for EOF with a 1-byte
// stack buffer at limit (avoiding an extra full-limit reallocation), returning
// ErrDataTooLarge immediately if the stream exceeds limit.
func ReadLimited(r io.Reader, limit int) ([]byte, error) {
	if limit < 0 {
		limit = 0
	}
	lr := io.LimitReader(r, int64(limit)+1)
	if limit == 0 {
		var one [1]byte
		for {
			n, err := lr.Read(one[:])
			if n > 0 {
				return nil, ErrDataTooLarge
			}
			if err == io.EOF {
				return []byte{}, nil
			}
			if err != nil {
				return nil, err
			}
		}
	}
	buf := make([]byte, 0, min(512, limit))
	for {
		if len(buf) == limit {
			var one [1]byte
			n, err := lr.Read(one[:])
			if n > 0 {
				return nil, ErrDataTooLarge
			}
			if err == io.EOF {
				return buf, nil
			}
			if err != nil {
				return nil, err
			}
			continue
		}
		if len(buf) == cap(buf) {
			nextCap := cap(buf) * 2
			if nextCap == 0 {
				nextCap = 512
			}
			if nextCap > limit {
				nextCap = limit
			}
			grown := make([]byte, len(buf), nextCap)
			copy(grown, buf)
			buf = grown
		}
		n, err := lr.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err == io.EOF {
			return buf, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// DecodeClipboardTextBytes checks the UTF-8 size after converting a STRING
// selection from Latin-1 or replacing invalid UTF-8 in other text targets.
func DecodeClipboardTextBytes(raw []byte, latin1 bool) (string, error) {
	var text string
	if latin1 {
		var b strings.Builder
		b.Grow(len(raw))
		for _, c := range raw {
			b.WriteRune(rune(c))
		}
		text = b.String()
	} else {
		text = strings.ToValidUTF8(string(raw), "\uFFFD")
	}
	if err := ValidateReadableClipboardData(ClipboardData{Text: text}); err != nil {
		return "", err
	}
	return text, nil
}

// DecodeClipboardHTMLBytes decodes UTF-8 or UTF-16 (with BOM) HTML bytes and
// enforces MaxDataPackageBytes on the decoded UTF-8 string.
func DecodeClipboardHTMLBytes(raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	if len(raw) >= 2 && ((raw[0] == 0xff && raw[1] == 0xfe) || (raw[0] == 0xfe && raw[1] == 0xff)) {
		if len(raw) > MaxClipboardHTMLBytes {
			return "", ErrDataTooLarge
		}
		littleEndian := raw[0] == 0xff
		body := raw[2:]
		units := make([]uint16, 0, len(body)/2)
		for i := 0; i+1 < len(body); i += 2 {
			var u uint16
			if littleEndian {
				u = binary.LittleEndian.Uint16(body[i : i+2])
			} else {
				u = binary.BigEndian.Uint16(body[i : i+2])
			}
			if u == 0 {
				break
			}
			units = append(units, u)
		}
		out := strings.ToValidUTF8(string(utf16.Decode(units)), "\uFFFD")
		if len(out) > MaxDataPackageBytes {
			return "", ErrDataTooLarge
		}
		return out, nil
	}
	if i := bytes.IndexByte(raw, 0); i >= 0 {
		raw = raw[:i]
	}
	if len(raw) > MaxDataPackageBytes {
		return "", ErrDataTooLarge
	}
	out := strings.ToValidUTF8(string(raw), "\uFFFD")
	if len(out) > MaxDataPackageBytes {
		return "", ErrDataTooLarge
	}
	return out, nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// FormatFileURI encodes an absolute local filesystem path (POSIX, Windows drive,
// or Windows UNC) as a file:// URI. Relative paths and invalid hosts return "".
func FormatFileURI(rawPath string) string {
	cleanedRaw := strings.ReplaceAll(rawPath, "\x00", "")
	if cleanedRaw == "" {
		return ""
	}
	if len(cleanedRaw) >= 2 && isASCIIAlpha(cleanedRaw[0]) && cleanedRaw[1] == ':' {
		if len(cleanedRaw) > 2 && cleanedRaw[2] != '\\' && cleanedRaw[2] != '/' {
			return "" // drive-relative path (e.g. C:foo)
		}
		rest := strings.ReplaceAll(cleanedRaw[2:], "\\", "/")
		return "file:///" + string(cleanedRaw[0]) + ":" + escapeURIPath(path.Clean("/"+rest))
	}
	if strings.HasPrefix(cleanedRaw, "\\\\") {
		if len(cleanedRaw) <= 2 || cleanedRaw[2] == '\\' || cleanedRaw[2] == '/' {
			return ""
		}
		return formatUNCFileURI(cleanedRaw[2:], true)
	}
	if strings.HasPrefix(cleanedRaw, "//") && (len(cleanedRaw) == 2 || cleanedRaw[2] != '/') {
		return formatUNCFileURI(cleanedRaw[2:], false)
	}
	if !strings.HasPrefix(cleanedRaw, "/") {
		return ""
	}
	return "file://" + escapeURIPath(path.Clean(cleanedRaw))
}

func formatUNCFileURI(raw string, convertBackslash bool) string {
	if convertBackslash {
		raw = strings.ReplaceAll(raw, "\\", "/")
	}
	host, rest, hasRest := strings.Cut(raw, "/")
	if !isValidUNCHost(host) {
		return ""
	}
	if !hasRest {
		return "file://" + host + "/"
	}
	return "file://" + host + escapeURIPath(path.Clean("/"+rest))
}

func isValidUNCHost(host string) bool {
	if host == "" {
		return false
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		addr, err := netip.ParseAddr(host[1 : len(host)-1])
		return err == nil && addr.Is6() && addr.Zone() == ""
	}
	if len(host) > 255 || strings.HasPrefix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	for i := range len(host) {
		c := host[i]
		if !isASCIIAlpha(c) && (c < '0' || c > '9') && c != '-' && c != '.' && c != '_' {
			return false
		}
	}
	return true
}

func escapeURIPath(p string) string {
	var b strings.Builder
	b.Grow(len(p))
	for i := 0; i < len(p); i++ {
		c := p[i]
		isUnreserved := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '/' || c == '-' || c == '.' || c == '_' || c == '~'
		if isUnreserved {
			b.WriteByte(c)
			continue
		}
		const hex = "0123456789ABCDEF"
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0xf])
	}
	return b.String()
}

// FormatURIList formats URLs and local file paths into an RFC 2483
// text/uri-list payload separated by CRLF.
func FormatURIList(urls, files []string) []byte {
	var lines []string
	for _, raw := range urls {
		s := strings.TrimSpace(strings.ReplaceAll(raw, "\x00", ""))
		if s == "" || hasASCIIControl(s) {
			continue
		}
		lines = append(lines, s)
	}
	for _, p := range files {
		if u := FormatFileURI(p); u != "" {
			lines = append(lines, u)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}

// FormatGnomeCopiedFiles formats files as an x-special/gnome-copied-files
// copy payload.
func FormatGnomeCopiedFiles(files []string) []byte {
	var lines []string
	for _, p := range files {
		if u := FormatFileURI(p); u != "" {
			lines = append(lines, u)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return []byte("copy\n" + strings.Join(lines, "\n"))
}

// CloneStrings returns a shallow slice copy of s (nil when empty).
func CloneStrings(s []string) []string {
	return slices.Clone(s)
}

// CopyStringMapKeys returns a sorted slice of keys present in m (testing/order helper).
func CopyStringMapKeys(m map[string][]byte) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range maps.Keys(m) {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
