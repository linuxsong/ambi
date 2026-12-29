//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
)

const (
	appRootPath    = dbus.ObjectPath("/org/a11y/atspi/accessible/root")
	cachePath      = dbus.ObjectPath("/org/a11y/atspi/cache")
	accessibleBase = dbus.ObjectPath("/org/a11y/atspi/accessible")
	nullPath       = dbus.ObjectPath("/org/a11y/atspi/null")
	nodePathPrefix = "/org/a11y/atspi/accessible/e"

	socketIface       = "org.a11y.atspi.Socket"
	cacheIface        = "org.a11y.atspi.Cache"
	eventObjectIface  = "org.a11y.atspi.Event.Object"
	eventWindowIface  = "org.a11y.atspi.Event.Window"
	accessibleIface   = "org.a11y.atspi.Accessible"
	applicationIface  = "org.a11y.atspi.Application"
	componentIface    = "org.a11y.atspi.Component"
	actionIface       = "org.a11y.atspi.Action"
	valueIface        = "org.a11y.atspi.Value"
	tableIface        = "org.a11y.atspi.Table"
	tableCellIface    = "org.a11y.atspi.TableCell"
	selectionIface    = "org.a11y.atspi.Selection"
	textIface         = "org.a11y.atspi.Text"
	editableTextIface = "org.a11y.atspi.EditableText"
	propsIface        = "org.freedesktop.DBus.Properties"
	introspectIface   = "org.freedesktop.DBus.Introspectable"

	errUnknownObject    = "org.freedesktop.DBus.Error.UnknownObject"
	errUnknownInterface = "org.freedesktop.DBus.Error.UnknownInterface"
	errUnknownMethod    = "org.freedesktop.DBus.Error.UnknownMethod"
	errUnknownProperty  = "org.freedesktop.DBus.Error.UnknownProperty"
	errPropertyReadOnly = "org.freedesktop.DBus.Error.PropertyReadOnly"
	errInvalidArgs      = "org.freedesktop.DBus.Error.InvalidArgs"
	errAccessDenied     = "org.freedesktop.DBus.Error.AccessDenied"
	errTimeout          = "org.freedesktop.DBus.Error.Timeout"
	errFailed           = "org.freedesktop.DBus.Error.Failed"

	accessibleIfaceVersion      uint32 = 1
	cacheIfaceVersion           uint32 = 2
	componentIfaceVersion       uint32 = 1
	actionIfaceVersion          uint32 = 1
	valueIfaceVersion           uint32 = 1
	tableIfaceVersion           uint32 = 1
	tableCellIfaceVersion       uint32 = 1
	selectionIfaceVersion       uint32 = 1
	textIfaceVersion            uint32 = 1
	editableTextIfaceVersion    uint32 = 1
	applicationInterfaceVersion uint32 = 1
	atspiSpecVersion                   = "2.1"
	toolkitName                        = "ambi"
	toolkitVersion                     = "0.1"
)

// objectRef encodes the AT-SPI2 (so) object reference wire tuple.
type objectRef struct {
	Name string
	Path dbus.ObjectPath
}

var nullRef = objectRef{Name: "", Path: nullPath}

// relationEntry encodes one element of GetRelationSet()'s a(ua(so)).
type relationEntry struct {
	Relation uint32
	Targets  []objectRef
}

type parsedPathKind uint8

const (
	pathInvalid parsedPathKind = iota
	pathAppRoot
	pathCache
	pathAccessibleBase
	pathEpochDir
	pathWindowNode
)

type parsedPath struct {
	kind     parsedPathKind
	winEpoch uint64
	nodeID   uint64
}

func formatEpochDirPath(winEpoch uint64) dbus.ObjectPath {
	buf := make([]byte, 0, len(nodePathPrefix)+20)
	buf = append(buf, nodePathPrefix...)
	buf = strconv.AppendUint(buf, winEpoch, 10)
	return dbus.ObjectPath(buf)
}

func formatNodePath(winEpoch, nodeID uint64) dbus.ObjectPath {
	buf := make([]byte, 0, len(nodePathPrefix)+41)
	buf = append(buf, nodePathPrefix...)
	buf = strconv.AppendUint(buf, winEpoch, 10)
	buf = append(buf, '/')
	buf = strconv.AppendUint(buf, nodeID, 10)
	return dbus.ObjectPath(buf)
}

func parseCanonicalUint(s string) (uint64, bool) {
	if s == "" || s[0] == '0' {
		return 0, false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil || v == 0 {
		return 0, false
	}
	return v, true
}

func parseObjectPath(path dbus.ObjectPath) parsedPath {
	switch path {
	case appRootPath:
		return parsedPath{kind: pathAppRoot}
	case cachePath:
		return parsedPath{kind: pathCache}
	case accessibleBase:
		return parsedPath{kind: pathAccessibleBase}
	}
	raw := string(path)
	if !strings.HasPrefix(raw, nodePathPrefix) {
		return parsedPath{kind: pathInvalid}
	}
	rest := raw[len(nodePathPrefix):]
	epochStr, nodeStr, hasNode := strings.Cut(rest, "/")
	epoch, ok := parseCanonicalUint(epochStr)
	if !ok {
		return parsedPath{kind: pathInvalid}
	}
	if !hasNode {
		if formatEpochDirPath(epoch) != path {
			return parsedPath{kind: pathInvalid}
		}
		return parsedPath{kind: pathEpochDir, winEpoch: epoch}
	}
	nodeID, ok := parseCanonicalUint(nodeStr)
	if !ok || formatNodePath(epoch, nodeID) != path {
		return parsedPath{kind: pathInvalid}
	}
	return parsedPath{kind: pathWindowNode, winEpoch: epoch, nodeID: nodeID}
}

func sanitizeText(s string) string {
	if s == "" {
		return ""
	}
	hasNUL := strings.IndexByte(s, 0) >= 0
	if !hasNUL && utf8.ValidString(s) {
		return s
	}
	valid := strings.ToValidUTF8(s, "\uFFFD")
	if !hasNUL {
		return valid
	}
	return strings.ReplaceAll(valid, "\x00", "")
}

func validCoordType(coord uint32) bool {
	return coord <= uint32(CoordParent)
}
