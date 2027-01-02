struct _8
{
    float4 _m0;
    float2 _m1;
    float4 _m2;
    float2 _m3;
};

Texture2D<float4> _11 : register(t0);

static float4 gl_FragCoord;
static float2 _18;
static float4 _21;
static float2 _23;
static float4 _25;

struct SPIRV_Cross_Input
{
    float2 _18 : TEXCOORD0;
    nointerpolation float4 _21 : TEXCOORD1;
    nointerpolation float2 _23 : TEXCOORD2;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _25 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

void frag_main()
{
    _8 _14 = { gl_FragCoord, _18, _21, _23 };
    int2 _42 = int2(clamp(floor(_14._m1), (-2147483648.0f).xx, 2147483520.0f.xx));
    int _45;
    spvTextureSize(_11, 0u, _45);
    float4 _55;
    if (uint(0) < uint(int(_45)))
    {
        uint _49_dummy_parameter;
        int2 _49 = int2(spvTextureSize(_11, uint(0), _49_dummy_parameter));
        if (all(bool2(uint(_42.x) < uint(_49.x), uint(_42.y) < uint(_49.y))))
        {
            _55 = _11.Load(int3(_42, 0));
        }
        else
        {
            _55 = 0.0f.xxxx;
        }
    }
    else
    {
        _55 = 0.0f.xxxx;
    }
    _25 = float4(_55.x, 0.0f, 0.0f, 1.0f);
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _18 = stage_input._18;
    _21 = stage_input._21;
    _23 = stage_input._23;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._25 = _25;
    return stage_output;
}
