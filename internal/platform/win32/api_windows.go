//go:build windows

package win32

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	dwmapi           = windows.NewLazySystemDLL("dwmapi.dll")
	ole32            = windows.NewLazySystemDLL("ole32.dll")
	shell32          = windows.NewLazySystemDLL("shell32.dll")
	imm32            = windows.NewLazySystemDLL("imm32.dll")
	shcore           = windows.NewLazySystemDLL("shcore.dll")
	uiautomationcore = windows.NewLazySystemDLL("uiautomationcore.dll")

	// Optional HDR metadata only. Keep this out of mustFind so SDR enumeration never loads DXGI.
	procCreateDXGIFactory1 = windows.NewLazySystemDLL("dxgi.dll").NewProc("CreateDXGIFactory1")

	procAdjustWindowRectExForDpi    = user32.NewProc("AdjustWindowRectExForDpi")
	procChangeWindowMessageFilterEx = user32.NewProc("ChangeWindowMessageFilterEx")
	procClientToScreen              = user32.NewProc("ClientToScreen")
	procCloseClipboard              = user32.NewProc("CloseClipboard")
	procCreateCaret                 = user32.NewProc("CreateCaret")
	procCreateIcon                  = user32.NewProc("CreateIcon")
	procCreateMenu                  = user32.NewProc("CreateMenu")
	procCreatePopupMenu             = user32.NewProc("CreatePopupMenu")
	procCreateWindowExW             = user32.NewProc("CreateWindowExW")
	procDefWindowProcW              = user32.NewProc("DefWindowProcW")
	procDestroyCaret                = user32.NewProc("DestroyCaret")
	procDestroyIcon                 = user32.NewProc("DestroyIcon")
	procDestroyMenu                 = user32.NewProc("DestroyMenu")
	procDestroyWindow               = user32.NewProc("DestroyWindow")
	procDispatchMessageW            = user32.NewProc("DispatchMessageW")
	procDrawMenuBar                 = user32.NewProc("DrawMenuBar")
	procEmptyClipboard              = user32.NewProc("EmptyClipboard")
	procEnableMenuItem              = user32.NewProc("EnableMenuItem")
	procEnableWindow                = user32.NewProc("EnableWindow")
	procEndMenu                     = user32.NewProc("EndMenu")
	procEnumDisplayMonitors         = user32.NewProc("EnumDisplayMonitors")
	procEnumDisplaySettingsW        = user32.NewProc("EnumDisplaySettingsW")
	// Optional DisplayConfig queries (loaded lazily; omitted from mustFind).
	procGetDisplayConfigBufferSizes   = user32.NewProc("GetDisplayConfigBufferSizes")
	procQueryDisplayConfig            = user32.NewProc("QueryDisplayConfig")
	procDisplayConfigGetDeviceInfo    = user32.NewProc("DisplayConfigGetDeviceInfo")
	procFlashWindowEx                 = user32.NewProc("FlashWindowEx")
	procGetActiveWindow               = user32.NewProc("GetActiveWindow")
	procGetAncestor                   = user32.NewProc("GetAncestor")
	procGetCapture                    = user32.NewProc("GetCapture")
	procGetCaretBlinkTime             = user32.NewProc("GetCaretBlinkTime")
	procGetClassNameW                 = user32.NewProc("GetClassNameW")
	procGetClientRect                 = user32.NewProc("GetClientRect")
	procGetClipboardData              = user32.NewProc("GetClipboardData")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procGetDoubleClickTime            = user32.NewProc("GetDoubleClickTime")
	procGetDpiForSystem               = user32.NewProc("GetDpiForSystem")
	procGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	procGetForegroundWindow           = user32.NewProc("GetForegroundWindow")
	procGetGUIThreadInfo              = user32.NewProc("GetGUIThreadInfo")
	procGetKeyState                   = user32.NewProc("GetKeyState")
	procGetKeyboardLayout             = user32.NewProc("GetKeyboardLayout")
	procGetMessageExtraInfo           = user32.NewProc("GetMessageExtraInfo")
	procGetMessageTime                = user32.NewProc("GetMessageTime")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procGetMonitorInfoW               = user32.NewProc("GetMonitorInfoW")
	procGetPointerPenInfo             = user32.NewProc("GetPointerPenInfo")
	procGetPointerTouchInfo           = user32.NewProc("GetPointerTouchInfo")
	procGetPointerType                = user32.NewProc("GetPointerType")
	procGetSystemMenu                 = user32.NewProc("GetSystemMenu")
	procGetSysColor                   = user32.NewProc("GetSysColor")
	procGetSystemMetricsForDpi        = user32.NewProc("GetSystemMetricsForDpi")
	procGetWindow                     = user32.NewProc("GetWindow")
	procGetWindowLongPtrW             = user32.NewProc("GetWindowLongPtrW")
	procGetWindowPlacement            = user32.NewProc("GetWindowPlacement")
	procGetWindowRect                 = user32.NewProc("GetWindowRect")
	procInsertMenuItemW               = user32.NewProc("InsertMenuItemW")
	procIsClipboardFormatAvailable    = user32.NewProc("IsClipboardFormatAvailable")
	procIsIconic                      = user32.NewProc("IsIconic")
	procIsWindow                      = user32.NewProc("IsWindow")
	procIsWindowEnabled               = user32.NewProc("IsWindowEnabled")
	procIsWindowVisible               = user32.NewProc("IsWindowVisible")
	procIsZoomed                      = user32.NewProc("IsZoomed")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procLoadImageW                    = user32.NewProc("LoadImageW")
	procMapVirtualKeyW                = user32.NewProc("MapVirtualKeyW")
	procMessageBeep                   = user32.NewProc("MessageBeep")
	procMonitorFromPoint              = user32.NewProc("MonitorFromPoint")
	procMonitorFromRect               = user32.NewProc("MonitorFromRect")
	procMonitorFromWindow             = user32.NewProc("MonitorFromWindow")
	procOpenClipboard                 = user32.NewProc("OpenClipboard")
	procPeekMessageW                  = user32.NewProc("PeekMessageW")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procPostQuitMessage               = user32.NewProc("PostQuitMessage")
	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procRegisterWindowMessageW        = user32.NewProc("RegisterWindowMessageW")
	procReleaseCapture                = user32.NewProc("ReleaseCapture")
	procScreenToClient                = user32.NewProc("ScreenToClient")
	procSendMessageW                  = user32.NewProc("SendMessageW")
	procSetActiveWindow               = user32.NewProc("SetActiveWindow")
	procSetCapture                    = user32.NewProc("SetCapture")
	procSetCaretPos                   = user32.NewProc("SetCaretPos")
	procSetClipboardData              = user32.NewProc("SetClipboardData")
	procSetCursor                     = user32.NewProc("SetCursor")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procSetMenu                       = user32.NewProc("SetMenu")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetWinEventHook               = user32.NewProc("SetWinEventHook")
	procSetWindowLongPtrW             = user32.NewProc("SetWindowLongPtrW")
	procSetWindowPlacement            = user32.NewProc("SetWindowPlacement")
	procSetWindowPos                  = user32.NewProc("SetWindowPos")
	procSetWindowTextW                = user32.NewProc("SetWindowTextW")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procSystemParametersInfoW         = user32.NewProc("SystemParametersInfoW")
	procTrackMouseEvent               = user32.NewProc("TrackMouseEvent")
	procTrackPopupMenuEx              = user32.NewProc("TrackPopupMenuEx")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procUnhookWinEvent                = user32.NewProc("UnhookWinEvent")
	procValidateRect                  = user32.NewProc("ValidateRect")
	procWindowFromPoint               = user32.NewProc("WindowFromPoint")

	procCloseHandle               = kernel32.NewProc("CloseHandle")
	procCreateEventW              = kernel32.NewProc("CreateEventW")
	procGetModuleHandleW          = kernel32.NewProc("GetModuleHandleW")
	procGlobalAlloc               = kernel32.NewProc("GlobalAlloc")
	procGlobalFree                = kernel32.NewProc("GlobalFree")
	procGlobalLock                = kernel32.NewProc("GlobalLock")
	procGlobalSize                = kernel32.NewProc("GlobalSize")
	procGetTickCount              = kernel32.NewProc("GetTickCount")
	procGlobalUnlock              = kernel32.NewProc("GlobalUnlock")
	procQueryPerformanceFrequency = kernel32.NewProc("QueryPerformanceFrequency")
	procResetEvent                = kernel32.NewProc("ResetEvent")
	procSetEvent                  = kernel32.NewProc("SetEvent")

	procDwmExtendFrameIntoClientArea = dwmapi.NewProc("DwmExtendFrameIntoClientArea")
	procDwmFlush                     = dwmapi.NewProc("DwmFlush")
	procDwmGetCompositionTimingInfo  = dwmapi.NewProc("DwmGetCompositionTimingInfo")
	procDwmGetWindowAttribute        = dwmapi.NewProc("DwmGetWindowAttribute")
	procDwmSetWindowAttribute        = dwmapi.NewProc("DwmSetWindowAttribute")

	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoTaskMemFree    = ole32.NewProc("CoTaskMemFree")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procOleInitialize    = ole32.NewProc("OleInitialize")
	procOleUninitialize  = ole32.NewProc("OleUninitialize")
	procRegisterDragDrop = ole32.NewProc("RegisterDragDrop")
	procReleaseStgMedium = ole32.NewProc("ReleaseStgMedium")
	procRevokeDragDrop   = ole32.NewProc("RevokeDragDrop")

	procSHAppBarMessage                         = shell32.NewProc("SHAppBarMessage")
	procSHCreateItemFromParsingName             = shell32.NewProc("SHCreateItemFromParsingName")
	procSHOpenFolderAndSelectItems              = shell32.NewProc("SHOpenFolderAndSelectItems")
	procSHParseDisplayName                      = shell32.NewProc("SHParseDisplayName")
	procSetCurrentProcessExplicitAppUserModelID = shell32.NewProc("SetCurrentProcessExplicitAppUserModelID")
	procShellExecuteExW                         = shell32.NewProc("ShellExecuteExW")
	procShellNotifyIconW                        = shell32.NewProc("Shell_NotifyIconW")
	procShellNotifyIconGetRect                  = shell32.NewProc("Shell_NotifyIconGetRect")

	procCreateRandomAccessStreamOverStream = shcore.NewProc("CreateRandomAccessStreamOverStream")
	procGetDpiForMonitor                   = shcore.NewProc("GetDpiForMonitor")

	procImmAssociateContextEx    = imm32.NewProc("ImmAssociateContextEx")
	procImmGetCompositionStringW = imm32.NewProc("ImmGetCompositionStringW")
	procImmGetContext            = imm32.NewProc("ImmGetContext")
	procImmNotifyIME             = imm32.NewProc("ImmNotifyIME")
	procImmReleaseContext        = imm32.NewProc("ImmReleaseContext")
	procImmSetCandidateWindow    = imm32.NewProc("ImmSetCandidateWindow")
	procImmSetCompositionWindow  = imm32.NewProc("ImmSetCompositionWindow")

	// Loaded on demand only when disconnecting an activated UIA provider or
	// checking active UIA listeners.
	procUiaReturnRawElementProvider = uiautomationcore.NewProc("UiaReturnRawElementProvider")
	procUiaClientsAreListening      = uiautomationcore.NewProc("UiaClientsAreListening")
)

