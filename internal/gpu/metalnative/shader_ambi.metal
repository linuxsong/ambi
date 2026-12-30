// language: metal2.3
#include <metal_stdlib>
#include <simd/simd.h>

using metal::uint;

struct Viewport {
    metal::float2 size;
    metal::float2 pad;
};
struct type_6 {
    metal::float2 inner[6];
};
struct QuadOut {
    metal::float4 pos;
    metal::float2 local;
    metal::float2 half_size;
    metal::float4 fill;
    metal::float4 border;
    metal::float4 radii;
    metal::float4 params;
    metal::float4 edges;
};
struct GlyphOut {
    metal::float4 pos;
    metal::float2 uv;
    char _pad2[8];
    metal::float4 color;
    float clip_idx;
    char _pad4[12];
};
struct GradMaskOut {
    metal::float4 pos;
    metal::float2 uv;
    metal::float2 local;
    metal::float4 grad;
    metal::float4 c0_;
    metal::float4 c1_;
    float clip_idx;
    char _pad7[12];
};
struct ShadowOut {
    metal::float4 pos;
    metal::float4 rect;
    metal::float4 color;
    metal::float4 radii;
    metal::float4 params;
};
struct ImageOut {
    metal::float4 pos;
    metal::float4 rect;
    metal::float4 radii;
    metal::float4 params;
    metal::float4 src_uv;
    metal::float4 clamp_uv;
    metal::float4 inv;
};
struct LayerOut {
    metal::float4 pos;
    metal::float4 rect;
    metal::float4 src;
    metal::float4 inv;
    metal::float4 params;
    metal::float3 inv0_;
    metal::float3 inv1_;
    metal::float3 inv2_;
};
constant int MAX_CLIP_MASK_DEPTH = 32;
constant float NEAR_PLANE = 0.001;

metal::float2 corner(
    uint i_1
) {
    type_6 c = type_6 {{metal::float2(0.0, 0.0), metal::float2(1.0, 0.0), metal::float2(0.0, 1.0), metal::float2(0.0, 1.0), metal::float2(1.0, 0.0), metal::float2(1.0, 1.0)}};
    metal::float2 _e22 = c.inner[i_1];
    return _e22;
}

metal::float4 to_clip(
    metal::float2 p,
    constant Viewport& viewport
) {
    float _e5 = viewport.size.x;
    float _e15 = viewport.size.y;
    return metal::float4(((p.x / _e5) * 2.0) - 1.0, 1.0 - ((p.y / _e15) * 2.0), 0.0, 1.0);
}

float sd_round_rect4_(
    metal::float2 pt,
    metal::float2 size_1,
    metal::float4 radii_in
) {
    float d = {};
    metal::float4 r = metal::clamp(radii_in, metal::float4(0.0), metal::float4(metal::max(metal::min(size_1.x, size_1.y), 0.0)));
    metal::float2 s_1 = metal::max(-(pt), pt - size_1);
    d = metal::length(metal::max(s_1, metal::float2(0.0))) + metal::min(metal::max(s_1.x, s_1.y), 0.0);
    metal::float2 q_tl = metal::float2(r.x) - pt;
    bool hit_tl = metal::all(metal::float3(r.x, q_tl.x, q_tl.y) > metal::float3(0.0));
    float _e37 = d;
    float _e38 = d;
    d = hit_tl ? metal::max(_e38, metal::length(q_tl) - r.x) : _e37;
    metal::float2 q_tr = metal::float2(pt.x - (size_1.x - r.y), r.y - pt.y);
    bool hit_tr = metal::all(metal::float3(r.y, q_tr.x, q_tr.y) > metal::float3(0.0));
    float _e61 = d;
    float _e62 = d;
    d = hit_tr ? metal::max(_e62, metal::length(q_tr) - r.y) : _e61;
    metal::float2 q_br = pt - (size_1 - metal::float2(r.z));
    bool hit_br = metal::all(metal::float3(r.z, q_br.x, q_br.y) > metal::float3(0.0));
    float _e80 = d;
    float _e81 = d;
    d = hit_br ? metal::max(_e81, metal::length(q_br) - r.z) : _e80;
    metal::float2 q_bl = metal::float2(r.w - pt.x, pt.y - (size_1.y - r.w));
    bool hit_bl = metal::all(metal::float3(r.w, q_bl.x, q_bl.y) > metal::float3(0.0));
    float _e104 = d;
    float _e105 = d;
    d = hit_bl ? metal::max(_e105, metal::length(q_bl) - r.w) : _e104;
    float _e111 = d;
    return _e111;
}

float ellipse_corner_dist(
    metal::float2 toward,
    metal::float2 er,
    float dist
) {
    bool valid = metal::all(metal::float4(er.x, er.y, toward.x, toward.y) > metal::float4(0.00001, 0.00001, 0.0, 0.0));
    metal::float2 safe_er = valid ? er : metal::float2(1.0);
    metal::float2 safe_toward = valid ? toward : metal::float2(1.0);
    metal::float2 q = safe_toward / safe_er;
    float d_1 = metal::length(q);
    float grad_1 = metal::length(q / safe_er);
    bool take = valid ? (grad_1 > 0.0) : false;
    float safe_grad = take ? grad_1 : 1.0;
    float candidate = metal::max(dist, ((d_1 - 1.0) * d_1) / safe_grad);
    return take ? candidate : dist;
}

float inner_sdf_local(
    metal::float2 pt_1,
    metal::float2 size_2,
    metal::float4 radii_in_1,
    metal::float4 edges_1
) {
    float distance = {};
    metal::float2 start = edges_1.wx;
    metal::float2 end = size_2 - edges_1.yz;
    bool empty = metal::any(end <= start);
    metal::float4 r_1 = metal::clamp(radii_in_1, metal::float4(0.0), metal::float4(metal::max(metal::min(size_2.x, size_2.y), 0.0)));
    metal::float2 straight = metal::max(start - pt_1, pt_1 - end);
    distance = metal::max(straight.x, straight.y);
    metal::float2 er_tl = metal::float2(r_1.x) - edges_1.wx;
    float _e31 = distance;
    float _e32 = ellipse_corner_dist((start - pt_1) + er_tl, er_tl, _e31);
    distance = _e32;
    metal::float2 er_tr = metal::float2(r_1.y) - edges_1.yx;
    float _e45 = distance;
    float _e46 = ellipse_corner_dist(metal::float2(pt_1.x - end.x, start.y - pt_1.y) + er_tr, er_tr, _e45);
    distance = _e46;
    metal::float2 er_br = metal::float2(r_1.z) - edges_1.yz;
    float _e53 = distance;
    float _e54 = ellipse_corner_dist((pt_1 - end) + er_br, er_br, _e53);
    distance = _e54;
    metal::float2 er_bl = metal::float2(r_1.w) - edges_1.wz;
    float _e67 = distance;
    float _e68 = ellipse_corner_dist(metal::float2(start.x - pt_1.x, pt_1.y - end.y) + er_bl, er_bl, _e67);
    distance = _e68;
    float _e69 = distance;
    return empty ? 1000000000.0 : _e69;
}

float inner_sdf(
    metal::float2 p_1,
    metal::float4 rect_6,
    metal::float4 radii_in_2,
    metal::float4 edges_2
) {
    float _e7 = inner_sdf_local(p_1 - rect_6.xy, rect_6.zw, radii_in_2, edges_2);
    return _e7;
}

float inner_mask(
    metal::float2 p_2,
    metal::float4 rect_7,
    metal::float4 radii_in_3,
    metal::float4 edges_3
) {
    float _e4 = inner_sdf(p_2, rect_7, radii_in_3, edges_3);
    return metal::clamp(0.5 - _e4, 0.0, 1.0);
}

