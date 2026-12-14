package win32

import (
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// webViewOrigin returns the serialized origin of an HTTP(S) document.
// Invalid URLs and other schemes have the opaque origin "null".
func webViewOrigin(source string) string {
	u, err := url.Parse(source)
	if err != nil {
		return "null"
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname())
	if (scheme != "http" && scheme != "https") || host == "" {
		return "null"
	}
	if port := u.Port(); port != "" && !(scheme == "http" && port == "80") && !(scheme == "https" && port == "443") {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return "null"
		}
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

func webViewBounds(r platform.Rect, scale float32) rect {
	pixel := func(v float32) int32 { return int32(math.Round(float64(v) * float64(scale))) }
	return rect{pixel(r.X), pixel(r.Y), pixel(r.X + r.W), pixel(r.Y + r.H)}
}

func intersectWebRects(a, b platform.Rect) platform.Rect {
	left, top := max(a.X, b.X), max(a.Y, b.Y)
	right, bottom := min(a.X+a.W, b.X+b.W), min(a.Y+a.H, b.Y+b.H)
	if right <= left || bottom <= top {
		return platform.Rect{}
	}
	return platform.Rect{X: left, Y: top, W: right - left, H: bottom - top}
}

func webViewPlacement(area, clip platform.Rect, scale float32) (container, bounds rect) {
	container = webViewBounds(intersectWebRects(area, clip), scale)
	bounds = webViewBounds(area, scale).relativeTo(container)
	return
}

func (r rect) relativeTo(origin rect) rect {
	return rect{r.left - origin.left, r.top - origin.top, r.right - origin.left, r.bottom - origin.top}
}

func (r rect) empty() bool { return r.width() <= 0 || r.height() <= 0 }

// webNavigation retains a declarative navigation until it commits or
// fails. Renderer loss can interrupt this first load before there is any
// document for Reload to use.
type webNavigation struct {
	source, pending string
	id              uint64
	awaiting        []string // issued commands without a NavigationStarting ID yet
}

func (n *webNavigation) start(url string) {
	n.pending, n.id = url, 0
	n.awaiting = append(n.awaiting, webNavigationKey(url))
}

// WebView2 normalizes the origin and adds a slash to an empty HTTP path.
func webNavigationKey(raw string) string {
	if origin := webViewOrigin(raw); origin != "null" {
		u, _ := url.Parse(raw)
		return origin + u.RequestURI() + "#" + u.EscapedFragment()
	}
	return raw
}

func (n *webNavigation) started(id uint64, address string) {
	// Navigate can be called twice before either start arrives. Match the
	// oldest corresponding command, skipping starts coalesced by WebView2.
	if len(n.awaiting) == 0 {
		return
	}
	if i := slices.Index(n.awaiting, webNavigationKey(address)); i >= 0 {
		n.awaiting = n.awaiting[i+1:]
		if len(n.awaiting) == 0 {
			n.awaiting, n.id = nil, id
		}
	}
}

func (n *webNavigation) settled(id uint64) {
	if len(n.awaiting) == 0 && n.id == id {
		n.pending = ""
	}
}

func (n *webNavigation) resumeURL() string {
	if n.pending != "" {
		return n.pending
	}
	return n.source
}