// requiredProcs are resolved by New, which fails instead of a later call
// panicking. All exist on Windows 10 1703 and later; imm32 is loaded by
// user32 in every GUI process.
var requiredProcs = []*windows.LazyProc{
	procAdjustWindowRectExForDpi, procChangeWindowMessageFilterEx, procClientToScreen,
	procCloseClipboard, procCreateCaret, procCreateIcon, procCreateMenu, procCreatePopupMenu, procCreateWindowExW, procDefWindowProcW,
	procDestroyCaret, procDestroyIcon, procDestroyMenu, procDestroyWindow, procDispatchMessageW, procDrawMenuBar, procEmptyClipboard, procEnableMenuItem, procEnableWindow, procEndMenu, procEnumDisplayMonitors, procEnumDisplaySettingsW, procFlashWindowEx,
	procGetActiveWindow, procGetAncestor, procGetCapture, procGetCaretBlinkTime, procGetClassNameW, procGetClientRect, procGetClipboardData, procGetCursorPos,
	procGetDoubleClickTime, procGetDpiForSystem, procGetDpiForWindow, procGetForegroundWindow, procGetGUIThreadInfo, procGetKeyState, procGetKeyboardLayout, procGetMessageTime,
	procGetMessageW, procGetMonitorInfoW, procGetSysColor, procGetSystemMenu, procGetSystemMetricsForDpi, procGetWindow, procGetWindowLongPtrW, procGetWindowPlacement, procGetWindowRect, procInsertMenuItemW,
	procIsClipboardFormatAvailable,
	procIsIconic, procIsWindow, procIsWindowEnabled, procIsWindowVisible, procIsZoomed, procLoadCursorW, procLoadImageW, procMapVirtualKeyW, procMessageBeep, procMonitorFromPoint, procMonitorFromRect, procMonitorFromWindow, procMsgWaitForMultipleObjectsEx, procOpenClipboard,
	procPeekMessageW, procPostMessageW, procPostQuitMessage, procRegisterClassExW,
	procRegisterWindowMessageW, procReleaseCapture, procScreenToClient, procSendMessageW, procSetActiveWindow, procSetCapture, procSetCaretPos, procSetClipboardData,
	procSetCursor, procSetForegroundWindow, procSetMenu, procSetProcessDpiAwarenessContext, procSetWinEventHook,
	procSetWindowLongPtrW, procSetWindowPlacement, procSetWindowPos, procSetWindowTextW, procShowWindow, procSystemParametersInfoW, procTrackMouseEvent,
	procTrackPopupMenuEx, procTranslateMessage, procUnhookWinEvent, procValidateRect, procWindowFromPoint,
	procCloseHandle, procCreateEventW, procGetModuleHandleW, procGetTickCount, procGlobalAlloc, procGlobalFree, procGlobalLock, procGlobalSize, procGlobalUnlock, procQueryPerformanceFrequency, procResetEvent, procSetEvent,
	procDwmExtendFrameIntoClientArea, procDwmFlush, procDwmGetWindowAttribute, procDwmSetWindowAttribute,
	procImmAssociateContextEx, procImmGetCompositionStringW, procImmGetContext, procImmNotifyIME,
	procImmReleaseContext, procImmSetCandidateWindow, procImmSetCompositionWindow,
}

