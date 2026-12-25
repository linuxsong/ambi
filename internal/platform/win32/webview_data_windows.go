//go:build windows

package win32

import (
	"fmt"
	"strings"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	// ICoreWebView2Environment10.
	webCreateControllerOptions     = 20
	webCreateControllerWithOptions = 21
	// ICoreWebView2ControllerOptions.
	webPutProfileName = 4
	webPutInPrivate   = 6
	// ICoreWebView2_13 and ICoreWebView2Profile2.
	webGetProfile           = 105
	webClearBrowsingDataAll = 12
)

var (
	iidWebEnvironment10 = windows.GUID{Data1: 0xee0eb9df, Data2: 0x6f12, Data3: 0x46ce,
		Data4: [8]byte{0xb5, 0x3f, 0x3f, 0x47, 0xb9, 0xc9, 0x28, 0xe0}}
	iidWebCore13 = windows.GUID{Data1: 0xf75f09a8, Data2: 0x667e, Data3: 0x4983,
		Data4: [8]byte{0x88, 0xd6, 0xc8, 0x77, 0x3f, 0x31, 0x5e, 0x84}}
	iidWebProfile2 = windows.GUID{Data1: 0xfa740d4b, Data2: 0x5eae, Data3: 0x4344,
		Data4: [8]byte{0xa8, 0xad, 0x74, 0xbe, 0x31, 0x92, 0x53, 0x97}}
	iidWebClearCompleted = windows.GUID{Data1: 0xe9710a06, Data2: 0x1d1d, Data3: 0x49b2,
		Data4: [8]byte{0x82, 0x34, 0x22, 0x6f, 0x35, 0x84, 0x6a, 0xe5}}
)

func webCreateHostController(env comObject, parent uintptr, ephemeral bool, handler comObject) error {
	if !ephemeral {
		if hr := env.call(webCreateController, parent, uintptr(handler)); failed(hr) {
			return hresultError("CreateCoreWebView2Controller", hr)
		}
		return nil
	}
	env10 := env.query(&iidWebEnvironment10)
	if env10 == 0 {
		return fmt.Errorf("%w: WebView2 InPrivate controller options", platform.ErrUnsupported)
	}
	defer env10.release()
	options, hr := env10.interfaceAt(webCreateControllerOptions)
	if err := webCreationError("CreateCoreWebView2ControllerOptions", hr, uintptr(options)); err != nil {
		return err
	}
	defer options.release()
	id, err := windows.GenerateGUID()
	if err != nil {
		return fmt.Errorf("win32: WebView2 InPrivate profile name: %w", err)
	}
	name := windows.StringToUTF16Ptr(strings.Trim(id.String(), "{}"))
	if hr := options.call(webPutProfileName, uintptr(unsafe.Pointer(name))); failed(hr) {
		return hresultError("put_ProfileName", hr)
	}
	if hr := options.call(webPutInPrivate, 1); failed(hr) {
		return hresultError("put_IsInPrivateModeEnabled", hr)
	}
	if hr := env10.call(webCreateControllerWithOptions, parent, uintptr(options), uintptr(handler)); failed(hr) {
		return hresultError("CreateCoreWebView2ControllerWithOptions", hr)
	}
	return nil
}

type webDataClear struct {
	p           *plat
	environment comObject // borrowed identity, reset before the environment can be reused
	parent      uintptr
	controller  comObject
	core        comObject
	failedSub   webEventSub
	done        func(error)
}

var _ platform.WebsiteData = (*plat)(nil)

func (p *plat) ClearWebsiteData(done func(error)) {
	p.Post(func() {
		if p.quit.Load() || p.webView.stopping {
			if done != nil {
				done(errWebHostClosed)
			}
			return
		}
		request := &webDataClear{p: p, done: done}
		if p.webView.clearing == nil {
			p.webView.clearing = make(map[*webDataClear]struct{})
		}
		p.webView.clearing[request] = struct{}{}
		p.withWebEnvironment(func(env comObject, err error) {
			if _, live := p.webView.clearing[request]; !live {
				return
			}
			if err == nil && p.webView.environment != env {
				err = errWebTerminated
			}
			if err == nil {
				request.environment = env
				err = request.createController()
			}
			if err != nil {
				request.finish(err)
			}
		})
	})
}

func (p *plat) invalidateWebDataClears(env comObject) {
	for r := range p.webView.clearing {
		if r.environment == env {
			// Retire this generation synchronously, even if a success is already
			// queued. Close the controller and call user code outside ProcessFailed.
			r.environment = 0
			p.Post(func() { r.finish(errWebTerminated) })
		}
	}
}

