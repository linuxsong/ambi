//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

// Minimum supported WPE WebKit version.
// WPE WebKit 2.54.3 fixed wpe_buffer_import_to_pixels() for both WPEBufferSHM
// and WPEBufferDMABuf so returned pixel rows never include alignment padding.
const (
	minWPEMajor uint32 = 2
	minWPEMinor uint32 = 54
	minWPEMicro uint32 = 3
)

// WPEPixelFormat constants (wpe/WPEBufferSHM.h).
const (
	wpePixelFormatARGB8888 uint32 = 0
)

// Linux DRM FourCC pixel format codes (drm/drm_fourcc.h) returned by
// wpe_buffer_dma_buf_get_format.
const (
	drmFormatARGB8888 uint32 = 'A' | 'R'<<8 | '2'<<16 | '4'<<24 // 0x34325241
	drmFormatXRGB8888 uint32 = 'X' | 'R'<<8 | '2'<<16 | '4'<<24 // 0x34325258
)

// GLib fundamental GType constants (glib-2.0/gobject/gtype.h).
const (
	gTypeFundamentalShift = 2
	gTypeString           = 16 << gTypeFundamentalShift
	gTypeObject           = 20 << gTypeFundamentalShift
)

// WebKitInputPurpose constants (wpe/WebKitInputMethodContext.h).
const (
	webkitInputPurposeFreeForm uint32 = 0
	webkitInputPurposePassword uint32 = 6
)

// WPEEventType constants (wpe/WPEEvent.h).
const (
	wpeEventPointerDown     uint32 = 1
	wpeEventPointerUp       uint32 = 2
	wpeEventPointerMove     uint32 = 3
	wpeEventPointerEnter    uint32 = 4
	wpeEventPointerLeave    uint32 = 5
	wpeEventKeyboardKeyDown uint32 = 7
	wpeEventKeyboardKeyUp   uint32 = 8
)

// WPEInputSource constants (wpe/WPEEvent.h).
const (
	wpeInputSourceMouse    uint32 = 0
	wpeInputSourceKeyboard uint32 = 2
	wpeInputSourceTouchpad uint32 = 4
)

// WebKitLoadEvent constants (wpe/WebKitWebView.h).
const (
	webkitLoadStarted    uint32 = 0
	webkitLoadRedirected uint32 = 1
	webkitLoadCommitted  uint32 = 2
	webkitLoadFinished   uint32 = 3
)

// WebKitPolicyDecisionType constants (wpe/WebKitWebView.h).
const (
	webkitPolicyDecisionNavigationAction uint32 = 0
	webkitPolicyDecisionNewWindowAction  uint32 = 1
	webkitPolicyDecisionResponse         uint32 = 2
)

// WebKitScriptDialogType constants (wpe/WebKitScriptDialog.h).
const (
	webkitScriptDialogAlert               uint32 = 0
	webkitScriptDialogConfirm             uint32 = 1
	webkitScriptDialogPrompt              uint32 = 2
	webkitScriptDialogBeforeUnloadConfirm uint32 = 3
)

// WebKitUserContent constants (wpe/WebKitUserContent.h).
const (
	webkitUserContentInjectTopFrame       uint32 = 1
	webkitUserScriptInjectAtDocumentStart uint32 = 0
)

// WebKitWebsiteDataTypes bitmask (wpe/WebKitWebsiteData.h).
const webkitWebsiteDataAll uint32 = (1 << 12) - 1

// WebKit error codes (wpe/WebKitError.h).
const (
	webkitNetworkErrorCancelled                   int32 = 302
	webkitPolicyErrorFrameLoadInterruptedByPolicy int32 = 102
)

// GValue matches GLib's struct _GValue on 64-bit Linux (24 bytes).
type GValue struct {
	GType uintptr
	Data  [2]uint64
}

// GTypeQuery matches GLib's struct _GTypeQuery on 64-bit Linux.
type GTypeQuery struct {
	Type         uintptr
	TypeName     uintptr
	ClassSize    uint32
	InstanceSize uint32
}

// GError matches GLib's struct _GError on 64-bit Linux.
type GError struct {
	Domain  uint32
	Code    int32
	Message uintptr
}

