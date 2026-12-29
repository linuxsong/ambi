package netimage

import "github.com/linuxsong/ambi/core"

// Resource binds a reactive Request source to scope and returns a declarative
// *core.Resource[*core.ImageData] powered by the default Loader.
func Resource(
	scope core.Scope,
	source func(rc core.ReadContext) (Request, bool),
) *core.Resource[*core.ImageData] {
	return Default().Resource(scope, source)
}

// ResourceURL binds a reactive URL source with optional LoadOptions to scope
// and returns a declarative *core.Resource[*core.ImageData] powered by the
// default Loader.
func ResourceURL(
	scope core.Scope,
	urlSource func(rc core.ReadContext) (string, bool),
	opts ...LoadOption,
) *core.Resource[*core.ImageData] {
	return Default().ResourceURL(scope, urlSource, opts...)
}

// Resource binds a reactive Request source to scope and returns a declarative
// *core.Resource[*core.ImageData]. No custom disposer is registered because
// delivered *core.ImageData handles are immutable snapshots sharing cached
// pixel buffers.
func (l *Loader) Resource(
	scope core.Scope,
	source func(rc core.ReadContext) (Request, bool),
) *core.Resource[*core.ImageData] {
	return core.NewResource(
		scope,
		source,
		func(ctx core.ResourceContext, req Request) (*core.ImageData, error) {
			return l.LoadRequest(ctx, req)
		},
	)
}

// ResourceURL binds a reactive URL source with optional LoadOptions to scope
// and returns a declarative *core.Resource[*core.ImageData]. It panics
// immediately if urlSource is nil.
func (l *Loader) ResourceURL(
	scope core.Scope,
	urlSource func(rc core.ReadContext) (string, bool),
	opts ...LoadOption,
) *core.Resource[*core.ImageData] {
	if urlSource == nil {
		panic("netimage: ResourceURL requires a non-nil source function")
	}
	var base Request
	for _, opt := range opts {
		if opt != nil {
			opt(&base)
		}
	}
	return l.Resource(scope, func(rc core.ReadContext) (Request, bool) {
		rawURL, ok := urlSource(rc)
		if !ok {
			return Request{}, false
		}
		req := base
		req.URL = rawURL
		return req, true
	})
}
