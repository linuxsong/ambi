struct _6
{
    float2 _m0;
    float2 _m1;
};

struct _12
{
    float4 _m0;
    float4 _m1;
    float4 _m2;
    float4 _m3;
    float4 _m4;
    float3 _m5;
    float3 _m6;
    float3 _m7;
};

static const float2 _28[6] = { 0.0f.xx, float2(1.0f, 0.0f), float2(0.0f, 1.0f), float2(0.0f, 1.0f), float2(1.0f, 0.0f), 1.0f.xx };
static const _12 _117 = { 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxx, 0.0f.xxx, 0.0f.xxx };

cbuffer _16_15 : register(b0)
{
    _6 _15_m0 : packoffset(c0);
};


static float4 gl_Position;
static int gl_VertexIndex;
static float4 _87;
static float4 _90;
static float4 _92;
static float4 _94;
static float4 _96;
static float4 _100;
static float4 _101;
static float4 _102;
static float4 _103;
static float3 _104;
static float3 _106;
static float3 _107;

struct SPIRV_Cross_Input
{
    float4 _87 : TEXCOORD0;
    float4 _90 : TEXCOORD1;
    float4 _92 : TEXCOORD2;
    float4 _94 : TEXCOORD3;
    float4 _96 : TEXCOORD4;
    uint gl_VertexIndex : SV_VertexID;
};

struct SPIRV_Cross_Output
{
    nointerpolation float4 _100 : TEXCOORD0;
    nointerpolation float4 _101 : TEXCOORD1;
    nointerpolation float4 _102 : TEXCOORD2;
    nointerpolation float4 _103 : TEXCOORD3;
    nointerpolation float3 _104 : TEXCOORD4;
    nointerpolation float3 _106 : TEXCOORD5;
    nointerpolation float3 _107 : TEXCOORD6;
    float4 gl_Position : SV_Position;
};

float2 _20(uint _19)
{
    return _28[min(_19, 5u)];
}

float2 _65(float4 _63, float2 _64)
{
    return float2((_63.x * _64.x) + (_63.y * _64.y), (_63.z * _64.x) + (_63.w * _64.y));
}

float4 _39(float2 _38)
{
    return float4(((_38.x / _15_m0._m0.x) * 2.0f) - 1.0f, 1.0f - ((_38.y / _15_m0._m0.y) * 2.0f), 0.0f, 1.0f);
}

void vert_main()
{
    _12 _115 = _117;
    float2 _125 = (_87.xy - 1.0f.xx) + (_20(uint(gl_VertexIndex)) * (_87.zw + 2.0f.xx));
    _115._m1 = _87;
    _115._m2 = _90;
    _115._m4 = _94;
    if (_90.w == 0.0f)
    {
        _115._m0 = _39(_94.xy + _65(_92, _125 - _94.xy));
        _115._m3 = float4(_92.w, -_92.y, -_92.z, _92.x) / ((_92.x * _92.w) - (_92.y * _92.z)).xxxx;
        gl_Position = _115._m0;
        _100 = _115._m1;
        _101 = _115._m2;
        _102 = _115._m3;
        _103 = _115._m4;
        _104 = _115._m5;
        _106 = _115._m6;
        _107 = _115._m7;
        return;
    }
    float3 _174 = float3(_92.xy, _96.x);
    float3 _178 = float3(_92.zw, _96.y);
    float3 _182 = float3(_96.zw, _90.z);
    float3 _185 = float3(_125 - _94.xy, 1.0f);
    float3 _189 = float3(dot(_174, _185), dot(_178, _185), dot(_182, _185));
    _115._m0 = float4(((2.0f * ((_94.x * _189.z) + _189.x)) / _15_m0._m0.x) - _189.z, _189.z - ((2.0f * ((_94.y * _189.z) + _189.y)) / _15_m0._m0.y), 0.001000000047497451305389404296875f, _189.z);
    float3 _219 = max(max(abs(_174), abs(_178)), abs(_182));
    float _229 = asfloat(asuint(max(1.0f, max(max(_219.x, _219.y), _219.z) * 2.3283064365386962890625e-10f)) & 2139095040u);
    float3 _231 = _174 / _229.xxx;
    float3 _233 = _178 / _229.xxx;
    float3 _235 = _182 / _229.xxx;
    float3 _236 = cross(_233, _235);
    float3 _237 = cross(_235, _231);
    float3 _238 = cross(_231, _233);
    float _239 = dot(_231, _236);
    _115._m5 = float3(_236.x, _237.x, _238.x) / _239.xxx;
    _115._m6 = float3(_236.y, _237.y, _238.y) / _239.xxx;
    _115._m7 = float3(_236.z, _237.z, _238.z) / _239.xxx;
    gl_Position = _115._m0;
    _100 = _115._m1;
    _101 = _115._m2;
    _102 = _115._m3;
    _103 = _115._m4;
    _104 = _115._m5;
    _106 = _115._m6;
    _107 = _115._m7;
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_VertexIndex = int(stage_input.gl_VertexIndex);
    _87 = stage_input._87;
    _90 = stage_input._90;
    _92 = stage_input._92;
    _94 = stage_input._94;
    _96 = stage_input._96;
    vert_main();
    SPIRV_Cross_Output stage_output;
    stage_output.gl_Position = gl_Position;
    stage_output._100 = _100;
    stage_output._101 = _101;
    stage_output._102 = _102;
    stage_output._103 = _103;
    stage_output._104 = _104;
    stage_output._106 = _106;
    stage_output._107 = _107;
    return stage_output;
}