// Runtime holds dynamically loaded GLib, GObject, GIO, WPEPlatform 2.54.3+, and
// WPEWebKit 2.0 function bindings loaded via purego (zero cgo).
type Runtime struct {
	libGLib    uintptr
	libGObject uintptr
	libGIO     uintptr
	libWPE     uintptr
	wpePath    string

	// GLib
	gGetenv               func(variable string) uintptr
	gSetenv               func(variable, value string, overwrite int32) int32
	gMainContextDefault   func() uintptr
	gMainContextAcquire   func(ctx uintptr) int32
	gMainContextRelease   func(ctx uintptr)
	gMainContextPrepare   func(ctx uintptr, priority *int32) int32
	gMainContextQuery     func(ctx uintptr, maxPriority int32, timeout *int32, fds *GPollFD, nFDs int32) int32
	gMainContextCheck     func(ctx uintptr, maxPriority int32, fds *GPollFD, nFDs int32) int32
	gMainContextDispatch  func(ctx uintptr)
	gBytesGetData         func(bytes uintptr, size *uintptr) uintptr
	gErrorFree            func(err uintptr)
	gFree                 func(mem uintptr)
	gStrdup               func(s string) uintptr
	gListAppend           func(list, data uintptr) uintptr
	gListFree             func(list uintptr)
	gVariantRef           func(v uintptr) uintptr
	gVariantUnref         func(v uintptr)
	gVariantGetTypeString func(v uintptr) uintptr
	gVariantGetBoolean    func(v uintptr) int32

	// GObject
	gObjectNewWithProps   func(objType uintptr, nProps uint32, names **byte, values *GValue) uintptr
	gObjectRef            func(obj uintptr) uintptr
	gObjectUnref          func(obj uintptr)
	gValueInit            func(val *GValue, gType uintptr) uintptr
	gValueUnset           func(val *GValue)
	gValueSetObject       func(val *GValue, obj uintptr)
	gValueSetString       func(val *GValue, s string)
	gSignalConnectData    func(inst uintptr, sig string, cb uintptr, data uintptr, destroy uintptr, flags uint32) uintptr
	gSignalDisconnect     func(inst uintptr, id uintptr)
	gSignalLookup         func(name string, itype uintptr) uint32
	gSignalEmitv          func(params *GValue, signalID uint32, detail uint32, ret *GValue)
	gTypeQuery            func(gType uintptr, query *GTypeQuery)
	gTypeParent           func(gType uintptr) uintptr
	gTypeClassRef         func(gType uintptr) uintptr
	gTypeClassUnref       func(klass uintptr)
	gTypeCheckInstanceIsA func(inst uintptr, ifaceType uintptr) int32
	gTypeRegisterSimple   func(parentType uintptr, typeName string, classSize uint32, classInit uintptr, instSize uint32, instInit uintptr, flags uint32) uintptr

	// GIO
	gActionGetEnabled  func(action uintptr) int32
	gActionGetState    func(action uintptr) uintptr
	gActionActivate    func(action uintptr, param uintptr)
	gCancellableNew    func() uintptr
	gCancellableCancel func(cancellable uintptr)

	// WPEPlatform 2.54.3+ headless & core
	wpeDisplayHeadlessNew     func() uintptr
	wpeDisplayConnect         func(display uintptr, err **GError) int32
	wpeDisplayCreateToplevel  func(display uintptr, maxViews uint32) uintptr
	wpeDisplayGetClipboard    func(display uintptr) uintptr
	wpeClipboardGetContent    func(clip uintptr) uintptr
	wpeClipboardSetContent    func(clip uintptr, content uintptr)
	wpeClipboardContentNew    func() uintptr
	wpeClipboardContentUnref  func(content uintptr)
	wpeClipboardContentSetTxt func(content uintptr, text string)
	wpeClipboardContentGetTxt func(content uintptr) uintptr
	wpeClipboardContentGetB   func(content uintptr, format string) uintptr
	wpeToplevelResize         func(toplevel uintptr, w, h int32) int32
	wpeToplevelScaleChanged   func(toplevel uintptr, scale float64)
	wpeViewSetToplevel        func(view uintptr, toplevel uintptr)
	wpeViewSetVisible         func(view uintptr, visible int32)
	wpeViewMap                func(view uintptr)
	wpeViewUnmap              func(view uintptr)
	wpeViewFocusIn            func(view uintptr)
	wpeViewFocusOut           func(view uintptr)
	wpeViewEvent              func(view uintptr, ev uintptr)
	wpeBufferGetWidth         func(buf uintptr) int32
	wpeBufferGetHeight        func(buf uintptr) int32
	wpeBufferImportToPixels   func(buf uintptr, err **GError) uintptr
	wpeBufferSHMGetType       func() uintptr
	wpeBufferSHMGetFormat     func(buf uintptr) uint32
	wpeBufferDMABufGetType    func() uintptr
	wpeBufferDMABufGetFormat  func(buf uintptr) uint32
	wpeEventPointerButtonNew  func(evType uint32, view uintptr, src uint32, ts uint32, mods uint32, btn uint32, x, y float64, pressCount uint32) uintptr
	wpeEventPointerMoveNew    func(evType uint32, view uintptr, src uint32, ts uint32, mods uint32, x, y, dx, dy float64) uintptr
	wpeEventScrollNew         func(view uintptr, src uint32, ts uint32, mods uint32, dx, dy float64, precise int32, isStop int32, x, y float64) uintptr
	wpeEventKeyboardNew       func(evType uint32, view uintptr, src uint32, ts uint32, mods uint32, keycode uint32, keyval uint32) uintptr
	wpeEventUnref             func(ev uintptr)
	wpeViewType               func() uintptr
	wpeViewHeadlessType       func() uintptr
	wpeToplevelHeadlessType   func() uintptr

	// WPEWebKit 2.0
	webkitGetMajorVersion                 func() uint32
	webkitGetMinorVersion                 func() uint32
	webkitGetMicroVersion                 func() uint32
	webkitWebViewGetType                  func() uintptr
	webkitWebViewGetWPEView               func(wv uintptr) uintptr
	webkitWebViewLoadURI                  func(wv uintptr, uri string)
	webkitWebViewGoBack                   func(wv uintptr)
	webkitWebViewGoForward                func(wv uintptr)
	webkitWebViewReload                   func(wv uintptr)
	webkitWebViewStopLoading              func(wv uintptr)
	webkitWebViewGetURI                   func(wv uintptr) uintptr
	webkitWebViewGetTitle                 func(wv uintptr) uintptr
	webkitWebViewGetSettings              func(wv uintptr) uintptr
	webkitWebViewEvaluateJS               func(wv uintptr, script string, length int64, world uintptr, sourceURI uintptr, cancel uintptr, cb uintptr, userData uintptr)
	webkitWebViewEvaluateJSFinish         func(wv uintptr, res uintptr, err **GError) uintptr
	webkitWebViewTerminateWebProcess      func(wv uintptr)
	webkitWebViewSetIMContext             func(wv uintptr, imCtx uintptr)
	webkitWebViewExecEditingCommand       func(wv uintptr, command string)
	webkitIMContextGetType                func() uintptr
	webkitIMContextGetInputPurpose        func(imCtx uintptr) uint32
	webkitIMUnderlineNew                  func(start, end uint32) uintptr
	webkitIMUnderlineFree                 func(ul uintptr)
	webkitOptionMenuGetNItems             func(menu uintptr) uint32
	webkitOptionMenuGetItem               func(menu uintptr, index uint32) uintptr
	webkitOptionMenuActivateItem          func(menu uintptr, index uint32)
	webkitOptionMenuClose                 func(menu uintptr)
	webkitOptionMenuItemGetLabel          func(item uintptr) uintptr
	webkitOptionMenuItemIsGroupLabel      func(item uintptr) int32
	webkitOptionMenuItemIsEnabled         func(item uintptr) int32
	webkitOptionMenuItemIsSelected        func(item uintptr) int32
	webkitContextMenuGetNItems            func(menu uintptr) uint32
	webkitContextMenuGetItemAtPosition    func(menu uintptr, pos uint32) uintptr
	webkitContextMenuGetPosition          func(menu uintptr, x, y *int32) int32
	webkitContextMenuItemGetTitle         func(item uintptr) uintptr
	webkitContextMenuItemIsSeparator      func(item uintptr) int32
	webkitContextMenuItemGetStockAction   func(item uintptr) uint32
	webkitContextMenuItemGetGAction       func(item uintptr) uintptr
	webkitContextMenuItemGetGActionTarget func(item uintptr) uintptr
	webkitContextMenuItemGetSubmenu       func(item uintptr) uintptr
	webkitHitTestResultContextIsLink      func(hit uintptr) int32
	webkitHitTestResultContextIsImage     func(hit uintptr) int32
	webkitHitTestResultContextIsMedia     func(hit uintptr) int32
	webkitHitTestResultGetLinkURI         func(hit uintptr) uintptr
	webkitHitTestResultGetImageURI        func(hit uintptr) uintptr
	webkitHitTestResultGetMediaURI        func(hit uintptr) uintptr
	webkitSettingsSetJSCanOpenWindows     func(settings uintptr, enabled int32)
	webkitSettingsSetEnableDevExtras      func(settings uintptr, enabled int32)
	webkitWebContextNew                   func() uintptr
	webkitNetworkSessionNew               func(dataDir, cacheDir string) uintptr
	webkitNetworkSessionNewEphemeral      func() uintptr
	webkitNetworkSessionGetDataManager    func(session uintptr) uintptr
	webkitWebsiteDataManagerClear         func(mgr uintptr, types uint32, timespan int64, cancel uintptr, cb uintptr, userData uintptr)
	webkitWebsiteDataManagerClearFinish   func(mgr uintptr, res uintptr, err **GError) int32
	webkitUserContentManagerNew           func() uintptr
	webkitUserContentManagerRegisterMsg   func(ucm uintptr, name string, worldName uintptr) int32
	webkitUserContentManagerUnregisterMsg func(ucm uintptr, name string, worldName uintptr)
	webkitUserContentManagerAddScript     func(ucm uintptr, script uintptr)
	webkitUserContentManagerRemoveScripts func(ucm uintptr)
	webkitUserScriptNew                   func(src string, frames uint32, injTime uint32, allow uintptr, block uintptr) uintptr
	webkitUserScriptNewForWorld           func(src string, frames uint32, injTime uint32, worldName string, allow uintptr, block uintptr) uintptr
	webkitUserScriptUnref                 func(script uintptr)
	webkitPolicyDecisionUse               func(decision uintptr)
	webkitPolicyDecisionIgnore            func(decision uintptr)
	webkitNavPolicyDecisionGetAction      func(decision uintptr) uintptr
	webkitRespPolicyDecisionGetResponse   func(decision uintptr) uintptr
	webkitRespPolicyDecisionIsMainFrame   func(decision uintptr) int32
	webkitRespPolicyDecisionIsMIMESupp    func(decision uintptr) int32
	webkitNavActionGetRequest             func(action uintptr) uintptr
	webkitURIRequestGetURI                func(req uintptr) uintptr
	webkitURIResponseGetURI               func(resp uintptr) uintptr
	webkitScriptDialogRef                 func(d uintptr) uintptr
	webkitScriptDialogUnref               func(d uintptr)
	webkitScriptDialogGetType             func(d uintptr) uint32
	webkitScriptDialogGetMessage          func(d uintptr) uintptr
	webkitScriptDialogConfirmSet          func(d uintptr, confirmed int32)
	webkitScriptDialogPromptDefaultText   func(d uintptr) uintptr
	webkitScriptDialogPromptSetText       func(d uintptr, text string)
	webkitScriptDialogClose               func(d uintptr)
	webkitFileChooserGetSelectMultiple    func(req uintptr) int32
	webkitFileChooserSelectFiles          func(req uintptr, files **byte)
	webkitFileChooserCancel               func(req uintptr)
	webkitNetworkErrorQuark               func() uint32
	webkitPolicyErrorQuark                func() uint32
	jscValueIsUndefined                   func(val uintptr) int32
	jscValueIsNull                        func(val uintptr) int32
	jscValueIsString                      func(val uintptr) int32
	jscValueToString                      func(val uintptr) uintptr
	jscValueToJSON                        func(val uintptr, indent uint32) uintptr

	cursorHookOnce      sync.Once
	cursorHookInstalled bool
	imOnce              sync.Once
	imGType             uintptr
}

