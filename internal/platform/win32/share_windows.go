//go:build windows

package win32

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	hrBounds           uintptr = 0x8000000b
	hrNoPackageHRESULT uint32  = 0x80073d54 // HRESULT_FROM_WIN32(APPMODEL_ERROR_NO_PACKAGE)
	hrNotImpl          uint32  = 0x80004001
	hrAccessDenied     uint32  = 0x80070005

	asyncStatusCompleted uint32 = 1
	asyncStatusCanceled  uint32 = 2
)

var (
	iidIInspectable = windows.GUID{Data1: 0xaf86e2e0, Data2: 0xb12d, Data3: 0x4c6a,
		Data4: [8]byte{0x9c, 0x5a, 0xd7, 0xaa, 0x65, 0x10, 0x1e, 0x90}}
	iidIAsyncInfo = windows.GUID{Data1: 0x00000036, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}

	iidDataTransferManagerInterop = windows.GUID{Data1: 0x3a3dcd6c, Data2: 0x3eab, Data3: 0x43dc,
		Data4: [8]byte{0xbc, 0xde, 0x45, 0x67, 0x1c, 0xe8, 0x00, 0xc8}}
	iidDataTransferManager = windows.GUID{Data1: 0xa5caee9b, Data2: 0x8708, Data3: 0x49d1,
		Data4: [8]byte{0x8d, 0x36, 0x67, 0xd2, 0x5a, 0x8d, 0xa0, 0x0c}}
	iidDataPackage2 = windows.GUID{Data1: 0x041c1fe9, Data2: 0x2409, Data3: 0x45e1,
		Data4: [8]byte{0xa5, 0x38, 0x4c, 0x53, 0xee, 0xee, 0x04, 0xa7}}
	iidDataPackage3 = windows.GUID{Data1: 0x88f31f5d, Data2: 0x787b, Data3: 0x4d32,
		Data4: [8]byte{0x96, 0x5a, 0xa9, 0x83, 0x81, 0x05, 0xa0, 0x56}}
	iidDataPackage4 = windows.GUID{Data1: 0x13a24ec8, Data2: 0x9382, Data3: 0x536f,
		Data4: [8]byte{0x85, 0x2a, 0x30, 0x45, 0xe1, 0xb2, 0x9a, 0x3b}}
	iidHtmlFormatHelperStatics = windows.GUID{Data1: 0xe22e7749, Data2: 0xdd70, Data3: 0x446f,
		Data4: [8]byte{0xae, 0xfc, 0x61, 0xce, 0xe5, 0x9f, 0x65, 0x5e}}
	iidUriFactory = windows.GUID{Data1: 0x44a9796f, Data2: 0x723e, Data3: 0x4fdf,
		Data4: [8]byte{0xa2, 0x18, 0x03, 0x3e, 0x75, 0xb0, 0xc0, 0x84}}
	iidStorageFileStatics = windows.GUID{Data1: 0x5984c710, Data2: 0xdaf2, Data3: 0x43c8,
		Data4: [8]byte{0x8b, 0xb4, 0xa4, 0xd3, 0xea, 0xcf, 0xd0, 0x3f}}
	iidStorageFolderStatics = windows.GUID{Data1: 0x08f327ff, Data2: 0x85d5, Data3: 0x48b9,
		Data4: [8]byte{0xae, 0xe9, 0x28, 0x51, 0x1e, 0x33, 0x9f, 0x9f}}
	iidStorageItem = windows.GUID{Data1: 0x4207a996, Data2: 0xca2f, Data3: 0x42f7,
		Data4: [8]byte{0xbd, 0xe8, 0x8b, 0x10, 0x45, 0x7a, 0x7f, 0x30}}
	iidRandomAccessStream = windows.GUID{Data1: 0x905a0fe1, Data2: 0xbc53, Data3: 0x11df,
		Data4: [8]byte{0x8c, 0x49, 0x00, 0x1e, 0x4f, 0xc6, 0x86, 0xda}}
	iidRandomAccessStreamReferenceStatics = windows.GUID{Data1: 0x857309dc, Data2: 0x3fbf, Data3: 0x4e7d,
		Data4: [8]byte{0x98, 0x6f, 0xef, 0x3b, 0x1a, 0x07, 0xa9, 0x64}}

	iidHandlerDataRequested = windows.GUID{Data1: 0xec6f9cc8, Data2: 0x46d0, Data3: 0x5e0e,
		Data4: [8]byte{0xb4, 0xd2, 0x7d, 0x77, 0x73, 0xae, 0x37, 0xa0}}
	// TypedEventHandler<DataPackage, ShareCompletedEventArgs> and
	// TypedEventHandler<DataPackage, Object> (ShareCanceled).
	iidHandlerShareCompleted = windows.GUID{Data1: 0xf8f7e24a, Data2: 0x56fe, Data3: 0x58df,
		Data4: [8]byte{0xbc, 0x15, 0x23, 0x65, 0xae, 0xc0, 0x39, 0x66}}
	iidHandlerDataPackageObject = windows.GUID{Data1: 0xc156b0c3, Data2: 0x1cbc, Data3: 0x5ca4,
		Data4: [8]byte{0x90, 0x1c, 0x62, 0xc5, 0xa8, 0xca, 0x5c, 0xb5}}
	iidIterableStorageItem = windows.GUID{Data1: 0xbb8b8418, Data2: 0x65d1, Data3: 0x544b,
		Data4: [8]byte{0xb0, 0x83, 0x6d, 0x17, 0x2f, 0x56, 0x8c, 0x73}}
	iidIteratorStorageItem = windows.GUID{Data1: 0x05b487c2, Data2: 0x3830, Data3: 0x5d3c,
		Data4: [8]byte{0x98, 0xda, 0x25, 0xfa, 0x11, 0x54, 0x2d, 0xbd}}
	iidAsyncOpStorageFileDone = windows.GUID{Data1: 0xe521c894, Data2: 0x2c26, Data3: 0x5946,
		Data4: [8]byte{0x9e, 0x61, 0x2b, 0x5e, 0x18, 0x8d, 0x01, 0xed}}
	iidAsyncOpStorageFolderDone = windows.GUID{Data1: 0xc211026e, Data2: 0x9e63, Data3: 0x5452,
		Data4: [8]byte{0xba, 0x54, 0x3a, 0x07, 0xd6, 0xa9, 0x68, 0x74}}
)

