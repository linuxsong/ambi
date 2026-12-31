//go:build js && wasm

package web

import (
	"slices"
	"syscall/js"
	"testing"

	"github.com/linuxsong/ambi/internal/webglyph"
)

func testJSWebGlyphRequest(mode webglyph.ColorMode) webglyph.Request {
	return webglyph.Request{
		Style: webglyph.Style{
			FontStack: []string{"serif", "Noto Sans"},
			SizePx:    18.5,
			Weight:    600,
			Italic:    true,
			Lang:      "zh-Hans",
			DPR:       2,
		},
		Text:          "中a",
		ClusterStarts: []uint32{0, 3},
		ColorMode:     mode,
	}
}

func testJSWebGlyphResult(status webglyph.Status, mode webglyph.ColorMode) webglyph.Result {
	res := webglyph.Result{
		Status:          status,
		Ascent:          14,
		Descent:         5,
		Advance:         20,
		ClusterPrefixes: []float32{0, 10, 20},
		Color:           mode == webglyph.ColorModeColor,
	}
	if status == webglyph.StatusReady {
		res.Width = 2
		res.Height = 1
		res.BearingX = -1
		res.BearingY = 12
		if res.Color {
			res.Pixels = []byte{1, 2, 3, 4, 5, 6, 7, 8}
		} else {
			res.Pixels = []byte{9, 10}
		}
	}
	return res
}

func jsValueFromWebGlyphResult(res webglyph.Result) js.Value {
	prefixes := make([]any, len(res.ClusterPrefixes))
	for i, prefix := range res.ClusterPrefixes {
		prefixes[i] = float64(prefix)
	}
	pixels := js.Global().Get("Uint8Array").New(len(res.Pixels))
	js.CopyBytesToJS(pixels, res.Pixels)
	raw := map[string]any{
		"status":          int(res.Status),
		"width":           res.Width,
		"height":          res.Height,
		"ascent":          float64(res.Ascent),
		"descent":         float64(res.Descent),
		"advance":         float64(res.Advance),
		"clusterPrefixes": prefixes,
		"color":           res.Color,
		"pixels":          pixels,
	}
	if res.Status == webglyph.StatusReady {
		raw["bearingX"] = float64(res.BearingX)
		raw["bearingY"] = float64(res.BearingY)
	}
	return js.ValueOf(raw)
}

func newTestJSWebGlyphHost(callback func(js.Value) any) (js.Value, js.Func) {
	fn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		return callback(args[0])
	})
	host := js.Global().Get("Object").New()
	host.Set("webGlyphRasterize", fn)
	return host, fn
}

func TestJSWebGlyphProviderRoundTripAndPixelOwnership(t *testing.T) {
	for _, mode := range []webglyph.ColorMode{webglyph.ColorModeMono, webglyph.ColorModeColor} {
		t.Run(map[webglyph.ColorMode]string{webglyph.ColorModeMono: "mono", webglyph.ColorModeColor: "color"}[mode], func(t *testing.T) {
			want := testJSWebGlyphResult(webglyph.StatusReady, mode)
			var retained js.Value
			host, fn := newTestJSWebGlyphHost(func(raw js.Value) any {
				style := raw.Get("style")
				if raw.Get("text").String() != "中a" || raw.Get("clusterStarts").Index(1).Int() != 3 || raw.Get("colorMode").Int() != int(mode) {
					t.Errorf("request conversion mismatch: %+v", raw)
				}
				if style.Get("sizePx").Float() != 18.5 || style.Get("weight").Int() != 600 || !style.Get("italic").Bool() || style.Get("lang").String() != "zh-Hans" || style.Get("dpr").Float() != 2 {
					t.Errorf("style conversion mismatch: %+v", style)
				}
				value := jsValueFromWebGlyphResult(want)
				retained = value.Get("pixels")
				return value
			})
			defer fn.Release()

			provider := newJSWebGlyphProvider(host, nil)
			got := provider.Rasterize(testJSWebGlyphRequest(mode))
			if got.Status != webglyph.StatusReady || !webglyph.ValidateResult(testJSWebGlyphRequest(mode), got) {
				t.Fatalf("Rasterize() = %+v", got)
			}
			if !slices.Equal(got.Pixels, want.Pixels) || !slices.Equal(got.ClusterPrefixes, want.ClusterPrefixes) || got.Ascent != 14 || got.Descent != 5 {
				t.Fatalf("round trip mismatch: got %+v want %+v", got, want)
			}
			retained.SetIndex(0, 255)
			if got.Pixels[0] == 255 {
				t.Fatal("Go pixel buffer aliases retained JS memory")
			}
			got.ClusterPrefixes[0] = 99
			again := provider.Rasterize(testJSWebGlyphRequest(mode))
			if again.ClusterPrefixes[0] != 0 {
				t.Fatal("provider retained or reused prefix storage")
			}
		})
	}
}

