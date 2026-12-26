struct _10
{
    float4 _m0;
    float2 _m1;
    float2 _m2;
    float4 _m3;
    float4 _m4;
    float4 _m5;
    float _m6;
};

Texture2D<float4> _13 : register(t1);
Texture2D<float4> _15 : register(t0);

static float4 gl_FragCoord;
static float2 _490;
static float2 _493;
static float4 _495;
static float4 _497;
static float4 _499;
static float _501;
static float4 _504;

struct SPIRV_Cross_Input
{
    float2 _490 : TEXCOORD0;
    float2 _493 : TEXCOORD1;
    nointerpolation float4 _495 : TEXCOORD2;
    nointerpolation float4 _497 : TEXCOORD3;
    nointerpolation float4 _499 : TEXCOORD4;
    nointerpolation float _501 : TEXCOORD5;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _504 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

int _328(int _330, int _331)
{
    return _330 / (((_331 == 0) || ((_330 == int(0x80000000)) && (_331 == (-1)))) ? 1 : _331);
}

int _344(int _345, int _346)
{
    return _345 - (((_346 == 0) || ((_345 == int(0x80000000)) && (_346 == (-1)))) ? 1 : _346) * (_345 / (((_346 == 0) || ((_345 == int(0x80000000)) && (_346 == (-1)))) ? 1 : _346));
}

float _130(float2 _127, float2 _128, float _129)
{
    float4 _142 = float4(_128, _127);
    bool _145 = all(bool4(_142.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _142.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _142.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _142.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    bool2 _148 = _145.xx;
    float2 _146 = float2(_148.x ? _128.x : 1.0f.xx.x, _148.y ? _128.y : 1.0f.xx.y);
    bool2 _150 = _145.xx;
    float2 _151 = float2(_150.x ? _127.x : 1.0f.xx.x, _150.y ? _127.y : 1.0f.xx.y) / _146;
    float _152 = length(_151);
    float _154 = length(_151 / _146);
    bool _156 = _145 ? (_154 > 0.0f) : false;
    return _156 ? max(_129, ((_152 - 1.0f) * _152) / (_156 ? _154 : 1.0f)) : _129;
}

float _168(float2 _164, float2 _165, float4 _166, float4 _167)
{
    float _171 = 0.0f;
    float2 _176 = _165 - _167.yz;
    float4 _184 = clamp(_166, 0.0f.xxxx, max(min(_165.x, _165.y), 0.0f).xxxx);
    float2 _187 = max(_167.wx - _164, _164 - _176);
    _171 = max(_187.x, _187.y);
    float2 _194 = _184.x.xx - _167.wx;
    _171 = _130((_167.wx - _164) + _194, _194, _171);
    float2 _202 = _184.y.xx - _167.yx;
    _171 = _130(float2(_164.x - _176.x, _167.wx.y - _164.y) + _202, _202, _171);
    float2 _216 = _184.z.xx - _167.yz;
    _171 = _130((_164 - _176) + _216, _216, _171);
    float2 _224 = _184.w.xx - _167.wz;
    _171 = _130(float2(_167.wx.x - _164.x, _164.y - _176.y) + _224, _224, _171);
    return any(bool2(_176.x <= _167.wx.x, _176.y <= _167.wx.y)) ? 1000000000.0f : _171;
}

float _20(float2 _17, float2 _18, float4 _19)
{
    float _26 = 0.0f;
    float4 _35 = clamp(_19, 0.0f.xxxx, max(min(_18.x, _18.y), 0.0f).xxxx);
    float2 _38 = max(-_17, _17 - _18);
    _26 = length(max(_38, 0.0f.xx)) + min(max(_38.x, _38.y), 0.0f);
    float2 _48 = _35.x.xx - _17;
    float3 _52 = float3(_35.x, _48);
    _26 = all(bool3(_52.x > 0.0f.xxx.x, _52.y > 0.0f.xxx.y, _52.z > 0.0f.xxx.z)) ? max(_26, length(_48) - _35.x) : _26;
    float2 _72 = float2(_17.x - (_18.x - _35.y), _35.y - _17.y);
    float3 _76 = float3(_35.y, _72);
    _26 = all(bool3(_76.x > 0.0f.xxx.x, _76.y > 0.0f.xxx.y, _76.z > 0.0f.xxx.z)) ? max(_26, length(_72) - _35.y) : _26;
    float2 _89 = _17 - (_18 - _35.z.xx);
    float3 _93 = float3(_35.z, _89);
    _26 = all(bool3(_93.x > 0.0f.xxx.x, _93.y > 0.0f.xxx.y, _93.z > 0.0f.xxx.z)) ? max(_26, length(_89) - _35.z) : _26;
    float2 _111 = float2(_35.w - _17.x, _17.y - (_18.y - _35.w));
    float3 _115 = float3(_35.w, _111);
    _26 = all(bool3(_115.x > 0.0f.xxx.x, _115.y > 0.0f.xxx.y, _115.z > 0.0f.xxx.z)) ? max(_26, length(_111) - _35.w) : _26;
    return _26;
}

float4 _242(float2 _238, float4 _239, float4 _240, float4 _241)
{
    if (all(bool4(_240.x <= 0.0f.xxxx.x, _240.y <= 0.0f.xxxx.y, _240.z <= 0.0f.xxxx.z, _240.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_241.x > 0.0f.xxxx.x, _241.y > 0.0f.xxxx.y, _241.z > 0.0f.xxxx.z, _241.w > 0.0f.xxxx.w)))
    {
        float2 _268 = _238 - _239.xy;
        float2 _272 = _239.zw - _241.yz;
        if (any(bool2(_272.x <= _241.wx.x, _272.y <= _241.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _279 = max(_241.wx - _268, _268 - _272);
        if (max(_279.x, _279.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_168(_268 + float2(-0.375f, -0.125f), _239.zw, _240, _241), _168(_268 + float2(0.125f, -0.375f), _239.zw, _240, _241), _168(_268 + float2(0.375f, 0.125f), _239.zw, _240, _241), _168(_268 + float2(-0.125f, 0.375f), _239.zw, _240, _241)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _303 = _238 - _239.xy;
    float _305 = _20(_303, _239.zw, _240);
    if (_305 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_305 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_20(_303 + float2(-0.375f, -0.125f), _239.zw, _240), _20(_303 + float2(0.125f, -0.375f), _239.zw, _240), _20(_303 + float2(0.375f, 0.125f), _239.zw, _240), _20(_303 + float2(-0.125f, 0.375f), _239.zw, _240)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _358(float2 _356, float _357)
{
    float4 _368 = 1.0f.xxxx;
    int _370 = 0;
    int _373 = 0;
    uint2 _395 = uint2(4294967295u, 4294967295u);
    if (_357 < (-0.5f))
    {
        return 1.0f;
    }
    _370 = int(clamp(_357 + 0.5f, -2147483648.0f, 2147483520.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _395.x, uint2(0u, 0u).y == _395.y)))
        {
            break;
        }
        _395 -= uint2(uint(_395.y == 0u), 1u);
        if (!(_373 < 32))
        {
            break;
        }
        int _413 = _328(_370, 64);
        int _416 = _344(_370, 64) * 4;
        int2 _417 = int2(_416, _413);
        int _419;
        spvTextureSize(_13, 0u, _419);
        float4 _428;
        if (uint(0) < uint(int(_419)))
        {
            uint _423_dummy_parameter;
            int2 _423 = int2(spvTextureSize(_13, uint(0), _423_dummy_parameter));
            if (all(bool2(uint(_417.x) < uint(_423.x), uint(_417.y) < uint(_423.y))))
            {
                _428 = _13.Load(int3(_417, 0));
            }
            else
            {
                _428 = 0.0f.xxxx;
            }
        }
        else
        {
            _428 = 0.0f.xxxx;
        }
        int2 _430 = int2(_416 + 1, _413);
        int _431;
        spvTextureSize(_13, 0u, _431);
        float4 _440;
        if (uint(0) < uint(int(_431)))
        {
            uint _435_dummy_parameter;
            int2 _435 = int2(spvTextureSize(_13, uint(0), _435_dummy_parameter));
            if (all(bool2(uint(_430.x) < uint(_435.x), uint(_430.y) < uint(_435.y))))
            {
                _440 = _13.Load(int3(_430, 0));
            }
            else
            {
                _440 = 0.0f.xxxx;
            }
        }
        else
        {
            _440 = 0.0f.xxxx;
        }
        int2 _442 = int2(_416 + 2, _413);
        int _443;
        spvTextureSize(_13, 0u, _443);
        float4 _452;
        if (uint(0) < uint(int(_443)))
        {
            uint _447_dummy_parameter;
            int2 _447 = int2(spvTextureSize(_13, uint(0), _447_dummy_parameter));
            if (all(bool2(uint(_442.x) < uint(_447.x), uint(_442.y) < uint(_447.y))))
            {
                _452 = _13.Load(int3(_442, 0));
            }
            else
            {
                _452 = 0.0f.xxxx;
            }
        }
        else
        {
            _452 = 0.0f.xxxx;
        }
        int2 _454 = int2(_416 + 3, _413);
        int _455;
        spvTextureSize(_13, 0u, _455);
        float4 _464;
        if (uint(0) < uint(int(_455)))
        {
            uint _459_dummy_parameter;
            int2 _459 = int2(spvTextureSize(_13, uint(0), _459_dummy_parameter));
            if (all(bool2(uint(_454.x) < uint(_459.x), uint(_454.y) < uint(_459.y))))
            {
                _464 = _13.Load(int3(_454, 0));
            }
            else
            {
                _464 = 0.0f.xxxx;
            }
        }
        else
        {
            _464 = 0.0f.xxxx;
        }
        _368 = min(_368, _242(_356, _428, _440, _452));
        if (all(bool4(_368.x <= 0.0f.xxxx.x, _368.y <= 0.0f.xxxx.y, _368.z <= 0.0f.xxxx.z, _368.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_464.x < (-0.5f))
        {
            break;
        }
        _370 = int(clamp(_464.x + 0.5f, -2147483648.0f, 2147483520.0f));
        _373++;
        continue;
    }
    return dot(_368, 0.25f.xxxx);
}

void frag_main()
{
    _10 _486 = { gl_FragCoord, _490, _493, _495, _497, _499, _501 };
    int2 _516 = int2(clamp(floor(_486._m1), (-2147483648.0f).xx, 2147483520.0f.xx));
    int _517;
    spvTextureSize(_15, 0u, _517);
    float4 _526;
    if (uint(0) < uint(int(_517)))
    {
        uint _521_dummy_parameter;
        int2 _521 = int2(spvTextureSize(_15, uint(0), _521_dummy_parameter));
        if (all(bool2(uint(_516.x) < uint(_521.x), uint(_516.y) < uint(_521.y))))
        {
            _526 = _15.Load(int3(_516, 0));
        }
        else
        {
            _526 = 0.0f.xxxx;
        }
    }
    else
    {
        _526 = 0.0f.xxxx;
    }
    _504 = lerp(_486._m4, _486._m5, clamp((_486._m3.x + (_486._m2.x * _486._m3.y)) + (_486._m2.y * _486._m3.z), 0.0f, 1.0f).xxxx) * ((_526.x * _486._m3.w) * _358(_486._m0.xy, _486._m6));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _490 = stage_input._490;
    _493 = stage_input._493;
    _495 = stage_input._495;
    _497 = stage_input._497;
    _499 = stage_input._499;
    _501 = stage_input._501;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._504 = _504;
    return stage_output;
}