// ShareSupport implements platform.ShareTarget by probing WinRT
// IDataTransferManagerInterop availability (per-window when w is supplied).
func (p *plat) ShareSupport(w platform.Window) platform.CapabilitySupport {
	var hwnd uintptr
	if win, ok := w.(*window); ok && win != nil && !win.closed && win.hwnd != 0 {
		hwnd = win.hwnd
	} else if p.helper != 0 {
		hwnd = p.helper
	} else {
		for _, openWin := range p.order {
			if openWin != nil && !openWin.closed && openWin.hwnd != 0 {
				hwnd = openWin.hwnd
				break
			}
		}
	}
	if err := ensureWinRTProcs(); err != nil {
		return platform.CapabilityUnsupported
	}
	if err := p.initCOM(); err != nil || !p.comUninitialize {
		return platform.CapabilityUnsupported
	}
	interop, err := roGetActivationFactory("Windows.ApplicationModel.DataTransfer.DataTransferManager", &iidDataTransferManagerInterop)
	if err != nil {
		if uint32(errCodeFromError(err)) == hrNoPackageHRESULT && !hasWindowsPackageIdentity() {
			return platform.CapabilityRequiresPackage
		}
		return platform.CapabilityUnsupported
	}
	defer interop.release()

	if hwnd == 0 {
		if hasWindowsPackageIdentity() {
			return platform.CapabilitySupported
		}
		return platform.CapabilityRequiresPackage
	}
	var dtm uintptr
	hr := uint32(interop.call(3, hwnd, uintptr(unsafe.Pointer(&iidDataTransferManager)), uintptr(unsafe.Pointer(&dtm))))
	if dtm != 0 {
		comRelease(dtm)
	}
	return classifyGetForWindowHR(hr, dtm, hasWindowsPackageIdentity())
}

func classifyGetForWindowHR(hr uint32, dtm uintptr, hasPkgIdentity bool) platform.CapabilitySupport {
	switch {
	case hr == 0 && dtm != 0:
		return platform.CapabilitySupported
	case hr == hrNoPackageHRESULT && !hasPkgIdentity:
		return platform.CapabilityRequiresPackage
	case hr == hrAccessDenied || hr == hrNotImpl:
		return platform.CapabilityUnsupported
	default:
		return platform.CapabilityUnsupported
	}
}

func errCodeFromError(err error) uintptr {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return uintptr(errno)
	}
	return 0
}

type winSharePrepared struct {
	title        string
	text         string
	hasText      bool
	htmlFormat   string
	webURI       uintptr // agile Windows.Foundation.Uri
	storageItems []uintptr
	bitmapRef    uintptr // agile RandomAccessStreamReference
	onRelease    func()  // test hook invoked after releasing COM references
}

func (p *winSharePrepared) hasShareText() bool {
	return p.hasText || p.text != ""
}

func (p *winSharePrepared) release() {
	if p == nil {
		return
	}
	if p.webURI != 0 {
		comRelease(p.webURI)
		p.webURI = 0
	}
	for i, item := range p.storageItems {
		if item != 0 {
			comRelease(item)
			p.storageItems[i] = 0
		}
	}
	p.storageItems = nil
	if p.bitmapRef != 0 {
		comRelease(p.bitmapRef)
		p.bitmapRef = 0
	}
	if cb := p.onRelease; cb != nil {
		p.onRelease = nil
		cb()
	}
}

// maxShareTitleBytes bounds the share sheet title taken from the text.
const maxShareTitleBytes = 80

func deriveShareTitle(d platform.ClipboardData) string {
	if s := strings.TrimSpace(d.Text); s != "" {
		if line, _, found := strings.Cut(s, "\n"); found {
			s = strings.TrimSpace(line)
		}
		if len(s) > maxShareTitleBytes {
			cut := maxShareTitleBytes
			for cut > 0 && !utf8.RuneStart(s[cut]) {
				cut--
			}
			s = s[:cut]
		}
		if s != "" {
			return s
		}
	}
	if len(d.URLs) > 0 && strings.TrimSpace(d.URLs[0]) != "" {
		return strings.TrimSpace(d.URLs[0])
	}
	if len(d.Files) > 0 && d.Files[0] != "" {
		return filepath.Base(d.Files[0])
	}
	if d.Image != nil {
		return "Shared Image"
	}
	return "Shared Content"
}

// WinRT has one WebLink slot. Append any further links to Text in input order.
func shareLinkAndText(text string, urls []string) (string, string) {
	var link string
	var body strings.Builder
	for _, raw := range urls {
		u := strings.TrimSpace(raw)
		if u == "" {
			continue
		}
		if link == "" {
			link = u
			continue
		}
		if body.Len() == 0 {
			body.WriteString(strings.TrimRight(text, "\r\n"))
		}
		if body.Len() > 0 {
			body.WriteByte('\n')
		}
		body.WriteString(u)
	}
	if body.Len() == 0 {
		return link, text
	}
	return link, body.String()
}

func buildWinShareText(text string, hasText bool, urls []string) (link, body string, outHasText bool) {
	link, body = shareLinkAndText(text, urls)
	return link, body, hasText || body != ""
}