func TestJSWebGlyphProviderStatusesAndMalformedPayloads(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*webglyph.Result)
		want   webglyph.Status
	}{
		{name: "pending", mutate: func(res *webglyph.Result) { *res = webglyph.Result{Status: webglyph.StatusPending} }, want: webglyph.StatusPending},
		{name: "no_ink", mutate: func(res *webglyph.Result) { *res = testJSWebGlyphResult(webglyph.StatusNoInk, webglyph.ColorModeMono) }, want: webglyph.StatusNoInk},
		{name: "no_ink_bad_ascent", mutate: func(res *webglyph.Result) {
			*res = testJSWebGlyphResult(webglyph.StatusNoInk, webglyph.ColorModeMono)
			res.Ascent = -1
		}, want: webglyph.StatusRejected},
		{name: "no_ink_bad_prefix", mutate: func(res *webglyph.Result) {
			*res = testJSWebGlyphResult(webglyph.StatusNoInk, webglyph.ColorModeMono)
			res.ClusterPrefixes = []float32{0, 21, 20}
		}, want: webglyph.StatusRejected},
		{name: "no_ink_wrong_channel", mutate: func(res *webglyph.Result) {
			*res = testJSWebGlyphResult(webglyph.StatusNoInk, webglyph.ColorModeColor)
		}, want: webglyph.StatusRejected},
		{name: "too_large", mutate: func(res *webglyph.Result) { *res = webglyph.Result{Status: webglyph.StatusTooLarge} }, want: webglyph.StatusTooLarge},
		{name: "rejected", mutate: func(res *webglyph.Result) { *res = webglyph.Result{Status: webglyph.StatusRejected} }, want: webglyph.StatusRejected},
		{name: "unknown", mutate: func(res *webglyph.Result) { res.Status = webglyph.Status(99) }, want: webglyph.StatusRejected},
		{name: "oversized", mutate: func(res *webglyph.Result) { res.Width = webglyph.MaxDimensionPx + 1 }, want: webglyph.StatusRejected},
		{name: "zero_width", mutate: func(res *webglyph.Result) { res.Width = 0; res.Pixels = nil }, want: webglyph.StatusRejected},
		{name: "pixel_length", mutate: func(res *webglyph.Result) { res.Pixels = res.Pixels[:1] }, want: webglyph.StatusRejected},
		{name: "prefix_length", mutate: func(res *webglyph.Result) { res.ClusterPrefixes = []float32{0, 20} }, want: webglyph.StatusRejected},
		{name: "ascent", mutate: func(res *webglyph.Result) { res.Ascent = -1 }, want: webglyph.StatusRejected},
		{name: "channel", mutate: func(res *webglyph.Result) { res.Color = true }, want: webglyph.StatusRejected},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			host, fn := newTestJSWebGlyphHost(func(js.Value) any {
				res := testJSWebGlyphResult(webglyph.StatusReady, webglyph.ColorModeMono)
				tc.mutate(&res)
				return jsValueFromWebGlyphResult(res)
			})
			defer fn.Release()
			got := newJSWebGlyphProvider(host, nil).Rasterize(testJSWebGlyphRequest(webglyph.ColorModeMono))
			if got.Status != tc.want {
				t.Fatalf("status = %d, want %d (%+v)", got.Status, tc.want, got)
			}
		})
	}

	host, fn := newTestJSWebGlyphHost(func(js.Value) any { return nil })
	defer fn.Release()
	if got := newJSWebGlyphProvider(host, nil).Rasterize(testJSWebGlyphRequest(webglyph.ColorModeMono)); got.Status != webglyph.StatusRejected {
		t.Fatalf("non-object JS result = %+v", got)
	}
}

