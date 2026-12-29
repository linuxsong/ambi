package netimage

import (
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
)

type envProxySnapshot struct {
	httpProxy  string
	httpsProxy string
	noProxy    string
	cgi        bool
}

func readEnvProxySnapshot() envProxySnapshot {
	return envProxySnapshot{
		httpProxy:  getEnvAny("HTTP_PROXY", "http_proxy"),
		httpsProxy: getEnvAny("HTTPS_PROXY", "https_proxy"),
		noProxy:    getEnvAny("NO_PROXY", "no_proxy"),
		cgi:        os.Getenv("REQUEST_METHOD") != "",
	}
}

func getEnvAny(names ...string) string {
	for _, name := range names {
		if v := os.Getenv(name); v != "" {
			return v
		}
	}
	return ""
}

func resolveEnvProxy(snap envProxySnapshot, reqURL *url.URL, policy HostPolicy) (*url.URL, error) {
	if reqURL == nil {
		return nil, nil
	}
	scheme := strings.ToLower(reqURL.Scheme)
	rawProxy := selectSchemeProxy(snap, scheme)
	if rawProxy == "" {
		return nil, nil
	}
	proxyURL, ok := parseProxyURL(rawProxy)
	if scheme == "http" && ok && snap.cgi {
		return nil, errCGIHTTPProxy
	}
	if shouldBypassProxy(snap.noProxy, reqURL, scheme) {
		return nil, nil
	}
	if policy != HostPolicyAny {
		return nil, ErrHostBlocked
	}
	if !ok {
		return nil, nil
	}
	return proxyURL, nil
}

func selectSchemeProxy(snap envProxySnapshot, scheme string) string {
	switch scheme {
	case "https":
		return snap.httpsProxy
	case "http":
		return snap.httpProxy
	default:
		return ""
	}
}

func parseProxyURL(raw string) (*url.URL, bool) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err == nil && u.Scheme != "" && u.Host != "" {
		return u, true
	}
	if strings.Contains(raw, "://") {
		return nil, false
	}
	u2, err2 := url.Parse("http://" + raw)
	if err2 == nil && u2.Host != "" {
		return u2, true
	}
	return nil, false
}

func shouldBypassProxy(noProxy string, reqURL *url.URL, scheme string) bool {
	host := strings.ToLower(strings.TrimSuffix(reqURL.Hostname(), "."))
	if host == "" || host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	isIP := err == nil
	if isIP {
		addr = addr.Unmap()
		if addr.IsLoopback() {
			return true
		}
	}
	port := reqURL.Port()
	if port == "" {
		port = defaultSchemePort(scheme)
	}
	return matchesNoProxyList(noProxy, host, port, addr, isIP)
}

func defaultSchemePort(scheme string) string {
	switch scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func matchesNoProxyList(noProxy, host, port string, addr netip.Addr, isIP bool) bool {
	if noProxy == "" {
		return false
	}
	for raw := range strings.SplitSeq(noProxy, ",") {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if matchNoProxyEntry(entry, host, port, addr, isIP) {
			return true
		}
	}
	return false
}

func matchNoProxyEntry(entry, host, port string, addr netip.Addr, isIP bool) bool {
	if prefix, err := netip.ParsePrefix(entry); err == nil {
		if !isIP {
			return false
		}
		return prefixContainsUnmapped(prefix, addr)
	}
	phost, pport, ok := splitNoProxyHostPort(entry)
	if !ok {
		return false
	}
	if pip, err := netip.ParseAddr(phost); err == nil {
		return isIP && pip.Unmap() == addr && (pport == "" || pport == port)
	}
	if isIP {
		return false
	}
	return matchNoProxyDomain(phost, pport, host, port)
}

func prefixContainsUnmapped(prefix netip.Prefix, addr netip.Addr) bool {
	if prefix.Contains(addr) {
		return true
	}
	if prefix.Bits() >= 96 && prefix.Addr().Is4In6() {
		unmappedPrefix := netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		return unmappedPrefix.Contains(addr)
	}
	return false
}

func splitNoProxyHostPort(entry string) (phost, pport string, ok bool) {
	if h, p, err := net.SplitHostPort(entry); err == nil {
		if h == "" {
			return "", "", false
		}
		if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
			h = h[1 : len(h)-1]
		}
		if h == "" {
			return "", "", false
		}
		return h, p, true
	}
	phost = entry
	if strings.HasPrefix(phost, "[") && strings.HasSuffix(phost, "]") {
		phost = phost[1 : len(phost)-1]
	}
	if phost == "" {
		return "", "", false
	}
	return phost, "", true
}

func matchNoProxyDomain(phost, pport, host, port string) bool {
	if pport != "" && pport != port {
		return false
	}
	if strings.HasPrefix(phost, "*.") {
		phost = phost[1:]
	}
	phost = strings.TrimSuffix(phost, ".")
	if phost == "" || phost == "." {
		return false
	}
	if strings.HasPrefix(phost, ".") {
		return strings.HasSuffix(host, phost)
	}
	return host == phost || strings.HasSuffix(host, "."+phost)
}
