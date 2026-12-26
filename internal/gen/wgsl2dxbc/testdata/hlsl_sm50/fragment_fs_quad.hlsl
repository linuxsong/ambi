struct _10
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

Texture2D<float4> _13 : register(t1);

static float4 gl_FragCoord;
static float2 _511;
static float2 _514;
static float4 _516;
static float4 _518;
static float4 _520;
static float4 _522;
static float4 _524;
static float4 _526;

struct SPIRV_Cross_Input
{
    float2 _511 : TEXCOORD0;
    nointerpolation float2 _514 : TEXCOORD1;
    nointerpolation float4 _516 : TEXCOORD2;
    nointerpolation float4 _518 : TEXCOORD3;
    nointerpolation float4 _520 : TEXCOORD4;
    nointerpolation float4 _522 : TEXCOORD5;
    nointerpolation float4 _524 : TEXCOORD6;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _526 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float _19(float2 _16, float2 _17, float4 _18)
{
    float _25 = 0.0f;
    float4 _34 = clamp(_18, 0.0f.xxxx, max(min(_17.x, _17.y), 0.0f).xxxx);
    float2 _37 = max(-_16, _16 - _17);
    _25 = length(max(_37, 0.0f.xx)) + min(max(_37.x, _37.y), 0.0f);
    float2 _47 = _34.x.xx - _16;
    float3 _51 = float3(_34.x, _47);
    _25 = all(bool3(_51.x > 0.0f.xxx.x, _51.y > 0.0f.xxx.y, _51.z > 0.0f.xxx.z)) ? max(_25, length(_47) - _34.x) : _25;
    float2 _71 = float2(_16.x - (_17.x - _34.y), _34.y - _16.y);
    float3 _75 = float3(_34.y, _71);
    _25 = all(bool3(_75.x > 0.0f.xxx.x, _75.y > 0.0f.xxx.y, _75.z > 0.0f.xxx.z)) ? max(_25, length(_71) - _34.y) : _25;
    float2 _88 = _16 - (_17 - _34.z.xx);
    float3 _92 = float3(_34.z, _88);
    _25 = all(bool3(_92.x > 0.0f.xxx.x, _92.y > 0.0f.xxx.y, _92.z > 0.0f.xxx.z)) ? max(_25, length(_88) - _34.z) : _25;
    float2 _110 = float2(_34.w - _16.x, _16.y - (_17.y - _34.w));
    float3 _114 = float3(_34.w, _110);
    _25 = all(bool3(_114.x > 0.0f.xxx.x, _114.y > 0.0f.xxx.y, _114.z > 0.0f.xxx.z)) ? max(_25, length(_110) - _34.w) : _25;
    return _25;
}

float _129(float2 _126, float2 _127, float _128)
{
    float4 _141 = float4(_127, _126);
    bool _144 = all(bool4(_141.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _141.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _141.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _141.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    bool2 _147 = _144.xx;
    float2 _145 = float2(_147.x ? _127.x : 1.0f.xx.x, _147.y ? _127.y : 1.0f.xx.y);
    bool2 _149 = _144.xx;
    float2 _150 = float2(_149.x ? _126.x : 1.0f.xx.x, _149.y ? _126.y : 1.0f.xx.y) / _145;
    float _151 = length(_150);
    float _153 = length(_150 / _145);
    bool _155 = _144 ? (_153 > 0.0f) : false;
    return _155 ? max(_128, ((_151 - 1.0f) * _151) / (_155 ? _153 : 1.0f)) : _128;
}

float _167(float2 _163, float2 _164, float4 _165, float4 _166)
{
    float _170 = 0.0f;
    float2 _175 = _164 - _166.yz;
    float4 _183 = clamp(_165, 0.0f.xxxx, max(min(_164.x, _164.y), 0.0f).xxxx);
    float2 _186 = max(_166.wx - _163, _163 - _175);
    _170 = max(_186.x, _186.y);
    float2 _193 = _183.x.xx - _166.wx;
    _170 = _129((_166.wx - _163) + _193, _193, _170);
    float2 _201 = _183.y.xx - _166.yx;
    _170 = _129(float2(_163.x - _175.x, _166.wx.y - _163.y) + _201, _201, _170);
    float2 _215 = _183.z.xx - _166.yz;
    _170 = _129((_163 - _175) + _215, _215, _170);
    float2 _223 = _183.w.xx - _166.wz;
    _170 = _129(float2(_166.wx.x - _163.x, _163.y - _175.y) + _223, _223, _170);
    return any(bool2(_175.x <= _166.wx.x, _175.y <= _166.wx.y)) ? 1000000000.0f : _170;
}

float _241(float2 _237, float4 _238, float4 _239, float4 _240)
{
    return _167(_237 - _238.xy, _238.zw, _239, _240);
}

float _253(float2 _249, float4 _250, float4 _251, float4 _252)
{
    return clamp(0.5f - _241(_249, _250, _251, _252), 0.0f, 1.0f);
}

int _349(int _351, int _352)
{
    return _351 / (((_352 == 0) || ((_351 == int(0x80000000)) && (_352 == (-1)))) ? 1 : _352);
}

int _365(int _366, int _367)
{
    return _366 - (((_367 == 0) || ((_366 == int(0x80000000)) && (_367 == (-1)))) ? 1 : _367) * (_366 / (((_367 == 0) || ((_366 == int(0x80000000)) && (_367 == (-1)))) ? 1 : _367));
}

float4 _264(float2 _260, float4 _261, float4 _262, float4 _263)
{
    if (all(bool4(_262.x <= 0.0f.xxxx.x, _262.y <= 0.0f.xxxx.y, _262.z <= 0.0f.xxxx.z, _262.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_263.x > 0.0f.xxxx.x, _263.y > 0.0f.xxxx.y, _263.z > 0.0f.xxxx.z, _263.w > 0.0f.xxxx.w)))
    {
        float2 _289 = _260 - _261.xy;
        float2 _293 = _261.zw - _263.yz;
        if (any(bool2(_293.x <= _263.wx.x, _293.y <= _263.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _300 = max(_263.wx - _289, _289 - _293);
        if (max(_300.x, _300.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_167(_289 + float2(-0.375f, -0.125f), _261.zw, _262, _263), _167(_289 + float2(0.125f, -0.375f), _261.zw, _262, _263), _167(_289 + float2(0.375f, 0.125f), _261.zw, _262, _263), _167(_289 + float2(-0.125f, 0.375f), _261.zw, _262, _263)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _324 = _260 - _261.xy;
    float _326 = _19(_324, _261.zw, _262);
    if (_326 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_326 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_19(_324 + float2(-0.375f, -0.125f), _261.zw, _262), _19(_324 + float2(0.125f, -0.375f), _261.zw, _262), _19(_324 + float2(0.375f, 0.125f), _261.zw, _262), _19(_324 + float2(-0.125f, 0.375f), _261.zw, _262)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _379(float2 _377, float _378)
{
    float4 _389 = 1.0f.xxxx;
    int _391 = 0;
    int _394 = 0;
    uint2 _416 = uint2(4294967295u, 4294967295u);
    if (_378 < (-0.5f))
    {
        return 1.0f;
    }
    _391 = int(clamp(_378 + 0.5f, -2147483648.0f, 2147483520.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _416.x, uint2(0u, 0u).y == _416.y)))
        {
            break;
        }
        _416 -= uint2(uint(_416.y == 0u), 1u);
        if (!(_394 < 32))
        {
            break;
        }
        int _434 = _349(_391, 64);
        int _437 = _365(_391, 64) * 4;
        int2 _438 = int2(_437, _434);
        int _440;
        spvTextureSize(_13, 0u, _440);
        float4 _449;
        if (uint(0) < uint(int(_440)))
        {
            uint _444_dummy_parameter;
            int2 _444 = int2(spvTextureSize(_13, uint(0), _444_dummy_parameter));
            if (all(bool2(uint(_438.x) < uint(_444.x), uint(_438.y) < uint(_444.y))))
            {
                _449 = _13.Load(int3(_438, 0));
            }
            else
            {
                _449 = 0.0f.xxxx;
            }
        }
        else
        {
            _449 = 0.0f.xxxx;
        }
        int2 _451 = int2(_437 + 1, _434);
        int _452;
        spvTextureSize(_13, 0u, _452);
        float4 _461;
        if (uint(0) < uint(int(_452)))
        {
            uint _456_dummy_parameter;
            int2 _456 = int2(spvTextureSize(_13, uint(0), _456_dummy_parameter));
            if (all(bool2(uint(_451.x) < uint(_456.x), uint(_451.y) < uint(_456.y))))
            {
                _461 = _13.Load(int3(_451, 0));
            }
            else
            {
                _461 = 0.0f.xxxx;
            }
        }
        else
        {
            _461 = 0.0f.xxxx;
        }
        int2 _463 = int2(_437 + 2, _434);
        int _464;
        spvTextureSize(_13, 0u, _464);
        float4 _473;
        if (uint(0) < uint(int(_464)))
        {
            uint _468_dummy_parameter;
            int2 _468 = int2(spvTextureSize(_13, uint(0), _468_dummy_parameter));
            if (all(bool2(uint(_463.x) < uint(_468.x), uint(_463.y) < uint(_468.y))))
            {
                _473 = _13.Load(int3(_463, 0));
            }
            else
            {
                _473 = 0.0f.xxxx;
            }
        }
        else
        {
            _473 = 0.0f.xxxx;
        }
        int2 _475 = int2(_437 + 3, _434);
        int _476;
        spvTextureSize(_13, 0u, _476);
        float4 _485;
        if (uint(0) < uint(int(_476)))
        {
            uint _480_dummy_parameter;
            int2 _480 = int2(spvTextureSize(_13, uint(0), _480_dummy_parameter));
            if (all(bool2(uint(_475.x) < uint(_480.x), uint(_475.y) < uint(_480.y))))
            {
                _485 = _13.Load(int3(_475, 0));
            }
            else
            {
                _485 = 0.0f.xxxx;
            }
        }
        else
        {
            _485 = 0.0f.xxxx;
        }
        _389 = min(_389, _264(_377, _449, _461, _473));
        if (all(bool4(_389.x <= 0.0f.xxxx.x, _389.y <= 0.0f.xxxx.y, _389.z <= 0.0f.xxxx.z, _389.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_485.x < (-0.5f))
        {
            break;
        }
        _391 = int(clamp(_485.x + 0.5f, -2147483648.0f, 2147483520.0f));
        _394++;
        continue;
    }
    return dot(_389, 0.25f.xxxx);
}

void frag_main()
{
    float _536 = 1.0f;
    float _539 = 0.0f;
    float _534 = 0.0f;
    float _537 = 0.0f;
    _10 _507 = { gl_FragCoord, _511, _514, _516, _518, _520, _522, _524 };
    if (_507._m6.x >= 2.0f)
    {
        float2 _554 = abs(_507._m0.xy - _507._m6.zw);
        float _557 = max(_554.x, _554.y);
        float _560 = min(_554.x, _554.y);
        _537 = -_507._m2.x;
        if (_557 > 0.0f)
        {
            _537 = (_557 - _507._m2.x) + ((_560 * _560) / (sqrt((_557 * _557) + (_560 * _560)) + _557));
        }
        _534 = clamp(0.5f - _537, 0.0f, 1.0f);
        if (_507._m6.x >= 3.0f)
        {
            if ((_507._m2.x - _507._m7.x) > 0.0f)
            {
                _539 = clamp(0.5f - (_537 + _507._m7.x), 0.0f, 1.0f);
            }
            _536 = min(_534, _539) / max(_534, 9.9999999392252902907785028219223e-09f);
        }
    }
    else
    {
        float2 _601 = _507._m2 * 2.0f;
        _534 = clamp(0.5f - _19(_507._m1 + _507._m2, _601, _507._m5), 0.0f, 1.0f);
        if (_507._m6.x > 0.0f)
        {
            _536 = min(_534, _253(_507._m1, float4(-_507._m2, _601), _507._m5, _507._m7)) / max(_534, 9.9999999392252902907785028219223e-09f);
        }
    }
    float _642 = lerp(_507._m4.w, _507._m3.w, _536);
    float _649 = _534 * _379(_507._m0.xy, _507._m6.y);
    if ((_642 * _649) <= 0.0f)
    {
        _526 = 0.0f.xxxx;
        return;
    }
    _526 = float4(lerp(_507._m4.xyz * _507._m4.w, _507._m3.xyz * _507._m3.w, _536.xxx) / _642.xxx, _642 * _649);
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _511 = stage_input._511;
    _514 = stage_input._514;
    _516 = stage_input._516;
    _518 = stage_input._518;
    _520 = stage_input._520;
    _522 = stage_input._522;
    _524 = stage_input._524;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._526 = _526;
    return stage_output;
}