func TestJSWebGlyphProviderRejectsMalformedJSFields(t *testing.T) {
	tests := []struct {
		name   string
		mode   webglyph.ColorMode
		status webglyph.Status
		mutate func(js.Value)
	}{
		{name: "status_overflow", status: webglyph.StatusReady, mutate: func(raw js.Value) { raw.Set("status", 256) }},
		{name: "status_fraction", status: webglyph.StatusReady, mutate: func(raw js.Value) { raw.Set("status", 1.9) }},
		{name: "status_string", status: webglyph.StatusReady, mutate: func(raw js.Value) { raw.Set("status", "0") }},
		{name: "width_fraction", status: webglyph.StatusReady, mutate: func(raw js.Value) { raw.Set("width", 1.9) }},
		{name: "ready_missing_bearing_x", status: webglyph.StatusReady, mutate: func(raw js.Value) { raw.Set("bearingX", js.Undefined()) }},
		{name: "ready_string_bearing_x", status: webglyph.StatusReady, mutate: func(raw js.Value) { raw.Set("bearingX", "0") }},
		{name: "prefixes_missing", status: webglyph.StatusReady, mutate: func(raw js.Value) { raw.Set("clusterPrefixes", js.Undefined()) }},
		{name: "prefix_string", status: webglyph.StatusReady, mutate: func(raw js.Value) { raw.Get("clusterPrefixes").SetIndex(0, "0") }},
		{name: "mono_no_ink_color", mode: webglyph.ColorModeMono, status: webglyph.StatusNoInk, mutate: func(raw js.Value) { raw.Set("color", true) }},
		{name: "color_no_ink_mono", mode: webglyph.ColorModeColor, status: webglyph.StatusNoInk, mutate: func(raw js.Value) { raw.Set("color", false) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := testJSWebGlyphRequest(tc.mode)
			raw := jsValueFromWebGlyphResult(testJSWebGlyphResult(tc.status, tc.mode))
			tc.mutate(raw)
			if got := decodeJSWebGlyphResult(req, raw); got.Status != webglyph.StatusRejected {
				t.Fatalf("decodeJSWebGlyphResult() = %+v", got)
			}
		})
	}
}

func TestJSWebGlyphProviderRejectsExceptionsAndClosedHost(t *testing.T) {
	called := false
	host, fn := newTestJSWebGlyphHost(func(js.Value) any {
		called = true
		return jsValueFromWebGlyphResult(testJSWebGlyphResult(webglyph.StatusReady, webglyph.ColorModeMono))
	})
	defer fn.Release()
	provider := newJSWebGlyphProvider(host, nil)
	invalid := testJSWebGlyphRequest(webglyph.ColorModeMono)
	invalid.Text = ""
	if got := provider.Rasterize(invalid); got.Status != webglyph.StatusRejected || called {
		t.Fatalf("invalid request reached host: %+v", got)
	}

	throwing := js.Global().Get("Object").New()
	throwing.Set("webGlyphRasterize", js.Global().Get("Function").New("throw new Error('glyph failure')"))
	if got := newJSWebGlyphProvider(throwing, nil).Rasterize(testJSWebGlyphRequest(webglyph.ColorModeMono)); got.Status != webglyph.StatusRejected {
		t.Fatalf("JS exception status = %d", got.Status)
	}

	platform := newWithHost(host)
	first := platform.WebGlyphProvider()
	if first == nil || first != platform.WebGlyphProvider() || platform.LiveJSFuncs() != 0 {
		t.Fatal("Platform must expose one stable provider without resident callbacks")
	}
	if got := first.Rasterize(testJSWebGlyphRequest(webglyph.ColorModeMono)); got.Status != webglyph.StatusReady {
		t.Fatalf("stable provider before dispose = %+v", got)
	}
	called = false
	if err := platform.Run(nil); err == nil {
		t.Fatal("Run() without attach unexpectedly succeeded")
	}
	if platform.LiveJSFuncs() != 0 {
		t.Fatalf("LiveJSFuncs() = %d after teardown", platform.LiveJSFuncs())
	}
	if got := first.Rasterize(testJSWebGlyphRequest(webglyph.ColorModeMono)); got.Status != webglyph.StatusRejected || called {
		t.Fatalf("closed provider reached host: %+v, called=%v", got, called)
	}
}
