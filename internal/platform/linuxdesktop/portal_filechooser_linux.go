//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

const fileChooserInterface = "org.freedesktop.portal.FileChooser"

type dbusFilter struct {
	Label string
	Rules []PortalFilterRule
}

func makeDBusFilters(filters []PortalFileFilter) []dbusFilter {
	out := make([]dbusFilter, len(filters))
	for i, f := range filters {
		out[i] = dbusFilter{Label: f.Label, Rules: f.Rules}
	}
	return out
}

func portalOpenFiles(ctx context.Context, parentWindow string, opts platform.OpenOptions) (paths []string, handled bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	conn, err := openPortalSession(ctx)
	if err != nil {
		return nil, false, nil
	}
	defer conn.Close()

	if _, ok := portalInterfaceVersion(ctx, conn, fileChooserInterface); !ok {
		return nil, false, nil
	}

	options := map[string]dbus.Variant{
		"modal":     dbus.MakeVariant(true),
		"multiple":  dbus.MakeVariant(opts.Multiple),
		"directory": dbus.MakeVariant(opts.Directories),
	}
	if !opts.Directories {
		if filters := encodeFileChooserFilters(opts.AllowedSuffixes); len(filters) > 0 {
			options["filters"] = dbus.MakeVariant(makeDBusFilters(filters))
		}
	}

	parent := sanitizePortalParentWindow(parentWindow)
	code, results, err := callPortalRequest(ctx, conn, fileChooserInterface+".OpenFile", options, func(_ string, o map[string]dbus.Variant) []any {
		return []any{parent, opts.Title, o}
	})
	if err != nil {
		if isPortalUnavailable(err) {
			return nil, false, nil
		}
		return nil, true, err
	}
	if code != 0 {
		// Response 1 (user canceled) or 2 (ended): return nil paths, nil err.
		return nil, true, nil
	}
	var uris []string
	if v, ok := results["uris"]; ok {
		if list, ok := v.Value().([]string); ok {
			uris = list
		}
	}
	return decodeFileURIs(uris), true, nil
}

func portalSaveFile(ctx context.Context, parentWindow string, opts platform.SaveOptions) (path string, handled bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	conn, err := openPortalSession(ctx)
	if err != nil {
		return "", false, nil
	}
	defer conn.Close()

	if _, ok := portalInterfaceVersion(ctx, conn, fileChooserInterface); !ok {
		return "", false, nil
	}

	options := map[string]dbus.Variant{
		"modal": dbus.MakeVariant(true),
	}
	if opts.Name != "" {
		options["current_name"] = dbus.MakeVariant(opts.Name)
	}
	if dirBytes := encodePortalPath(opts.Directory); len(dirBytes) > 0 {
		options["current_folder"] = dbus.MakeVariant(dirBytes)
	}
	if filters := encodeFileChooserFilters(opts.AllowedSuffixes); len(filters) > 0 {
		options["filters"] = dbus.MakeVariant(makeDBusFilters(filters))
	}

	parent := sanitizePortalParentWindow(parentWindow)
	code, results, err := callPortalRequest(ctx, conn, fileChooserInterface+".SaveFile", options, func(_ string, o map[string]dbus.Variant) []any {
		return []any{parent, opts.Title, o}
	})
	if err != nil {
		if isPortalUnavailable(err) {
			return "", false, nil
		}
		return "", true, err
	}
	if code != 0 {
		return "", true, nil
	}
	var uris []string
	if v, ok := results["uris"]; ok {
		if list, ok := v.Value().([]string); ok {
			uris = list
		}
	}
	decoded := decodeFileURIs(uris)
	if len(decoded) > 0 {
		return decoded[0], true, nil
	}
	return "", true, nil
}