// Implement GLibPollOps directly on *Runtime.
func (r *Runtime) Acquire(ctx uintptr) bool {
	if r == nil || r.gMainContextAcquire == nil {
		return false
	}
	return r.gMainContextAcquire(ctx) != 0
}

func (r *Runtime) Prepare(ctx uintptr, priority *int32) bool {
	if r == nil || r.gMainContextPrepare == nil {
		return false
	}
	return r.gMainContextPrepare(ctx, priority) != 0
}

func (r *Runtime) Query(ctx uintptr, maxPriority int32, timeoutMs *int32, fds *GPollFD, nFDs int32) int32 {
	if r == nil || r.gMainContextQuery == nil {
		return 0
	}
	return r.gMainContextQuery(ctx, maxPriority, timeoutMs, fds, nFDs)
}

func (r *Runtime) Check(ctx uintptr, maxPriority int32, fds *GPollFD, nFDs int32) bool {
	if r == nil || r.gMainContextCheck == nil {
		return false
	}
	return r.gMainContextCheck(ctx, maxPriority, fds, nFDs) != 0
}

func (r *Runtime) Dispatch(ctx uintptr) {
	if r == nil || r.gMainContextDispatch == nil {
		return
	}
	r.gMainContextDispatch(ctx)
}

func (r *Runtime) Release(ctx uintptr) {
	if r == nil || r.gMainContextRelease == nil {
		return
	}
	r.gMainContextRelease(ctx)
}

// VersionString returns the loaded WPE WebKit version ("major.minor.micro").
func (r *Runtime) VersionString() string {
	if r == nil || r.webkitGetMajorVersion == nil || r.webkitGetMinorVersion == nil || r.webkitGetMicroVersion == nil {
		return "0.0.0"
	}
	return fmt.Sprintf("%d.%d.%d", r.webkitGetMajorVersion(), r.webkitGetMinorVersion(), r.webkitGetMicroVersion())
}

var (
	runtimeOnce   sync.Once
	loadedRuntime *Runtime
	loadErr       error
)

// supportedWPEVersion reports whether major.minor.micro meets the minimum
// WPEPlatform 2.54.3+ baseline within the WPEWebKit 2.x ABI series.
func supportedWPEVersion(major, minor, micro uint32) bool {
	if major != minWPEMajor {
		return false
	}
	if minor != minWPEMinor {
		return minor > minWPEMinor
	}
	return micro >= minWPEMicro
}

type unsupportedVersionError struct {
	path  string
	major uint32
	minor uint32
	micro uint32
}

func (e *unsupportedVersionError) version() string {
	return fmt.Sprintf("%d.%d.%d", e.major, e.minor, e.micro)
}

func (e *unsupportedVersionError) Error() string {
	return fmt.Sprintf("linuxwpe: %s version %d.%d.%d is unsupported (require WPE WebKit >= %d.%d.%d for tightly packed import_to_pixels): %v",
		e.path, e.major, e.minor, e.micro, minWPEMajor, minWPEMinor, minWPEMicro, platform.ErrUnsupported)
}

func (e *unsupportedVersionError) Unwrap() error {
	return platform.ErrUnsupported
}

func (r *Runtime) validateVersion() error {
	if r == nil {
		return fmt.Errorf("linuxwpe: nil runtime: %w", platform.ErrUnsupported)
	}
	if r.webkitGetMajorVersion == nil || r.webkitGetMinorVersion == nil || r.webkitGetMicroVersion == nil {
		return fmt.Errorf("linuxwpe: %s lacks version query bindings: %w", r.wpePath, platform.ErrUnsupported)
	}
	major := r.webkitGetMajorVersion()
	minor := r.webkitGetMinorVersion()
	micro := r.webkitGetMicroVersion()
	if !supportedWPEVersion(major, minor, micro) {
		return &unsupportedVersionError{
			path:  r.wpePath,
			major: major,
			minor: minor,
			micro: micro,
		}
	}
	return nil
}

// LoadRuntime lazily loads GLib, GObject, GIO, and WPEPlatform 2.54.3+ once per
// process. Setting AMBI_WPE_DISABLE=1 bypasses loading and reports
// platform.ErrUnsupported (used by tests to verify graceful fallback even when
// system WPE libraries are installed).
func LoadRuntime() (*Runtime, error) {
	if os.Getenv("AMBI_WPE_DISABLE") == "1" {
		return nil, fmt.Errorf("linuxwpe: disabled by AMBI_WPE_DISABLE: %w", platform.ErrUnsupported)
	}
	runtimeOnce.Do(func() {
		loadedRuntime, loadErr = openRuntime()
		if loadErr != nil {
			var verErr *unsupportedVersionError
			if errors.As(loadErr, &verErr) {
				slog.Warn("linuxwpe: WPE WebKit runtime version unsupported",
					"path", verErr.path, "version", verErr.version(),
					"minVersion", fmt.Sprintf("%d.%d.%d", minWPEMajor, minWPEMinor, minWPEMicro),
					"err", loadErr)
			} else {
				slog.Debug("linuxwpe: WPEPlatform 2.54.3+ unavailable", "err", loadErr)
			}
		} else {
			slog.Debug("linuxwpe: loaded WPEPlatform runtime", "path", loadedRuntime.wpePath, "version", loadedRuntime.VersionString())
		}
	})
	return loadedRuntime, loadErr
}

// wpeLibraryCandidates returns ordered libWPEWebKit shared-library candidates.
// When AMBI_WPE_LIB is non-empty it is the sole candidate so an explicit
// override fails cleanly instead of silently falling back to system libraries.
func wpeLibraryCandidates() []string {
	if env := os.Getenv("AMBI_WPE_LIB"); env != "" {
		return []string{env}
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "..", "lib", "libWPEWebKit-2.0.so.1"),
			filepath.Join(dir, "libWPEWebKit-2.0.so.1"),
		)
	}
	candidates = append(candidates, "libWPEWebKit-2.0.so.1", "libWPEWebKit-2.0.so")
	return candidates
}

func openFirst(candidates []string) (uintptr, string, error) {
	return openFirstWith(candidates, purego.Dlopen)
}

func openFirstWith(
	candidates []string,
	dlopen func(path string, mode int) (uintptr, error),
) (uintptr, string, error) {
	var lastErr error
	for _, p := range candidates {
		if p == "" {
			continue
		}
		h, err := dlopen(p, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err == nil {
			return h, p, nil
		}
		lastErr = err
	}
	return 0, "", lastErr
}

func (r *Runtime) configureBundledExecPath() {
	if r == nil {
		return
	}
	if os.Getenv("WEBKIT_EXEC_PATH") != "" || (r.gGetenv != nil && r.gGetenv("WEBKIT_EXEC_PATH") != 0) {
		return
	}
	// Only probe relative to r.wpePath when it contains a path separator (bundled
	// candidate or explicit AMBI_WPE_LIB file path). Never probe exeDir for bare
	// system SONAMEs (e.g. "libWPEWebKit-2.0.so.1"), preventing version mismatch.
	if !strings.ContainsRune(r.wpePath, '/') && !strings.ContainsRune(r.wpePath, filepath.Separator) {
		return
	}
	absLib, err := filepath.Abs(r.wpePath)
	if err != nil {
		return
	}
	libDir := filepath.Dir(absLib)
	dirs := []string{
		filepath.Join(libDir, "..", "libexec", "wpe-webkit-2.0"),
		filepath.Join(libDir, "wpe-webkit-2.0"),
	}
	isExecFile := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && !st.IsDir() && st.Mode().IsRegular() && st.Mode()&0o111 != 0
	}
	for _, d := range dirs {
		if isExecFile(filepath.Join(d, "WPEWebProcess")) && isExecFile(filepath.Join(d, "WPENetworkProcess")) {
			if r.gSetenv != nil {
				r.gSetenv("WEBKIT_EXEC_PATH", d, 0)
			}
			_ = os.Setenv("WEBKIT_EXEC_PATH", d)
			return
		}
	}
}

