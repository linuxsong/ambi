//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	documentsPortalName         = "org.freedesktop.portal.Documents"
	documentsPortalPath         = dbus.ObjectPath("/org/freedesktop/portal/documents")
	fileTransferInterface       = "org.freedesktop.portal.FileTransfer"
	fileTransferRetrieveTimeout = 5 * time.Second
)

// RetrievePortalTransferFiles exchanges a key read from
// application/vnd.portal.filetransfer via org.freedesktop.portal.FileTransfer.RetrieveFiles
// and returns local document portal paths. handled reports whether the portal
// handled the lookup (false means the portal is unavailable and callers may
// fall back to text/uri-list).
func (p *Services) RetrievePortalTransferFiles(ctx context.Context, key string) ([]string, bool, error) {
	return RetrievePortalTransferFiles(ctx, key)
}

// RetrievePortalTransferFiles calls org.freedesktop.portal.FileTransfer.RetrieveFiles
// on org.freedesktop.portal.Documents for key.
func RetrievePortalTransferFiles(ctx context.Context, key string) ([]string, bool, error) {
	cleanKey, err := ParsePortalFileTransferKey([]byte(key))
	if err != nil {
		return nil, true, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, true, platform.ErrCanceled
	}
	conn, err := openPortalSession(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, true, platform.ErrCanceled
		}
		return nil, false, nil
	}
	defer conn.Close()

	if _, ok := portalObjectVersion(ctx, conn, documentsPortalName, documentsPortalPath, fileTransferInterface); !ok {
		if ctx.Err() != nil {
			return nil, true, platform.ErrCanceled
		}
		return nil, false, nil
	}

	callCtx, cancel := context.WithTimeout(ctx, fileTransferRetrieveTimeout)
	defer cancel()
	var rawPaths []string
	err = conn.Object(documentsPortalName, documentsPortalPath).
		CallWithContext(callCtx, fileTransferInterface+".RetrieveFiles", 0, cleanKey, map[string]dbus.Variant{}).
		Store(&rawPaths)
	if err != nil {
		if ctx.Err() != nil {
			return nil, true, platform.ErrCanceled
		}
		if isPortalUnavailable(err) {
			return nil, false, nil
		}
		return nil, true, err
	}
	return NormalizePortalTransferredPaths(rawPaths), true, nil
}
