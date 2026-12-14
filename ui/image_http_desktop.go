//go:build !js || !wasm

package ui

import (
	"net"
	"net/http"
	"time"
)

func newDefaultImageHTTPTransport(maxConns, maxPerHost int) *http.Transport {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.Proxy = http.ProxyFromEnvironment
	base.DialContext = (&net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	base.TLSHandshakeTimeout = 10 * time.Second
	base.ResponseHeaderTimeout = 15 * time.Second
	base.IdleConnTimeout = 60 * time.Second
	base.ForceAttemptHTTP2 = true
	base.MaxIdleConns = max(32, maxConns*4)
	base.MaxIdleConnsPerHost = max(6, maxPerHost)
	return base
}

func configureImageHTTPRequest(req *http.Request, userAgent string) {
	req.Header.Set("Accept", defaultImageHTTPAccept)
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
}
