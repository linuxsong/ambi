struct _6
{
    float2 _m0;
    float2 _m1;
};

struct _11
{
    float4 _m0;
    float2 _m1;
    float4 _m2;
    float2 _m3;
};

static const float2 _27[6] = { 0.0f.xx, float2(1.0f, 0.0f), float2(0.0f, 1.0f), float2(0.0f, 1.0f), float2(1.0f, 0.0f), 1.0f.xx };
static const _11 _83 = { 0.0f.xxxx, 0.0f.xx, 0.0f.xxxx, 0.0f.xx };

cbuffer _15_14 : register(b0)
{
    _6 _14_m0 : packoffset(c0);
};


static float4 gl_Position;
static int gl_VertexIndex;
static float4 _65;
static float4 _68;
static float4 _70;
static float2 _74;
static float4 _76;
static float2 _77;

struct SPIRV_Cross_Input
{
    float4 _65 : TEXCOORD0;
    float4 _68 : TEXCOORD1;
    float4 _70 : TEXCOORD2;
    uint gl_VertexIndex : SV_VertexID;
};

struct SPIRV_Cross_Output
{
    float2 _74 : TEXCOORD0;
    nointerpolation float4 _76 : TEXCOORD1;
    nointerpolation float2 _77 : TEXCOORD2;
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
    _11 _81 = _83;
    float2 _85 = _19(uint(gl_VertexIndex));
    _81._m0 = _38(_65.xy + (_85 * _65.zw));
    _81._m1 = _68.xy + (_85 * _65.zw);
    _81._m2 = _70;
    _81._m3 = _68.zw;
    gl_Position = _81._m0;
    _74 = _81._m1;
    _76 = _81._m2;
    _77 = _81._m3;
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_VertexIndex = int(stage_input.gl_VertexIndex);
    _65 = stage_input._65;
    _68 = stage_input._68;
    _70 = stage_input._70;
    vert_main();
    SPIRV_Cross_Output stage_output;
    stage_output.gl_Position = gl_Position;
    stage_output._74 = _74;
    stage_output._76 = _76;
    stage_output._77 = _77;
    return stage_output;
}