// dialogProcs (file dialogs) and trayProcs (trays) are resolved when the
// feature is first used.
var (
	dialogProcs = []*windows.LazyProc{
		procCoCreateInstance, procCoInitializeEx, procCoTaskMemAlloc, procCoTaskMemFree, procCoUninitialize,
		procSHCreateItemFromParsingName,
	}
	trayProcs = []*windows.LazyProc{procShellNotifyIconW, procShellNotifyIconGetRect}
	oleProcs  = []*windows.LazyProc{
		procOleInitialize, procOleUninitialize, procRegisterDragDrop, procRevokeDragDrop,
		procReleaseStgMedium, procCoTaskMemAlloc, procCoTaskMemFree,
	}
	launcherProcs   = []*windows.LazyProc{procCoInitializeEx, procCoUninitialize, procShellExecuteExW}
	shellFilesProcs = []*windows.LazyProc{
		procCoCreateInstance, procCoInitializeEx, procCoTaskMemAlloc, procCoTaskMemFree, procCoUninitialize,
		procSHCreateItemFromParsingName, procSHOpenFolderAndSelectItems, procSHParseDisplayName,
	}
	winrtShareProcs = []*windows.LazyProc{
		procCreateStreamOnHGlobal, procCreateRandomAccessStreamOverStream,
	}
)

