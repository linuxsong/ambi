// Package netimage provides cross-platform asynchronous HTTP(S) image loading,
// bounded safe bitmap decoding, fair concurrency scheduling with 64 MiB
// decode-queue encoded-byte backpressure, and a causally ordered dual-key
// in-memory cache delivering isolated immutable *core.ImageData handles.
//
// # Lazy Default Loader and Lifecycle
//
// Package netimage defines no init() functions. Package-level helpers ([Load],
// [Resource], [ResourceURL]) delegate to [Default], which lazily initializes a
// process-wide [*Loader] once on first use. Applications and tests requiring
// isolated caches, custom transports, or explicit shutdown should construct an
// independent loader via [New] and call [Loader.Close] when done.
//
// After [Loader.Close] is called, all subsequent load requests and any
// in-flight operations that have not yet published their result normalize to
// [ErrClosed]. Closing a loader closes idle connections on its internally
// created default transport only; a caller-supplied [Options.Transport] is
// never closed or modified.
//
// # Immutable Handle Isolation
//
// Decoded bitmaps are transferred without copying pixels into immutable
// *core.ImageData snapshots via core.NewImageFromRGBA. Every public load or
// cache hit returns an independent shallow-copied *core.ImageData handle that
// shares the underlying immutable pixel buffer and GPU texture key/version
// without exposing internal cache pointers.
//
// # Cross-Platform HostPolicy and Redirect Matrix
//
//   - Default transport on desktop and mobile (!js || !wasm, Options.Transport == nil):
//     [HostPolicyAny] (the zero default) allows any HTTP(S) host and follows
//     HTTP_PROXY, HTTPS_PROXY, and NO_PROXY dynamically per request (with
//     localhost and loopback addresses bypassing proxies).
//     [HostPolicyPublicOnly] (and any unknown non-zero HostPolicy value,
//     normalized fail-closed) enforces per-hop lexical/ASCII/WHATWG numeric
//     IPv4 validation, fails closed with [ErrHostBlocked] when an applicable
//     environment proxy is configured, and enforces post-DNS public-routable IP
//     validation in net.Dialer.Control.
//     Redirects are executed explicitly hop-by-hop via RoundTrip (max 10 hops),
//     resolving relative Location values against the landed URL, blocking
//     https-to-http downgrades, stripping sensitive headers, and excluding
//     redirected responses from in-memory caches.
//
//   - Custom [Options.Transport] (all 6 first-tier platforms, including js/wasm):
//     Both [HostPolicyAny] and [HostPolicyPublicOnly] are accepted symmetrically.
//     The loader enforces per-hop lexical host validation and explicit
//     single-hop redirect guards on top of RoundTrip, while underlying proxy,
//     DNS, and SSRF enforcement belong to the caller's Transport.
//
//   - Default browser Fetch transport on js/wasm (Options.Transport == nil):
//     [HostPolicyAny] is supported out of the box using browser Fetch with
//     js.fetch:mode="cors" and js.fetch:credentials="omit", omitting User-Agent
//     and keeping browser default redirect:"follow" (js.fetch:redirect is never
//     set to "error" or "manual").
//     [HostPolicyPublicOnly] (and unknown non-zero HostPolicy values) fail fast
//     after URL canonicalization with an error wrapping core.ErrUnsupported
//     without issuing any network request, acquiring slots, or mutating caches.
//     Three browser Fetch boundaries are physically unobservable from Go on
//     js/wasm: (1) browser Fetch enforces its own 20-redirect ceiling before
//     returning, (2) intermediate plaintext redirects inside a plaintext http://
//     host page cannot be inspected before landing, and (3) an A->B->A redirect
//     loop returning the original URL does not expose Response.redirected
//     through Go's net/http Response.
//
// # Declarative Resource Integration
//
// Use [Loader.Resource] or [Loader.ResourceURL] (or package-level [Resource] /
// [ResourceURL]) to bind reactive image loading to a core.Scope without
// registering custom disposers:
//
//	res := netimage.ResourceURL(ic, func(rc core.ReadContext) (string, bool) {
//		u := avatarURL.Get(rc)
//		return u, u != ""
//	})
package netimage
