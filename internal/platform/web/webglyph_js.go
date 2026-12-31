//go:build js && wasm

package web

import (
	"math"
	"sync/atomic"
	"syscall/js"

	"github.com/linuxsong/ambi/internal/webglyph"
)

type jsWebGlyphProvider struct {
	host  js.Value
	state *atomic.Uint32
}

func newJSWebGlyphProvider(host js.Value, state *atomic.Uint32) *jsWebGlyphProvider {
	return &jsWebGlyphProvider{host: host, state: state}
}

func (p *jsWebGlyphProvider) Rasterize(req webglyph.Request) (res webglyph.Result) {
	res.Status = webglyph.StatusRejected
	if p == nil || !webglyph.ValidRequest(req) {
		return res
	}
	if p.state != nil && p.state.Load() >= platClosing {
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
	statusValue, ok := jsWebGlyphStrictInt(raw.Get("status"), int(webglyph.StatusReady), int(webglyph.StatusRejected))
	if !ok {
		return webglyph.Result{Status: webglyph.StatusRejected}
	}
	status := webglyph.Status(statusValue)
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
	width, widthOK := jsWebGlyphStrictInt(raw.Get("width"), 0, webglyph.MaxDimensionPx)
	height, heightOK := jsWebGlyphStrictInt(raw.Get("height"), 0, webglyph.MaxDimensionPx)
	pixels := raw.Get("pixels")
	pixelLength, pixelsOK := 0, false
	if isHostObject(pixels) {
		pixelLength, pixelsOK = jsWebGlyphStrictInt(pixels.Get("byteLength"), 0, webglyph.MaxDimensionPx*webglyph.MaxDimensionPx*4)
	}
	bearingX, bearingXOK := jsWebGlyphNumber(raw, "bearingX", status == webglyph.StatusNoInk)
	bearingY, bearingYOK := jsWebGlyphNumber(raw, "bearingY", status == webglyph.StatusNoInk)
	ascent, ascentOK := jsWebGlyphNumber(raw, "ascent", false)
	descent, descentOK := jsWebGlyphNumber(raw, "descent", false)
	advance, advanceOK := jsWebGlyphNumber(raw, "advance", false)
	if !widthOK || !heightOK || !pixelsOK || !bearingXOK || !bearingYOK || !ascentOK || !descentOK || !advanceOK || raw.Get("color").Type() != js.TypeBoolean {
		return webglyph.Result{Status: webglyph.StatusRejected}
	}
	res := webglyph.Result{
		Width:           width,
		Height:          height,
		BearingX:        float32(bearingX),
		BearingY:        float32(bearingY),
		Ascent:          float32(ascent),
		Descent:         float32(descent),
		Advance:         float32(advance),
		ClusterPrefixes: decodeJSWebGlyphPrefixes(raw.Get("clusterPrefixes"), len(req.ClusterStarts)+1),
		Color:           raw.Get("color").Bool(),
		Status:          status,
	}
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
	if js.CopyBytesToGo(res.Pixels, pixels) != pixelLength || !webglyph.ValidateResult(req, res) {
		return webglyph.Result{Status: webglyph.StatusRejected}
	}
	return res
}

func jsWebGlyphStrictInt(value js.Value, minVal, maxVal int) (int, bool) {
	if value.Type() != js.TypeNumber {
		return 0, false
	}
	f := value.Float()
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f || f < float64(minVal) || f > float64(maxVal) {
		return 0, false
	}
	return int(f), true
}

func jsWebGlyphNumber(value js.Value, name string, optional bool) (float64, bool) {
	prop := value.Get(name)
	if prop.Type() == js.TypeUndefined || prop.Type() == js.TypeNull {
		return 0, optional
	}
	if prop.Type() != js.TypeNumber {
		return 0, false
	}
	return prop.Float(), true
}

func decodeJSWebGlyphPrefixes(raw js.Value, want int) []float32 {
	if raw.Type() != js.TypeObject || raw.IsNull() {
		return nil
	}
	length, ok := jsWebGlyphStrictInt(raw.Get("length"), want, want)
	if !ok || length != want {
		return nil
	}
	prefixes := make([]float32, want)
	for i := range prefixes {
		if raw.Index(i).Type() != js.TypeNumber {
			return nil
		}
		prefixes[i] = float32(raw.Index(i).Float())
	}
	return prefixes
}

func validJSWebGlyphNoInk(req webglyph.Request, res webglyph.Result) bool {
	if res.Color != (req.ColorMode == webglyph.ColorModeColor) {
		return false
	}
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
