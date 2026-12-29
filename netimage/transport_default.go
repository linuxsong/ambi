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
	return &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			return resolveEnvProxy(readEnvProxySnapshot(), req.URL, policy)
		},
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          max(32, cfg.maxConcurrent*4),
		MaxIdleConnsPerHost:   max(6, cfg.maxConcurrentPerHost),
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: cfg.responseHeaderTimeout,
		IdleConnTimeout:       60 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

func applyPlatformRequestHeaders(req *http.Request, userAgent string) {
	req.Header.Set("Accept", defaultAcceptHeader)
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
}
