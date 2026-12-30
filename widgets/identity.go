package widgets

import (
	"math"
	"slices"

	"github.com/linuxsong/ambi/core"
)

var hiddenSem = core.NewSemantics().Hidden(true).Build()

type elemIdentity struct {
	key       string
	hasKey    bool
	globalKey core.GlobalKey
	id        string
	scopeID   string
	ref       *core.Ref
	private   bool
}

type commonConfig struct {
	styles   []core.Style
	paint    core.PaintBindings
	hasPaint bool
	ident    elemIdentity
}

func (c *commonConfig) addStyles(styles []core.Style) {
	c.styles = append(c.styles, styles...)
}

func (c *commonConfig) setPaint(b core.PaintBindings) {
	c.paint = b
	c.hasPaint = true
}

func (c *commonConfig) setRef(r *core.Ref) {
	c.ident.ref = r
}

func (c *commonConfig) setPrivate() {
	c.ident.private = true
}

func (c *commonConfig) setID(id string) {
	c.ident.id = id
}

func (c *commonConfig) setScopeID(scope string) {
	c.ident.scopeID = scope
}

func (c *commonConfig) setKey(key string) {
	c.ident.key = key
	c.ident.hasKey = true
}

func (c *commonConfig) setGlobalKey(key core.GlobalKey) {
	c.ident.globalKey = key
}

func (c *commonConfig) freeze() commonConfig {
	return commonConfig{
		styles:   slices.Clone(c.styles),
		paint:    c.paint,
		hasPaint: c.hasPaint,
		ident:    c.ident,
	}
}

func applyShellIdentity(el core.Element, id elemIdentity) core.Element {
	if id.scopeID != "" {
		el = core.WithScopeID(id.scopeID, el)
	}
	if id.globalKey.Valid() {
		el = core.GlobalKeyed(id.globalKey, el)
	}
	if id.hasKey {
		el = core.Keyed(id.key, el)
	}
	return el
}

func applyRootIdentity(d *core.DivElement, id elemIdentity) *core.DivElement {
	if id.id != "" {
		d.ID(id.id)
	}
	if id.private {
		d.Private()
	}
	if id.ref != nil {
		d.Ref(id.ref)
	}
	return d
}

func applyRootVisual(d *core.DivElement, defStyle core.Style, cfg commonConfig) *core.DivElement {
	d.Style(defStyle)
	if len(cfg.styles) > 0 {
		d.Style(cfg.styles...)
	}
	if cfg.hasPaint {
		d.Paint(cfg.paint)
	}
	return applyRootIdentity(d, cfg.ident)
}

func hasActionCall(call core.ActionCall) bool {
	return call != nil && call.Name() != ""
}

func sanitizeFinite(v float32) float32 {
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v == 0 {
		return 0
	}
	return v
}
