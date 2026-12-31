//go:build js && wasm

package web

import (
	"math"
	"syscall/js"

	"github.com/linuxsong/ambi/internal/webglyph"
)

type jsWebGlyphProvider struct {
	host js.Value
}

func newJSWebGlyphProvider(host js.Value) *jsWebGlyphProvider {
	return &jsWebGlyphProvider{host: host}
}

func (p *jsWebGlyphProvider) Rasterize(req webglyph.Request) (res webglyph.Result) {
	res.Status = webglyph.StatusRejected
	if p == nil || !webglyph.ValidRequest(req) {
		return res
	}
	defer func() {
		if recover() != nil {
			res = webglyph.Result{Status: webglyph.StatusRejected}
		}
	}()
	if !isHostObject(p.host) || p.host.Get("webGlyphRasterize").Type() != js.TypeFunction {
		return res
	}
	raw := p.host.Call("webGlyphRasterize", jsWebGlyphRequest(req))
	return decodeJSWebGlyphResult(req, raw)
}

func jsWebGlyphRequest(req webglyph.Request) js.Value {
	stack := make([]any, len(req.Style.FontStack))
	for i, family := range req.Style.FontStack {
		stack[i] = family
	}
	starts := make([]any, len(req.ClusterStarts))
	for i, start := range req.ClusterStarts {
		starts[i] = int(start)
	}
	return js.ValueOf(map[string]any{
		"style": map[string]any{
			"fontStack": stack,
			"sizePx":    float64(req.Style.SizePx),
			"weight":    int(req.Style.Weight),
			"italic":    req.Style.Italic,
			"lang":      req.Style.Lang,
			"dpr":       float64(req.Style.DPR),
		},
		"text":          req.Text,
		"clusterStarts": starts,
		"rightToLeft":   req.RightToLeft,
		"colorMode":     int(req.ColorMode),
	})
}

func decodeJSWebGlyphResult(req webglyph.Request, raw js.Value) webglyph.Result {
	if !isHostObject(raw) {
		return webglyph.Result{Status: webglyph.StatusRejected}
	}
	status := webglyph.Status(raw.Get("status").Int())
	switch status {
	case webglyph.StatusPending, webglyph.StatusTooLarge, webglyph.StatusRejected:
		return webglyph.Result{Status: status}
	case webglyph.StatusReady, webglyph.StatusNoInk:
		return decodeJSWebGlyphPayload(req, raw, status)
	default:
		return webglyph.Result{Status: webglyph.StatusRejected}
	}
}

func decodeJSWebGlyphPayload(req webglyph.Request, raw js.Value, status webglyph.Status) webglyph.Result {
	res := webglyph.Result{
		Width:           raw.Get("width").Int(),
		Height:          raw.Get("height").Int(),
		BearingX:        float32(jsWebGlyphOptionalNumber(raw, "bearingX")),
		BearingY:        float32(jsWebGlyphOptionalNumber(raw, "bearingY")),
		Ascent:          float32(raw.Get("ascent").Float()),
		Descent:         float32(raw.Get("descent").Float()),
		Advance:         float32(raw.Get("advance").Float()),
		ClusterPrefixes: decodeJSWebGlyphPrefixes(raw.Get("clusterPrefixes"), len(req.ClusterStarts)+1),
		Color:           raw.Get("color").Bool(),
		Status:          status,
	}
	if res.Width < 0 || res.Height < 0 || res.Width > webglyph.MaxDimensionPx || res.Height > webglyph.MaxDimensionPx {
		return webglyph.Result{Status: webglyph.StatusRejected}
	}
	pixelLength := raw.Get("pixels").Get("byteLength").Int()
	if status == webglyph.StatusNoInk {
		if res.Width != 0 || res.Height != 0 || pixelLength != 0 || !validJSWebGlyphNoInk(req, res) {
			return webglyph.Result{Status: webglyph.StatusRejected}
		}
		return res
	}
	if res.Width <= 0 || res.Height <= 0 {
		return webglyph.Result{Status: webglyph.StatusRejected}
	}
	bytesPerPixel := 1
	if res.Color {
		bytesPerPixel = 4
	}
	if pixelLength != res.Width*res.Height*bytesPerPixel {
		return webglyph.Result{Status: webglyph.StatusRejected}
	}
	res.Pixels = make([]byte, pixelLength)
	if js.CopyBytesToGo(res.Pixels, raw.Get("pixels")) != pixelLength || !webglyph.ValidateResult(req, res) {
		return webglyph.Result{Status: webglyph.StatusRejected}
	}
	return res
}

func jsWebGlyphOptionalNumber(value js.Value, name string) float64 {
	prop := value.Get(name)
	if prop.Type() == js.TypeUndefined || prop.Type() == js.TypeNull {
		return 0
	}
	return prop.Float()
}

func decodeJSWebGlyphPrefixes(raw js.Value, want int) []float32 {
	if raw.Type() != js.TypeObject || raw.Get("length").Int() != want {
		return nil
	}
	prefixes := make([]float32, want)
	for i := range prefixes {
		prefixes[i] = float32(raw.Index(i).Float())
	}
	return prefixes
}

func validJSWebGlyphNoInk(req webglyph.Request, res webglyph.Result) bool {
	if !isSafeJSWebGlyphCoord(res.BearingX) || !isSafeJSWebGlyphCoord(res.BearingY) || !isSafeJSWebGlyphCoord(res.Advance) || res.Advance < 0 {
		return false
	}
	if !isSafeJSWebGlyphCoord(res.Ascent) || !isSafeJSWebGlyphCoord(res.Descent) || res.Ascent < 0 || res.Descent < 0 {
		return false
	}
	if len(res.ClusterPrefixes) != len(req.ClusterStarts)+1 || res.ClusterPrefixes[0] != 0 {
		return false
	}
	for i := 1; i < len(res.ClusterPrefixes); i++ {
		if !isSafeJSWebGlyphCoord(res.ClusterPrefixes[i]) || res.ClusterPrefixes[i] < res.ClusterPrefixes[i-1] {
			return false
		}
	}
	return res.ClusterPrefixes[len(res.ClusterPrefixes)-1] == res.Advance
}

func isSafeJSWebGlyphCoord(value float32) bool {
	converted := float64(value)
	return !math.IsNaN(converted) && !math.IsInf(converted, 0) && math.Abs(converted) <= webglyph.MaxCoordPx
}
