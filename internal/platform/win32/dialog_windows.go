//go:build windows

package win32

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var errDialogShown = fmt.Errorf("win32: a file dialog is already shown: %w", platform.ErrUnavailable)

// File dialog classes and interfaces (shobjidl_core.h).
var (
	clsidFileOpenDialog = windows.GUID{Data1: 0xdc1c5a9c, Data2: 0xe88a, Data3: 0x4dde,
		Data4: [8]byte{0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}}
	clsidFileSaveDialog = windows.GUID{Data1: 0xc0b4e2f3, Data2: 0xba21, Data3: 0x4773,
		Data4: [8]byte{0x8d, 0xba, 0x33, 0x5e, 0xc9, 0x46, 0xeb, 0x8b}}
	iidFileOpenDialog = windows.GUID{Data1: 0xd57c7288, Data2: 0xd4ad, Data3: 0x4768,
		Data4: [8]byte{0xbe, 0x02, 0x9d, 0x96, 0x95, 0x32, 0xd9, 0x60}}
	iidFileSaveDialog = windows.GUID{Data1: 0x84bccd23, Data2: 0x5fde, Data3: 0x4cdb,
		Data4: [8]byte{0xae, 0xa4, 0xaf, 0x64, 0xb8, 0x3d, 0x78, 0xab}}
	iidShellItem = windows.GUID{Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee,
		Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}
	iidOleWindow = windows.GUID{Data1: 0x00000114,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

// Vtable indices of the methods used. IFileDialog derives from
// IModalWindow, which derives from IUnknown.
const (
	modalWindowShow = 3

	fileDialogSetFileTypes        = 4
	fileDialogSetFileTypeIndex    = 5
	fileDialogSetOptions          = 9
	fileDialogGetOptions          = 10
	fileDialogSetFolder           = 12
	fileDialogGetFolder           = 13
	fileDialogSetFileName         = 15
	fileDialogGetFileName         = 16
	fileDialogSetTitle            = 17
	fileDialogGetResult           = 20
	fileDialogSetDefaultExtension = 22
	fileDialogClose               = 23
	fileOpenDialogGetResults      = 27

	shellItemGetDisplayName = 5

	shellItemArrayGetCount  = 7
	shellItemArrayGetItemAt = 8

	oleWindowGetWindow = 3
)

// File dialog options (FILEOPENDIALOGOPTIONS) and other COM constants.
const (
	fosOverwritePrompt  = 0x2
	fosNoChangeDir      = 0x8
	fosPickFolders      = 0x20
	fosForceFileSystem  = 0x40
	fosAllowMultiSelect = 0x200
	fosPathMustExist    = 0x800
	fosFileMustExist    = 0x1000
	fosNoTestFileCreate = 0x10000
	sigdnFileSysPath    = 0x80058000
	hrCancelled         = 0x800704c7 // HRESULT_FROM_WIN32(ERROR_CANCELLED)
)

// filterSpec is COMDLG_FILTERSPEC.
type filterSpec struct {
	name, spec *uint16
}

// taskString converts and frees a string the callee allocated with
// CoTaskMemAlloc.
func taskString(p uintptr) string {
	if p == 0 {
		return ""
	}
	defer call(procCoTaskMemFree, p)
	return windows.UTF16PtrToString((*uint16)(addrPointer(p)))
}

// path returns the file system path of an IShellItem.
func (o comObject) path() (string, error) {
	var name uintptr
	if hr := o.call(shellItemGetDisplayName, sigdnFileSysPath, uintptr(unsafe.Pointer(&name))); failed(hr) {
		return "", hresultError("IShellItem.GetDisplayName", hr)
	}
	return taskString(name), nil
}

// closeDialog cancels an active COM file dialog. Because comdlg32 only honors
// IFileDialog.Close in narrow event-callback contexts, also query IOleWindow
// and post WM_CLOSE to the dialog HWND when available.
func (o comObject) closeDialog() {
	if o == 0 {
		return
	}
	o.call(fileDialogClose, hrCancelled)
	var oleWin comObject
	if hr := o.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidOleWindow)), uintptr(unsafe.Pointer(&oleWin))); !failed(hr) && oleWin != 0 {
		defer oleWin.release()
		var dlgHWND uintptr
		if hr := oleWin.call(oleWindowGetWindow, uintptr(unsafe.Pointer(&dlgHWND))); !failed(hr) && dlgHWND != 0 {
			postMessage(dlgHWND, wmClose, 0, 0)
		}
	}
}

