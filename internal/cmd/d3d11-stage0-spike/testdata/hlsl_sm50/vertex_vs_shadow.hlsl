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
};

static const float2 _27[6] = { 0.0f.xx, float2(1.0f, 0.0f), float2(0.0f, 1.0f), float2(0.0f, 1.0f), float2(1.0f, 0.0f), 1.0f.xx };
static const _11 _86 = { 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx };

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
static float4 _76;
static float4 _77;
static float4 _78;
static float4 _79;

struct SPIRV_Cross_Input
{
    float4 _65 : TEXCOORD0;
    float4 _68 : TEXCOORD1;
    float4 _70 : TEXCOORD2;
    float4 _72 : TEXCOORD3;
    uint gl_VertexIndex : SV_VertexID;
};

struct SPIRV_Cross_Output
{
    nointerpolation float4 _76 : TEXCOORD0;
    nointerpolation float4 _77 : TEXCOORD1;
    nointerpolation float4 _78 : TEXCOORD2;
    nointerpolation float4 _79 : TEXCOORD3;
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
    _11 _84 = _86;
    float2 _91 = ((3.0f * _72.x) + 1.0f).xx;
    _84._m0 = _38((_65.xy - _91) + (_19(uint(gl_VertexIndex)) * (_65.zw + (_91 * 2.0f))));
    _84._m1 = _65;
    _84._m2 = _68;
    _84._m3 = _70;
    _84._m4 = _72;
    gl_Position = _84._m0;
    _76 = _84._m1;
    _77 = _84._m2;
    _78 = _84._m3;
    _79 = _84._m4;
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_VertexIndex = int(stage_input.gl_VertexIndex);
    _65 = stage_input._65;
    _68 = stage_input._68;
    _70 = stage_input._70;
    _72 = stage_input._72;
    vert_main();
    SPIRV_Cross_Output stage_output;
    stage_output.gl_Position = gl_Position;
    stage_output._76 = _76;
    stage_output._77 = _77;
    stage_output._78 = _78;
    stage_output._79 = _79;
    return stage_output;
}