// prepareWinRTSharePayload creates the agile WinRT objects of the share
// payload on a worker thread and attaches them to s before leaving the WinRT
// MTA apartment so late releases on canceled sessions still run under COM.
func prepareWinRTSharePayload(d platform.ClipboardData, s *winShareSession) (bool, error) {
	ctx := s.ctx
	var pngBytes []byte
	if d.Image != nil {
		select {
		case <-d.Image.Done():
			pngBytes = d.Image.PNG()
		case <-ctx.Done():
			return false, platform.ErrCanceled
		}
		if len(pngBytes) == 0 && !d.HasText && d.Text == "" && d.HTML == "" && len(d.URLs) == 0 && len(d.Files) == 0 {
			return false, errors.New("win32: Share image could not be encoded")
		}
	}

	if ctx.Err() != nil {
		return false, platform.ErrCanceled
	}
	releaseWinRT, err := acquireWinRTThread()
	if err != nil {
		return false, err
	}
	defer releaseWinRT()

	link, text, hasText := buildWinShareText(d.Text, d.HasText, d.URLs)
	prep := &winSharePrepared{
		title:   deriveShareTitle(d),
		text:    text,
		hasText: hasText,
	}
	ok := false
	defer func() {
		if !ok {
			prep.release()
		}
	}()

	if d.HTML != "" {
		htmlFmt, err := createWinRTHTMLFormat(d.HTML)
		if err != nil {
			return false, err
		}
		prep.htmlFormat = htmlFmt
	}

	if link != "" {
		prep.webURI, err = createWinRTURI(link)
		if err != nil {
			return false, err
		}
	}

	for _, rawPath := range d.Files {
		if rawPath == "" {
			continue
		}
		if ctx.Err() != nil {
			return false, platform.ErrCanceled
		}
		info, err := os.Stat(rawPath)
		if err != nil {
			return false, fmt.Errorf("win32: Share %q: %w", rawPath, err)
		}
		absPath, err := filepath.Abs(rawPath)
		if err != nil {
			absPath = filepath.Clean(rawPath)
		}
		item, err := createWinRTStorageItem(ctx, absPath, info.IsDir())
		if err != nil {
			return false, err
		}
		prep.storageItems = append(prep.storageItems, item)
	}

	if len(pngBytes) > 0 {
		ref, err := createWinRTBitmapReference(pngBytes)
		if err != nil {
			return false, err
		}
		prep.bitmapRef = ref
	}

	ok = true
	return s.attachPrepared(prep), nil
}

func createWinRTHTMLFormat(html string) (string, error) {
	factory, err := roGetActivationFactory("Windows.ApplicationModel.DataTransfer.HtmlFormatHelper", &iidHtmlFormatHelperStatics)
	if err != nil {
		return "", err
	}
	defer factory.release()

	hsIn, err := newHString(html)
	if err != nil {
		return "", err
	}
	defer freeHString(hsIn)

	var hsOut uintptr
	hr := uint32(factory.call(7, hsIn, uintptr(unsafe.Pointer(&hsOut)))) // CreateHtmlFormat
	if failed(hr) {
		return "", hresultError("IHtmlFormatHelperStatics.CreateHtmlFormat", hr)
	}
	defer freeHString(hsOut)
	return hstringToString(hsOut), nil
}

func createWinRTURI(rawURL string) (uintptr, error) {
	factory, err := roGetActivationFactory("Windows.Foundation.Uri", &iidUriFactory)
	if err != nil {
		return 0, err
	}
	defer factory.release()

	hs, err := newHString(rawURL)
	if err != nil {
		return 0, err
	}
	defer freeHString(hs)

	var uriObj uintptr
	hr := uint32(factory.call(6, hs, uintptr(unsafe.Pointer(&uriObj)))) // CreateUri
	if failed(hr) {
		return 0, hresultError("IUriRuntimeClassFactory.CreateUri", hr)
	}
	return uriObj, nil
}

func createWinRTStorageItem(ctx context.Context, absPath string, isDir bool) (uintptr, error) {
	className := "Windows.Storage.StorageFile"
	staticsIID := &iidStorageFileStatics
	handlerIID := iidAsyncOpStorageFileDone
	if isDir {
		className = "Windows.Storage.StorageFolder"
		staticsIID = &iidStorageFolderStatics
		handlerIID = iidAsyncOpStorageFolderDone
	}

	factory, err := roGetActivationFactory(className, staticsIID)
	if err != nil {
		return 0, err
	}
	defer factory.release()

	hs, err := newHString(absPath)
	if err != nil {
		return 0, err
	}
	defer freeHString(hs)

	var op uintptr
	hr := uint32(factory.call(6, hs, uintptr(unsafe.Pointer(&op)))) // GetFileFromPathAsync / GetFolderFromPathAsync
	if failed(hr) {
		return 0, hresultError(className+".FromPathAsync", hr)
	}
	if op == 0 {
		return 0, errors.New("win32: null WinRT async operation")
	}
	defer comRelease(op)

	obj, err := awaitWinRTAsyncOp(ctx, op, handlerIID)
	if err != nil {
		return 0, err
	}
	defer comRelease(obj)

	item, err := comQueryInterface(obj, &iidStorageItem)
	if err != nil {
		return 0, err
	}
	return item, nil
}

func awaitWinRTAsyncOp(ctx context.Context, op uintptr, handlerIID windows.GUID) (uintptr, error) {
	doneCh := make(chan uint32, 1)
	var once sync.Once
	handler, err := newWinRTHandler(handlerIID, func(_, status uintptr) {
		once.Do(func() {
			doneCh <- uint32(status)
		})
	})
	if err != nil {
		return 0, err
	}
	defer func() {
		disconnectWinRTHandler(handler)
		comRelease(handler)
	}()

	if hr := comCall(op, 6, handler); failed(hr) { // IAsyncOperation::put_Completed
		return 0, hresultError("IAsyncOperation.put_Completed", hr)
	}

	var ctxDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}

	var status uint32
	select {
	case status = <-doneCh:
	case <-ctxDone:
		if info, qerr := comQueryInterface(op, &iidIAsyncInfo); qerr == nil {
			_ = comCall(info, 9) // IAsyncInfo::Cancel
			comRelease(info)
		}
		return 0, platform.ErrCanceled
	}

	if status == asyncStatusCanceled {
		if ctx != nil && ctx.Err() != nil {
			return 0, platform.ErrCanceled
		}
		return 0, platform.ErrCanceled
	}
	if status != asyncStatusCompleted {
		if info, qerr := comQueryInterface(op, &iidIAsyncInfo); qerr == nil {
			var errHR uint32
			_ = comCall(info, 8, uintptr(unsafe.Pointer(&errHR))) // IAsyncInfo::get_ErrorCode
			comRelease(info)
			if errHR != 0 {
				return 0, hresultError("WinRT async operation", errHR)
			}
		}
		return 0, fmt.Errorf("win32: WinRT async operation ended with status %d", status)
	}

	var res uintptr
	if hr := comCall(op, 8, uintptr(unsafe.Pointer(&res))); failed(hr) { // IAsyncOperation::GetResults
		return 0, hresultError("IAsyncOperation.GetResults", hr)
	}
	if res == 0 {
		return 0, errors.New("win32: WinRT async GetResults returned null")
	}
	return res, nil
}

