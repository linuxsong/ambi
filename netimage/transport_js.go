//go:build js && wasm

package netimage

import "net/http"

const defaultTransportSupportsPublicHostPolicy = false

func newDefaultTransport(_ normalizedOptions) *http.Transport {
	return &http.Transport{}
}

func applyPlatformRequestHeaders(req *http.Request, _ string) {
	req.Header.Set("Accept", defaultAcceptHeader)
	req.Header.Set("js.fetch:mode", "cors")
	req.Header.Set("js.fetch:credentials", "omit")
}
