struct _6
{
    float2 _m0;
    float2 _m1;
};

struct _11
{
    float4 _m0;
    float2 _m1;
    float2 _m2;
    float4 _m3;
    float4 _m4;
    float4 _m5;
    float _m6;
};

static const float2 _27[6] = { 0.0f.xx, float2(1.0f, 0.0f), float2(0.0f, 1.0f), float2(0.0f, 1.0f), float2(1.0f, 0.0f), 1.0f.xx };
static const _11 _91 = { 0.0f.xxxx, 0.0f.xx, 0.0f.xx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f };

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
static float2 _78;
static float2 _80;
static float4 _81;
static float4 _82;
static float4 _83;
static float _84;

struct SPIRV_Cross_Input
{
    float4 _65 : TEXCOORD0;
    float4 _68 : TEXCOORD1;
    float4 _70 : TEXCOORD2;
    float4 _72 : TEXCOORD3;
    float4 _74 : TEXCOORD4;
    uint gl_VertexIndex : SV_VertexID;
};

struct SPIRV_Cross_Output
{
    float2 _78 : TEXCOORD0;
    float2 _80 : TEXCOORD1;
    nointerpolation float4 _81 : TEXCOORD2;
    nointerpolation float4 _82 : TEXCOORD3;
    nointerpolation float4 _83 : TEXCOORD4;
    nointerpolation float _84 : TEXCOORD5;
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
    _11 _89 = _91;
    _89._m2 = _19(uint(gl_VertexIndex)) * _65.zw;
    _89._m0 = _38(_65.xy + _89._m2);
    _89._m1 = _68.xy + _89._m2;
    _89._m3 = _70;
    _89._m4 = _72;
    _89._m5 = _74;
    _89._m6 = _68.z;
    gl_Position = _89._m0;
    _78 = _89._m1;
    _80 = _89._m2;
    _81 = _89._m3;
    _82 = _89._m4;
    _83 = _89._m5;
    _84 = _89._m6;
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_VertexIndex = int(stage_input.gl_VertexIndex);
    _65 = stage_input._65;
    _68 = stage_input._68;
    _70 = stage_input._70;
    _72 = stage_input._72;
    _74 = stage_input._74;
    vert_main();
    SPIRV_Cross_Output stage_output;
    stage_output.gl_Position = gl_Position;
    stage_output._78 = _78;
    stage_output._80 = _80;
    stage_output._81 = _81;
    stage_output._82 = _82;
    stage_output._83 = _83;
    stage_output._84 = _84;
    return stage_output;
}