func createWinRTBitmapReference(pngBytes []byte) (uintptr, error) {
	hMem := call(procGlobalAlloc, gmemMoveable, uintptr(len(pngBytes)))
	if hMem == 0 {
		return 0, hresultError("GlobalAlloc", hrOutOfMemory)
	}
	ptr := call(procGlobalLock, hMem)
	if ptr == 0 {
		call(procGlobalFree, hMem)
		return 0, hresultError("GlobalLock", hrOutOfMemory)
	}
	copy(unsafe.Slice((*byte)(addrPointer(ptr)), len(pngBytes)), pngBytes)
	call(procGlobalUnlock, hMem)

	var istream uintptr
	hr := uint32(call(procCreateStreamOnHGlobal, hMem, 1, uintptr(unsafe.Pointer(&istream))))
	if failed(hr) || istream == 0 {
		call(procGlobalFree, hMem)
		if failed(hr) {
			return 0, hresultError("CreateStreamOnHGlobal", hr)
		}
		return 0, errors.New("win32: CreateStreamOnHGlobal returned null")
	}
	defer comRelease(istream)

	var rastream uintptr
	hr = uint32(call(procCreateRandomAccessStreamOverStream, istream, 0,
		uintptr(unsafe.Pointer(&iidRandomAccessStream)), uintptr(unsafe.Pointer(&rastream))))
	if failed(hr) || rastream == 0 {
		if failed(hr) {
			return 0, hresultError("CreateRandomAccessStreamOverStream", hr)
		}
		return 0, errors.New("win32: CreateRandomAccessStreamOverStream returned null")
	}
	defer comRelease(rastream)

	factory, err := roGetActivationFactory("Windows.Storage.Streams.RandomAccessStreamReference", &iidRandomAccessStreamReferenceStatics)
	if err != nil {
		return 0, err
	}
	defer factory.release()

	var ref uintptr
	hr = uint32(factory.call(8, rastream, uintptr(unsafe.Pointer(&ref)))) // CreateFromStream
	if failed(hr) {
		return 0, hresultError("IRandomAccessStreamReferenceStatics.CreateFromStream", hr)
	}
	return ref, nil
}

func wrapWinRTShareError(op string, hr uint32) error {
	return classifyWinRTShareError(hresultError(op, hr), hr)
}

func wrapWinRTShareErr(err error) error {
	if err == nil {
		return nil
	}
	return classifyWinRTShareError(err, uint32(errCodeFromError(err)))
}

func classifyWinRTShareError(base error, hr uint32) error {
	return classifyWinRTShareErrorWithIdentity(base, hr, hasWindowsPackageIdentity())
}

func classifyWinRTShareErrorWithIdentity(base error, hr uint32, hasPkgIdentity bool) error {
	const hrClassNotReg uint32 = 0x80040154 // REGDB_E_CLASSNOTREG
	switch hr {
	case hrNoPackageHRESULT:
		if !hasPkgIdentity {
			return fmt.Errorf("%w: Windows Share UI requires packaged app identity: %w", platform.ErrUnsupported, base)
		}
		return fmt.Errorf("%w: Windows Share package identity unavailable: %w", platform.ErrUnavailable, base)
	case hrNotImpl, hrClassNotReg:
		return fmt.Errorf("%w: Windows Share UI not supported: %w", platform.ErrUnsupported, base)
	case hrAccessDenied:
		return fmt.Errorf("win32: Windows Share denied: %w", base)
	default:
		return fmt.Errorf("win32: Windows Share failed: %w", base)
	}
}

func populateDataPackage(pkg uintptr, prep *winSharePrepared) error {
	if prep == nil {
		return errors.New("win32: empty prepared share data")
	}

	var props uintptr
	if hr := comCall(pkg, 7, uintptr(unsafe.Pointer(&props))); failed(hr) || props == 0 { // get_Properties
		return hresultError("IDataPackage.get_Properties", hr)
	}
	hsTitle, err := newHString(prep.title)
	if err != nil {
		comRelease(props)
		return err
	}
	hr := comCall(props, 7, hsTitle) // IDataPackagePropertySet::put_Title
	freeHString(hsTitle)
	comRelease(props)
	if failed(hr) {
		return hresultError("IDataPackagePropertySet.put_Title", hr)
	}

	if prep.hasShareText() {
		hsText, err := newHString(prep.text)
		if err != nil {
			return err
		}
		hr = comCall(pkg, 16, hsText) // SetText
		freeHString(hsText)
		if failed(hr) {
			return hresultError("IDataPackage.SetText", hr)
		}
	}

	if prep.htmlFormat != "" {
		hsHTML, err := newHString(prep.htmlFormat)
		if err != nil {
			return err
		}
		hr = comCall(pkg, 18, hsHTML) // SetHtmlFormat
		freeHString(hsHTML)
		if failed(hr) {
			return hresultError("IDataPackage.SetHtmlFormat", hr)
		}
	}

	if prep.webURI != 0 {
		pkg2, err := comQueryInterface(pkg, &iidDataPackage2)
		if err != nil {
			return err
		}
		hr = comCall(pkg2, 7, prep.webURI) // IDataPackage2::SetWebLink
		comRelease(pkg2)
		if failed(hr) {
			return hresultError("IDataPackage2.SetWebLink", hr)
		}
	}

	if len(prep.storageItems) > 0 {
		iterable, err := newStorageItemIterable(prep.storageItems)
		if err != nil {
			return err
		}
		hr = comCall(pkg, 22, iterable) // SetStorageItemsReadOnly
		comRelease(iterable)
		if failed(hr) {
			return hresultError("IDataPackage.SetStorageItemsReadOnly", hr)
		}
	}

	if prep.bitmapRef != 0 {
		if hr = comCall(pkg, 21, prep.bitmapRef); failed(hr) { // SetBitmap
			return hresultError("IDataPackage.SetBitmap", hr)
		}
	}

	return nil
}

var _ platform.ShareTarget = (*plat)(nil)

// shareDataRequestTimeout bounds the wait between ShowShareUIForWindow and the
// DataRequested event (Chromium uses the same 30 s limit).
var shareDataRequestTimeout = 30 * time.Second

