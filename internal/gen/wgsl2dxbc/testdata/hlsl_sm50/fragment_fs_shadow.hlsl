struct _11
{
    float4 _m0;
    float4 _m1;
    float4 _m2;
    float4 _m3;
    float4 _m4;
};

Texture2D<float4> _14 : register(t1);

static float4 gl_FragCoord;
static float4 _580;
static float4 _582;
static float4 _584;
static float4 _586;
static float4 _588;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _580 : TEXCOORD0;
    nointerpolation float4 _582 : TEXCOORD1;
    nointerpolation float4 _584 : TEXCOORD2;
    nointerpolation float4 _586 : TEXCOORD3;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _588 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float _512(float _508, float _509, float _510, float _511)
{
    if (_508 < _510)
    {
        float _518 = _510 - _508;
        return _510 - sqrt(max(0.0f, (_510 * _510) - (_518 * _518)));
    }
    if (_509 < _511)
    {
        float _528 = _511 - _509;
        return _511 - sqrt(max(0.0f, (_511 * _511) - (_528 * _528)));
    }
    return 0.0f;
}

float2 _480(float2 _479)
{
    float2 _492 = sign(_479);
    float2 _494 = min(abs(_479), 8.0f.xx);
    float2 _502 = 1.0f.xx + ((0.2783930003643035888671875f.xx + ((0.23038899898529052734375f.xx + ((0.0009720000089146196842193603515625f.xx + (_494 * 0.07810799777507781982421875f)) * _494)) * _494)) * _494);
    float2 _503 = _502 * _502;
    return _492 - (_492 / (_503 * _503));
}

float _541(float _536, float _537, float _538, float4 _539, float2 _540)
{
    float _547 = _537 + _540.y;
    float _549 = _540.y - _537;
    float _555 = (-_540.x) + _512(_547, _549, _539.x, _539.w);
    float _560 = _540.x - _512(_547, _549, _539.y, _539.z);
    if (_560 <= _555)
    {
        return 0.0f;
    }
    float2 _571 = 0.5f.xx + (_480(float2(_536 - _560, _536 - _555) * (0.707106769084930419921875f / _538)) * 0.5f);
    return _571.y - _571.x;
}