metal::float4 clip_mask_sample(
    metal::float2 p_3,
    metal::float4 clip,
    metal::float4 radii_3,
    metal::float4 insets
) {
    if (metal::all(radii_3 <= metal::float4(0.0))) {
        return metal::float4(1.0);
    }
    metal::float2 o0_ = metal::float2(-0.375, -0.125);
    metal::float2 o1_ = metal::float2(0.125, -0.375);
    metal::float2 o2_ = metal::float2(0.375, 0.125);
    metal::float2 o3_ = metal::float2(-0.125, 0.375);
    if (metal::any(insets > metal::float4(0.0))) {
        metal::float2 pt_2 = p_3 - clip.xy;
        metal::float2 start_1 = insets.wx;
        metal::float2 end_1 = clip.zw - insets.yz;
        if (metal::any(end_1 <= start_1)) {
            return metal::float4(0.0);
        }
        metal::float2 straight_1 = metal::max(start_1 - pt_2, pt_2 - end_1);
        if (metal::max(straight_1.x, straight_1.y) >= 0.55) {
            return metal::float4(0.0);
        }
        float _e48 = inner_sdf_local(pt_2 + o0_, clip.zw, radii_3, insets);
        float _e51 = inner_sdf_local(pt_2 + o1_, clip.zw, radii_3, insets);
        float _e54 = inner_sdf_local(pt_2 + o2_, clip.zw, radii_3, insets);
        float _e57 = inner_sdf_local(pt_2 + o3_, clip.zw, radii_3, insets);
        metal::float4 dists = metal::float4(_e48, _e51, _e54, _e57);
        return metal::clamp(metal::float4(0.5) - (4.0 * dists), metal::float4(0.0), metal::float4(1.0));
    }
    metal::float2 pt_3 = p_3 - clip.xy;
    float _e72 = sd_round_rect4_(pt_3, clip.zw, radii_3);
    if (_e72 <= -0.55) {
        return metal::float4(1.0);
    }
    if (_e72 >= 0.55) {
        return metal::float4(0.0);
    }
    float _e83 = sd_round_rect4_(pt_3 + o0_, clip.zw, radii_3);
    float _e86 = sd_round_rect4_(pt_3 + o1_, clip.zw, radii_3);
    float _e89 = sd_round_rect4_(pt_3 + o2_, clip.zw, radii_3);
    float _e92 = sd_round_rect4_(pt_3 + o3_, clip.zw, radii_3);
    metal::float4 dists_1 = metal::float4(_e83, _e86, _e89, _e92);
    return metal::clamp(metal::float4(0.5) - (4.0 * dists_1), metal::float4(0.0), metal::float4(1.0));
}

int naga_f2i32(float value) {
    return static_cast<int>(metal::clamp(value, -2147483600.0, 2147483500.0));
}

int naga_div(int lhs, int rhs) {
    return lhs / metal::select(rhs, 1, (lhs == (-2147483647 - 1) & rhs == -1) | (rhs == 0));
}

int naga_mod(int lhs, int rhs) {
    int divisor = metal::select(rhs, 1, (lhs == (-2147483647 - 1) & rhs == -1) | (rhs == 0));
    return lhs - (lhs / divisor) * divisor;
}

float clip_mask_chain(
    metal::float2 p_4,
    float head_idx,
    metal::texture2d<float, metal::access::sample> mask_tex
) {
    metal::float4 acc = metal::float4(1.0);
    int idx = {};
    int step = 0;
    if (head_idx < -0.5) {
        return 1.0;
    }
    idx = naga_f2i32(head_idx + 0.5);
    uint2 loop_bound = uint2(4294967295u);
    bool loop_init = true;
    while(true) {
        if (metal::all(loop_bound == uint2(0u))) { break; }
        loop_bound -= uint2(loop_bound.y == 0u, 1u);
        if (!loop_init) {
            int _e63 = step;
            step = as_type<int>(as_type<uint>(_e63) + as_type<uint>(1));
        }
        loop_init = false;
        int _e14 = step;
        if (_e14 < MAX_CLIP_MASK_DEPTH) {
        } else {
            break;
        }
        {
            int _e17 = idx;
            int row = naga_div(_e17, 64);
            int _e20 = idx;
            int base_x = as_type<int>(as_type<uint>(naga_mod(_e20, 64)) * as_type<uint>(4));
            metal::float4 rect_8 = mask_tex.read(metal::uint2(metal::int2(base_x, row)), 0);
            metal::float4 radii_5 = mask_tex.read(metal::uint2(metal::int2(as_type<int>(as_type<uint>(base_x) + as_type<uint>(1)), row)), 0);
            metal::float4 insets_1 = mask_tex.read(metal::uint2(metal::int2(as_type<int>(as_type<uint>(base_x) + as_type<uint>(2)), row)), 0);
            metal::float4 mask_meta = mask_tex.read(metal::uint2(metal::int2(as_type<int>(as_type<uint>(base_x) + as_type<uint>(3)), row)), 0);
            metal::float4 _e47 = acc;
            metal::float4 _e48 = clip_mask_sample(p_4, rect_8, radii_5, insets_1);
            acc = metal::min(_e47, _e48);
            metal::float4 _e50 = acc;
            if (metal::all(_e50 <= metal::float4(0.0))) {
                return 0.0;
            }
            if (mask_meta.x < -0.5) {
                break;
            }
            idx = naga_f2i32(mask_meta.x + 0.5);
        }
    }
    metal::float4 _e66 = acc;
    return metal::dot(_e66, metal::float4(0.25));
}

float gaussian(
    float x,
    float sigma
) {
    return metal::exp(-((x * x)) / ((2.0 * sigma) * sigma)) / (2.5066283 * sigma);
}

metal::float2 erf2_(
    metal::float2 v
) {
    metal::float2 s_2 = metal::sign(v);
    metal::float2 a_2 = metal::min(metal::abs(v), metal::float2(8.0));
    metal::float2 r1_ = metal::float2(1.0) + ((metal::float2(0.278393) + ((metal::float2(0.230389) + ((metal::float2(0.000972) + (0.078108 * a_2)) * a_2)) * a_2)) * a_2);
    metal::float2 r2_ = r1_ * r1_;
    return s_2 - (s_2 / (r2_ * r2_));
}

float shadow_edge_inset(
    float dy_top,
    float dy_bot,
    float r_top,
    float r_bot
) {
    if (dy_top < r_top) {
        float d_2 = r_top - dy_top;
        return r_top - metal::sqrt(metal::max(0.0, (r_top * r_top) - (d_2 * d_2)));
    }
    if (dy_bot < r_bot) {
        float d_3 = r_bot - dy_bot;
        return r_bot - metal::sqrt(metal::max(0.0, (r_bot * r_bot) - (d_3 * d_3)));
    }
    return 0.0;
}

float shadow_x(
    float x_1,
    float row_y,
    float sigma_1,
    metal::float4 radii_4,
    metal::float2 half_
) {
    float dy_top_1 = row_y + half_.y;
    float dy_bot_1 = half_.y - row_y;
    float _e13 = shadow_edge_inset(dy_top_1, dy_bot_1, radii_4.x, radii_4.w);
    float left = -(half_.x) + _e13;
    float _e18 = shadow_edge_inset(dy_top_1, dy_bot_1, radii_4.y, radii_4.z);
    float right = half_.x - _e18;
    if (right <= left) {
        return 0.0;
    }
    metal::float2 _e28 = erf2_(metal::float2(x_1 - right, x_1 - left) * (0.70710677 / sigma_1));
    metal::float2 integral = metal::float2(0.5) + (0.5 * _e28);
    return integral.y - integral.x;
}