// winShareSession is one Window.Share request. A window has at most one
// session. The worker shares ctx and the prepMu-protected payload with
// the UI (STA) thread, which owns the remaining fields. WinRT callbacks
// that may run on other threads post to the UI thread and find the session by
// HWND and generation.
type winShareSession struct {
	ctx        context.Context
	cancel     context.CancelFunc
	hwnd       uintptr
	gen        uint64
	done       func(error)
	doneErr    error
	stopCancel func() bool
	timeout    *time.Timer
	ended      bool
	showing    bool // inside ShowShareUIForWindow; release waits until it returns
	handedOff  bool // the DataPackage has been filled for the share broker

	prepMu      sync.Mutex
	pendingPrep *winSharePrepared
	released    bool

	prep           *winSharePrepared
	dtm            uintptr // IDataTransferManager of hwnd
	dataReqHandler uintptr
	dataReqToken   uintptr
	// IDataPackage3/IDataPackage4 of the handed-off package while waiting for
	// ShareCompleted or ShareCanceled.
	pkg3, pkg4                        uintptr
	completedHandler, canceledHandler uintptr
	completedToken, canceledToken     uintptr
}

func (s *winShareSession) attachPrepared(prep *winSharePrepared) bool {
	s.prepMu.Lock()
	if s.released {
		s.prepMu.Unlock()
		prep.release()
		return false
	}
	s.pendingPrep = prep
	s.prepMu.Unlock()
	return true
}

func (s *winShareSession) takePrepared() *winSharePrepared {
	s.prepMu.Lock()
	defer s.prepMu.Unlock()
	if s.released {
		return nil
	}
	prep := s.pendingPrep
	s.pendingPrep = nil
	return prep
}

// Share implements platform.ShareTarget with WinRT DataTransferManager bound
// to w's HWND (IDataTransferManagerInterop). A newer Share on the same window
// ends the previous session with ErrCanceled.
func (p *plat) Share(ctx context.Context, w platform.Window, data platform.ShareData, _ platform.Rect, done func(error)) {
	if p.shuttingDown || p.dead {
		return
	}
	report := func(err error) {
		if done != nil {
			p.Post(func() { done(err) })
		}
	}
	win, _ := w.(*window)
	switch {
	case ctx != nil && ctx.Err() != nil:
		report(platform.ErrCanceled)
		return
	case win == nil || win.closed || win.hwnd == 0:
		report(errors.New("win32: Share target window is closed"))
		return
	case len(data.StreamFiles) > 0:
		report(platform.ErrUnsupported)
		return
	}
	if ensureWinRTProcs() != nil || findProcs(winrtShareProcs) != nil {
		report(platform.ErrUnsupported)
		return
	}
	if err := p.initCOM(); err != nil || !p.comUninitialize {
		report(platform.ErrUnsupported)
		return
	}
	s := p.beginShare(ctx, win.hwnd, done)
	go func() {
		attached, err := prepareWinRTSharePayload(data.Clipboard, s)
		if err == nil && !attached {
			return
		}
		p.Post(func() {
			if err != nil {
				p.endShare(s, err)
				return
			}
			p.presentShare(s, nil, interopGetForWindow, interopShowShareUI)
		})
	}()
}