type symBinding struct {
	dst  any
	lib  uintptr
	name string
}

func (r *Runtime) symbolBindings() []symBinding {
	var syms []symBinding
	bindSym := func(dst any, lib uintptr, name string) {
		syms = append(syms, symBinding{dst: dst, lib: lib, name: name})
	}

	// GLib
	bindSym(&r.gGetenv, r.libGLib, "g_getenv")
	bindSym(&r.gSetenv, r.libGLib, "g_setenv")
	bindSym(&r.gMainContextDefault, r.libGLib, "g_main_context_default")
	bindSym(&r.gMainContextAcquire, r.libGLib, "g_main_context_acquire")
	bindSym(&r.gMainContextRelease, r.libGLib, "g_main_context_release")
	bindSym(&r.gMainContextPrepare, r.libGLib, "g_main_context_prepare")
	bindSym(&r.gMainContextQuery, r.libGLib, "g_main_context_query")
	bindSym(&r.gMainContextCheck, r.libGLib, "g_main_context_check")
	bindSym(&r.gMainContextDispatch, r.libGLib, "g_main_context_dispatch")
	bindSym(&r.gBytesGetData, r.libGLib, "g_bytes_get_data")
	bindSym(&r.gErrorFree, r.libGLib, "g_error_free")
	bindSym(&r.gFree, r.libGLib, "g_free")
	bindSym(&r.gStrdup, r.libGLib, "g_strdup")
	bindSym(&r.gListAppend, r.libGLib, "g_list_append")
	bindSym(&r.gListFree, r.libGLib, "g_list_free")
	bindSym(&r.gVariantRef, r.libGLib, "g_variant_ref")
	bindSym(&r.gVariantUnref, r.libGLib, "g_variant_unref")
	bindSym(&r.gVariantGetTypeString, r.libGLib, "g_variant_get_type_string")
	bindSym(&r.gVariantGetBoolean, r.libGLib, "g_variant_get_boolean")

	// GObject
	bindSym(&r.gObjectNewWithProps, r.libGObject, "g_object_new_with_properties")
	bindSym(&r.gObjectRef, r.libGObject, "g_object_ref")
	bindSym(&r.gObjectUnref, r.libGObject, "g_object_unref")
	bindSym(&r.gValueInit, r.libGObject, "g_value_init")
	bindSym(&r.gValueUnset, r.libGObject, "g_value_unset")
	bindSym(&r.gValueSetObject, r.libGObject, "g_value_set_object")
	bindSym(&r.gValueSetString, r.libGObject, "g_value_set_string")
	bindSym(&r.gSignalConnectData, r.libGObject, "g_signal_connect_data")
	bindSym(&r.gSignalDisconnect, r.libGObject, "g_signal_handler_disconnect")
	bindSym(&r.gSignalLookup, r.libGObject, "g_signal_lookup")
	bindSym(&r.gSignalEmitv, r.libGObject, "g_signal_emitv")
	bindSym(&r.gTypeQuery, r.libGObject, "g_type_query")
	bindSym(&r.gTypeParent, r.libGObject, "g_type_parent")
	bindSym(&r.gTypeClassRef, r.libGObject, "g_type_class_ref")
	bindSym(&r.gTypeClassUnref, r.libGObject, "g_type_class_unref")
	bindSym(&r.gTypeCheckInstanceIsA, r.libGObject, "g_type_check_instance_is_a")
	bindSym(&r.gTypeRegisterSimple, r.libGObject, "g_type_register_static_simple")

	// GIO
	bindSym(&r.gActionGetEnabled, r.libGIO, "g_action_get_enabled")
	bindSym(&r.gActionGetState, r.libGIO, "g_action_get_state")
	bindSym(&r.gActionActivate, r.libGIO, "g_action_activate")
	bindSym(&r.gCancellableNew, r.libGIO, "g_cancellable_new")
	bindSym(&r.gCancellableCancel, r.libGIO, "g_cancellable_cancel")

	// WPEPlatform
	bindSym(&r.wpeDisplayHeadlessNew, r.libWPE, "wpe_display_headless_new")
	bindSym(&r.wpeDisplayConnect, r.libWPE, "wpe_display_connect")
	bindSym(&r.wpeDisplayCreateToplevel, r.libWPE, "wpe_display_create_toplevel")
	bindSym(&r.wpeDisplayGetClipboard, r.libWPE, "wpe_display_get_clipboard")
	bindSym(&r.wpeClipboardGetContent, r.libWPE, "wpe_clipboard_get_content")
	bindSym(&r.wpeClipboardSetContent, r.libWPE, "wpe_clipboard_set_content")
	bindSym(&r.wpeClipboardContentNew, r.libWPE, "wpe_clipboard_content_new")
	bindSym(&r.wpeClipboardContentUnref, r.libWPE, "wpe_clipboard_content_unref")
	bindSym(&r.wpeClipboardContentSetTxt, r.libWPE, "wpe_clipboard_content_set_text")
	bindSym(&r.wpeClipboardContentGetTxt, r.libWPE, "wpe_clipboard_content_get_text")
	bindSym(&r.wpeClipboardContentGetB, r.libWPE, "wpe_clipboard_content_get_bytes")
	bindSym(&r.wpeToplevelResize, r.libWPE, "wpe_toplevel_resize")
	bindSym(&r.wpeToplevelScaleChanged, r.libWPE, "wpe_toplevel_scale_changed")
	bindSym(&r.wpeViewSetToplevel, r.libWPE, "wpe_view_set_toplevel")
	bindSym(&r.wpeViewSetVisible, r.libWPE, "wpe_view_set_visible")
	bindSym(&r.wpeViewMap, r.libWPE, "wpe_view_map")
	bindSym(&r.wpeViewUnmap, r.libWPE, "wpe_view_unmap")
	bindSym(&r.wpeViewFocusIn, r.libWPE, "wpe_view_focus_in")
	bindSym(&r.wpeViewFocusOut, r.libWPE, "wpe_view_focus_out")
	bindSym(&r.wpeViewEvent, r.libWPE, "wpe_view_event")
	bindSym(&r.wpeBufferGetWidth, r.libWPE, "wpe_buffer_get_width")
	bindSym(&r.wpeBufferGetHeight, r.libWPE, "wpe_buffer_get_height")
	bindSym(&r.wpeBufferImportToPixels, r.libWPE, "wpe_buffer_import_to_pixels")
	bindSym(&r.wpeBufferSHMGetType, r.libWPE, "wpe_buffer_shm_get_type")
	bindSym(&r.wpeBufferSHMGetFormat, r.libWPE, "wpe_buffer_shm_get_format")
	bindSym(&r.wpeBufferDMABufGetType, r.libWPE, "wpe_buffer_dma_buf_get_type")
	bindSym(&r.wpeBufferDMABufGetFormat, r.libWPE, "wpe_buffer_dma_buf_get_format")
	bindSym(&r.wpeEventPointerButtonNew, r.libWPE, "wpe_event_pointer_button_new")
	bindSym(&r.wpeEventPointerMoveNew, r.libWPE, "wpe_event_pointer_move_new")
	bindSym(&r.wpeEventScrollNew, r.libWPE, "wpe_event_scroll_new")
	bindSym(&r.wpeEventKeyboardNew, r.libWPE, "wpe_event_keyboard_new")
	bindSym(&r.wpeEventUnref, r.libWPE, "wpe_event_unref")
	bindSym(&r.wpeViewType, r.libWPE, "wpe_view_get_type")
	bindSym(&r.wpeViewHeadlessType, r.libWPE, "wpe_view_headless_get_type")
	bindSym(&r.wpeToplevelHeadlessType, r.libWPE, "wpe_toplevel_headless_get_type")

	// WPEWebKit
	bindSym(&r.webkitGetMajorVersion, r.libWPE, "webkit_get_major_version")
	bindSym(&r.webkitGetMinorVersion, r.libWPE, "webkit_get_minor_version")
	bindSym(&r.webkitGetMicroVersion, r.libWPE, "webkit_get_micro_version")
	bindSym(&r.webkitWebViewGetType, r.libWPE, "webkit_web_view_get_type")
	bindSym(&r.webkitWebViewGetWPEView, r.libWPE, "webkit_web_view_get_wpe_view")
	bindSym(&r.webkitWebViewLoadURI, r.libWPE, "webkit_web_view_load_uri")
	bindSym(&r.webkitWebViewGoBack, r.libWPE, "webkit_web_view_go_back")
	bindSym(&r.webkitWebViewGoForward, r.libWPE, "webkit_web_view_go_forward")
	bindSym(&r.webkitWebViewReload, r.libWPE, "webkit_web_view_reload")
	bindSym(&r.webkitWebViewStopLoading, r.libWPE, "webkit_web_view_stop_loading")
	bindSym(&r.webkitWebViewGetURI, r.libWPE, "webkit_web_view_get_uri")
	bindSym(&r.webkitWebViewGetTitle, r.libWPE, "webkit_web_view_get_title")
	bindSym(&r.webkitWebViewGetSettings, r.libWPE, "webkit_web_view_get_settings")
	bindSym(&r.webkitWebViewEvaluateJS, r.libWPE, "webkit_web_view_evaluate_javascript")
	bindSym(&r.webkitWebViewEvaluateJSFinish, r.libWPE, "webkit_web_view_evaluate_javascript_finish")
	bindSym(&r.webkitWebViewTerminateWebProcess, r.libWPE, "webkit_web_view_terminate_web_process")
	bindSym(&r.webkitWebViewSetIMContext, r.libWPE, "webkit_web_view_set_input_method_context")
	bindSym(&r.webkitWebViewExecEditingCommand, r.libWPE, "webkit_web_view_execute_editing_command")
	bindSym(&r.webkitIMContextGetType, r.libWPE, "webkit_input_method_context_get_type")
	bindSym(&r.webkitIMContextGetInputPurpose, r.libWPE, "webkit_input_method_context_get_input_purpose")
	bindSym(&r.webkitIMUnderlineNew, r.libWPE, "webkit_input_method_underline_new")
	bindSym(&r.webkitIMUnderlineFree, r.libWPE, "webkit_input_method_underline_free")
	bindSym(&r.webkitOptionMenuGetNItems, r.libWPE, "webkit_option_menu_get_n_items")
	bindSym(&r.webkitOptionMenuGetItem, r.libWPE, "webkit_option_menu_get_item")
	bindSym(&r.webkitOptionMenuActivateItem, r.libWPE, "webkit_option_menu_activate_item")
	bindSym(&r.webkitOptionMenuClose, r.libWPE, "webkit_option_menu_close")
	bindSym(&r.webkitOptionMenuItemGetLabel, r.libWPE, "webkit_option_menu_item_get_label")
	bindSym(&r.webkitOptionMenuItemIsGroupLabel, r.libWPE, "webkit_option_menu_item_is_group_label")
	bindSym(&r.webkitOptionMenuItemIsEnabled, r.libWPE, "webkit_option_menu_item_is_enabled")
	bindSym(&r.webkitOptionMenuItemIsSelected, r.libWPE, "webkit_option_menu_item_is_selected")
	bindSym(&r.webkitContextMenuGetNItems, r.libWPE, "webkit_context_menu_get_n_items")
	bindSym(&r.webkitContextMenuGetItemAtPosition, r.libWPE, "webkit_context_menu_get_item_at_position")
	bindSym(&r.webkitContextMenuGetPosition, r.libWPE, "webkit_context_menu_get_position")
	bindSym(&r.webkitContextMenuItemGetTitle, r.libWPE, "webkit_context_menu_item_get_title")
	bindSym(&r.webkitContextMenuItemIsSeparator, r.libWPE, "webkit_context_menu_item_is_separator")
	bindSym(&r.webkitContextMenuItemGetStockAction, r.libWPE, "webkit_context_menu_item_get_stock_action")
	bindSym(&r.webkitContextMenuItemGetGAction, r.libWPE, "webkit_context_menu_item_get_gaction")
	bindSym(&r.webkitContextMenuItemGetGActionTarget, r.libWPE, "webkit_context_menu_item_get_gaction_target")
	bindSym(&r.webkitContextMenuItemGetSubmenu, r.libWPE, "webkit_context_menu_item_get_submenu")
	bindSym(&r.webkitHitTestResultContextIsLink, r.libWPE, "webkit_hit_test_result_context_is_link")
	bindSym(&r.webkitHitTestResultContextIsImage, r.libWPE, "webkit_hit_test_result_context_is_image")
	bindSym(&r.webkitHitTestResultContextIsMedia, r.libWPE, "webkit_hit_test_result_context_is_media")
	bindSym(&r.webkitHitTestResultGetLinkURI, r.libWPE, "webkit_hit_test_result_get_link_uri")
	bindSym(&r.webkitHitTestResultGetImageURI, r.libWPE, "webkit_hit_test_result_get_image_uri")
	bindSym(&r.webkitHitTestResultGetMediaURI, r.libWPE, "webkit_hit_test_result_get_media_uri")
	bindSym(&r.webkitSettingsSetJSCanOpenWindows, r.libWPE, "webkit_settings_set_javascript_can_open_windows_automatically")
	bindSym(&r.webkitSettingsSetEnableDevExtras, r.libWPE, "webkit_settings_set_enable_developer_extras")
	bindSym(&r.webkitWebContextNew, r.libWPE, "webkit_web_context_new")
	bindSym(&r.webkitNetworkSessionNew, r.libWPE, "webkit_network_session_new")
	bindSym(&r.webkitNetworkSessionNewEphemeral, r.libWPE, "webkit_network_session_new_ephemeral")
	bindSym(&r.webkitNetworkSessionGetDataManager, r.libWPE, "webkit_network_session_get_website_data_manager")
	bindSym(&r.webkitWebsiteDataManagerClear, r.libWPE, "webkit_website_data_manager_clear")
	bindSym(&r.webkitWebsiteDataManagerClearFinish, r.libWPE, "webkit_website_data_manager_clear_finish")
	bindSym(&r.webkitUserContentManagerNew, r.libWPE, "webkit_user_content_manager_new")
	bindSym(&r.webkitUserContentManagerRegisterMsg, r.libWPE, "webkit_user_content_manager_register_script_message_handler")
	bindSym(&r.webkitUserContentManagerUnregisterMsg, r.libWPE, "webkit_user_content_manager_unregister_script_message_handler")
	bindSym(&r.webkitUserContentManagerAddScript, r.libWPE, "webkit_user_content_manager_add_script")
	bindSym(&r.webkitUserContentManagerRemoveScripts, r.libWPE, "webkit_user_content_manager_remove_all_scripts")
	bindSym(&r.webkitUserScriptNew, r.libWPE, "webkit_user_script_new")
	bindSym(&r.webkitUserScriptNewForWorld, r.libWPE, "webkit_user_script_new_for_world")
	bindSym(&r.webkitUserScriptUnref, r.libWPE, "webkit_user_script_unref")
	bindSym(&r.webkitPolicyDecisionUse, r.libWPE, "webkit_policy_decision_use")
	bindSym(&r.webkitPolicyDecisionIgnore, r.libWPE, "webkit_policy_decision_ignore")
	bindSym(&r.webkitNavPolicyDecisionGetAction, r.libWPE, "webkit_navigation_policy_decision_get_navigation_action")
	bindSym(&r.webkitRespPolicyDecisionGetResponse, r.libWPE, "webkit_response_policy_decision_get_response")
	bindSym(&r.webkitRespPolicyDecisionIsMainFrame, r.libWPE, "webkit_response_policy_decision_is_main_frame_main_resource")
	bindSym(&r.webkitRespPolicyDecisionIsMIMESupp, r.libWPE, "webkit_response_policy_decision_is_mime_type_supported")
	bindSym(&r.webkitNavActionGetRequest, r.libWPE, "webkit_navigation_action_get_request")
	bindSym(&r.webkitURIRequestGetURI, r.libWPE, "webkit_uri_request_get_uri")
	bindSym(&r.webkitURIResponseGetURI, r.libWPE, "webkit_uri_response_get_uri")
	bindSym(&r.webkitScriptDialogRef, r.libWPE, "webkit_script_dialog_ref")
	bindSym(&r.webkitScriptDialogUnref, r.libWPE, "webkit_script_dialog_unref")
	bindSym(&r.webkitScriptDialogGetType, r.libWPE, "webkit_script_dialog_get_dialog_type")
	bindSym(&r.webkitScriptDialogGetMessage, r.libWPE, "webkit_script_dialog_get_message")
	bindSym(&r.webkitScriptDialogConfirmSet, r.libWPE, "webkit_script_dialog_confirm_set_confirmed")
	bindSym(&r.webkitScriptDialogPromptDefaultText, r.libWPE, "webkit_script_dialog_prompt_get_default_text")
	bindSym(&r.webkitScriptDialogPromptSetText, r.libWPE, "webkit_script_dialog_prompt_set_text")
	bindSym(&r.webkitScriptDialogClose, r.libWPE, "webkit_script_dialog_close")
	bindSym(&r.webkitFileChooserGetSelectMultiple, r.libWPE, "webkit_file_chooser_request_get_select_multiple")
	bindSym(&r.webkitFileChooserSelectFiles, r.libWPE, "webkit_file_chooser_request_select_files")
	bindSym(&r.webkitFileChooserCancel, r.libWPE, "webkit_file_chooser_request_cancel")
	bindSym(&r.webkitNetworkErrorQuark, r.libWPE, "webkit_network_error_quark")
	bindSym(&r.webkitPolicyErrorQuark, r.libWPE, "webkit_policy_error_quark")
	bindSym(&r.jscValueIsUndefined, r.libWPE, "jsc_value_is_undefined")
	bindSym(&r.jscValueIsNull, r.libWPE, "jsc_value_is_null")
	bindSym(&r.jscValueIsString, r.libWPE, "jsc_value_is_string")
	bindSym(&r.jscValueToString, r.libWPE, "jsc_value_to_string")
	bindSym(&r.jscValueToJSON, r.libWPE, "jsc_value_to_json")

	return syms
}