metal::float2 mul2_(
    metal::float4 m_1,
    metal::float2 v_1
) {
    return metal::float2((m_1.x * v_1.x) + (m_1.y * v_1.y), (m_1.z * v_1.x) + (m_1.w * v_1.y));
}

float seg_dist(
    metal::float2 p_5,
    metal::float2 a_1,
    metal::float2 b
) {
    metal::float2 ab = b - a_1;
    float denom = metal::dot(ab, ab);
    if (denom <= 0.0) {
        return metal::length(p_5 - a_1);
    }
    float t = metal::clamp(metal::dot(p_5 - a_1, ab) / denom, 0.0, 1.0);
    return metal::length(p_5 - (a_1 + (ab * t)));
}

float srgb_to_linear_ch(
    float c_1
) {
    float x_2 = metal::max(c_1, 0.0);
    if (x_2 <= 0.04045) {
        return x_2 / 12.92;
    }
    return metal::pow((x_2 + 0.055) / 1.055, 2.4);
}

float linear_to_srgb_ch(
    float c_2
) {
    float x_3 = metal::clamp(c_2, 0.0, 1.0);
    if (x_3 <= 0.0031308) {
        return x_3 * 12.92;
    }
    return (1.055 * metal::pow(x_3, 0.41666666)) - 0.055;
}

metal::float4 apply_image_color_xform(
    metal::float4 texel_2,
    uint color_xform
) {
    metal::float3 mapped = {};
    if (color_xform == 0u) {
        return texel_2;
    }
    if (!((texel_2.w > 0.0))) {
        return metal::float4(0.0);
    }
    metal::float3 straight_2 = texel_2.xyz / metal::float3(texel_2.w);
    float _e15 = srgb_to_linear_ch(straight_2.x);
    float _e17 = srgb_to_linear_ch(straight_2.y);
    float _e19 = srgb_to_linear_ch(straight_2.z);
    metal::float3 lin = metal::float3(_e15, _e17, _e19);
    mapped = lin;
    if (color_xform == 1u) {
        mapped = metal::float3((0.82246196 * lin.x) + (0.17753804 * lin.y), (0.0331942 * lin.x) + (0.9668058 * lin.y), ((0.01708263 * lin.x) + (0.07239744 * lin.y)) + (0.91051996 * lin.z));
    } else {
        if (color_xform == 2u) {
            mapped = metal::float3((1.2249402 * lin.x) - (0.22494018 * lin.y), (-0.04205695 * lin.x) + (1.0420569 * lin.y), ((-0.01963755 * lin.x) - (0.07863605 * lin.y)) + (1.0982736 * lin.z));
        } else {
            return texel_2;
        }
    }
    float _e79 = mapped.x;
    float _e80 = linear_to_srgb_ch(_e79);
    float _e82 = mapped.y;
    float _e83 = linear_to_srgb_ch(_e82);
    float _e85 = mapped.z;
    float _e86 = linear_to_srgb_ch(_e85);
    metal::float3 out_rgb = metal::float3(_e80, _e83, _e86);
    return metal::float4(out_rgb * texel_2.w, texel_2.w);
}

struct vs_quadInput {
    metal::float4 rect [[attribute(0)]];
    metal::float4 fill [[attribute(1)]];
    metal::float4 border [[attribute(2)]];
    metal::float4 radii [[attribute(3)]];
    metal::float4 params [[attribute(4)]];
    metal::float4 edges [[attribute(5)]];
};
struct vs_quadOutput {
    metal::float4 pos [[position]];
    metal::float2 local [[user(loc0), center_perspective]];
    metal::float2 half_size [[user(loc1), flat]];
    metal::float4 fill [[user(loc2), flat]];
    metal::float4 border [[user(loc3), flat]];
    metal::float4 radii [[user(loc4), flat]];
    metal::float4 params [[user(loc5), flat]];
    metal::float4 edges [[user(loc6), flat]];
};
vertex vs_quadOutput vs_quad(
  vs_quadInput varyings [[stage_in]]
, uint vi [[vertex_id]]
, constant Viewport& viewport [[buffer(0)]]
) {
    const auto rect = varyings.rect;
    const auto fill = varyings.fill;
    const auto border = varyings.border;
    const auto radii = varyings.radii;
    const auto params = varyings.params;
    const auto edges = varyings.edges;
    metal::float2 lo = {};
    metal::float2 size = {};
    bool local = {};
    bool local_1 = {};
    bool local_2 = {};
    bool local_3 = {};
    QuadOut o = {};
    lo = rect.xy;
    size = rect.zw;
    metal::float2 _e11 = size;
    metal::float2 full_half = _e11 * 0.5;
    metal::float2 _e14 = size;
    if (metal::any(_e14 > metal::float2(2097152.0))) {
        if (!((params.x >= 2.0))) {
            if (params.x == 0.0) {
                local_2 = params.y < 0.0;
            } else {
                local_2 = false;
            }
            bool _e36 = local_2;
            if (_e36) {
                local_3 = metal::all(radii == metal::float4(0.0));
            } else {
                local_3 = false;
            }
            bool _e44 = local_3;
            local_1 = _e44;
        } else {
            local_1 = true;
        }
        bool _e46 = local_1;
        local = _e46;
    } else {
        local = false;
    }
    bool _e48 = local;
    if (_e48) {
        metal::float2 lower = metal::float2(-1.0);
        metal::float2 _e53 = viewport.size;
        metal::float2 upper = _e53 + metal::float2(1.0);
        lo = metal::clamp(rect.xy, lower, upper);
        metal::float2 _e63 = lo;
        size = metal::clamp(rect.xy + rect.zw, lower, upper) - _e63;
    }
    metal::float2 _e65 = size;
    metal::float2 half_1 = _e65 * 0.5;
    metal::float2 _e68 = lo;
    metal::float2 center = _e68 + half_1;
    metal::float2 _e70 = corner(vi);
    metal::float2 p_6 = center + (((_e70 * 2.0) - metal::float2(1.0)) * (half_1 + metal::float2(1.0)));
    metal::float4 _e83 = to_clip(p_6, viewport);
    o.pos = _e83;
    o.local = p_6 - center;
    if (params.x >= 2.0) {
        o.half_size = full_half;
    } else {
        o.half_size = half_1;
    }
    o.fill = fill;
    o.border = border;
    o.radii = radii;
    o.params = params;
    o.edges = edges;
    QuadOut _e96 = o;
    const auto _tmp = _e96;
    return vs_quadOutput { _tmp.pos, _tmp.local, _tmp.half_size, _tmp.fill, _tmp.border, _tmp.radii, _tmp.params, _tmp.edges };
}