func (r *webDataClear) createController() error {
	parent, err := newWebContainer(r.p, r.p.helper)
	if err != nil {
		return err
	}
	r.parent = parent
	handler, err := newCOMHandler(iidWebControllerCompleted, func(hr, value uintptr) uint32 {
		err := webCreationError("create WebView2 data controller", uint32(hr), value)
		controller := comObject(value)
		if _, live := r.p.webView.clearing[r]; !live || r.environment == 0 {
			if controller != 0 {
				controller.call(webCloseController)
			}
			return 0
		}
		if err == nil {
			controller.call(unknownAddRef)
			r.controller = controller
			err = r.clearData()
		}
		if err != nil {
			r.p.Post(func() { r.finish(err) })
		}
		return 0
	})
	if err != nil {
		return err
	}
	defer handler.release()
	return webCreateHostController(r.environment, parent, false, handler)
}

func (r *webDataClear) clearData() error {
	core, hr := r.controller.interfaceAt(webGetCore)
	if err := webCreationError("get_CoreWebView2", hr, uintptr(core)); err != nil {
		return err
	}
	defer core.release()
	if _, live := r.p.webView.clearing[r]; !live || r.environment == 0 {
		return errWebTerminated
	}
	// Hold our own Core reference until finish() unsubscribes failedSub.
	core.call(unknownAddRef)
	r.core = core
	// The clearing controller may be the only WebView in the application.
	// Read r.environment dynamically so a retired request invalidated before
	// finish() unsubscribes cannot pass a reused COM address to webBrowserExited.
	failedHandler, err := newCOMHandler(iidWebProcessFailed, func(_, args uintptr) uint32 {
		if kind, ok := webUint(comObject(args), webProcessFailedKind); ok && kind == 0 {
			if env := r.environment; env != 0 {
				r.p.webBrowserExited(env)
			}
		}
		return 0
	})
	if err != nil {
		return err
	}
	var token int64
	if hr := core.call(webAddProcessFailed, uintptr(failedHandler), uintptr(unsafe.Pointer(&token))); failed(hr) {
		failedHandler.release()
		return hresultError("add_ProcessFailed", hr)
	}
	sub := webEventSub{
		object:       core,
		removeMethod: webAddProcessFailed + 1,
		token:        token,
		handler:      failedHandler,
	}
	if _, live := r.p.webView.clearing[r]; !live || r.environment == 0 {
		unbindWebEventSub(&sub)
		return errWebTerminated
	}
	r.failedSub = sub
	core13 := core.query(&iidWebCore13)
	if core13 == 0 {
		return platform.ErrUnsupported
	}
	defer core13.release()
	profile, hr := core13.interfaceAt(webGetProfile)
	if err := webCreationError("get_Profile", hr, uintptr(profile)); err != nil {
		return err
	}
	defer profile.release()
	profile2 := profile.query(&iidWebProfile2)
	if profile2 == 0 {
		return platform.ErrUnsupported
	}
	defer profile2.release()
	handler, err := newCOMHandler(iidWebClearCompleted, func(hr, _ uintptr) uint32 {
		var err error
		if failed(uint32(hr)) {
			err = hresultError("ClearBrowsingDataAll completion", uint32(hr))
		}
		r.p.Post(func() { r.finish(err) })
		return 0
	})
	if err != nil {
		return err
	}
	defer handler.release()
	if hr := profile2.call(webClearBrowsingDataAll, uintptr(handler)); failed(hr) {
		return hresultError("ClearBrowsingDataAll", hr)
	}
	return nil
}

func (r *webDataClear) finish(err error) {
	if _, live := r.p.webView.clearing[r]; !live {
		return
	}
	delete(r.p.webView.clearing, r)
	if err == nil && r.environment == 0 {
		err = errWebTerminated
	}
	failedSub := r.failedSub
	controller, core, parent := r.controller, r.core, r.parent
	r.failedSub = webEventSub{}
	r.controller, r.core, r.parent, r.environment = 0, 0, 0, 0
	unbindWebEventSub(&failedSub)
	if controller != 0 {
		controller.call(webCloseController)
	}
	if core != 0 {
		core.release()
	}
	if controller != 0 {
		controller.release()
	}
	if parent != 0 {
		call(procDestroyWindow, parent)
	}
	if r.done != nil {
		r.p.enterUI()
		defer r.p.leaveUI()
		r.done(err)
	}
}