func findProcs(procs []*windows.LazyProc) error {
	for _, p := range procs {
		if err := p.Find(); err != nil {
			return fmt.Errorf("win32: %w", err)
		}
	}
	return nil
}

// Window messages.
const (
	mwmoInputAvailable            = 0x0004
	wmNull                        = 0x0000
	wmDestroy                     = 0x0002
	wmMove                        = 0x0003
	wmSize                        = 0x0005
	wmSetFocus                    = 0x0007
	wmKillFocus                   = 0x0008
	wmPaint                       = 0x000f
	wmClose                       = 0x0010
	wmQueryEndSession             = 0x0011
	wmQuit                        = 0x0012
	wmEraseBkgnd                  = 0x0014
	wmEndSession                  = 0x0016
	wmSettingChange               = 0x001a
	wmSysColorChange              = 0x0015
	wmDisplayChange               = 0x007e
	wmWindowPosChanged            = 0x0047
	wmDeviceChange                = 0x0219
	dbtDevnodesChanged            = 0x0007
	wmThemeChanged                = 0x031a
	wmDwmColorizationColorChanged = 0x0320
	wmCancelMode                  = 0x001f
	wmSetCursor                   = 0x0020
	wmGetMinMaxInfo               = 0x0024
	wmGetObject                   = 0x003d
	wmContextMenu                 = 0x007b
	wmNCDestroy                   = 0x0082
	wmNCCalcSize                  = 0x0083
	wmNCHitTest                   = 0x0084
	wmNCActivate                  = 0x0086
	wmNCMouseMove                 = 0x00a0
	wmNCLButtonUp                 = 0x00a2
	wmNCRButtonDown               = 0x00a4
	wmNCRButtonUp                 = 0x00a5
	wmNCRButtonDblClk             = 0x00a6
	wmNCMButtonDown               = 0x00a7
	wmNCXButtonDown               = 0x00ab
	wmKeyDown                     = 0x0100
	wmKeyUp                       = 0x0101
	wmChar                        = 0x0102
	wmDeadChar                    = 0x0103
	wmSysKeyDown                  = 0x0104
	wmSysKeyUp                    = 0x0105
	wmSysChar                     = 0x0106
	wmSysDeadChar                 = 0x0107
	wmKeyLast                     = 0x0109 // WM_KEYLAST (WM_UNICHAR)
	wmIMEStartComposition         = 0x010d
	wmIMEEndComposition           = 0x010e
	wmIMEComposition              = 0x010f
	wmCommand                     = 0x0111
	wmSysCommand                  = 0x0112
	wmMenuChar                    = 0x0120
	wmMouseMove                   = 0x0200
	wmLButtonUp                   = 0x0202
	wmRButtonDown                 = 0x0204
	wmRButtonUp                   = 0x0205
	wmMButtonDown                 = 0x0207
	wmMButtonUp                   = 0x0208
	wmMouseWheel                  = 0x020a
	wmXButtonDown                 = 0x020b
	wmXButtonUp                   = 0x020c
	wmMouseHWheel                 = 0x020e
	wmEnterMenuLoop               = 0x0211
	wmExitMenuLoop                = 0x0212
	wmCaptureChanged              = 0x0215
	wmEnterSizeMove               = 0x0231
	wmExitSizeMove                = 0x0232
	wmDMPointerHitTest            = 0x0250
	wmIMEChar                     = 0x0286
	wmIMEKeyDown                  = 0x0290
	wmIMEKeyUp                    = 0x0291
	wmNCMouseLeave                = 0x02a2
	wmMouseLeave                  = 0x02a3
	wmIMESetContext               = 0x0281
	wmIMERequest                  = 0x0288
	wmDPIChanged                  = 0x02e0
	wmApp                         = 0x8000
	wmAmbiPost                    = wmApp + 1 // runs the Post queue (helper window)
	wmAmbiFrame                   = wmApp + 2 // a frame tick (helper window)
	wmAmbiDialog                  = wmApp + 3 // shows the requested file dialog (helper window)
	wmAmbiTray                    = wmApp + 4 // notifications of the tray icons (helper window)
	wmAmbiMenuDone                = wmApp + 5 // releases a menu after its WM_COMMAND (owner window)
	wmAmbiSystemMenu              = wmApp + 6 // shows an Overlay window's system menu
	wmAmbiAX                      = wmApp + 7 // flushes staged AccessKit updates when uiBusy == 0 (helper window)
	wmAmbiWebMenu                 = wmApp + 8 // opens a window menu bar requested by a WebView accelerator (owner window)
	kfExtended                    = 1 << 24   // lParam bit of keyboard messages
	kfRepeat                      = 1 << 30
	sizeRestored                  = 0
	sizeMinimized                 = 1
	sizeMaximized                 = 2
	mfSysMenu                     = 0x2000
	mncClose                      = 1
	scSize                        = 0xf000
	scMove                        = 0xf010
	scMinimize                    = 0xf020
	scMaximize                    = 0xf030
	scMouseMenu                   = 0xf090
	scKeyMenu                     = 0xf100
	scRestore                     = 0xf120
	htNowhere                     = 0
	htClient                      = 1
	htCaption                     = 2
	htMinButton                   = 8
	xbutton1                      = 1
	xbutton2                      = 2
	htMaxButton                   = 9
	htLeft                        = 10
	htRight                       = 11
	htTop                         = 12
	htTopLeft                     = 13
	htTopRight                    = 14
	htBottom                      = 15
	htClose                       = 20
	pmNoRemove                    = 0
	pmRemove                      = 1
	waitObject0                   = 0x00000000
	waitTimeout                   = 0x00000102
	waitFailed                    = 0xffffffff
	infiniteTimeout               = 0xffffffff
	mapvkVKToChar                 = 2
	smCXSizeFrame                 = 32
	smCYSizeFrame                 = 33
	smCXDoubleClk                 = 36
	smCYDoubleClk                 = 37
	smMenuDropAlignment           = 40
	smCXSmIcon                    = 49
	smCXDrag                      = 68
	smCYDrag                      = 69
	smCXPaddedBorder              = 92
	monitorDefaultToPrimary       = 1
	monitorNearest                = 2
	gaRoot                        = 2
	mdtEffectiveDPI               = 0
	cfUnicodeText                 = 13
	gmemMoveable                  = 0x0002
	gmemZeroInit                  = 0x0040
	ghnd                          = gmemMoveable | gmemZeroInit
	tmeLeave                      = 0x00000002
	tmeNonClient                  = 0x00000010
	tmeQuery                      = 0x40000000
	spiGetHighContrast            = 0x0042
	spiGetScreenReader            = 0x0046
	hcfHighContrastOn             = 0x00000001
	colorHighlight                = 13
	colorHighlightText            = 14
	colorBtnFace                  = 15
	colorBtnText                  = 18
	spiGetClientAreaAnimation     = 0x1042
	spiSetWorkArea                = 0x002f
	spiSetClientAreaAnimation     = 0x1043
	msgfltAllow                   = 1
)