// OpenFiles implements platform.Platform with IFileOpenDialog. The dialog
// is modal to opts.Parent (or the active window of the application when Parent
// is nil), if any; one file dialog is shown at a time. An invalid or closed
// non-nil Parent fails with an error reported through done.
func (p *plat) OpenFiles(ctx context.Context, opts platform.OpenOptions, done func(paths []string, err error)) {
	opts.AllowedSuffixes = slices.Clone(opts.AllowedSuffixes)
	if done != nil {
		var doneOnce sync.Once
		orig := done
		done = func(paths []string, err error) {
			doneOnce.Do(func() { orig(paths, err) })
		}
	}
	if ctx != nil && ctx.Err() != nil {
		if done != nil {
			p.Post(func() { done(nil, platform.ErrCanceled) })
		}
		return
	}
	parent, err := validateWindowParent(p, opts.Parent)
	if err != nil {
		if done != nil {
			p.Post(func() { done(nil, err) })
		}
		return
	}
	p.requestDialog(ctx, parent, func(quitting bool) (func(), *window) {
		var owner *window
		var paths []string
		var err error
		if !quitting {
			owner, paths, err = p.showOpenDialog(ctx, opts, parent)
		}
		return func() {
			if done != nil {
				done(paths, err)
			}
		}, owner
	}, func(err error) {
		if done != nil {
			done(nil, err)
		}
	})
}

// SaveFile implements platform.Platform with IFileSaveDialog, like
// OpenFiles. The dialog confirms replacing an existing file and creates
// none; with suffixes it appends the first one to a name without a
// suffix. An invalid or closed non-nil Parent fails with an error reported
// through done.
func (p *plat) SaveFile(ctx context.Context, opts platform.SaveOptions, done func(path string, err error)) {
	opts.AllowedSuffixes = slices.Clone(opts.AllowedSuffixes)
	if done != nil {
		var doneOnce sync.Once
		orig := done
		done = func(path string, err error) {
			doneOnce.Do(func() { orig(path, err) })
		}
	}
	if ctx != nil && ctx.Err() != nil {
		if done != nil {
			p.Post(func() { done("", platform.ErrCanceled) })
		}
		return
	}
	parent, err := validateWindowParent(p, opts.Parent)
	if err != nil {
		if done != nil {
			p.Post(func() { done("", err) })
		}
		return
	}
	p.requestDialog(ctx, parent, func(quitting bool) (func(), *window) {
		var owner *window
		var path string
		var err error
		if !quitting {
			owner, path, err = p.showSaveDialog(ctx, opts, parent)
		}
		return func() {
			if done != nil {
				done(path, err)
			}
		}, owner
	}, func(err error) {
		if done != nil {
			done("", err)
		}
	})
}

// requestDialog asks the helper window to call show, which shows the
// dialog (unless the application is quitting) and returns the function
// that reports the result. The dialog runs from its own message rather
// than from Post: runPosted takes the queue in batches, so posted
// functions after it in the batch would wait for the dialog while newer
// ones ran inside it. While a dialog is requested or shown, fail reports
// errDialogShown instead.
func (p *plat) requestDialog(ctx context.Context, parent *window, show func(quitting bool) (report func(), owner *window), fail func(error)) {
	switch {
	case p.dialogBusy:
		p.Post(func() { fail(errDialogShown) })
	case p.helper == 0:
		p.Post(func() { fail(errors.New("win32: file dialog requested before Run")) })
	default:
		p.dialogGen++
		p.dialogBusy = true
		p.dialogRequest = func(quitting bool) (func(), *window) {
			if ctx != nil && ctx.Err() != nil {
				return func() { fail(platform.ErrCanceled) }, parent
			}
			report, owner := show(quitting)
			if owner == nil {
				owner = parent
			}
			return func() {
				if ctx != nil && ctx.Err() != nil {
					fail(platform.ErrCanceled)
					return
				}
				report()
			}, owner
		}
		if !postMessage(p.helper, wmAmbiDialog, 0, 0) {
			p.dialogBusy, p.dialogRequest = false, nil
			p.Post(func() { fail(errors.New("win32: cannot post the file dialog request")) })
		}
	}
}