struct fs_quadInput {
    metal::float2 local [[user(loc0), center_perspective]];
    metal::float2 half_size [[user(loc1), flat]];
    metal::float4 fill [[user(loc2), flat]];
    metal::float4 border [[user(loc3), flat]];
    metal::float4 radii [[user(loc4), flat]];
    metal::float4 params [[user(loc5), flat]];
    metal::float4 edges [[user(loc6), flat]];
};
struct fs_quadOutput {
    metal::float4 member_1 [[color(0)]];
};
fragment fs_quadOutput fs_quad(
  fs_quadInput varyings_1 [[stage_in]]
, metal::float4 pos [[position]]
, metal::texture2d<float, metal::access::sample> mask_tex [[texture(0)]]
) {
    const QuadOut in = { pos, varyings_1.local, varyings_1.half_size, varyings_1.fill, varyings_1.border, varyings_1.radii, varyings_1.params, varyings_1.edges };
    float outer = {};
    float inner = 1.0;
    float outer_d = {};
    float covered = 0.0;
    if (in.params.x >= 2.0) {
        float r_2 = in.half_size.x;
        metal::float2 dxy = metal::abs(in.pos.xy - in.params.zw);
        float a_3 = metal::max(dxy.x, dxy.y);
        float b_1 = metal::min(dxy.x, dxy.y);
        outer_d = -(r_2);
        if (a_3 > 0.0) {
            outer_d = (a_3 - r_2) + ((b_1 * b_1) / (metal::sqrt((a_3 * a_3) + (b_1 * b_1)) + a_3));
        }
        float _e35 = outer_d;
        outer = metal::clamp(0.5 - _e35, 0.0, 1.0);
        if (in.params.x >= 3.0) {
            if ((r_2 - in.edges.x) > 0.0) {
                float _e52 = outer_d;
                covered = metal::clamp(0.5 - (_e52 + in.edges.x), 0.0, 1.0);
            }
            float _e61 = outer;
            float _e62 = covered;
            float _e64 = outer;
            inner = metal::min(_e61, _e62) / metal::max(_e64, 0.00000001);
        }
    } else {
        metal::float2 half_2 = in.half_size;
        metal::float2 size_3 = half_2 * 2.0;
        float _e74 = sd_round_rect4_(in.local + half_2, size_3, in.radii);
        outer = metal::clamp(0.5 - _e74, 0.0, 1.0);
        if (in.params.x > 0.0) {
            float _e89 = inner_mask(in.local, metal::float4(-(half_2), size_3), in.radii, in.edges);
            float _e90 = outer;
            float _e92 = outer;
            inner = metal::min(_e90, _e89) / metal::max(_e92, 0.00000001);
        }
    }
    float _e106 = inner;
    metal::float3 pm = metal::mix(in.border.xyz * in.border.w, in.fill.xyz * in.fill.w, _e106);
    float _e112 = inner;
    float a_4 = metal::mix(in.border.w, in.fill.w, _e112);
    float _e114 = outer;
    float _e119 = clip_mask_chain(in.pos.xy, in.params.y, mask_tex);
    float cover = _e114 * _e119;
    if ((a_4 * cover) <= 0.0) {
        return fs_quadOutput { metal::float4(0.0) };
    }
    return fs_quadOutput { metal::float4(pm / metal::float3(a_4), a_4 * cover) };
}


struct vs_glyphInput {
    metal::float4 rect_1 [[attribute(0)]];
    metal::float4 uv [[attribute(1)]];
    metal::float4 color [[attribute(2)]];
};
struct vs_glyphOutput {
    metal::float4 pos [[position]];
    metal::float2 uv [[user(loc0), center_perspective]];
    metal::float4 color [[user(loc1), flat]];
    float clip_idx [[user(loc2), flat]];
};
vertex vs_glyphOutput vs_glyph(
  vs_glyphInput varyings_2 [[stage_in]]
, uint vi_1 [[vertex_id]]
, constant Viewport& viewport [[buffer(0)]]
) {
    const auto rect_1 = varyings_2.rect_1;
    const auto uv = varyings_2.uv;
    const auto color = varyings_2.color;
    GlyphOut o_1 = {};
    metal::float2 _e4 = corner(vi_1);
    metal::float4 _e11 = to_clip(rect_1.xy + (_e4 * rect_1.zw), viewport);
    o_1.pos = _e11;
    o_1.uv = uv.xy + (_e4 * rect_1.zw);
    o_1.color = color;
    o_1.clip_idx = uv.z;
    GlyphOut _e20 = o_1;
    const auto _tmp = _e20;
    return vs_glyphOutput { _tmp.pos, _tmp.uv, _tmp.color, _tmp.clip_idx };
}

metal::int2 naga_f2i32(metal::float2 value) {
    return static_cast<metal::int2>(metal::clamp(value, -2147483600.0, 2147483500.0));
}


struct fs_glyphInput {
    metal::float2 uv [[user(loc0), center_perspective]];
    metal::float4 color [[user(loc1), flat]];
    float clip_idx [[user(loc2), flat]];
};
struct fs_glyphOutput {
    metal::float4 member_3 [[color(0)]];
};
fragment fs_glyphOutput fs_glyph(
  fs_glyphInput varyings_3 [[stage_in]]
, metal::float4 pos_1 [[position]]
, metal::texture2d<float, metal::access::sample> mask_tex [[texture(0)]]
, metal::texture2d<float, metal::access::sample> tex [[texture(1)]]
) {
    const GlyphOut in_1 = { pos_1, varyings_3.uv, {}, varyings_3.color, varyings_3.clip_idx };
    metal::float4 _e6 = tex.read(metal::uint2(naga_f2i32(metal::floor(in_1.uv))), 0);
    float coverage = _e6.x;
    float _e16 = clip_mask_chain(in_1.pos.xy, in_1.clip_idx, mask_tex);
    return fs_glyphOutput { metal::float4(in_1.color.xyz, (in_1.color.w * coverage) * _e16) };
}


struct fs_atlasInput {
    metal::float2 uv [[user(loc0), center_perspective]];
    metal::float4 color [[user(loc1), flat]];
    float clip_idx [[user(loc2), flat]];
};
struct fs_atlasOutput {
    metal::float4 member_4 [[color(0)]];
};
fragment fs_atlasOutput fs_atlas(
  fs_atlasInput varyings_4 [[stage_in]]
, metal::float4 pos_2 [[position]]
, metal::texture2d<float, metal::access::sample> tex [[texture(1)]]
) {
    const GlyphOut in_2 = { pos_2, varyings_4.uv, {}, varyings_4.color, varyings_4.clip_idx };
    metal::float4 _e6 = tex.read(metal::uint2(naga_f2i32(metal::floor(in_2.uv))), 0);
    return fs_atlasOutput { metal::float4(_e6.x, 0.0, 0.0, 1.0) };
}


struct vs_grad_maskInput {
    metal::float4 rect_2 [[attribute(0)]];
    metal::float4 uv_1 [[attribute(1)]];
    metal::float4 grad [[attribute(2)]];
    metal::float4 c0_ [[attribute(3)]];
    metal::float4 c1_ [[attribute(4)]];
};
struct vs_grad_maskOutput {
    metal::float4 pos [[position]];
    metal::float2 uv [[user(loc0), center_perspective]];
    metal::float2 local [[user(loc1), center_perspective]];
    metal::float4 grad [[user(loc2), flat]];
    metal::float4 c0_ [[user(loc3), flat]];
    metal::float4 c1_ [[user(loc4), flat]];
    float clip_idx [[user(loc5), flat]];
};
vertex vs_grad_maskOutput vs_grad_mask(
  vs_grad_maskInput varyings_5 [[stage_in]]
, uint vi_2 [[vertex_id]]
, constant Viewport& viewport [[buffer(0)]]
) {
    const auto rect_2 = varyings_5.rect_2;
    const auto uv_1 = varyings_5.uv_1;
    const auto grad = varyings_5.grad;
    const auto c0_ = varyings_5.c0_;
    const auto c1_ = varyings_5.c1_;
    GradMaskOut o_2 = {};
    metal::float2 _e6 = corner(vi_2);
    o_2.local = _e6 * rect_2.zw;
    metal::float2 _e14 = o_2.local;
    metal::float4 _e16 = to_clip(rect_2.xy + _e14, viewport);
    o_2.pos = _e16;
    metal::float2 _e20 = o_2.local;
    o_2.uv = uv_1.xy + _e20;
    o_2.grad = grad;
    o_2.c0_ = c0_;
    o_2.c1_ = c1_;
    o_2.clip_idx = uv_1.z;
    GradMaskOut _e27 = o_2;
    const auto _tmp = _e27;
    return vs_grad_maskOutput { _tmp.pos, _tmp.uv, _tmp.local, _tmp.grad, _tmp.c0_, _tmp.c1_, _tmp.clip_idx };
}