// bindRuntimeSymbols resolves and verifies every required symbol via dlsym
// before calling register with each resolved address, collecting all missing
// symbols so older or partial runtimes degrade cleanly without panicking and
// without repeating dlsym calls during registration.
func bindRuntimeSymbols(
	syms []symBinding,
	dlsym func(handle uintptr, name string) (uintptr, error),
	register func(fptr any, addr uintptr),
) []string {
	addrs := make([]uintptr, len(syms))
	var missing []string
	for i, s := range syms {
		if s.lib == 0 {
			missing = append(missing, s.name)
			continue
		}
		addr, err := dlsym(s.lib, s.name)
		if err != nil || addr == 0 {
			missing = append(missing, s.name)
			continue
		}
		addrs[i] = addr
	}
	if len(missing) > 0 {
		return missing
	}
	for i, s := range syms {
		register(s.dst, addrs[i])
	}
	return nil
}

func openRuntime() (*Runtime, error) {
	r, err := openRuntimeWith(purego.Dlopen, purego.Dlclose, purego.Dlsym, purego.RegisterFunc)
	if err != nil {
		return nil, err
	}
	r.configureBundledExecPath()
	return r, nil
}

func openRuntimeWith(
	dlopen func(path string, mode int) (uintptr, error),
	dlclose func(handle uintptr) error,
	dlsym func(handle uintptr, name string) (uintptr, error),
	register func(fptr any, addr uintptr),
) (*Runtime, error) {
	r := &Runtime{}
	var opened []uintptr
	ok := false
	defer func() {
		if ok || dlclose == nil {
			return
		}
		for i := len(opened) - 1; i >= 0; i-- {
			if opened[i] != 0 {
				_ = dlclose(opened[i])
			}
		}
	}()

	var err error
	// Open libWPEWebKit-2.0 first so systems without WPE fail immediately
	// without dlopen-ing GLib, GObject, and GIO unnecessarily.
	if r.libWPE, r.wpePath, err = openFirstWith(wpeLibraryCandidates(), dlopen); err != nil {
		return nil, fmt.Errorf("linuxwpe: dlopen libWPEWebKit-2.0: %w (%w)", err, platform.ErrUnsupported)
	}
	opened = append(opened, r.libWPE)

	if r.libGLib, _, err = openFirstWith([]string{"libglib-2.0.so.0", "libglib-2.0.so"}, dlopen); err != nil {
		return nil, fmt.Errorf("linuxwpe: dlopen libglib-2.0: %w (%w)", err, platform.ErrUnsupported)
	}
	opened = append(opened, r.libGLib)

	if r.libGObject, _, err = openFirstWith([]string{"libgobject-2.0.so.0", "libgobject-2.0.so"}, dlopen); err != nil {
		return nil, fmt.Errorf("linuxwpe: dlopen libgobject-2.0: %w (%w)", err, platform.ErrUnsupported)
	}
	opened = append(opened, r.libGObject)

	if r.libGIO, _, err = openFirstWith([]string{"libgio-2.0.so.0", "libgio-2.0.so"}, dlopen); err != nil {
		return nil, fmt.Errorf("linuxwpe: dlopen libgio-2.0: %w (%w)", err, platform.ErrUnsupported)
	}
	opened = append(opened, r.libGIO)

	if missing := bindRuntimeSymbols(r.symbolBindings(), dlsym, register); len(missing) > 0 {
		return nil, fmt.Errorf("linuxwpe: %s lacks required WPEPlatform 2.54.3+ / GLib symbols %v: %w", r.wpePath, missing, platform.ErrUnsupported)
	}
	if err := r.validateVersion(); err != nil {
		return nil, err
	}

	ok = true
	return r, nil
}

