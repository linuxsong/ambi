//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"github.com/godbus/dbus/v5"
)

const xmlCacheInterface = `
  <interface name="org.a11y.atspi.Cache">
    <property name="version" type="u" access="read"/>
    <method name="GetItems"><arg direction="out" type="a((so)(so)(so)iiassusau)"/></method>
    <signal name="Ready"/>
    <signal name="AddAccessible"><arg name="nodeAdded" type="((so)(so)(so)iiassusau)"/></signal>
    <signal name="RemoveAccessible"><arg name="nodeRemoved" type="(so)"/></signal>
  </interface>`

// cacheItem encodes the AT-SPI2 org.a11y.atspi.Cache item wire tuple:
// ((so)(so)(so)iiassusau).
type cacheItem struct {
	Node        objectRef
	Application objectRef
	Parent      objectRef
	Index       int32
	ChildCount  int32
	Interfaces  []string
	Name        string
	Role        uint32
	Description string
	States      []uint32
}

func appCacheItem(busName string, rootChildCount int32) cacheItem {
	appRef := objectRef{Name: busName, Path: appRootPath}
	return cacheItem{
		Node:        appRef,
		Application: appRef,
		Parent:      nullRef,
		Index:       -1,
		ChildCount:  rootChildCount,
		Interfaces:  []string{accessibleIface, applicationIface},
		Name:        "",
		Role:        uint32(RoleApplication),
		Description: "",
		States:      []uint32{0, 0},
	}
}

func nodeCacheItem(busName string, snap *busSnapshot, ws *winSnapshot, node *pubNode) cacheItem {
	appRef := objectRef{Name: busName, Path: appRootPath}
	parentRef := appRef
	idx := node.indexInParent
	if node.parentID == 0 {
		idx = snap.rootIndex(ws.winEpoch)
	} else {
		parentRef = objectRef{Name: busName, Path: formatNodePath(ws.winEpoch, node.parentID)}
	}
	return cacheItem{
		Node:        objectRef{Name: busName, Path: formatNodePath(ws.winEpoch, node.id)},
		Application: appRef,
		Parent:      parentRef,
		Index:       idx,
		ChildCount:  int32(len(node.children)),
		Interfaces:  node.ifaces.names(),
		Name:        node.name,
		Role:        uint32(node.role),
		Description: node.description,
		States:      []uint32{node.states[0], node.states[1]},
	}
}

// buildCacheItems returns the Application root followed by every published
// window tree in parent-before-child preorder so libatspi resolves parents
// cleanly in a single pass.
func buildCacheItems(busName string, snap *busSnapshot) []cacheItem {
	if snap == nil {
		return []cacheItem{appCacheItem(busName, 0)}
	}
	total := 1
	for _, ep := range snap.rootEpochs {
		if ws := snap.windows[ep]; ws != nil && ws.rootID != 0 {
			total += len(ws.nodes)
		}
	}
	items := make([]cacheItem, 0, total)
	items = append(items, appCacheItem(busName, int32(len(snap.rootEpochs))))
	for _, ep := range snap.rootEpochs {
		ws := snap.windows[ep]
		if ws == nil || ws.rootID == 0 {
			continue
		}
		appendWindowCacheItems(&items, busName, snap, ws, ws.rootID)
	}
	return items
}

func appendWindowCacheItems(out *[]cacheItem, busName string, snap *busSnapshot, ws *winSnapshot, nodeID uint64) {
	node := ws.nodes[nodeID]
	if node == nil {
		return
	}
	*out = append(*out, nodeCacheItem(busName, snap, ws, node))
	for _, cid := range node.children {
		appendWindowCacheItems(out, busName, snap, ws, cid)
	}
}

func (r *connRouter) handleCache(method string, body []any) ([]any, error) {
	if method != "GetItems" {
		return nil, makeDBusError(errUnknownMethod, method)
	}
	if len(body) != 0 {
		return nil, makeDBusError(errInvalidArgs, "GetItems takes no arguments")
	}
	return []any{buildCacheItems(r.busNameString(), r.currentSnapshot())}, nil
}

func getCacheProperty(prop string) (dbus.Variant, error) {
	if prop == "version" {
		return dbus.MakeVariant(cacheIfaceVersion), nil
	}
	return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
}

func allCacheProperties() map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"version": dbus.MakeVariant(cacheIfaceVersion),
	}
}
