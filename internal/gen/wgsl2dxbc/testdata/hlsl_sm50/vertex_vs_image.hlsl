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
    float4 _m7;
    float4 _m8;
};

static const float2 _27[6] = { 0.0f.xx, float2(1.0f, 0.0f), float2(0.0f, 1.0f), float2(0.0f, 1.0f), float2(1.0f, 0.0f), 1.0f.xx };
static const _11 _102 = { 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx };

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
static float4 _78;
static float4 _80;
static float4 _82;
static float4 _86;
static float4 _87;
static float4 _88;
static float4 _89;
static float4 _90;
static float4 _91;
static float4 _92;
static float4 _93;

struct SPIRV_Cross_Input
{
    float4 _65 : TEXCOORD0;
    float4 _68 : TEXCOORD1;
    float4 _70 : TEXCOORD2;
    float4 _72 : TEXCOORD3;
    float4 _74 : TEXCOORD4;
    float4 _76 : TEXCOORD5;
    float4 _78 : TEXCOORD6;
    float4 _80 : TEXCOORD7;
    float4 _82 : TEXCOORD8;
    uint gl_VertexIndex : SV_VertexID;
};

struct SPIRV_Cross_Output
{
    nointerpolation float4 _86 : TEXCOORD0;
    nointerpolation float4 _87 : TEXCOORD1;
    nointerpolation float4 _88 : TEXCOORD2;
    nointerpolation float4 _89 : TEXCOORD3;
    nointerpolation float4 _90 : TEXCOORD4;
    nointerpolation float4 _91 : TEXCOORD5;
    nointerpolation float4 _92 : TEXCOORD6;
    nointerpolation float4 _93 : TEXCOORD7;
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
    _11 _100 = _102;
    float2 _111 = _19(uint(gl_VertexIndex));
    if (!((uint(clamp(_76.z, 0.0f, 4294967040.0f)) & 32u) != 0u))
    {
        _100._m0 = _38((_65.xy - 1.0f.xx) + (_111 * (_65.zw + 2.0f.xx)));
        _100._m1 = _65;
        _100._m2 = _68;
    }
    else
    {
        _100._m0 = _38(lerp(_65.xy, _65.zw, _111));
        _100._m1 = _68;
        _100._m2 = _70;
    }
    _100._m3 = _72;
    _100._m4 = _74;
    _100._m5 = _76;
    _100._m6 = _78;
    _100._m7 = _80;
    _100._m8 = _82;
    gl_Position = _100._m0;
    _86 = _100._m1;
    _87 = _100._m2;
    _88 = _100._m3;
    _89 = _100._m4;
    _90 = _100._m5;
    _91 = _100._m6;
    _92 = _100._m7;
    _93 = _100._m8;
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
    _78 = stage_input._78;
    _80 = stage_input._80;
    _82 = stage_input._82;
    vert_main();
    SPIRV_Cross_Output stage_output;
    stage_output.gl_Position = gl_Position;
    stage_output._86 = _86;
    stage_output._87 = _87;
    stage_output._88 = _88;
    stage_output._89 = _89;
    stage_output._90 = _90;
    stage_output._91 = _91;
    stage_output._92 = _92;
    stage_output._93 = _93;
    return stage_output;
}
