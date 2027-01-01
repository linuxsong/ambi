package webglyph

import (
	"math"
	"testing"
)

func validMonoRequest() Request {
	return Request{
		Style: Style{
			FontStack: []string{"system-ui", "sans-serif"},
			SizePx:    16,
			Weight:    400,
			Lang:      "zh-CN",
			DPR:       2,
		},
		Text:          "ab",
		ClusterStarts: []uint32{0, 1},
	}
}

func validMonoResult() Result {
	return Result{
		Pixels:          make([]byte, 4*5),
		Width:           4,
		Height:          5,
		BearingX:        1,
		BearingY:        4,
		Ascent:          12,
		Descent:         4,
		Advance:         12,
		ClusterPrefixes: []float32{0, 6, 12},
		Color:           false,
		Status:          StatusReady,
	}
}

func TestValidateResult(t *testing.T) {
	nan := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))

	cases := []struct {
		name string
		req  func(*Request)
		res  func(*Result)
		want bool
	}{
		{name: "valid_mono", want: true},
		{
			name: "valid_color_rgba",
			req: func(q *Request) {
				q.ColorMode = ColorModeColor
			},
			res: func(r *Result) {
				r.Color = true
				r.Pixels = make([]byte, 4*5*4)
			},
			want: true,
		},
		{
			name: "valid_zero_width_combining_prefix",
			res: func(r *Result) {
				r.ClusterPrefixes = []float32{0, 0, 12}
			},
			want: true,
		},
		{
			name: "valid_rtl_reading_order_prefixes",
			req: func(q *Request) {
				q.RightToLeft = true
			},
			res: func(r *Result) {
				r.ClusterPrefixes = []float32{0, 5.5, 12}
			},
			want: true,
		},
		{
			name: "valid_max_dimension",
			res: func(r *Result) {
				r.Width = MaxDimensionPx
				r.Height = 1
				r.Pixels = make([]byte, MaxDimensionPx)
			},
			want: true,
		},
		{
			name: "valid_zero_dpr",
			req: func(q *Request) {
				q.Style.DPR = 0
			},
			want: true,
		},
		{
			name: "valid_negative_zero_prefix_and_advance",
			res: func(r *Result) {
				negZero := float32(math.Copysign(0, -1))
				r.Advance = 0
				r.ClusterPrefixes = []float32{negZero, 0, negZero}
			},
			want: true,
		},
		{
			name: "reject_pending",
			res:  func(r *Result) { r.Status = StatusPending },
		},
		{
			name: "reject_no_ink",
			res:  func(r *Result) { r.Status = StatusNoInk },
		},
		{
			name: "reject_too_large_status",
			res:  func(r *Result) { r.Status = StatusTooLarge },
		},
		{
			name: "reject_rejected_status",
			res:  func(r *Result) { r.Status = StatusRejected },
		},
		{
			name: "reject_unknown_status_enum",
			res:  func(r *Result) { r.Status = Status(99) },
		},
		{
			name: "reject_empty_text",
			req:  func(q *Request) { q.Text = "" },
		},
		{
			name: "reject_zero_size",
			req:  func(q *Request) { q.Style.SizePx = 0 },
		},
		{
			name: "reject_nan_size",
			req:  func(q *Request) { q.Style.SizePx = nan },
		},
		{
			name: "reject_inf_size",
			req:  func(q *Request) { q.Style.SizePx = posInf },
		},
		{
			name: "reject_negative_dpr",
			req:  func(q *Request) { q.Style.DPR = -1 },
		},
		{
			name: "reject_unknown_color_mode",
			req:  func(q *Request) { q.ColorMode = ColorMode(2) },
		},
		{
			name: "reject_nan_dpr",
			req:  func(q *Request) { q.Style.DPR = nan },
		},
		{
			name: "reject_empty_cluster_starts",
			req:  func(q *Request) { q.ClusterStarts = nil },
		},
		{
			name: "reject_nonzero_first_cluster_start",
			req:  func(q *Request) { q.ClusterStarts = []uint32{1} },
		},
		{
			name: "reject_non_increasing_cluster_starts",
			req:  func(q *Request) { q.ClusterStarts = []uint32{0, 0} },
		},
		{
			name: "reject_out_of_range_cluster_start",
			req:  func(q *Request) { q.ClusterStarts = []uint32{0, 2} },
		},
		{
			name: "reject_zero_width",
			res:  func(r *Result) { r.Width = 0; r.Pixels = nil },
		},
		{
			name: "reject_negative_height",
			res:  func(r *Result) { r.Height = -1 },
		},
		{
			name: "reject_width_over_limit",
			res: func(r *Result) {
				r.Width = MaxDimensionPx + 1
				r.Height = 1
				r.Pixels = make([]byte, MaxDimensionPx+1)
			},
		},
		{
			name: "reject_height_over_limit",
			res: func(r *Result) {
				r.Width = 1
				r.Height = MaxDimensionPx + 1
				r.Pixels = make([]byte, MaxDimensionPx+1)
			},
		},
		{
			name: "reject_mono_pixel_length_mismatch",
			res:  func(r *Result) { r.Pixels = make([]byte, 4*5-1) },
		},
		{
			name: "reject_color_pixel_length_mismatch",
			req:  func(q *Request) { q.ColorMode = ColorModeColor },
			res: func(r *Result) {
				r.Color = true
				r.Pixels = make([]byte, 4*5)
			},
		},
		{
			name: "reject_mono_color_channel_mismatch",
			res: func(r *Result) {
				r.Color = true
				r.Pixels = make([]byte, 4*5*4)
			},
		},
		{
			name: "reject_color_mono_channel_mismatch",
			req:  func(q *Request) { q.ColorMode = ColorModeColor },
		},
		{
			name: "reject_nan_ascent",
			res:  func(r *Result) { r.Ascent = nan },
		},
		{
			name: "reject_inf_descent",
			res:  func(r *Result) { r.Descent = negInf },
		},
		{
			name: "reject_negative_ascent",
			res:  func(r *Result) { r.Ascent = -1 },
		},
		{
			name: "reject_negative_descent",
			res:  func(r *Result) { r.Descent = -1 },
		},
		{
			name: "reject_zero_font_metrics",
			res: func(r *Result) {
				r.Ascent = 0
				r.Descent = 0
			},
		},
		{
			name: "reject_ascent_over_max_coord",
			res:  func(r *Result) { r.Ascent = MaxCoordPx + 1 },
		},
		{
			name: "reject_descent_over_max_coord",
			res:  func(r *Result) { r.Descent = MaxCoordPx + 1 },
		},
		{
			name: "reject_nan_bearing_x",
			res:  func(r *Result) { r.BearingX = nan },
		},
		{
			name: "reject_inf_bearing_y",
			res:  func(r *Result) { r.BearingY = negInf },
		},
		{
			name: "reject_nan_advance",
			res:  func(r *Result) { r.Advance = nan },
		},
		{
			name: "reject_negative_advance",
			res: func(r *Result) {
				r.Advance = -1
				r.ClusterPrefixes = []float32{0, -1, -1}
			},
		},
		{
			name: "reject_prefix_length_mismatch",
			res:  func(r *Result) { r.ClusterPrefixes = []float32{0, 12} },
		},
		{
			name: "reject_prefix_nonzero_start",
			res:  func(r *Result) { r.ClusterPrefixes = []float32{1, 6, 12} },
		},
		{
			name: "reject_prefix_non_monotonic",
			res:  func(r *Result) { r.ClusterPrefixes = []float32{0, 8, 6} },
		},
		{
			name: "reject_prefix_nan",
			res:  func(r *Result) { r.ClusterPrefixes = []float32{0, nan, 12} },
		},
		{
			name: "valid_max_coord",
			res: func(r *Result) {
				r.BearingX = MaxCoordPx
				r.BearingY = -MaxCoordPx
				r.Advance = MaxCoordPx
				r.ClusterPrefixes = []float32{0, MaxCoordPx / 2, MaxCoordPx}
			},
			want: true,
		},
		{
			name: "valid_multibyte_utf8_cluster_starts",
			req: func(q *Request) {
				q.Text = "中a"
				q.ClusterStarts = []uint32{0, 3}
			},
			want: true,
		},
		{
			name: "reject_invalid_utf8_text",
			req: func(q *Request) {
				q.Text = "\xffa"
				q.ClusterStarts = []uint32{0, 1}
			},
		},
		{
			name: "reject_mid_rune_cluster_start",
			req: func(q *Request) {
				q.Text = "中a"
				q.ClusterStarts = []uint32{0, 1}
			},
		},
		{
			name: "reject_bearing_x_over_max_coord",
			res:  func(r *Result) { r.BearingX = MaxCoordPx + 1 },
		},
		{
			name: "reject_bearing_y_over_max_coord",
			res:  func(r *Result) { r.BearingY = -(MaxCoordPx + 1) },
		},
		{
			name: "reject_advance_over_max_coord",
			res: func(r *Result) {
				r.Advance = MaxCoordPx + 1
				r.ClusterPrefixes = []float32{0, 1, MaxCoordPx + 1}
			},
		},
		{
			name: "reject_advance_ne_last_prefix",
			res:  func(r *Result) { r.Advance = 13 },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validMonoRequest()
			res := validMonoResult()
			if tc.req != nil {
				tc.req(&req)
			}
			if tc.res != nil {
				tc.res(&res)
			}
			if got := ValidateResult(req, res); got != tc.want {
				t.Fatalf("ValidateResult() = %v, want %v (req=%+v res={W:%d H:%d Pix:%d Color:%v Status:%d Adv:%v Pref:%v})",
					got, tc.want, req, res.Width, res.Height, len(res.Pixels), res.Color, res.Status, res.Advance, res.ClusterPrefixes)
			}
		})
	}
}

func TestValidRequestAndProviderContract(t *testing.T) {
	req := validMonoRequest()
	if !ValidRequest(req) {
		t.Fatal("expected ValidRequest to accept valid request")
	}
	var p Provider = funcProvider(func(r Request) Result {
		return validMonoResult()
	})
	if !ValidateResult(req, p.Rasterize(req)) {
		t.Fatal("expected provider result to pass ValidateResult")
	}
}

type funcProvider func(Request) Result

func (f funcProvider) Rasterize(req Request) Result { return f(req) }