float _465(float _463, float _464)
{
    return exp((-(_463 * _463)) / ((2.0f * _464) * _464)) / (2.5066282749176025390625f * _464);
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

float _331(float2 _329, float _330)
{
    float4 _344 = 1.0f.xxxx;
    uint _346 = 0u;
    int _349 = 0;
    uint2 _370 = uint2(4294967295u, 4294967295u);
    if (_330 < (-0.5f))
    {
        return 1.0f;
    }
    _346 = uint(clamp(_330 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _370.x, uint2(0u, 0u).y == _370.y)))
        {
            break;
        }
        _370 -= uint2(uint(_370.y == 0u), 1u);
        if (!(_349 < 32))
        {
            break;
        }
        int _389 = int(_346 >> 6u);
        int _393 = int((_346 & 63u) << 2u);
        int2 _394 = int2(_393, _389);
        int _396;
        spvTextureSize(_14, 0u, _396);
        float4 _405;
        if (uint(0) < uint(int(_396)))
        {
            uint _400_dummy_parameter;
            int2 _400 = int2(spvTextureSize(_14, uint(0), _400_dummy_parameter));
            if (all(bool2(uint(_394.x) < uint(_400.x), uint(_394.y) < uint(_400.y))))
            {
                _405 = _14.Load(int3(_394, 0));
            }
            else
            {
                _405 = 0.0f.xxxx;
            }
        }
        else
        {
            _405 = 0.0f.xxxx;
        }
        int2 _407 = int2(_393 + 1, _389);
        int _408;
        spvTextureSize(_14, 0u, _408);
        float4 _417;
        if (uint(0) < uint(int(_408)))
        {
            uint _412_dummy_parameter;
            int2 _412 = int2(spvTextureSize(_14, uint(0), _412_dummy_parameter));
            if (all(bool2(uint(_407.x) < uint(_412.x), uint(_407.y) < uint(_412.y))))
            {
                _417 = _14.Load(int3(_407, 0));
            }
            else
            {
                _417 = 0.0f.xxxx;
            }
        }
        else
        {
            _417 = 0.0f.xxxx;
        }
        int2 _419 = int2(_393 + 2, _389);
        int _420;
        spvTextureSize(_14, 0u, _420);
        float4 _429;
        if (uint(0) < uint(int(_420)))
        {
            uint _424_dummy_parameter;
            int2 _424 = int2(spvTextureSize(_14, uint(0), _424_dummy_parameter));
            if (all(bool2(uint(_419.x) < uint(_424.x), uint(_419.y) < uint(_424.y))))
            {
                _429 = _14.Load(int3(_419, 0));
            }
            else
            {
                _429 = 0.0f.xxxx;
            }
        }
        else
        {
            _429 = 0.0f.xxxx;
        }
        int2 _431 = int2(_393 + 3, _389);
        int _432;
        spvTextureSize(_14, 0u, _432);
        float4 _441;
        if (uint(0) < uint(int(_432)))
        {
            uint _436_dummy_parameter;
            int2 _436 = int2(spvTextureSize(_14, uint(0), _436_dummy_parameter));
            if (all(bool2(uint(_431.x) < uint(_436.x), uint(_431.y) < uint(_436.y))))
            {
                _441 = _14.Load(int3(_431, 0));
            }
            else
            {
                _441 = 0.0f.xxxx;
            }
        }
        else
        {
            _441 = 0.0f.xxxx;
        }
        _344 = min(_344, _242(_329, _405, _417, _429));
        if (all(bool4(_344.x <= 0.0f.xxxx.x, _344.y <= 0.0f.xxxx.y, _344.z <= 0.0f.xxxx.z, _344.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_441.x < (-0.5f))
        {
            break;
        }
        _346 = uint(clamp(_441.x + 0.5f, 0.0f, 4294967040.0f));
        _349++;
        continue;
    }
    return dot(_344, 0.25f.xxxx);
}

void frag_main()
{
    float _596 = 0.0f;
    float _598 = 0.0f;
    int _599 = 0;
    uint2 _639 = uint2(4294967295u, 4294967295u);
    _11 _576 = { gl_FragCoord, _580, _582, _584, _586 };
    float2 _603 = _576._m1.zw * 0.5f;
    float2 _609 = _576._m0.xy - (_576._m1.xy + _603);
    float4 _620 = clamp(_576._m3, 0.0f.xxxx, max(min(_576._m1.z, _576._m1.w), 0.0f).xxxx);
    float _623 = _609.y - _603.y;
    float _626 = _609.y + _603.y;
    float _628 = clamp((-3.0f) * _576._m4.x, _623, _626);
    float _632 = (clamp(3.0f * _576._m4.x, _623, _626) - _628) / 4.0f;
    _596 = _628 + (_632 * 0.5f);
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _639.x, uint2(0u, 0u).y == _639.y)))
        {
            break;
        }
        _639 -= uint2(uint(_639.y == 0u), 1u);
        if (!(_599 < 4))
        {
            break;
        }
        _598 += ((_541(_609.x, _609.y - _596, _576._m4.x, _620, _603) * _465(_596, _576._m4.x)) * _632);
        _596 += _632;
        _599++;
        continue;
    }
    _598 = clamp(_598, 0.0f, 1.0f) * _331(_576._m0.xy, _576._m4.y);
    _588 = float4(_576._m2.xyz, _576._m2.w * _598);
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _580 = stage_input._580;
    _582 = stage_input._582;
    _584 = stage_input._584;
    _586 = stage_input._586;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._588 = _588;
    return stage_output;
}
