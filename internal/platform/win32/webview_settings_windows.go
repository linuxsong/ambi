//go:build windows

package win32

import "golang.org/x/sys/windows"

var (
	iidWebSettings3 = windows.GUID{Data1: 0xfdb5ab74, Data2: 0xaf33, Data3: 0x4854,
		Data4: [8]byte{0x84, 0xf0, 0x0a, 0x63, 0x1d, 0xeb, 0x5e, 0xba}}
	iidWebSettings4 = windows.GUID{Data1: 0xcb56846c, Data2: 0x4168, Data3: 0x4d53,
		Data4: [8]byte{0xb0, 0x4f, 0x03, 0xb6, 0xd6, 0x79, 0x6f, 0xf2}}
	iidWebSettings5 = windows.GUID{Data1: 0x183e7052, Data2: 0x1d03, Data3: 0x43a0,
		Data4: [8]byte{0xab, 0x99, 0x98, 0xe0, 0x43, 0xb6, 0x6b, 0x39}}
	iidWebSettings6 = windows.GUID{Data1: 0x11cb3acd, Data2: 0x9bc8, Data3: 0x43b8,
		Data4: [8]byte{0x83, 0xbf, 0xf4, 0x07, 0x53, 0x71, 0x4f, 0x87}}
)

type webSetting struct {
	slot int
	name string
}

func applyWebSettings(settings comObject) error {
	// Leave the context menu and ordinary editing keys enabled.
	if err := disableWebSettings(settings, []webSetting{
		{8, "AreDefaultScriptDialogsEnabled"},
		{10, "IsStatusBarEnabled"},
		{12, "AreDevToolsEnabled"},
		{16, "AreHostObjectsAllowed"},
		{18, "IsZoomControlEnabled"},
		{20, "IsBuiltInErrorPageEnabled"},
	}); err != nil {
		return err
	}
	for _, extended := range []struct {
		iid      *windows.GUID
		settings []webSetting
	}{
		{&iidWebSettings3, []webSetting{{24, "AreBrowserAcceleratorKeysEnabled"}}},
		{&iidWebSettings4, []webSetting{{26, "IsPasswordAutosaveEnabled"}, {28, "IsGeneralAutofillEnabled"}}},
		{&iidWebSettings5, []webSetting{{30, "IsPinchZoomEnabled"}}},
		{&iidWebSettings6, []webSetting{{32, "IsSwipeNavigationEnabled"}}},
	} {
		if version := settings.query(extended.iid); version != 0 {
			err := disableWebSettings(version, extended.settings)
			version.release()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func disableWebSettings(settings comObject, properties []webSetting) error {
	for _, property := range properties {
		if hr := settings.call(property.slot, 0); failed(hr) {
			return hresultError("put_"+property.name, hr)
		}
	}
	return nil
}
