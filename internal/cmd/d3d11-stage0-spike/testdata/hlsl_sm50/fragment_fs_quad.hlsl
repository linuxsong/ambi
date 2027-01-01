struct _11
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

Texture2D<float4> _14 : register(t1);

static float4 gl_FragCoord;
static float2 _489;
static float2 _492;
static float4 _494;
static float4 _496;
static float4 _498;
static float4 _500;
static float4 _502;
static float4 _504;

struct SPIRV_Cross_Input
{
    float2 _489 : TEXCOORD0;
    nointerpolation float2 _492 : TEXCOORD1;
    nointerpolation float4 _494 : TEXCOORD2;
    nointerpolation float4 _496 : TEXCOORD3;
    nointerpolation float4 _498 : TEXCOORD4;
    nointerpolation float4 _500 : TEXCOORD5;
    nointerpolation float4 _502 : TEXCOORD6;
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

float _242(float2 _238, float4 _239, float4 _240, float4 _241)
{
    return _168(_238 - _239.xy, _239.zw, _240, _241);
}

float _254(float2 _250, float4 _251, float4 _252, float4 _253)
{
    return clamp(0.5f - _242(_250, _251, _252, _253), 0.0f, 1.0f);
}

float4 _265(float2 _261, float4 _262, float4 _263, float4 _264)
{
    if (all(bool4(_263.x <= 0.0f.xxxx.x, _263.y <= 0.0f.xxxx.y, _263.z <= 0.0f.xxxx.z, _263.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_264.x > 0.0f.xxxx.x, _264.y > 0.0f.xxxx.y, _264.z > 0.0f.xxxx.z, _264.w > 0.0f.xxxx.w)))
    {
        float2 _290 = _261 - _262.xy;
        float2 _294 = _262.zw - _264.yz;
        if (any(bool2(_294.x <= _264.wx.x, _294.y <= _264.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _301 = max(_264.wx - _290, _290 - _294);
        if (max(_301.x, _301.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_168(_290 + float2(-0.375f, -0.125f), _262.zw, _263, _264), _168(_290 + float2(0.125f, -0.375f), _262.zw, _263, _264), _168(_290 + float2(0.375f, 0.125f), _262.zw, _263, _264), _168(_290 + float2(-0.125f, 0.375f), _262.zw, _263, _264)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _325 = _261 - _262.xy;
    float _327 = _20(_325, _262.zw, _263);
    if (_327 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_327 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_20(_325 + float2(-0.375f, -0.125f), _262.zw, _263), _20(_325 + float2(0.125f, -0.375f), _262.zw, _263), _20(_325 + float2(0.375f, 0.125f), _262.zw, _263), _20(_325 + float2(-0.125f, 0.375f), _262.zw, _263)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _353(float2 _351, float _352)
{
    float4 _366 = 1.0f.xxxx;
    uint _368 = 0u;
    int _371 = 0;
    uint2 _392 = uint2(4294967295u, 4294967295u);
    if (_352 < (-0.5f))
    {
        return 1.0f;
    }
    _368 = uint(clamp(_352 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _392.x, uint2(0u, 0u).y == _392.y)))
        {
            break;
        }
        _392 -= uint2(uint(_392.y == 0u), 1u);
        if (!(_371 < 32))
        {
            break;
        }
        int _411 = int(_368 >> 6u);
        int _415 = int((_368 & 63u) << 2u);
        int2 _416 = int2(_415, _411);
        int _418;
        spvTextureSize(_14, 0u, _418);
        float4 _427;
        if (uint(0) < uint(int(_418)))
        {
            uint _422_dummy_parameter;
            int2 _422 = int2(spvTextureSize(_14, uint(0), _422_dummy_parameter));
            if (all(bool2(uint(_416.x) < uint(_422.x), uint(_416.y) < uint(_422.y))))
            {
                _427 = _14.Load(int3(_416, 0));
            }
            else
            {
                _427 = 0.0f.xxxx;
            }
        }
        else
        {
            _427 = 0.0f.xxxx;
        }
        int2 _429 = int2(_415 + 1, _411);
        int _430;
        spvTextureSize(_14, 0u, _430);
        float4 _439;
        if (uint(0) < uint(int(_430)))
        {
            uint _434_dummy_parameter;
            int2 _434 = int2(spvTextureSize(_14, uint(0), _434_dummy_parameter));
            if (all(bool2(uint(_429.x) < uint(_434.x), uint(_429.y) < uint(_434.y))))
            {
                _439 = _14.Load(int3(_429, 0));
            }
            else
            {
                _439 = 0.0f.xxxx;
            }
        }
        else
        {
            _439 = 0.0f.xxxx;
        }
        int2 _441 = int2(_415 + 2, _411);
        int _442;
        spvTextureSize(_14, 0u, _442);
        float4 _451;
        if (uint(0) < uint(int(_442)))
        {
            uint _446_dummy_parameter;
            int2 _446 = int2(spvTextureSize(_14, uint(0), _446_dummy_parameter));
            if (all(bool2(uint(_441.x) < uint(_446.x), uint(_441.y) < uint(_446.y))))
            {
                _451 = _14.Load(int3(_441, 0));
            }
            else
            {
                _451 = 0.0f.xxxx;
            }
        }
        else
        {
            _451 = 0.0f.xxxx;
        }
        int2 _453 = int2(_415 + 3, _411);
        int _454;
        spvTextureSize(_14, 0u, _454);
        float4 _463;
        if (uint(0) < uint(int(_454)))
        {
            uint _458_dummy_parameter;
            int2 _458 = int2(spvTextureSize(_14, uint(0), _458_dummy_parameter));
            if (all(bool2(uint(_453.x) < uint(_458.x), uint(_453.y) < uint(_458.y))))
            {
                _463 = _14.Load(int3(_453, 0));
            }
            else
            {
                _463 = 0.0f.xxxx;
            }
        }
        else
        {
            _463 = 0.0f.xxxx;
        }
        _366 = min(_366, _265(_351, _427, _439, _451));
        if (all(bool4(_366.x <= 0.0f.xxxx.x, _366.y <= 0.0f.xxxx.y, _366.z <= 0.0f.xxxx.z, _366.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_463.x < (-0.5f))
        {
            break;
        }
        _368 = uint(clamp(_463.x + 0.5f, 0.0f, 4294967040.0f));
        _371++;
        continue;
    }
    return dot(_366, 0.25f.xxxx);
}

void frag_main()
{
    float _514 = 1.0f;
    float _517 = 0.0f;
    float _512 = 0.0f;
    float _515 = 0.0f;
    _11 _485 = { gl_FragCoord, _489, _492, _494, _496, _498, _500, _502 };
    if (_485._m6.x >= 2.0f)
    {
        float2 _532 = abs(_485._m0.xy - _485._m6.zw);
        float _535 = max(_532.x, _532.y);
        float _538 = min(_532.x, _532.y);
        _515 = -_485._m2.x;
        if (_535 > 0.0f)
        {
            _515 = (_535 - _485._m2.x) + ((_538 * _538) / (sqrt((_535 * _535) + (_538 * _538)) + _535));
        }
        _512 = clamp(0.5f - _515, 0.0f, 1.0f);
        if (_485._m6.x >= 3.0f)
        {
            if ((_485._m2.x - _485._m7.x) > 0.0f)
            {
                _517 = clamp(0.5f - (_515 + _485._m7.x), 0.0f, 1.0f);
            }
            _514 = min(_512, _517) / max(_512, 9.9999999392252902907785028219223e-09f);
        }
    }
    else
    {
        float2 _579 = _485._m2 * 2.0f;
        _512 = clamp(0.5f - _20(_485._m1 + _485._m2, _579, _485._m5), 0.0f, 1.0f);
        if (_485._m6.x > 0.0f)
        {
            _514 = min(_512, _254(_485._m1, float4(-_485._m2, _579), _485._m5, _485._m7)) / max(_512, 9.9999999392252902907785028219223e-09f);
        }
    }
    float _620 = lerp(_485._m4.w, _485._m3.w, _514);
    float _627 = _512 * _353(_485._m0.xy, _485._m6.y);
    if ((_620 * _627) <= 0.0f)
    {
        _504 = 0.0f.xxxx;
        return;
    }
    _504 = float4(lerp(_485._m4.xyz * _485._m4.w, _485._m3.xyz * _485._m3.w, _514.xxx) / _620.xxx, _620 * _627);
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _489 = stage_input._489;
    _492 = stage_input._492;
    _494 = stage_input._494;
    _496 = stage_input._496;
    _498 = stage_input._498;
    _500 = stage_input._500;
    _502 = stage_input._502;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._504 = _504;
    return stage_output;
}
