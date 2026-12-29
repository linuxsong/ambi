//go:build !js || !wasm

package netimage

import (
	"net"
	"net/http"
	"net/url"
	"time"
)

const defaultTransportSupportsPublicHostPolicy = true

func newDefaultTransport(cfg normalizedOptions) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	if cfg.hostPolicy != HostPolicyAny {
		dialer.Control = controlPublicIPOnly
	}
	policy := cfg.hostPolicy
	tr := baseDefaultTransport()
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		return resolveEnvProxy(readEnvProxySnapshot(), req.URL, policy)
	}
	tr.DialContext = dialer.DialContext
	tr.ForceAttemptHTTP2 = true
	tr.MaxIdleConns = max(32, cfg.maxConcurrent*4)
	tr.MaxIdleConnsPerHost = max(6, cfg.maxConcurrentPerHost)
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = cfg.responseHeaderTimeout
	tr.IdleConnTimeout = 60 * time.Second
	tr.ExpectContinueTimeout = 1 * time.Second
	return tr
}

func baseDefaultTransport() *http.Transport {
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		return base.Clone()
	}
	return &http.Transport{}
}

func applyPlatformRequestHeaders(req *http.Request, userAgent string) {
	req.Header.Set("Accept", defaultAcceptHeader)
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
}