struct fs_grad_maskInput {
    metal::float2 uv [[user(loc0), center_perspective]];
    metal::float2 local [[user(loc1), center_perspective]];
    metal::float4 grad [[user(loc2), flat]];
    metal::float4 c0_ [[user(loc3), flat]];
    metal::float4 c1_ [[user(loc4), flat]];
    float clip_idx [[user(loc5), flat]];
};
struct fs_grad_maskOutput {
    metal::float4 member_6 [[color(0)]];
};
fragment fs_grad_maskOutput fs_grad_mask(
  fs_grad_maskInput varyings_6 [[stage_in]]
, metal::float4 pos_3 [[position]]
, metal::texture2d<float, metal::access::sample> mask_tex [[texture(0)]]
, metal::texture2d<float, metal::access::sample> tex [[texture(1)]]
) {
    const GradMaskOut in_3 = { pos_3, varyings_6.uv, varyings_6.local, varyings_6.grad, varyings_6.c0_, varyings_6.c1_, varyings_6.clip_idx };
    metal::float4 _e6 = tex.read(metal::uint2(naga_f2i32(metal::floor(in_3.uv))), 0);
    float coverage_1 = _e6.x;
    float t_1 = metal::clamp((in_3.grad.x + (in_3.local.x * in_3.grad.y)) + (in_3.local.y * in_3.grad.z), 0.0, 1.0);
    metal::float4 pm_1 = metal::mix(in_3.c0_, in_3.c1_, t_1);
    float _e34 = clip_mask_chain(in_3.pos.xy, in_3.clip_idx, mask_tex);
    float weight = (coverage_1 * in_3.grad.w) * _e34;
    return fs_grad_maskOutput { pm_1 * weight };
}


struct vs_shadowInput {
    metal::float4 rect_3 [[attribute(0)]];
    metal::float4 color_1 [[attribute(1)]];
    metal::float4 radii_1 [[attribute(2)]];
    metal::float4 params_1 [[attribute(3)]];
};
struct vs_shadowOutput {
    metal::float4 pos [[position]];
    metal::float4 rect [[user(loc0), flat]];
    metal::float4 color [[user(loc1), flat]];
    metal::float4 radii [[user(loc2), flat]];
    metal::float4 params [[user(loc3), flat]];
};
vertex vs_shadowOutput vs_shadow(
  vs_shadowInput varyings_7 [[stage_in]]
, uint vi_3 [[vertex_id]]
, constant Viewport& viewport [[buffer(0)]]
) {
    const auto rect_3 = varyings_7.rect_3;
    const auto color_1 = varyings_7.color_1;
    const auto radii_1 = varyings_7.radii_1;
    const auto params_1 = varyings_7.params_1;
    ShadowOut o_3 = {};
    metal::float2 margin = metal::float2((3.0 * params_1.x) + 1.0);
    metal::float2 _e15 = corner(vi_3);
    metal::float4 _e22 = to_clip((rect_3.xy - margin) + (_e15 * (rect_3.zw + (2.0 * margin))), viewport);
    o_3.pos = _e22;
    o_3.rect = rect_3;
    o_3.color = color_1;
    o_3.radii = radii_1;
    o_3.params = params_1;
    ShadowOut _e27 = o_3;
    const auto _tmp = _e27;
    return vs_shadowOutput { _tmp.pos, _tmp.rect, _tmp.color, _tmp.radii, _tmp.params };
}


struct fs_shadowInput {
    metal::float4 rect [[user(loc0), flat]];
    metal::float4 color [[user(loc1), flat]];
    metal::float4 radii [[user(loc2), flat]];
    metal::float4 params [[user(loc3), flat]];
};
struct fs_shadowOutput {
    metal::float4 member_8 [[color(0)]];
};
fragment fs_shadowOutput fs_shadow(
  fs_shadowInput varyings_8 [[stage_in]]
, metal::float4 pos_4 [[position]]
, metal::texture2d<float, metal::access::sample> mask_tex [[texture(0)]]
) {
    const ShadowOut in_4 = { pos_4, varyings_8.rect, varyings_8.color, varyings_8.radii, varyings_8.params };
    float y = {};
    float a = 0.0;
    int i = 0;
    metal::float2 half_3 = in_4.rect.zw * 0.5;
    metal::float2 p_7 = in_4.pos.xy - (in_4.rect.xy + half_3);
    float sigma_2 = in_4.params.x;
    metal::float4 radii_6 = metal::clamp(in_4.radii, metal::float4(0.0), metal::float4(metal::max(metal::min(in_4.rect.z, in_4.rect.w), 0.0)));
    float low = p_7.y - half_3.y;
    float high = p_7.y + half_3.y;
    float start_2 = metal::clamp(-3.0 * sigma_2, low, high);
    float end_2 = metal::clamp(3.0 * sigma_2, low, high);
    float step_1 = (end_2 - start_2) / 4.0;
    y = start_2 + (step_1 * 0.5);
    uint2 loop_bound_1 = uint2(4294967295u);
    bool loop_init_1 = true;
    while(true) {
        if (metal::all(loop_bound_1 == uint2(0u))) { break; }
        loop_bound_1 -= uint2(loop_bound_1.y == 0u, 1u);
        if (!loop_init_1) {
            int _e64 = i;
            i = as_type<int>(as_type<uint>(_e64) + as_type<uint>(1));
        }
        loop_init_1 = false;
        int _e48 = i;
        if (_e48 < 4) {
        } else {
            break;
        }
        {
            float _e51 = a;
            float _e54 = y;
            float _e56 = shadow_x(p_7.x, p_7.y - _e54, sigma_2, radii_6, half_3);
            float _e57 = y;
            float _e58 = gaussian(_e57, sigma_2);
            a = _e51 + ((_e56 * _e58) * step_1);
            float _e62 = y;
            y = _e62 + step_1;
        }
    }
    float _e67 = a;
    float _e75 = clip_mask_chain(in_4.pos.xy, in_4.params.y, mask_tex);
    a = metal::clamp(_e67, 0.0, 1.0) * _e75;
    float _e81 = a;
    return fs_shadowOutput { metal::float4(in_4.color.xyz, in_4.color.w * _e81) };
}

uint naga_f2u32(float value) {
    return static_cast<uint>(metal::clamp(value, 0.0, 4294967000.0));
}