// Window styles and ShowWindow/SetWindowPos arguments.
const (
	wsPopup          = 0x80000000
	wsExTopmost      = 0x00000008
	gwlStyle         = ^uintptr(15) // GWL_STYLE (-16)
	gwlExStyle       = ^uintptr(19) // GWL_EXSTYLE (-20)
	gwOwner          = 4
	waInactive       = 0
	flashwCaption    = 0x00000001
	hwndTop          = 0
	hwndTopmost      = ^uintptr(0) // HWND_TOPMOST (-1)
	cwUseDefault     = 0x80000000
	swpNoSize        = 0x0001
	swpNoMove        = 0x0002
	swpNoZOrder      = 0x0004
	swpNoActivate    = 0x0010
	swpFrameChanged  = 0x0020
	swpNoOwnerZOrder = 0x0200
)

// DWM and accessibility events.
const (
	dwmwaCloaked                = 14
	dwmwaUseImmersiveDarkMode   = 20
	dwmwaWindowCornerPreference = 33
	dwmwcpRound                 = 2
	eventObjectCloaked          = 0x8017
	eventObjectUncloaked        = 0x8018
	winEventOutOfContext        = 0
	objIDWindow                 = 0
	dpiAwarenessPerMonitorV2    = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
)

// Input method (IMM32) values.
const (
	gcsCompStr                 = 0x0008
	gcsCompAttr                = 0x0010
	gcsCompClause              = 0x0020
	gcsCursorPos               = 0x0080
	gcsResultStr               = 0x0800
	iscShowUICompositionWindow = 0x80000000
	niCompositionStr           = 0x0015
	cpsComplete                = 0x0001
	cpsCancel                  = 0x0004
	iaceDefault                = 0x0010
	cfsPoint                   = 0x0002
	cfsCandidatePos            = 0x0040
	cfsExclude                 = 0x0080
	imrQueryCharPosition       = 0x0006
	langChinese                = 0x04 // primary language of a LANGID
)

