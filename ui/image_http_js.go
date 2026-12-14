//go:build js && wasm

package ui

import "net/http"

func newDefaultImageHTTPTransport(_, _ int) *http.Transport {
	// Keep DialContext nil on js/wasm so Go's Transport routes requests
	// through the browser Fetch API (net/http/roundtrip_js.go).
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		return base.Clone()
	}
	return &http.Transport{}
}

func configureImageHTTPRequest(req *http.Request, _ string) {
	req.Header.Set("Accept", defaultImageHTTPAccept)
	req.Header.Set("js.fetch:mode", "cors")
	req.Header.Set("js.fetch:credentials", "omit")
}