// runDialog handles wmAmbiDialog. The result is reported like a posted
// function, after the next dialog may be requested.
func (p *plat) runDialog() {
	show := p.dialogRequest
	p.dialogRequest = nil
	if show == nil {
		return
	}
	report, owner := show(p.quit.Load())
	p.dialogBusy = false
	p.enterUI()
	report()
	if owner != nil {
		owner.syncModalEnabled()
	}
	p.leaveUI()
}

func (p *plat) createDialog(class, iid *windows.GUID) (comObject, error) {
	if err := findProcs(dialogProcs); err != nil {
		return 0, err
	}
	if err := p.initCOM(); err != nil {
		return 0, err
	}
	var d comObject
	hr := uint32(call(procCoCreateInstance, uintptr(unsafe.Pointer(class)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&d))))
	if failed(hr) {
		return 0, hresultError("CoCreateInstance", hr)
	}
	return d, nil
}

// setup sets the options, title and filter both dialogs share. The
// dialog copies what it is given.
func (d comObject) setup(options uint32, title string, patterns []string) error {
	var current uint32
	if hr := d.call(fileDialogGetOptions, uintptr(unsafe.Pointer(&current))); failed(hr) {
		return hresultError("IFileDialog.GetOptions", hr)
	}
	if hr := d.call(fileDialogSetOptions, uintptr(current|options|fosForceFileSystem|fosNoChangeDir)); failed(hr) {
		return hresultError("IFileDialog.SetOptions", hr)
	}
	if title != "" {
		d.call(fileDialogSetTitle, uintptr(unsafe.Pointer(utf16Ptr(title))))
	}
	if len(patterns) > 0 {
		filter := []filterSpec{{name: utf16Ptr(strings.Join(patterns, "; ")), spec: utf16Ptr(strings.Join(patterns, ";"))}}
		if hr := d.call(fileDialogSetFileTypes, 1, uintptr(unsafe.Pointer(&filter[0]))); failed(hr) {
			return hresultError("IFileDialog.SetFileTypes", hr)
		}
		d.call(fileDialogSetFileTypeIndex, 1)
	}
	return nil
}

// A cancellation may already be queued when Show returns. Resolve the COM
// pointer on the UI thread only if the original request is still showing.
func (p *plat) watchDialogCancel(ctx context.Context, closeDialog func(comObject)) func() bool {
	gen := p.dialogGen
	return context.AfterFunc(ctx, func() {
		p.Post(func() {
			if gen == p.dialogGen && p.dialog != 0 {
				closeDialog(p.dialog)
			}
		})
	})
}

// show shows d, modal to the active window of the application if there
// is one, and reports whether the user chose something.
func (p *plat) show(ctx context.Context, d comObject) (bool, error) {
	_, chosen, err := p.showOwned(ctx, d, nil)
	return chosen, err
}

// showOwned shows d, modal to explicitParent (when non-nil) or the active
// application window otherwise, and reports the resolved owner window and
// whether the user chose something. The dialog runs a message loop, in which
// posted functions and frames go on; Quit closes the dialog (runPosted).
func (p *plat) showOwned(ctx context.Context, d comObject, explicitParent *window) (*window, bool, error) {
	var ownerW *window
	var owner uintptr
	if explicitParent != nil {
		if !explicitParent.isLiveRegular() || explicitParent.hwnd == 0 || p.windows[explicitParent.hwnd] != explicitParent {
			return nil, false, errors.New("win32: invalid or closed parent window")
		}
		ownerW = explicitParent
		owner = explicitParent.hwnd
	} else {
		owner = call(procGetActiveWindow)
		if w := p.windows[owner]; !w.isLiveRegular() || w.hidden || w.modalBlocked || call(procIsWindowVisible, owner) == 0 {
			owner = 0
		} else {
			ownerW = w
		}
	}
	if ctx != nil && ctx.Done() != nil {
		stop := p.watchDialogCancel(ctx, func(active comObject) {
			active.closeDialog()
		})
		defer stop()
	}
	if ctx != nil && ctx.Err() != nil {
		return ownerW, false, platform.ErrCanceled
	}
	// COM IModalWindow.Show skips re-enabling and restoring focus to an owner
	// HWND that was already disabled on entry (e.g. when modalBlocked was set
	// beforehand). Temporarily ensure it is enabled so COM owns both transitions
	// atomically; runDialog re-syncs ownerW.modalBlocked after completion.
	if owner != 0 && ownerW != nil && call(procIsWindowEnabled, owner) == 0 {
		call(procEnableWindow, owner, 1)
	}
	p.dialog = d
	p.dialogOwner = owner
	p.syncAccessibilityWindowStates()
	hr := d.call(modalWindowShow, owner)
	p.dialog = 0
	p.dialogOwner = 0
	p.syncAccessibilityWindowStates()
	switch {
	case hr == hrCancelled || p.quit.Load():
		return ownerW, false, nil
	case failed(hr):
		return ownerW, false, hresultError("IModalWindow.Show", hr)
	}
	return ownerW, true, nil
}