// Standard cursors (IDC_*).
const (
	idcArrow   = 32512
	idcIBeam   = 32513
	idcSizeWE  = 32644
	idcSizeNS  = 32645
	idcSizeAll = 32646
	idcHand    = 32649
)

// wndClassEx is WNDCLASSEXW.
type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	iconSmall  uintptr
}

// msg is MSG.
type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
	private uint32
}

// trackMouseEvent is TRACKMOUSEEVENT.
type trackMouseEvent struct {
	size      uint32
	flags     uint32
	hwnd      uintptr
	hoverTime uint32
}

// monitorInfo is MONITORINFO.
type monitorInfo struct {
	size    uint32
	monitor rect
	work    rect
	flags   uint32
}

// monitorInfoExW is MONITORINFOEXW.
type monitorInfoExW struct {
	size    uint32
	monitor rect
	work    rect
	flags   uint32
	device  [32]uint16
}

// guiThreadInfo is GUITHREADINFO.
type guiThreadInfo struct {
	size                                               uint32
	flags                                              uint32
	active, focus, capture, menuOwner, moveSize, caret uintptr
	caretRect                                          rect
}

// candidateForm is CANDIDATEFORM.
type candidateForm struct {
	index, style uint32
	current      point
	area         rect
}

// compositionForm is COMPOSITIONFORM.
type compositionForm struct {
	style   uint32
	current point
	area    rect
}