struct vs_imageInput {
    metal::float4 rect_4 [[attribute(0)]];
    metal::float4 radii_2 [[attribute(1)]];
    metal::float4 params_2 [[attribute(2)]];
    metal::float4 src_uv [[attribute(3)]];
    metal::float4 clamp_uv [[attribute(4)]];
    metal::float4 xform [[attribute(5)]];
};
struct vs_imageOutput {
    metal::float4 pos [[position]];
    metal::float4 rect [[user(loc0), flat]];
    metal::float4 radii [[user(loc1), flat]];
    metal::float4 params [[user(loc2), flat]];
    metal::float4 src_uv [[user(loc3), flat]];
    metal::float4 clamp_uv [[user(loc4), flat]];
    metal::float4 inv [[user(loc5), flat]];
};
vertex vs_imageOutput vs_image(
  vs_imageInput varyings_9 [[stage_in]]
, uint vi_4 [[vertex_id]]
, constant Viewport& viewport [[buffer(0)]]
) {
    const auto rect_4 = varyings_9.rect_4;
    const auto radii_2 = varyings_9.radii_2;
    const auto params_2 = varyings_9.params_2;
    const auto src_uv = varyings_9.src_uv;
    const auto clamp_uv = varyings_9.clamp_uv;
    const auto xform = varyings_9.xform;
    ImageOut o_4 = {};
    bool local_4 = {};
    bool local_5 = {};
    o_4.params = metal::float4(params_2.xyz, 1.0);
    bool has_affine = (naga_f2u32(params_2.z) & 32u) != 0u;
    if (!(has_affine)) {
        metal::float2 _e24 = corner(vi_4);
        metal::float4 _e31 = to_clip((rect_4.xy - metal::float2(1.0)) + (_e24 * (rect_4.zw + metal::float2(2.0))), viewport);
        o_4.pos = _e31;
        o_4.inv = metal::float4(1.0, 0.0, 0.0, 1.0);
    } else {
        float det = (xform.x * xform.w) - (xform.y * xform.z);
        if (metal::abs(det) < 0.00000011920929) {
            o_4.pos = metal::float4(2.0, 2.0, 0.0, 1.0);
            o_4.inv = metal::float4(1.0, 0.0, 0.0, 1.0);
            o_4.params = metal::float4(params_2.xyz, 0.0);
        } else {
            metal::float4 inv = metal::float4(xform.w, -(xform.y), -(xform.z), xform.x) / metal::float4(det);
            float pad_x = metal::length(inv.xy);
            float pad_y = metal::length(inv.zw);
            uint m_mask = naga_f2u32(params_2.z) & 15u;
            float lx0_ = ((m_mask & 1u) != 0u) ? radii_2.x : metal::min(radii_2.x, -(pad_x));
            float lx1_ = ((m_mask & 2u) != 0u) ? radii_2.z : metal::max(radii_2.z, rect_4.z + pad_x);
            float ly0_ = ((m_mask & 4u) != 0u) ? radii_2.y : metal::min(radii_2.y, -(pad_y));
            float ly1_ = ((m_mask & 8u) != 0u) ? radii_2.w : metal::max(radii_2.w, rect_4.w + pad_y);
            metal::float2 bx = metal::float2(xform.x, xform.z);
            metal::float2 by = metal::float2(xform.y, xform.w);
            metal::float2 p00_ = (rect_4.xy + (bx * lx0_)) + (by * ly0_);
            metal::float2 p10_ = (rect_4.xy + (bx * lx1_)) + (by * ly0_);
            metal::float2 p01_ = (rect_4.xy + (bx * lx0_)) + (by * ly1_);
            metal::float2 p11_ = (rect_4.xy + (bx * lx1_)) + (by * ly1_);
            metal::float4 m_rec = metal::float4(inv.w, -(inv.y), -(inv.z), inv.x) * det;
            metal::float2 w00_ = rect_4.xy;
            metal::float2 w10_ = w00_ + (metal::float2(m_rec.x, m_rec.z) * rect_4.z);
            metal::float2 w01_ = w00_ + (metal::float2(m_rec.y, m_rec.w) * rect_4.w);
            metal::float2 w11_ = w10_ + (w01_ - w00_);
            metal::float2 w_pad = metal::max(metal::float2(2.0), metal::float2((0.00000023841886 * ((metal::abs(rect_4.x) + (metal::abs(m_rec.x) * rect_4.z)) + (metal::abs(m_rec.y) * rect_4.w))) + 0.000000000000000000000000000001, (0.00000023841886 * ((metal::abs(rect_4.y) + (metal::abs(m_rec.z) * rect_4.z)) + (metal::abs(m_rec.w) * rect_4.w))) + 0.000000000000000000000000000001) * 1.000001);
            metal::float2 whole_min = metal::min(metal::min(w00_, w10_), metal::min(w01_, w11_)) - w_pad;
            metal::float2 whole_max = metal::max(metal::max(w00_, w10_), metal::max(w01_, w11_)) + w_pad;
            metal::float2 clamped_min = metal::max(whole_min, metal::float2(0.0));
            metal::float2 _e217 = viewport.size;
            metal::float2 clamped_max = metal::min(whole_max, _e217);
            bool t_valid = metal::all(clamped_min <= clamped_max);
            float tx = t_valid ? metal::max(metal::abs(clamped_min.x - rect_4.x), metal::abs(clamped_max.x - rect_4.x)) : 0.0;
            float ty = t_valid ? metal::max(metal::abs(clamped_min.y - rect_4.y), metal::abs(clamped_max.y - rect_4.y)) : 0.0;
            float t_max = metal::max(tx, ty);
            float abs_a = metal::abs(xform.x);
            float abs_b = metal::abs(xform.y);
            float abs_c = metal::abs(xform.z);
            float abs_d = metal::abs(xform.w);
            float abs_e = metal::abs(inv.x);
            float abs_f = metal::abs(inv.y);
            float abs_g = metal::abs(inv.z);
            float abs_h = metal::abs(inv.w);
            float elx = (0.00000023841886 * ((abs_e * tx) + (abs_f * ty))) + 0.000000000000000000000000000001;
            float ely = (0.00000023841886 * ((abs_g * tx) + (abs_h * ty))) + 0.000000000000000000000000000001;
            float rho0_ = (((metal::abs(((xform.x * inv.x) + (xform.y * inv.z)) - 1.0) + (0.00000023841886 * (((abs_a * abs_e) + (abs_b * abs_g)) + 1.0))) + metal::abs((xform.x * inv.y) + (xform.y * inv.w))) + (0.00000023841886 * ((abs_a * abs_f) + (abs_b * abs_h)))) + 0.000000000000000000000000000001;
            float rho1_ = (((metal::abs((xform.z * inv.x) + (xform.w * inv.z)) + (0.00000023841886 * ((abs_c * abs_e) + (abs_d * abs_g)))) + metal::abs(((xform.z * inv.y) + (xform.w * inv.w)) - 1.0)) + (0.00000023841886 * (((abs_c * abs_f) + (abs_d * abs_h)) + 1.0))) + 0.000000000000000000000000000001;
            float lx_max = metal::max(metal::abs(lx0_), metal::abs(lx1_));
            float ly_max = metal::max(metal::abs(ly0_), metal::abs(ly1_));
            float vx = (0.00000023841886 * ((metal::abs(rect_4.x) + (abs_a * lx_max)) + (abs_b * ly_max))) + 0.000000000000000000000000000001;
            float vy = (0.00000023841886 * ((metal::abs(rect_4.y) + (abs_c * lx_max)) + (abs_d * ly_max))) + 0.000000000000000000000000000001;
            float ex = ((((abs_a * elx) + (abs_b * ely)) + (rho0_ * t_max)) + vx) * 1.000001;
            float ey = ((((abs_c * elx) + (abs_d * ely)) + (rho1_ * t_max)) + vy) * 1.000001;
            metal::float2 whole_span = whole_max - whole_min;
            if (ex >= 0.0) {
                local_4 = ex < 1000000000000000000000000000000.0;
            } else {
                local_4 = false;
            }
            bool _e379 = local_4;
            if (ey >= 0.0) {
                local_5 = ey < 1000000000000000000000000000000.0;
            } else {
                local_5 = false;
            }
            bool _e389 = local_5;
            metal::float2 e_safe = metal::float2(_e379 ? ex : whole_span.x, _e389 ? ey : whole_span.y);
            metal::float2 margin_1 = metal::max(metal::float2(1.0), e_safe);
            metal::float2 min_p = metal::max(metal::min(metal::min(p00_, p10_), metal::min(p01_, p11_)) - margin_1, whole_min);
            metal::float2 max_p = metal::min(metal::max(metal::max(p00_, p10_), metal::max(p01_, p11_)) + margin_1, whole_max);
            metal::float2 _e406 = corner(vi_4);
            metal::float4 _e410 = to_clip(min_p + (_e406 * (max_p - min_p)), viewport);
            o_4.pos = _e410;
            o_4.inv = inv;
            o_4.params = metal::float4(params_2.xyz, det);
        }
    }
    o_4.rect = rect_4;
    o_4.radii = radii_2;
    o_4.src_uv = src_uv;
    o_4.clamp_uv = clamp_uv;
    ImageOut _e419 = o_4;
    const auto _tmp = _e419;
    return vs_imageOutput { _tmp.pos, _tmp.rect, _tmp.radii, _tmp.params, _tmp.src_uv, _tmp.clamp_uv, _tmp.inv };
}