// beginShare registers a new session for hwnd, ending the current one.
func (p *plat) beginShare(ctx context.Context, hwnd uintptr, done func(error)) *winShareSession {
	if old := p.shareSessions[hwnd]; old != nil {
		p.endShare(old, platform.ErrCanceled)
	}
	if p.shareSessions == nil {
		p.shareSessions = make(map[uintptr]*winShareSession)
	}
	p.shareGen++
	if ctx == nil {
		ctx = context.Background()
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	s := &winShareSession{ctx: sessionCtx, cancel: cancel, hwnd: hwnd, gen: p.shareGen, done: done}
	p.shareSessions[hwnd] = s
	if ctx.Done() != nil {
		s.stopCancel = context.AfterFunc(ctx, func() {
			p.Post(func() { p.endShare(s, platform.ErrCanceled) })
		})
	}
	return s
}

// currentShare returns the live session of hwnd if it has generation gen.
func (p *plat) currentShare(hwnd uintptr, gen uint64) *winShareSession {
	if s := p.shareSessions[hwnd]; s != nil && s.gen == gen {
		return s
	}
	return nil
}

func interopGetForWindow(hwnd uintptr) (uintptr, uint32) {
	interop, err := roGetActivationFactory("Windows.ApplicationModel.DataTransfer.DataTransferManager", &iidDataTransferManagerInterop)
	if err != nil {
		return 0, uint32(errCodeFromError(err))
	}
	defer interop.release()
	var dtm uintptr
	hr := uint32(interop.call(3, hwnd, uintptr(unsafe.Pointer(&iidDataTransferManager)), uintptr(unsafe.Pointer(&dtm)))) // GetForWindow
	return dtm, hr
}

func interopShowShareUI(hwnd uintptr) uint32 {
	interop, err := roGetActivationFactory("Windows.ApplicationModel.DataTransfer.DataTransferManager", &iidDataTransferManagerInterop)
	if err != nil {
		return uint32(errCodeFromError(err))
	}
	defer interop.release()
	return uint32(interop.call(4, hwnd)) // ShowShareUIForWindow
}

// presentShare subscribes to DataRequested and shows the share sheet. It owns
// prep from here on (taking the background-prepared payload when prep is nil).
func (p *plat) presentShare(s *winShareSession, prep *winSharePrepared, getForWindow func(hwnd uintptr) (uintptr, uint32), show func(hwnd uintptr) uint32) {
	if prep == nil {
		prep = s.takePrepared()
	}
	if prep == nil {
		return
	}
	if s.ended {
		prep.release()
		return
	}
	s.prep = prep
	dtm, hr := getForWindow(s.hwnd)
	if failed(hr) || dtm == 0 {
		if dtm != 0 {
			comRelease(dtm)
		}
		p.endShare(s, wrapWinRTShareError("IDataTransferManagerInterop.GetForWindow", hr))
		return
	}
	s.dtm = dtm
	hwnd, gen := s.hwnd, s.gen
	handler, err := newWinRTHandler(iidHandlerDataRequested, func(_, args uintptr) {
		p.onDataRequested(hwnd, gen, args)
	})
	if err != nil {
		p.endShare(s, err)
		return
	}
	s.dataReqHandler = handler
	if hr := comCall(dtm, 6, handler, uintptr(unsafe.Pointer(&s.dataReqToken))); failed(hr) { // add_DataRequested
		s.dataReqToken = 0
		p.endShare(s, wrapWinRTShareError("IDataTransferManager.add_DataRequested", hr))
		return
	}
	if err := platform.ShellCanceled(s.ctx); err != nil {
		p.endShare(s, err)
		return
	}
	timeout := shareDataRequestTimeout
	s.timeout = time.AfterFunc(timeout, func() {
		p.Post(func() {
			if s := p.currentShare(hwnd, gen); s != nil && !s.handedOff {
				p.endShare(s, fmt.Errorf("win32: the share sheet did not request data within %v", timeout))
			}
		})
	})
	// DataRequested may run inside this call, and nested message loops may
	// end the session; its objects are released only after the call returns.
	s.showing = true
	hr = show(hwnd)
	s.showing = false
	switch {
	case s.ended:
		p.releaseShareSession(s, false)
	case failed(hr):
		p.endShare(s, wrapWinRTShareError("IDataTransferManagerInterop.ShowShareUIForWindow", hr))
	}
}

// onDataRequested fills the DataPackage of a DataRequested event. The event is
// raised on the thread of the HWND, which is the UI thread.
func (p *plat) onDataRequested(hwnd uintptr, gen uint64, args uintptr) {
	var req uintptr
	if hr := comCall(args, 6, uintptr(unsafe.Pointer(&req))); failed(hr) || req == 0 { // get_Request
		if p.onUIThread() {
			if s := p.currentShare(hwnd, gen); s != nil {
				p.endShare(s, wrapWinRTShareError("IDataRequestedEventArgs.get_Request", hr))
			}
		}
		return
	}
	defer comRelease(req)
	if !p.onUIThread() {
		failDataRequest(req, "Share is unavailable")
		return
	}
	s := p.currentShare(hwnd, gen)
	if s == nil || s.handedOff {
		failDataRequest(req, "Share was canceled")
		return
	}
	if err := platform.ShellCanceled(s.ctx); err != nil {
		failDataRequest(req, "Share was canceled")
		p.endShare(s, err)
		return
	}
	var pkg uintptr
	if hr := comCall(req, 6, uintptr(unsafe.Pointer(&pkg))); failed(hr) || pkg == 0 { // get_Data
		err := wrapWinRTShareError("IDataRequest.get_Data", hr)
		failDataRequest(req, err.Error())
		p.endShare(s, err)
		return
	}
	defer comRelease(pkg)
	if err := populateDataPackage(pkg, s.prep); err != nil {
		failDataRequest(req, err.Error())
		p.endShare(s, err)
		return
	}
	s.handedOff = true
	if s.timeout != nil {
		s.timeout.Stop()
	}
	if !p.watchShareOutcome(s, pkg) {
		p.endShare(s, nil)
	}
}

func failDataRequest(req uintptr, text string) {
	if msg, err := newHString(text); err == nil {
		_ = comCall(req, 9, msg) // FailWithDisplayText
		freeHString(msg)
	}
}

// watchShareOutcome subscribes to ShareCompleted (IDataPackage3) and
// ShareCanceled (IDataPackage4). It reports false, leaving nothing subscribed,
// when the host lacks either event; the caller then treats the hand-off as
// completion.
func (p *plat) watchShareOutcome(s *winShareSession, pkg uintptr) bool {
	pkg3, err3 := comQueryInterface(pkg, &iidDataPackage3)
	pkg4, err4 := comQueryInterface(pkg, &iidDataPackage4)
	s.pkg3, s.pkg4 = pkg3, pkg4
	if err3 != nil || err4 != nil {
		s.releaseOutcome()
		return false
	}
	hwnd, gen := s.hwnd, s.gen
	finish := func(err error) {
		p.Post(func() {
			if s := p.currentShare(hwnd, gen); s != nil {
				p.endShare(s, err)
			}
		})
	}
	var herr error
	s.completedHandler, herr = newWinRTHandler(iidHandlerShareCompleted, func(_, _ uintptr) { finish(nil) })
	if herr == nil {
		s.canceledHandler, herr = newWinRTHandler(iidHandlerDataPackageObject, func(_, _ uintptr) { finish(platform.ErrCanceled) })
	}
	if herr != nil ||
		failed(comCall(pkg3, 6, s.completedHandler, uintptr(unsafe.Pointer(&s.completedToken)))) || // add_ShareCompleted
		failed(comCall(pkg4, 6, s.canceledHandler, uintptr(unsafe.Pointer(&s.canceledToken)))) { // add_ShareCanceled
		s.releaseOutcome()
		return false
	}
	return true
}

func deliverShareDone(s *winShareSession) {
	if s != nil && s.done != nil {
		fn := s.done
		s.done = nil
		fn(s.doneErr)
	}
}

// endShare ends s once: it reports err asynchronously and releases the WinRT
// objects after the current callback returns (or, inside
// ShowShareUIForWindow, once that call returns), because the host does not
// expect DataRequested to be removed while it is raising it.
func (p *plat) endShare(s *winShareSession, err error) {
	if s.ended {
		return
	}
	s.ended = true
	s.doneErr = err
	if p.shareSessions[s.hwnd] == s {
		delete(p.shareSessions, s.hwnd)
	}
	if s.stopCancel != nil {
		s.stopCancel()
	}
	s.cancel()
	if s.timeout != nil {
		s.timeout.Stop()
	}
	if p.pendingShareReleases == nil {
		p.pendingShareReleases = make(map[*winShareSession]struct{})
	}
	p.pendingShareReleases[s] = struct{}{}
	if !p.shuttingDown {
		p.Post(func() { p.releaseShareSession(s, true) })
	}
}

func (p *plat) releaseShareSession(s *winShareSession, deliverDone bool) {
	if s == nil {
		return
	}
	if !s.showing {
		s.release()
	}
	if deliverDone {
		deliverShareDone(s)
	}
	if !s.showing && s.done == nil && p != nil && p.pendingShareReleases != nil {
		delete(p.pendingShareReleases, s)
	}
}

func (s *winShareSession) releaseOutcome() {
	// Snapshot and clear fields before COM calls so any reentrant STA pump sees clean state.
	pkg3, pkg4 := s.pkg3, s.pkg4
	completedHandler, canceledHandler := s.completedHandler, s.canceledHandler
	completedToken, canceledToken := s.completedToken, s.canceledToken
	s.pkg3, s.pkg4, s.completedHandler, s.canceledHandler, s.completedToken, s.canceledToken = 0, 0, 0, 0, 0, 0
	if pkg3 != 0 {
		if completedToken != 0 {
			_ = comCall(pkg3, 7, completedToken) // remove_ShareCompleted
		}
		comRelease(pkg3)
	}
	if pkg4 != 0 {
		if canceledToken != 0 {
			_ = comCall(pkg4, 7, canceledToken) // remove_ShareCanceled
		}
		comRelease(pkg4)
	}
	for _, h := range [...]uintptr{completedHandler, canceledHandler} {
		if h != 0 {
			disconnectWinRTHandler(h)
			comRelease(h)
		}
	}
}

func (s *winShareSession) release() {
	s.prepMu.Lock()
	s.released = true
	pendingPrep := s.pendingPrep
	s.pendingPrep = nil
	s.prepMu.Unlock()
	dtm, dataReqToken, dataReqHandler, prep := s.dtm, s.dataReqToken, s.dataReqHandler, s.prep
	s.dtm, s.dataReqToken, s.dataReqHandler, s.prep = 0, 0, 0, nil
	s.releaseOutcome()
	if pendingPrep != nil {
		pendingPrep.release()
	}
	if dtm != 0 {
		if dataReqToken != 0 {
			_ = comCall(dtm, 7, dataReqToken) // remove_DataRequested
		}
		comRelease(dtm)
	}
	if dataReqHandler != 0 {
		disconnectWinRTHandler(dataReqHandler)
		comRelease(dataReqHandler)
	}
	if prep != nil {
		prep.release()
	}
}

// cancelShareForWindow ends the share session of a closing window.
func (p *plat) cancelShareForWindow(hwnd uintptr) {
	if s := p.shareSessions[hwnd]; s != nil {
		p.endShare(s, platform.ErrCanceled)
	}
}

// cleanupShareSessions ends every share session at shutdown and flushes both
// COM release and any undelivered done callbacks on a finite snapshot.
func (p *plat) cleanupShareSessions() {
	for _, s := range p.shareSessions {
		p.endShare(s, platform.ErrCanceled)
	}
	if len(p.pendingShareReleases) == 0 {
		return
	}
	pending := make([]*winShareSession, 0, len(p.pendingShareReleases))
	for s := range p.pendingShareReleases {
		pending = append(pending, s)
	}
	p.pendingShareReleases = nil
	for _, s := range pending {
		s.release()
		deliverShareDone(s)
	}
}

// --- Unmanaged agile IIterable<IStorageItem> and IIterator<IStorageItem> ---

type storageItemList struct {
	vtable   uintptr
	refs     uint32
	count    uint32
	itemsPtr uintptr // CoTaskMemAlloc'd [count]uintptr of AddRef'd IStorageItem
}

type storageItemIterator struct {
	vtable uintptr
	refs   uint32
	list   uintptr // AddRef'd *storageItemList
	index  uint32
}

var (
	storageListMethods = [7]uintptr{
		syscall.NewCallback(storageListQI),
		syscall.NewCallback(storageListAddRef),
		syscall.NewCallback(storageListRelease),
		syscall.NewCallback(winrtStubGetIids),
		syscall.NewCallback(winrtStubGetClassName),
		syscall.NewCallback(winrtStubGetTrustLevel),
		syscall.NewCallback(storageListFirst),
	}
	storageIterMethods = [10]uintptr{
		syscall.NewCallback(storageIterQI),
		syscall.NewCallback(storageIterAddRef),
		syscall.NewCallback(storageIterRelease),
		syscall.NewCallback(winrtStubGetIids),
		syscall.NewCallback(winrtStubGetClassName),
		syscall.NewCallback(winrtStubGetTrustLevel),
		syscall.NewCallback(storageIterCurrent),
		syscall.NewCallback(storageIterHasCurrent),
		syscall.NewCallback(storageIterMoveNext),
		syscall.NewCallback(storageIterGetMany),
	}

	nativeStorageListVtable = sync.OnceValue(func() uintptr {
		ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(storageListMethods))
		if ptr != 0 {
			*(*[len(storageListMethods)]uintptr)(addrPointer(ptr)) = storageListMethods
		}
		return ptr
	})
	nativeStorageIterVtable = sync.OnceValue(func() uintptr {
		ptr := call(procCoTaskMemAlloc, unsafe.Sizeof(storageIterMethods))
		if ptr != 0 {
			*(*[len(storageIterMethods)]uintptr)(addrPointer(ptr)) = storageIterMethods
		}
		return ptr
	})
)