// imeCharPosition is IMECHARPOSITION.
type imeCharPosition struct {
	size, charPos uint32
	pt            point
	lineHeight    uint32
	document      rect
}

// flashWInfo is FLASHWINFO.
type flashWInfo struct {
	size    uint32
	hwnd    uintptr
	flags   uint32
	count   uint32
	timeout uint32
}

// addrPointer converts an address the system returned (a locked global
// memory block, a message's lParam) to a pointer.
func addrPointer(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

// call calls p and returns its first result. Pointers converted to
// uintptr in the arguments are moved to the heap, as for LazyProc.Call:
// the system may call Go code (window procedures) during the call, which
// can move the goroutine stack and leave a pointer into it dangling.
//
//go:uintptrescapes
func call(p *windows.LazyProc, args ...uintptr) uintptr {
	r, _, _ := p.Call(args...)
	return r
}

func defWindowProc(hwnd, m, wParam, lParam uintptr) uintptr {
	return call(procDefWindowProcW, hwnd, m, wParam, lParam)
}

func postMessage(hwnd, m, wParam, lParam uintptr) bool {
	return call(procPostMessageW, hwnd, m, wParam, lParam) != 0
}

func peekMessage(m *msg, hwnd uintptr, first, last uint32, remove uintptr) bool {
	return call(procPeekMessageW, uintptr(unsafe.Pointer(m)), hwnd, uintptr(first), uintptr(last), remove) != 0
}

func keyDown(vk uint32) bool {
	return int16(call(procGetKeyState, uintptr(vk))) < 0
}

func clientRect(hwnd uintptr) rect {
	var r rect
	call(procGetClientRect, hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func dpiForWindow(hwnd uintptr) uint32 {
	if d := uint32(call(procGetDpiForWindow, hwnd)); d != 0 {
		return d
	}
	return 96
}

func systemMetric(index int, dpi uint32) int32 {
	return int32(call(procGetSystemMetricsForDpi, uintptr(index), uintptr(dpi)))
}

// utf16Ptr converts s for the system, dropping NUL characters, which
// would end the string early.
func utf16Ptr(s string) *uint16 {
	u, err := windows.UTF16PtrFromString(s)
	if err != nil {
		u, _ = windows.UTF16PtrFromString(stripNUL(s))
	}
	return u
}

// notifyIconIdentifier is NOTIFYICONIDENTIFIER.
type notifyIconIdentifier struct {
	cbSize   uint32
	hWnd     uintptr
	uID      uint32
	guidItem windows.GUID
}

func monitorFromPoint(pt point, flags uintptr) uintptr {
	if unsafe.Sizeof(uintptr(0)) == 4 {
		return call(procMonitorFromPoint, uintptr(pt.x), uintptr(pt.y), flags)
	}
	return call(procMonitorFromPoint, uintptr(uint32(pt.x))|uintptr(uint32(pt.y))<<32, flags)
}

func setWindowCornerRound(hwnd uintptr) {
	if windows.RtlGetVersion().BuildNumber < windows11Build {
		return
	}
	v := uint32(dwmwcpRound)
	call(procDwmSetWindowAttribute, hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&v)), unsafe.Sizeof(v))
}

func setDarkTitleBar(hwnd uintptr, dark bool) {
	var v uint32
	if dark {
		v = 1
	}
	call(procDwmSetWindowAttribute, hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&v)), unsafe.Sizeof(v))
}

func cloaked(hwnd uintptr) bool {
	var v uint32
	r := call(procDwmGetWindowAttribute, hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&v)), unsafe.Sizeof(v))
	return r == 0 && v != 0
}