// cPtr converts a C-owned address returned by purego into an unsafe.Pointer
// without tripping go vet's uintptr-to-unsafe.Pointer rule.
func cPtr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

// goString copies a NUL-terminated C string at ptr into a Go string.
func goString(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	var n int
	for *(*byte)(cPtr(ptr + uintptr(n))) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(cPtr(ptr)), n))
}

// cStringBytes returns a NUL-terminated byte slice whose first element pointer can be passed to C.
func cStringBytes(s string) []byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return b
}

// takeGError formats a GError pointer and frees it with g_error_free.
func (r *Runtime) takeGError(gerr *GError) error {
	if gerr == nil {
		return nil
	}
	msg := goString(gerr.Message)
	code := gerr.Code
	if r != nil && r.gErrorFree != nil {
		r.gErrorFree(uintptr(unsafe.Pointer(gerr)))
	}
	if msg != "" {
		return fmt.Errorf("linuxwpe: %s", msg)
	}
	return fmt.Errorf("linuxwpe: error code %d", code)
}

// readGError formats a borrowed (transfer none) GError pointer without freeing it.
func readGError(gerrPtr uintptr) (domain uint32, code int32, msg string) {
	if gerrPtr == 0 {
		return 0, 0, ""
	}
	gerr := (*GError)(cPtr(gerrPtr))
	return gerr.Domain, gerr.Code, goString(gerr.Message)
}