func winrtStubGetIids(_, count, iids uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if count != 0 {
			*(*uint32)(addrPointer(count)) = 0
		}
		if iids != 0 {
			*(*uintptr)(addrPointer(iids)) = 0
		}
		return 0
	})
}

func winrtStubGetClassName(_, out uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if out == 0 {
			return hrPointer
		}
		*(*uintptr)(addrPointer(out)) = 0
		return 0
	})
}

func winrtStubGetTrustLevel(_, out uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if out == 0 {
			return hrPointer
		}
		*(*uint32)(addrPointer(out)) = 0
		return 0
	})
}

func newStorageItemIterable(items []uintptr) (uintptr, error) {
	vt := nativeStorageListVtable()
	if vt == 0 {
		return 0, hresultError("CoTaskMemAlloc", hrOutOfMemory)
	}
	objPtr := call(procCoTaskMemAlloc, unsafe.Sizeof(storageItemList{}))
	if objPtr == 0 {
		return 0, hresultError("CoTaskMemAlloc", hrOutOfMemory)
	}
	var arrPtr uintptr
	if len(items) > 0 {
		arrPtr = call(procCoTaskMemAlloc, uintptr(len(items))*unsafe.Sizeof(uintptr(0)))
		if arrPtr == 0 {
			call(procCoTaskMemFree, objPtr)
			return 0, hresultError("CoTaskMemAlloc", hrOutOfMemory)
		}
		dst := unsafe.Slice((*uintptr)(addrPointer(arrPtr)), len(items))
		for i, item := range items {
			comAddRef(item)
			dst[i] = item
		}
	}
	*(*storageItemList)(addrPointer(objPtr)) = storageItemList{
		vtable:   vt,
		refs:     1,
		count:    uint32(len(items)),
		itemsPtr: arrPtr,
	}
	return objPtr, nil
}

