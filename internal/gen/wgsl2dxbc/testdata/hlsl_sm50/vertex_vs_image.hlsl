struct _6
{
    float2 _m0;
    float2 _m1;
};

struct _11
{
    float4 _m0;
    float4 _m1;
    float4 _m2;
    float4 _m3;
    float4 _m4;
    float4 _m5;
    float4 _m6;
};

static const float2 _27[6] = { 0.0f.xx, float2(1.0f, 0.0f), float2(0.0f, 1.0f), float2(0.0f, 1.0f), float2(1.0f, 0.0f), 1.0f.xx };
static const _11 _101 = { 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx };

cbuffer _15_14 : register(b0)
{
    _6 _14_m0 : packoffset(c0);
};


static float4 gl_Position;
static int gl_VertexIndex;
static float4 _65;
static float4 _68;
static float4 _70;
static float4 _72;
static float4 _74;
static float4 _76;
static float4 _80;
static float4 _81;
static float4 _82;
static float4 _83;
static float4 _84;
static float4 _85;

struct SPIRV_Cross_Input
{
    float4 _65 : TEXCOORD0;
    float4 _68 : TEXCOORD1;
    float4 _70 : TEXCOORD2;
    float4 _72 : TEXCOORD3;
    float4 _74 : TEXCOORD4;
    float4 _76 : TEXCOORD5;
    uint gl_VertexIndex : SV_VertexID;
};

struct SPIRV_Cross_Output
{
    nointerpolation float4 _80 : TEXCOORD0;
    nointerpolation float4 _81 : TEXCOORD1;
    nointerpolation float4 _82 : TEXCOORD2;
    nointerpolation float4 _83 : TEXCOORD3;
    nointerpolation float4 _84 : TEXCOORD4;
    nointerpolation float4 _85 : TEXCOORD5;
    float4 gl_Position : SV_Position;
};

float2 _19(uint _18)
{
    return _27[min(_18, 5u)];
}

float4 _38(float2 _37)
{
    return float4(((_37.x / _14_m0._m0.x) * 2.0f) - 1.0f, 1.0f - ((_37.y / _14_m0._m0.y) * 2.0f), 0.0f, 1.0f);
}

void vert_main()
{
    _11 _99 = _101;
    if (!((uint(clamp(_70.z, 0.0f, 4294967040.0f)) & 32u) != 0u))
    {
        _99._m0 = _38((_65.xy - 1.0f.xx) + (_19(uint(gl_VertexIndex)) * (_65.zw + 2.0f.xx)));
        _99._m6 = float4(1.0f, 0.0f, 0.0f, 1.0f);
    }
    else
    {
        float _131 = (_76.x * _76.w) - (_76.y * _76.z);
        if (abs(_131) < 1.1920928955078125e-07f)
        {
            _99._m0 = float4(2.0f, 2.0f, 0.0f, 1.0f);
            _99._m6 = float4(1.0f, 0.0f, 0.0f, 1.0f);
        }
        else
        {
            float4 _147 = float4(_76.w, -_76.y, -_76.z, _76.x) / _131.xxxx;
            float _149 = length(_147.xy);
            float _151 = length(_147.zw);
            uint _155 = uint(clamp(_70.z, 0.0f, 4294967040.0f)) & 15u;
            float _162 = ((_155 & 1u) != 0u) ? _68.x : min(_68.x, -_149);
            float _170 = ((_155 & 2u) != 0u) ? _68.z : max(_68.z, _65.z + _149);
            float _177 = ((_155 & 4u) != 0u) ? _68.y : min(_68.y, -_151);
            float _185 = ((_155 & 8u) != 0u) ? _68.w : max(_68.w, _65.w + _151);
            float2 _188 = float2(_76.xz);
            float2 _191 = float2(_76.yw);
            float2 _196 = (_65.xy + (_188 * _162)) + (_191 * _177);
            float2 _201 = (_65.xy + (_188 * _170)) + (_191 * _177);
            float2 _206 = (_65.xy + (_188 * _162)) + (_191 * _185);
            float2 _211 = (_65.xy + (_188 * _170)) + (_191 * _185);
            float2 _216 = _65.xy + (_188 * _65.z);
            float2 _220 = _65.xy + (_191 * _65.w);
            float2 _223 = (_216 + _220) - _65.xy;
            float2 _236 = max(min(min(_196, _201), min(_206, _211)) - 1.0f.xx, min(min(_65.xy, _216), min(_220, _223)) - 2.0f.xx);
            _99._m0 = _38(_236 + (_19(uint(gl_VertexIndex)) * (min(max(max(_196, _201), max(_206, _211)) + 1.0f.xx, max(max(_65.xy, _216), max(_220, _223)) + 2.0f.xx) - _236)));
            _99._m6 = _147;
        }
    }
    _99._m1 = _65;
    _99._m2 = _68;
    _99._m3 = _70;
    _99._m4 = _72;
    _99._m5 = _74;
    gl_Position = _99._m0;
    _80 = _99._m1;
    _81 = _99._m2;
    _82 = _99._m3;
    _83 = _99._m4;
    _84 = _99._m5;
    _85 = _99._m6;
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_VertexIndex = int(stage_input.gl_VertexIndex);
    _65 = stage_input._65;
    _68 = stage_input._68;
    _70 = stage_input._70;
    _72 = stage_input._72;
    _74 = stage_input._74;
    _76 = stage_input._76;
    vert_main();
    SPIRV_Cross_Output stage_output;
    stage_output.gl_Position = gl_Position;
    stage_output._80 = _80;
    stage_output._81 = _81;
    stage_output._82 = _82;
    stage_output._83 = _83;
    stage_output._84 = _84;
    stage_output._85 = _85;
    return stage_output;
}