// registerScriptMessageHandler wraps webkit_user_content_manager_register_script_message_handler
// with //go:uintptrescapes so any Go-allocated NUL-terminated worldName uintptr
// passed directly at the call site escapes to the heap and stays pinned across the C call.
//
//go:uintptrescapes
func (r *Runtime) registerScriptMessageHandler(ucm uintptr, name string, worldName uintptr) int32 {
	if r == nil || r.webkitUserContentManagerRegisterMsg == nil {
		return 0
	}
	return r.webkitUserContentManagerRegisterMsg(ucm, name, worldName)
}

// unregisterScriptMessageHandler wraps webkit_user_content_manager_unregister_script_message_handler
// with //go:uintptrescapes so any Go-allocated NUL-terminated worldName uintptr
// passed directly at the call site escapes to the heap and stays pinned across the C call.
//
//go:uintptrescapes
func (r *Runtime) unregisterScriptMessageHandler(ucm uintptr, name string, worldName uintptr) {
	if r == nil || r.webkitUserContentManagerUnregisterMsg == nil {
		return
	}
	r.webkitUserContentManagerUnregisterMsg(ucm, name, worldName)
}

// newWebKitWebView constructs a WebKitWebView using g_object_new_with_properties
// (zero varargs). WPE's WebKitWebView inherits directly from GObject (not
// GInitiallyUnowned), so the returned reference has refcount=1; callers must NOT
// call g_object_ref_sink on it.
func (r *Runtime) newWebKitWebView(display, webCtx, session, ucm uintptr) uintptr {
	if r == nil || r.gValueInit == nil || r.gValueSetObject == nil ||
		r.gObjectNewWithProps == nil || r.webkitWebViewGetType == nil || r.gValueUnset == nil {
		return 0
	}
	propNames := []string{"display"}
	propObjs := []uintptr{display}
	if webCtx != 0 {
		propNames = append(propNames, "web-context")
		propObjs = append(propObjs, webCtx)
	}
	if session != 0 {
		propNames = append(propNames, "network-session")
		propObjs = append(propObjs, session)
	}
	if ucm != 0 {
		propNames = append(propNames, "user-content-manager")
		propObjs = append(propObjs, ucm)
	}

	cNameBufs := make([][]byte, len(propNames))
	namePtrs := make([]*byte, len(propNames))
	vals := make([]GValue, len(propNames))
	for i, name := range propNames {
		cNameBufs[i] = cStringBytes(name)
		namePtrs[i] = &cNameBufs[i][0]
		r.gValueInit(&vals[i], gTypeObject)
		r.gValueSetObject(&vals[i], propObjs[i])
	}

	wv := r.gObjectNewWithProps(r.webkitWebViewGetType(), uint32(len(propNames)), &namePtrs[0], &vals[0])
	for i := range vals {
		r.gValueUnset(&vals[i])
	}
	runtime.KeepAlive(cNameBufs)
	runtime.KeepAlive(namePtrs)
	runtime.KeepAlive(vals)
	return wv
}

// installCursorHook intercepts WPEViewClass.set_cursor_from_name on
// WPEViewHeadlessClass once per process so page cursor updates reach Go
// without polling (ADR-090 section 4.4), validating version, GType hierarchy,
// and class sizes before patching the vtable.
func (r *Runtime) installCursorHook() {
	if r == nil || r.webkitGetMajorVersion == nil || r.webkitGetMinorVersion == nil ||
		r.wpeViewType == nil || r.wpeViewHeadlessType == nil ||
		r.gTypeParent == nil || r.gTypeQuery == nil || r.gTypeClassRef == nil {
		return
	}
	r.cursorHookOnce.Do(func() {
		const (
			// In struct _WPEViewClass (wpe/WPEView.h):
			//  0: buffers_changed, 1: render_buffer, 2: lock_pointer,
			//  3: unlock_pointer, 4: set_cursor_from_name.
			setCursorSlot = 4
		)
		callbacks.ensureInit()

		major := r.webkitGetMajorVersion()
		minor := r.webkitGetMinorVersion()
		if major != minWPEMajor || minor < minWPEMinor {
			slog.Warn("linuxwpe: cursor vtable hook disabled for unsupported WPE version",
				"major", major, "minor", minor)
			return
		}

		viewType := r.wpeViewType()
		viewHeadlessType := r.wpeViewHeadlessType()
		if viewType == 0 || viewHeadlessType == 0 {
			slog.Warn("linuxwpe: cursor vtable hook disabled; view GTypes unavailable")
			return
		}
		if r.gTypeParent(viewType) != gTypeObject || r.gTypeParent(viewHeadlessType) != viewType {
			slog.Warn("linuxwpe: cursor vtable hook disabled; unexpected WPEView class hierarchy",
				"viewParent", r.gTypeParent(viewType), "headlessParent", r.gTypeParent(viewHeadlessType))
			return
		}

		var gobjQ, viewQ, headlessQ GTypeQuery
		r.gTypeQuery(gTypeObject, &gobjQ)
		r.gTypeQuery(viewType, &viewQ)
		r.gTypeQuery(viewHeadlessType, &headlessQ)

		ptrSize := unsafe.Sizeof(uintptr(0))
		slotOffset := uintptr(gobjQ.ClassSize) + setCursorSlot*ptrSize
		slotEnd := slotOffset + ptrSize
		if gobjQ.Type == 0 || viewQ.Type == 0 || headlessQ.Type == 0 ||
			gobjQ.ClassSize == 0 || uintptr(gobjQ.ClassSize)%ptrSize != 0 ||
			uintptr(viewQ.ClassSize) < slotEnd || uintptr(headlessQ.ClassSize) < uintptr(viewQ.ClassSize) {
			slog.Warn("linuxwpe: cursor vtable hook disabled; class size bounds check failed",
				"gobjectSize", gobjQ.ClassSize, "viewSize", viewQ.ClassSize,
				"headlessSize", headlessQ.ClassSize, "needEnd", slotEnd)
			return
		}

		klass := r.gTypeClassRef(viewHeadlessType)
		if klass == 0 {
			return
		}
		slotAddr := klass + slotOffset
		prev := *(*uintptr)(cPtr(slotAddr))
		if prev == callbacks.trampCursorVFunc {
			if r.gTypeClassUnref != nil {
				r.gTypeClassUnref(klass)
			}
			r.cursorHookInstalled = true
			return
		}
		callbacks.mu.Lock()
		callbacks.prevCursorVFunc = prev
		callbacks.mu.Unlock()
		*(*uintptr)(cPtr(slotAddr)) = callbacks.trampCursorVFunc
		r.cursorHookInstalled = true
	})
}

// -----------------------------------------------------------------------------
// Fixed Trampoline Callback Registry (prevents purego.NewCallback exhaustion)
// -----------------------------------------------------------------------------