struct fs_imageInput {
    metal::float4 rect [[user(loc0), flat]];
    metal::float4 radii [[user(loc1), flat]];
    metal::float4 params [[user(loc2), flat]];
    metal::float4 src_uv [[user(loc3), flat]];
    metal::float4 clamp_uv [[user(loc4), flat]];
    metal::float4 inv [[user(loc5), flat]];
};
struct fs_imageOutput {
    metal::float4 member_10 [[color(0)]];
};
fragment fs_imageOutput fs_image(
  fs_imageInput varyings_10 [[stage_in]]
, metal::float4 pos_5 [[position]]
, metal::texture2d<float, metal::access::sample> mask_tex [[texture(0)]]
, metal::texture2d<float, metal::access::sample> tex [[texture(1)]]
, metal::sampler samp [[sampler(0)]]
) {
    const ImageOut in_5 = { pos_5, varyings_10.rect, varyings_10.radii, varyings_10.params, varyings_10.src_uv, varyings_10.clamp_uv, varyings_10.inv };
    metal::float2 local_6 = {};
    float edge = {};
    bool local_7 = {};
    bool local_8 = {};
    bool local_9 = {};
    bool local_10 = {};
    bool local_11 = {};
    bool local_12 = {};
    bool local_13 = {};
    bool local_14 = {};
    bool local_15 = {};
    bool local_16 = {};
    metal::float4 texel = {};
    uint flags = naga_f2u32(in_5.params.z);
    bool has_affine_1 = (flags & 32u) != 0u;
    uint color_xform_1 = (flags >> 6u) & 15u;
    if (!(has_affine_1)) {
        local_6 = in_5.pos.xy - in_5.rect.xy;
        metal::float2 _e20 = local_6;
        float _e24 = sd_round_rect4_(_e20, in_5.rect.zw, in_5.radii);
        edge = metal::clamp(0.5 - _e24, 0.0, 1.0);
    } else {
        metal::float2 _e36 = mul2_(in_5.inv, in_5.pos.xy - in_5.rect.xy);
        local_6 = _e36;
        uint m_mask_1 = flags & 15u;
        if (!(((m_mask_1 & 1u) == 0u))) {
            float _e47 = local_6.x;
            local_7 = _e47 >= in_5.radii.x;
        } else {
            local_7 = true;
        }
        bool _e52 = local_7;
        if (_e52) {
            if (!(((m_mask_1 & 2u) == 0u))) {
                float _e63 = local_6.x;
                local_9 = _e63 < in_5.radii.z;
            } else {
                local_9 = true;
            }
            bool _e68 = local_9;
            local_8 = _e68;
        } else {
            local_8 = false;
        }
        bool _e70 = local_8;
        if (_e70) {
            if (!(((m_mask_1 & 4u) == 0u))) {
                float _e81 = local_6.y;
                local_11 = _e81 >= in_5.radii.y;
            } else {
                local_11 = true;
            }
            bool _e86 = local_11;
            local_10 = _e86;
        } else {
            local_10 = false;
        }
        bool _e88 = local_10;
        if (_e88) {
            if (!(((m_mask_1 & 8u) == 0u))) {
                float _e99 = local_6.y;
                local_13 = _e99 < in_5.radii.w;
            } else {
                local_13 = true;
            }
            bool _e104 = local_13;
            local_12 = _e104;
        } else {
            local_12 = false;
        }
        bool owned = local_12;
        if (!(owned)) {
            return fs_imageOutput { metal::float4(0.0) };
        }
        float det_1 = in_5.params.w;
        if (!((metal::abs(det_1) > 0.0))) {
            return fs_imageOutput { metal::float4(0.0) };
        }
        metal::float4 m_2 = metal::float4(in_5.inv.w, -(in_5.inv.y), -(in_5.inv.z), in_5.inv.x) * det_1;
        metal::float2 q0_ = in_5.rect.xy;
        metal::float2 q1_ = q0_ + (metal::float2(m_2.x, m_2.z) * in_5.rect.z);
        metal::float2 q3_ = q0_ + (metal::float2(m_2.y, m_2.w) * in_5.rect.w);
        metal::float2 q2_ = q1_ + (q3_ - q0_);
        metal::float2 p_8 = in_5.pos.xy;
        float _e150 = seg_dist(p_8, q0_, q1_);
        float _e151 = seg_dist(p_8, q1_, q2_);
        float _e152 = seg_dist(p_8, q2_, q3_);
        float _e153 = seg_dist(p_8, q3_, q0_);
        float d_edge = metal::min(metal::min(_e150, _e151), metal::min(_e152, _e153));
        float s_3 = (det_1 > 0.0) ? 1.0 : -1.0;
        metal::float2 e0_ = q1_ - q0_;
        metal::float2 e1_ = q2_ - q1_;
        metal::float2 e2_ = q3_ - q2_;
        metal::float2 e3_ = q0_ - q3_;
        float c0_1 = (e0_.x * (p_8.y - q0_.y)) - (e0_.y * (p_8.x - q0_.x));
        float c1_1 = (e1_.x * (p_8.y - q1_.y)) - (e1_.y * (p_8.x - q1_.x));
        float c2_ = (e2_.x * (p_8.y - q2_.y)) - (e2_.y * (p_8.x - q2_.x));
        float c3_ = (e3_.x * (p_8.y - q3_.y)) - (e3_.y * (p_8.x - q3_.x));
        if ((s_3 * c0_1) >= 0.0) {
            local_14 = (s_3 * c1_1) >= 0.0;
        } else {
            local_14 = false;
        }
        bool _e219 = local_14;
        if (_e219) {
            local_15 = (s_3 * c2_) >= 0.0;
        } else {
            local_15 = false;
        }
        bool _e226 = local_15;
        if (_e226) {
            local_16 = (s_3 * c3_) >= 0.0;
        } else {
            local_16 = false;
        }
        bool inside = local_16;
        float signed_dist = inside ? -(d_edge) : d_edge;
        edge = metal::clamp(0.5 - signed_dist, 0.0, 1.0);
    }
    metal::float2 _e243 = local_6;
    metal::float2 raw_uv = in_5.src_uv.xy + ((_e243 / in_5.rect.zw) * (in_5.src_uv.zw - in_5.src_uv.xy));
    metal::float2 uv_2 = metal::clamp(raw_uv, in_5.clamp_uv.xy, in_5.clamp_uv.zw);
    metal::float4 _e262 = tex.sample(samp, uv_2, metal::level(0.0));
    texel = _e262;
    if (color_xform_1 != 0u) {
        metal::float4 _e266 = texel;
        metal::float4 _e267 = apply_image_color_xform(_e266, color_xform_1);
        texel = _e267;
    }
    metal::float4 _e268 = texel;
    float _e269 = edge;
    float _e277 = clip_mask_chain(in_5.pos.xy, in_5.params.y, mask_tex);
    return fs_imageOutput { _e268 * ((_e269 * in_5.params.x) * _e277) };
}