func (p *plat) showOpenDialog(ctx context.Context, opts platform.OpenOptions, explicitParent *window) (*window, []string, error) {
	d, err := p.createDialog(&clsidFileOpenDialog, &iidFileOpenDialog)
	if err != nil {
		return explicitParent, nil, err
	}
	defer d.release()
	options := uint32(fosPathMustExist | fosFileMustExist)
	var patterns []string
	if opts.Directories {
		options |= fosPickFolders
	} else {
		patterns = filePatterns(opts.AllowedSuffixes)
	}
	if opts.Multiple {
		options |= fosAllowMultiSelect
	}
	if err := d.setup(options, opts.Title, patterns); err != nil {
		return explicitParent, nil, err
	}
	owner, chosen, err := p.showOwned(ctx, d, explicitParent)
	if !chosen {
		return owner, nil, err
	}
	var items comObject
	if hr := d.call(fileOpenDialogGetResults, uintptr(unsafe.Pointer(&items))); failed(hr) {
		return owner, nil, hresultError("IFileOpenDialog.GetResults", hr)
	}
	defer items.release()
	var n uint32
	if hr := items.call(shellItemArrayGetCount, uintptr(unsafe.Pointer(&n))); failed(hr) {
		return owner, nil, hresultError("IShellItemArray.GetCount", hr)
	}
	paths := make([]string, 0, n)
	for i := range n {
		var item comObject
		if hr := items.call(shellItemArrayGetItemAt, uintptr(i), uintptr(unsafe.Pointer(&item))); failed(hr) {
			return owner, nil, hresultError("IShellItemArray.GetItemAt", hr)
		}
		path, err := item.path()
		item.release()
		if err != nil {
			return owner, nil, err
		}
		paths = append(paths, path)
	}
	return owner, paths, nil
}

func (p *plat) showSaveDialog(ctx context.Context, opts platform.SaveOptions, explicitParent *window) (*window, string, error) {
	d, err := p.createDialog(&clsidFileSaveDialog, &iidFileSaveDialog)
	if err != nil {
		return explicitParent, "", err
	}
	defer d.release()
	patterns := filePatterns(opts.AllowedSuffixes)
	if err := d.setup(fosOverwritePrompt|fosPathMustExist|fosNoTestFileCreate, opts.Title, patterns); err != nil {
		return explicitParent, "", err
	}
	if len(patterns) > 0 {
		d.call(fileDialogSetDefaultExtension, uintptr(unsafe.Pointer(utf16Ptr(strings.TrimPrefix(patterns[0], "*.")))))
	}
	if opts.Directory != "" {
		var folder comObject
		hr := uint32(call(procSHCreateItemFromParsingName, uintptr(unsafe.Pointer(utf16Ptr(opts.Directory))), 0,
			uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&folder))))
		if !failed(hr) {
			d.call(fileDialogSetFolder, uintptr(folder))
			folder.release()
		}
	}
	if opts.Name != "" {
		d.call(fileDialogSetFileName, uintptr(unsafe.Pointer(utf16Ptr(opts.Name))))
	}
	owner, chosen, err := p.showOwned(ctx, d, explicitParent)
	if !chosen {
		return owner, "", err
	}
	var item comObject
	if hr := d.call(fileDialogGetResult, uintptr(unsafe.Pointer(&item))); failed(hr) {
		return owner, "", hresultError("IFileDialog.GetResult", hr)
	}
	defer item.release()
	path, err := item.path()
	return owner, path, err
}
