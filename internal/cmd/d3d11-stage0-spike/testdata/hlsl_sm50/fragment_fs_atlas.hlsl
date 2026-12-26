struct _8
{
    float4 _m0;
    float2 _m1;
    float4 _m2;
    float _m3;
};

Texture2D<float4> _11 : register(t0);

static float4 gl_FragCoord;
static float2 _18;
static float4 _21;
static float _23;
static float4 _26;

struct SPIRV_Cross_Input
{
    float2 _18 : TEXCOORD0;
    nointerpolation float4 _21 : TEXCOORD1;
    nointerpolation float _23 : TEXCOORD2;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _26 : SV_Target0;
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
    int2 _43 = int2(clamp(floor(_14._m1), (-2147483648.0f).xx, 2147483520.0f.xx));
    int _46;
    spvTextureSize(_11, 0u, _46);
    float4 _56;
    if (uint(0) < uint(int(_46)))
    {
        uint _50_dummy_parameter;
        int2 _50 = int2(spvTextureSize(_11, uint(0), _50_dummy_parameter));
        if (all(bool2(uint(_43.x) < uint(_50.x), uint(_43.y) < uint(_50.y))))
        {
            _56 = _11.Load(int3(_43, 0));
        }
        else
        {
            _56 = 0.0f.xxxx;
        }
    }
    else
    {
        _56 = 0.0f.xxxx;
    }
    _26 = float4(_56.x, 0.0f, 0.0f, 1.0f);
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
    stage_output._26 = _26;
    return stage_output;
}