struct vs_layerInput {
    metal::float4 rect_5 [[attribute(0)]];
    metal::float4 src [[attribute(1)]];
    metal::float4 m [[attribute(2)]];
    metal::float4 params_3 [[attribute(3)]];
    metal::float4 persp [[attribute(4)]];
};
struct vs_layerOutput {
    metal::float4 pos [[position]];
    metal::float4 rect [[user(loc0), flat]];
    metal::float4 src [[user(loc1), flat]];
    metal::float4 inv [[user(loc2), flat]];
    metal::float4 params [[user(loc3), flat]];
    metal::float3 inv0_ [[user(loc4), flat]];
    metal::float3 inv1_ [[user(loc5), flat]];
    metal::float3 inv2_ [[user(loc6), flat]];
};
vertex vs_layerOutput vs_layer(
  vs_layerInput varyings_11 [[stage_in]]
, uint vi_5 [[vertex_id]]
, constant Viewport& viewport [[buffer(0)]]
) {
    const auto rect_5 = varyings_11.rect_5;
    const auto src = varyings_11.src;
    const auto m = varyings_11.m;
    const auto params_3 = varyings_11.params_3;
    const auto persp = varyings_11.persp;
    LayerOut o_5 = {};
    metal::float2 _e10 = corner(vi_5);
    metal::float2 p_9 = (rect_5.xy - metal::float2(1.0)) + (_e10 * (rect_5.zw + metal::float2(2.0)));
    o_5.rect = rect_5;
    o_5.src = src;
    o_5.params = params_3;
    if (src.w == 0.0) {
        metal::float2 _e28 = mul2_(m, p_9 - params_3.xy);
        metal::float4 _e30 = to_clip(params_3.xy + _e28, viewport);
        o_5.pos = _e30;
        o_5.inv = metal::float4(m.w, -(m.y), -(m.z), m.x) / metal::float4((m.x * m.w) - (m.y * m.z));
        LayerOut _e48 = o_5;
        const auto _tmp = _e48;
        return vs_layerOutput { _tmp.pos, _tmp.rect, _tmp.src, _tmp.inv, _tmp.params, _tmp.inv0_, _tmp.inv1_, _tmp.inv2_ };
    }
    metal::float3 r0_ = metal::float3(m.x, m.y, persp.x);
    metal::float3 r1_1 = metal::float3(m.z, m.w, persp.y);
    metal::float3 r2_1 = metal::float3(persp.z, persp.w, src.z);
    metal::float3 d_4 = metal::float3(p_9 - params_3.xy, 1.0);
    metal::float3 h = metal::float3(metal::dot(r0_, d_4), metal::dot(r1_1, d_4), metal::dot(r2_1, d_4));
    float _e80 = viewport.size.x;
    float _e95 = viewport.size.y;
    o_5.pos = metal::float4(((2.0 * ((params_3.x * h.z) + h.x)) / _e80) - h.z, h.z - ((2.0 * ((params_3.y * h.z) + h.y)) / _e95), NEAR_PLANE, h.z);
    metal::float3 peak = metal::max(metal::max(metal::abs(r0_), metal::abs(r1_1)), metal::abs(r2_1));
    float largest = metal::max(metal::max(peak.x, peak.y), peak.z);
    float divisor = as_type<float>(as_type<uint>(metal::max(1.0, largest * 0.00000000023283064)) & 2139095040u);
    metal::float3 a_5 = r0_ / metal::float3(divisor);
    metal::float3 b_2 = r1_1 / metal::float3(divisor);
    metal::float3 c_3 = r2_1 / metal::float3(divisor);
    metal::float3 c0_2 = metal::cross(b_2, c_3);
    metal::float3 c1_2 = metal::cross(c_3, a_5);
    metal::float3 c2_1 = metal::cross(a_5, b_2);
    float det_2 = metal::dot(a_5, c0_2);
    o_5.inv0_ = metal::float3(c0_2.x, c1_2.x, c2_1.x) / metal::float3(det_2);
    o_5.inv1_ = metal::float3(c0_2.y, c1_2.y, c2_1.y) / metal::float3(det_2);
    o_5.inv2_ = metal::float3(c0_2.z, c1_2.z, c2_1.z) / metal::float3(det_2);
    LayerOut _e150 = o_5;
    const auto _tmp = _e150;
    return vs_layerOutput { _tmp.pos, _tmp.rect, _tmp.src, _tmp.inv, _tmp.params, _tmp.inv0_, _tmp.inv1_, _tmp.inv2_ };
}


struct fs_layerInput {
    metal::float4 rect [[user(loc0), flat]];
    metal::float4 src [[user(loc1), flat]];
    metal::float4 inv [[user(loc2), flat]];
    metal::float4 params [[user(loc3), flat]];
    metal::float3 inv0_ [[user(loc4), flat]];
    metal::float3 inv1_ [[user(loc5), flat]];
    metal::float3 inv2_ [[user(loc6), flat]];
};
struct fs_layerOutput {
    metal::float4 member_12 [[color(0)]];
};
fragment fs_layerOutput fs_layer(
  fs_layerInput varyings_12 [[stage_in]]
, metal::float4 pos_6 [[position]]
, metal::texture2d<float, metal::access::sample> mask_tex [[texture(0)]]
, metal::texture2d<float, metal::access::sample> tex [[texture(1)]]
, metal::sampler samp [[sampler(0)]]
) {
    const LayerOut in_6 = { pos_6, varyings_12.rect, varyings_12.src, varyings_12.inv, varyings_12.params, varyings_12.inv0_, varyings_12.inv1_, varyings_12.inv2_ };
    metal::float2 s = {};
    metal::float4 texel_1 = {};
    bool local_17 = {};
    bool local_18 = {};
    metal::float2 d_5 = in_6.pos.xy - in_6.params.xy;
    metal::float2 _e9 = mul2_(in_6.inv, d_5);
    s = in_6.pos.xy + (_e9 - d_5);
    if (in_6.src.w != 0.0) {
        metal::float3 q_1 = metal::float3(d_5, 1.0);
        float sw = metal::dot(in_6.inv2_, q_1);
        if (!((sw > 0.0))) {
            return fs_layerOutput { metal::float4(0.0) };
        }
        s = in_6.params.xy + (metal::float2(metal::dot(in_6.inv0_, q_1), metal::dot(in_6.inv1_, q_1)) / metal::float2(sw));
    }
    metal::float2 _e36 = s;
    metal::float2 t_2 = metal::clamp((_e36 - in_6.rect.xy) + in_6.src.xy, in_6.src.xy - metal::float2(0.5), (in_6.src.xy + in_6.rect.zw) + metal::float2(0.5));
    if (in_6.src.w == 0.0) {
        local_17 = metal::all(in_6.inv == metal::float4(1.0, 0.0, 0.0, 1.0));
    } else {
        local_17 = false;
    }
    bool _e73 = local_17;
    if (_e73) {
        metal::float2 _e74 = s;
        if (!(metal::any(_e74 < in_6.rect.xy))) {
            metal::float2 _e82 = s;
            local_18 = metal::any(_e82 >= (in_6.rect.xy + in_6.rect.zw));
        } else {
            local_18 = true;
        }
        bool _e91 = local_18;
        if (_e91) {
            return fs_layerOutput { metal::float4(0.0) };
        }
        metal::float4 _e98 = tex.read(metal::uint2(naga_f2i32(metal::floor(t_2))), 0);
        texel_1 = _e98;
    } else {
        metal::float4 _e106 = tex.sample(samp, t_2 / static_cast<metal::float2>(metal::uint2(tex.get_width(), tex.get_height())), metal::level(0.0));
        texel_1 = _e106;
    }
    metal::float4 _e107 = texel_1;
    float _e114 = clip_mask_chain(in_6.pos.xy, in_6.params.w, mask_tex);
    return fs_layerOutput { _e107 * (in_6.params.z * _e114) };
}
