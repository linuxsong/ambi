struct _6
{
    float2 _m0;
    float2 _m1;
};

struct _12
{
    float4 _m0;
    float2 _m1;
    float2 _m2;
    float4 _m3;
    float4 _m4;
    float4 _m5;
    float4 _m6;
    float4 _m7;
};

static const float2 _28[6] = { 0.0f.xx, float2(1.0f, 0.0f), float2(0.0f, 1.0f), float2(0.0f, 1.0f), float2(1.0f, 0.0f), 1.0f.xx };
static const _12 _116 = { 0.0f.xxxx, 0.0f.xx, 0.0f.xx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx };

cbuffer _16_15 : register(b0)
{
    _6 _15_m0 : packoffset(c0);
};


static float4 gl_Position;
static int gl_VertexIndex;
static float4 _66;
static float4 _69;
static float4 _71;
static float4 _73;
static float4 _75;
static float4 _77;
static float2 _81;
static float2 _83;
static float4 _84;
static float4 _85;
static float4 _86;
static float4 _87;
static float4 _88;

struct SPIRV_Cross_Input
{
    float4 _66 : TEXCOORD0;
    float4 _69 : TEXCOORD1;
    float4 _71 : TEXCOORD2;
    float4 _73 : TEXCOORD3;
    float4 _75 : TEXCOORD4;
    float4 _77 : TEXCOORD5;
    uint gl_VertexIndex : SV_VertexID;
};

struct SPIRV_Cross_Output
{
    float2 _81 : TEXCOORD0;
    nointerpolation float2 _83 : TEXCOORD1;
    nointerpolation float4 _84 : TEXCOORD2;
    nointerpolation float4 _85 : TEXCOORD3;
    nointerpolation float4 _86 : TEXCOORD4;
    nointerpolation float4 _87 : TEXCOORD5;
    nointerpolation float4 _88 : TEXCOORD6;
    float4 gl_Position : SV_Position;
};

float2 _20(uint _19)
{
    return _28[min(_19, 5u)];
}

float4 _39(float2 _38)
{
    return float4(((_38.x / _15_m0._m0.x) * 2.0f) - 1.0f, 1.0f - ((_38.y / _15_m0._m0.y) * 2.0f), 0.0f, 1.0f);
}

void vert_main()
{
    bool _110 = false;
    float2 _103 = 0.0f.xx;
    _12 _114 = _116;
    bool _108 = false;
    float2 _101 = 0.0f.xx;
    bool _112 = false;
    bool _105 = false;
    _101 = _66.xy;
    _103 = _66.zw;
    float2 _120 = _103;
    if (any(bool2(_103.x > 2097152.0f.xx.x, _103.y > 2097152.0f.xx.y)))
    {
        if (!(_75.x >= 2.0f))
        {
            if (_75.x == 0.0f)
            {
                _110 = _75.y < 0.0f;
            }
            else
            {
                _110 = false;
            }
            if (_110)
            {
                _112 = all(bool4(_73.x == 0.0f.xxxx.x, _73.y == 0.0f.xxxx.y, _73.z == 0.0f.xxxx.z, _73.w == 0.0f.xxxx.w));
            }
            else
            {
                _112 = false;
            }
            _108 = _112;
        }
        else
        {
            _108 = true;
        }
        _105 = _108;
    }
    else
    {
        _105 = false;
    }
    if (_105)
    {
        float2 _156 = _15_m0._m0 + 1.0f.xx;
        _101 = clamp(_66.xy, (-1.0f).xx, _156);
        _103 = clamp(_66.xy + _66.zw, (-1.0f).xx, _156) - _101;
    }
    float2 _166 = _103 * 0.5f;
    float2 _168 = _101 + _166;
    float2 _174 = _168 + (((_20(uint(gl_VertexIndex)) * 2.0f) - 1.0f.xx) * (_166 + 1.0f.xx));
    _114._m0 = _39(_174);
    _114._m1 = _174 - _168;
    if (_75.x >= 2.0f)
    {
        _114._m2 = _120 * 0.5f;
    }
    else
    {
        _114._m2 = _166;
    }
    _114._m3 = _69;
    _114._m4 = _71;
    _114._m5 = _73;
    _114._m6 = _75;
    _114._m7 = _77;
    gl_Position = _114._m0;
    _81 = _114._m1;
    _83 = _114._m2;
    _84 = _114._m3;
    _85 = _114._m4;
    _86 = _114._m5;
    _87 = _114._m6;
    _88 = _114._m7;
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_VertexIndex = int(stage_input.gl_VertexIndex);
    _66 = stage_input._66;
    _69 = stage_input._69;
    _71 = stage_input._71;
    _73 = stage_input._73;
    _75 = stage_input._75;
    _77 = stage_input._77;
    vert_main();
    SPIRV_Cross_Output stage_output;
    stage_output.gl_Position = gl_Position;
    stage_output._81 = _81;
    stage_output._83 = _83;
    stage_output._84 = _84;
    stage_output._85 = _85;
    stage_output._86 = _86;
    stage_output._87 = _87;
    stage_output._88 = _88;
    return stage_output;
}