func storageListQI(this, riid, out uintptr) uintptr {
	return guardedQueryInterface(out, func() uintptr {
		if out == 0 {
			return hrPointer
		}
		*(*uintptr)(addrPointer(out)) = 0
		if riid == 0 {
			return hrPointer
		}
		id := *(*windows.GUID)(addrPointer(riid))
		if id == iidIUnknown || id == iidIInspectable || id == iidIAgileObject || id == iidIterableStorageItem {
			*(*uintptr)(addrPointer(out)) = this
			storageListAddRef(this)
			return 0
		}
		return hrNoInterface
	})
}

func storageListAddRef(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		l := (*storageItemList)(addrPointer(this))
		return uintptr(atomic.AddUint32(&l.refs, 1))
	})
}

func storageListRelease(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		l := (*storageItemList)(addrPointer(this))
		n := atomic.AddUint32(&l.refs, ^uint32(0))
		if n == 0 {
			if l.itemsPtr != 0 {
				arr := unsafe.Slice((*uintptr)(addrPointer(l.itemsPtr)), l.count)
				for _, item := range arr {
					comRelease(item)
				}
				call(procCoTaskMemFree, l.itemsPtr)
			}
			call(procCoTaskMemFree, this)
		}
		return uintptr(n)
	})
}

func storageListFirst(this, out uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if out == 0 {
			return hrPointer
		}
		*(*uintptr)(addrPointer(out)) = 0
		vt := nativeStorageIterVtable()
		if vt == 0 {
			return hrOutOfMemory
		}
		itPtr := call(procCoTaskMemAlloc, unsafe.Sizeof(storageItemIterator{}))
		if itPtr == 0 {
			return hrOutOfMemory
		}
		storageListAddRef(this)
		*(*storageItemIterator)(addrPointer(itPtr)) = storageItemIterator{
			vtable: vt,
			refs:   1,
			list:   this,
		}
		*(*uintptr)(addrPointer(out)) = itPtr
		return 0
	})
}

func storageIterQI(this, riid, out uintptr) uintptr {
	return guardedQueryInterface(out, func() uintptr {
		if out == 0 {
			return hrPointer
		}
		*(*uintptr)(addrPointer(out)) = 0
		if riid == 0 {
			return hrPointer
		}
		id := *(*windows.GUID)(addrPointer(riid))
		if id == iidIUnknown || id == iidIInspectable || id == iidIAgileObject || id == iidIteratorStorageItem {
			*(*uintptr)(addrPointer(out)) = this
			storageIterAddRef(this)
			return 0
		}
		return hrNoInterface
	})
}

func storageIterAddRef(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		it := (*storageItemIterator)(addrPointer(this))
		return uintptr(atomic.AddUint32(&it.refs, 1))
	})
}

func storageIterRelease(this uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		it := (*storageItemIterator)(addrPointer(this))
		n := atomic.AddUint32(&it.refs, ^uint32(0))
		if n == 0 {
			if it.list != 0 {
				storageListRelease(it.list)
			}
			call(procCoTaskMemFree, this)
		}
		return uintptr(n)
	})
}

func storageIterCurrent(this, out uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if out == 0 {
			return hrPointer
		}
		*(*uintptr)(addrPointer(out)) = 0
		it := (*storageItemIterator)(addrPointer(this))
		l := (*storageItemList)(addrPointer(it.list))
		if it.index >= l.count {
			return hrBounds
		}
		arr := unsafe.Slice((*uintptr)(addrPointer(l.itemsPtr)), l.count)
		item := arr[it.index]
		comAddRef(item)
		*(*uintptr)(addrPointer(out)) = item
		return 0
	})
}

func storageIterHasCurrent(this, out uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if out == 0 {
			return hrPointer
		}
		it := (*storageItemIterator)(addrPointer(this))
		l := (*storageItemList)(addrPointer(it.list))
		if it.index < l.count {
			*(*byte)(addrPointer(out)) = 1
		} else {
			*(*byte)(addrPointer(out)) = 0
		}
		return 0
	})
}

func storageIterMoveNext(this, out uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		if out == 0 {
			return hrPointer
		}
		it := (*storageItemIterator)(addrPointer(this))
		l := (*storageItemList)(addrPointer(it.list))
		if it.index < l.count {
			it.index++
		}
		if it.index < l.count {
			*(*byte)(addrPointer(out)) = 1
		} else {
			*(*byte)(addrPointer(out)) = 0
		}
		return 0
	})
}

func storageIterGetMany(this, capacity uintptr, itemsPtr, actualOut uintptr) uintptr {
	return guardedHRESULT(func() uintptr {
		return storageIterGetManyInner(this, capacity, itemsPtr, actualOut)
	})
}

func storageIterGetManyInner(this, capacity uintptr, itemsPtr, actualOut uintptr) uintptr {
	if actualOut == 0 {
		return hrPointer
	}
	*(*uint32)(addrPointer(actualOut)) = 0
	capN := uint32(capacity)
	if capN == 0 {
		return 0
	}
	if itemsPtr == 0 {
		return hrPointer
	}
	it := (*storageItemIterator)(addrPointer(this))
	l := (*storageItemList)(addrPointer(it.list))
	rem := uint32(0)
	if it.index < l.count {
		rem = l.count - it.index
	}
	take := min(capN, rem)
	if take == 0 {
		return 0
	}
	src := unsafe.Slice((*uintptr)(addrPointer(l.itemsPtr)), l.count)
	dst := unsafe.Slice((*uintptr)(addrPointer(itemsPtr)), take)
	for i := uint32(0); i < take; i++ {
		item := src[it.index+i]
		comAddRef(item)
		dst[i] = item
	}
	it.index += take
	*(*uint32)(addrPointer(actualOut)) = take
	return 0
}

func comAddRef(obj uintptr) {
	if obj != 0 {
		_ = comCall(obj, unknownAddRef)
	}
}