type cbRegistry struct {
	mu       sync.Mutex
	nextID   uintptr
	initOnce sync.Once

	trampBuffer       uintptr // (view, buffer, id)
	trampLoadChanged  uintptr // (wv, loadEvent, id)
	trampLoadFailed   uintptr // (wv, loadEvent, uri, gerr, id) -> gboolean
	trampNotify       uintptr // (wv, pspec, id)
	trampDecidePolicy uintptr // (wv, decision, policyType, id) -> gboolean
	trampCreate       uintptr // (wv, navAction, id) -> WebKitWebView*
	trampScriptMsg    uintptr // (ucm, jscVal, id)
	trampEvalAsync    uintptr // (wv, res, id)
	trampClearAsync   uintptr // (mgr, res, id)
	trampDialog       uintptr // (wv, dialog, id) -> gboolean
	trampFileChooser  uintptr // (wv, req, id) -> gboolean
	trampOptionMenu   uintptr // (wv, menu, rect, id) -> gboolean
	trampContextMenu  uintptr // (wv, menu, hit, id) -> gboolean
	trampTerminated   uintptr // (wv, reason, id)
	trampCursorVFunc  uintptr // (view, namePtr)
	prevCursorVFunc   uintptr

	bufferHandlers       map[uintptr]func(view, buffer uintptr)
	loadChangedHandlers  map[uintptr]func(wv uintptr, ev uint32)
	loadFailedHandlers   map[uintptr]func(wv uintptr, ev uint32, uri, gerr uintptr) bool
	notifyHandlers       map[uintptr]func(wv, pspec uintptr)
	decidePolicyHandlers map[uintptr]func(wv, decision uintptr, policyType uint32) bool
	createHandlers       map[uintptr]func(wv, navAction uintptr) uintptr
	scriptMsgHandlers    map[uintptr]func(ucm, jscVal uintptr)
	evalAsyncHandlers    map[uintptr]func(wv, res uintptr)
	clearAsyncHandlers   map[uintptr]func(mgr, res uintptr)
	dialogHandlers       map[uintptr]func(wv, dialog uintptr) bool
	fileChooserHandlers  map[uintptr]func(wv, req uintptr) bool
	optionMenuHandlers   map[uintptr]func(wv, menu, rect uintptr) bool
	contextMenuHandlers  map[uintptr]func(wv, menu, hit uintptr) bool
	terminatedHandlers   map[uintptr]func(wv uintptr, reason uint32)
	cursorHandlers       map[uintptr]func(name string)
	cursorLeases         map[uintptr]*nativeDispatchLease
}

var callbacks = cbRegistry{
	bufferHandlers:       make(map[uintptr]func(view, buffer uintptr)),
	loadChangedHandlers:  make(map[uintptr]func(wv uintptr, ev uint32)),
	loadFailedHandlers:   make(map[uintptr]func(wv uintptr, ev uint32, uri, gerr uintptr) bool),
	notifyHandlers:       make(map[uintptr]func(wv, pspec uintptr)),
	decidePolicyHandlers: make(map[uintptr]func(wv, decision uintptr, policyType uint32) bool),
	createHandlers:       make(map[uintptr]func(wv, navAction uintptr) uintptr),
	scriptMsgHandlers:    make(map[uintptr]func(ucm, jscVal uintptr)),
	evalAsyncHandlers:    make(map[uintptr]func(wv, res uintptr)),
	clearAsyncHandlers:   make(map[uintptr]func(mgr, res uintptr)),
	dialogHandlers:       make(map[uintptr]func(wv, dialog uintptr) bool),
	fileChooserHandlers:  make(map[uintptr]func(wv, req uintptr) bool),
	optionMenuHandlers:   make(map[uintptr]func(wv, menu, rect uintptr) bool),
	contextMenuHandlers:  make(map[uintptr]func(wv, menu, hit uintptr) bool),
	terminatedHandlers:   make(map[uintptr]func(wv uintptr, reason uint32)),
	cursorHandlers:       make(map[uintptr]func(name string)),
	cursorLeases:         make(map[uintptr]*nativeDispatchLease),
}

func (c *cbRegistry) ensureInit() {
	c.initOnce.Do(func() {
		c.trampBuffer = purego.NewCallback(func(view, buffer, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.bufferHandlers[id]
				c.mu.Unlock()
				if fn != nil {
					fn(view, buffer)
				}
				return 0
			})
		})
		c.trampLoadChanged = purego.NewCallback(func(wv uintptr, ev uint32, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.loadChangedHandlers[id]
				c.mu.Unlock()
				if fn != nil {
					fn(wv, ev)
				}
				return 0
			})
		})
		c.trampLoadFailed = purego.NewCallback(func(wv uintptr, ev uint32, uri, gerr, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.loadFailedHandlers[id]
				c.mu.Unlock()
				if fn != nil && fn(wv, ev, uri, gerr) {
					return 1
				}
				return 0
			})
		})
		c.trampNotify = purego.NewCallback(func(wv, pspec, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.notifyHandlers[id]
				c.mu.Unlock()
				if fn != nil {
					fn(wv, pspec)
				}
				return 0
			})
		})
		c.trampDecidePolicy = purego.NewCallback(func(wv, decision uintptr, policyType uint32, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.decidePolicyHandlers[id]
				c.mu.Unlock()
				if fn != nil && fn(wv, decision, policyType) {
					return 1
				}
				return 0
			})
		})
		c.trampCreate = purego.NewCallback(func(wv, navAction, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.createHandlers[id]
				c.mu.Unlock()
				if fn != nil {
					return fn(wv, navAction)
				}
				return 0
			})
		})
		c.trampScriptMsg = purego.NewCallback(func(ucm, jscVal, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				// A page message can create the first JSCValue before any Eval.
				EnsureJSCSignalStacks()
				c.mu.Lock()
				fn := c.scriptMsgHandlers[id]
				c.mu.Unlock()
				if fn != nil {
					fn(ucm, jscVal)
				}
				return 0
			})
		})
		c.trampEvalAsync = purego.NewCallback(func(wv, res, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				// JSC is process-wide even if the originating host is already gone.
				EnsureJSCSignalStacks()
				c.mu.Lock()
				fn := c.evalAsyncHandlers[id]
				delete(c.evalAsyncHandlers, id)
				c.mu.Unlock()
				if fn != nil {
					fn(wv, res)
				}
				return 0
			})
		})
		c.trampClearAsync = purego.NewCallback(func(mgr, res, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.clearAsyncHandlers[id]
				delete(c.clearAsyncHandlers, id)
				c.mu.Unlock()
				if fn != nil {
					fn(mgr, res)
				}
				return 0
			})
		})
		c.trampDialog = purego.NewCallback(func(wv, dialog, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.dialogHandlers[id]
				c.mu.Unlock()
				if fn != nil && fn(wv, dialog) {
					return 1
				}
				return 0
			})
		})
		c.trampFileChooser = purego.NewCallback(func(wv, req, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.fileChooserHandlers[id]
				c.mu.Unlock()
				if fn != nil && fn(wv, req) {
					return 1
				}
				return 0
			})
		})
		c.trampOptionMenu = purego.NewCallback(func(wv, menu, rect, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.optionMenuHandlers[id]
				c.mu.Unlock()
				if fn != nil && fn(wv, menu, rect) {
					return 1
				}
				return 0
			})
		})
		c.trampContextMenu = purego.NewCallback(func(wv, menu, hit, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.contextMenuHandlers[id]
				c.mu.Unlock()
				if fn != nil && fn(wv, menu, hit) {
					return 1
				}
				return 0
			})
		})
		c.trampTerminated = purego.NewCallback(func(wv uintptr, reason uint32, id uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				fn := c.terminatedHandlers[id]
				c.mu.Unlock()
				if fn != nil {
					fn(wv, reason)
				}
				return 0
			})
		})
		c.trampCursorVFunc = purego.NewCallback(func(view, namePtr uintptr) uintptr {
			return guardedWPE(func() uintptr {
				c.mu.Lock()
				prev := c.prevCursorVFunc
				fn := c.cursorHandlers[view]
				lease := c.cursorLeases[view]
				c.mu.Unlock()
				if lease != nil {
					lease.enter()
					defer lease.leave()
				}
				if prev != 0 {
					purego.SyscallN(prev, view, namePtr)
				}
				if fn != nil {
					fn(goString(namePtr))
				}
				return 0
			})
		})
	})
}

func (c *cbRegistry) allocIDLocked() uintptr {
	c.nextID++
	return c.nextID
}
