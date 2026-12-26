struct _10
{
    float4 _m0;
    float4 _m1;
    float4 _m2;
    float4 _m3;
    float4 _m4;
};

Texture2D<float4> _13 : register(t1);

static float4 gl_FragCoord;
static float4 _602;
static float4 _604;
static float4 _606;
static float4 _608;
static float4 _610;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _602 : TEXCOORD0;
    nointerpolation float4 _604 : TEXCOORD1;
    nointerpolation float4 _606 : TEXCOORD2;
    nointerpolation float4 _608 : TEXCOORD3;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _610 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float _534(float _530, float _531, float _532, float _533)
{
    if (_530 < _532)
    {
        float _540 = _532 - _530;
        return _532 - sqrt(max(0.0f, (_532 * _532) - (_540 * _540)));
    }
    if (_531 < _533)
    {
        float _550 = _533 - _531;
        return _533 - sqrt(max(0.0f, (_533 * _533) - (_550 * _550)));
    }
    return 0.0f;
}

float2 _502(float2 _501)
{
    float2 _514 = sign(_501);
    float2 _516 = min(abs(_501), 8.0f.xx);
    float2 _524 = 1.0f.xx + ((0.2783930003643035888671875f.xx + ((0.23038899898529052734375f.xx + ((0.0009720000089146196842193603515625f.xx + (_516 * 0.07810799777507781982421875f)) * _516)) * _516)) * _516);
    float2 _525 = _524 * _524;
    return _514 - (_514 / (_525 * _525));
}

float _563(float _558, float _559, float _560, float4 _561, float2 _562)
{
    float _569 = _559 + _562.y;
    float _571 = _562.y - _559;
    float _577 = (-_562.x) + _534(_569, _571, _561.x, _561.w);
    float _582 = _562.x - _534(_569, _571, _561.y, _561.z);
    if (_582 <= _577)
    {
        return 0.0f;
    }
    float2 _593 = 0.5f.xx + (_502(float2(_558 - _582, _558 - _577) * (0.707106769084930419921875f / _560)) * 0.5f);
    return _593.y - _593.x;
}

float _487(float _485, float _486)
{
    return exp((-(_485 * _485)) / ((2.0f * _486) * _486)) / (2.5066282749176025390625f * _486);
}

int _327(int _329, int _330)
{
    return _329 / (((_330 == 0) || ((_329 == int(0x80000000)) && (_330 == (-1)))) ? 1 : _330);
}

int _343(int _344, int _345)
{
    return _344 - (((_345 == 0) || ((_344 == int(0x80000000)) && (_345 == (-1)))) ? 1 : _345) * (_344 / (((_345 == 0) || ((_344 == int(0x80000000)) && (_345 == (-1)))) ? 1 : _345));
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

float4 _241(float2 _237, float4 _238, float4 _239, float4 _240)
{
    if (all(bool4(_239.x <= 0.0f.xxxx.x, _239.y <= 0.0f.xxxx.y, _239.z <= 0.0f.xxxx.z, _239.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_240.x > 0.0f.xxxx.x, _240.y > 0.0f.xxxx.y, _240.z > 0.0f.xxxx.z, _240.w > 0.0f.xxxx.w)))
    {
        float2 _267 = _237 - _238.xy;
        float2 _271 = _238.zw - _240.yz;
        if (any(bool2(_271.x <= _240.wx.x, _271.y <= _240.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _278 = max(_240.wx - _267, _267 - _271);
        if (max(_278.x, _278.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_167(_267 + float2(-0.375f, -0.125f), _238.zw, _239, _240), _167(_267 + float2(0.125f, -0.375f), _238.zw, _239, _240), _167(_267 + float2(0.375f, 0.125f), _238.zw, _239, _240), _167(_267 + float2(-0.125f, 0.375f), _238.zw, _239, _240)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _302 = _237 - _238.xy;
    float _304 = _19(_302, _238.zw, _239);
    if (_304 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_304 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_19(_302 + float2(-0.375f, -0.125f), _238.zw, _239), _19(_302 + float2(0.125f, -0.375f), _238.zw, _239), _19(_302 + float2(0.375f, 0.125f), _238.zw, _239), _19(_302 + float2(-0.125f, 0.375f), _238.zw, _239)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _357(float2 _355, float _356)
{
    float4 _367 = 1.0f.xxxx;
    int _369 = 0;
    int _372 = 0;
    uint2 _394 = uint2(4294967295u, 4294967295u);
    if (_356 < (-0.5f))
    {
        return 1.0f;
    }
    _369 = int(clamp(_356 + 0.5f, -2147483648.0f, 2147483520.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _394.x, uint2(0u, 0u).y == _394.y)))
        {
            break;
        }
        _394 -= uint2(uint(_394.y == 0u), 1u);
        if (!(_372 < 32))
        {
            break;
        }
        int _412 = _327(_369, 64);
        int _415 = _343(_369, 64) * 4;
        int2 _416 = int2(_415, _412);
        int _418;
        spvTextureSize(_13, 0u, _418);
        float4 _427;
        if (uint(0) < uint(int(_418)))
        {
            uint _422_dummy_parameter;
            int2 _422 = int2(spvTextureSize(_13, uint(0), _422_dummy_parameter));
            if (all(bool2(uint(_416.x) < uint(_422.x), uint(_416.y) < uint(_422.y))))
            {
                _427 = _13.Load(int3(_416, 0));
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
        int2 _429 = int2(_415 + 1, _412);
        int _430;
        spvTextureSize(_13, 0u, _430);
        float4 _439;
        if (uint(0) < uint(int(_430)))
        {
            uint _434_dummy_parameter;
            int2 _434 = int2(spvTextureSize(_13, uint(0), _434_dummy_parameter));
            if (all(bool2(uint(_429.x) < uint(_434.x), uint(_429.y) < uint(_434.y))))
            {
                _439 = _13.Load(int3(_429, 0));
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
        int2 _441 = int2(_415 + 2, _412);
        int _442;
        spvTextureSize(_13, 0u, _442);
        float4 _451;
        if (uint(0) < uint(int(_442)))
        {
            uint _446_dummy_parameter;
            int2 _446 = int2(spvTextureSize(_13, uint(0), _446_dummy_parameter));
            if (all(bool2(uint(_441.x) < uint(_446.x), uint(_441.y) < uint(_446.y))))
            {
                _451 = _13.Load(int3(_441, 0));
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
        int2 _453 = int2(_415 + 3, _412);
        int _454;
        spvTextureSize(_13, 0u, _454);
        float4 _463;
        if (uint(0) < uint(int(_454)))
        {
            uint _458_dummy_parameter;
            int2 _458 = int2(spvTextureSize(_13, uint(0), _458_dummy_parameter));
            if (all(bool2(uint(_453.x) < uint(_458.x), uint(_453.y) < uint(_458.y))))
            {
                _463 = _13.Load(int3(_453, 0));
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
        _367 = min(_367, _241(_355, _427, _439, _451));
        if (all(bool4(_367.x <= 0.0f.xxxx.x, _367.y <= 0.0f.xxxx.y, _367.z <= 0.0f.xxxx.z, _367.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_463.x < (-0.5f))
        {
            break;
        }
        _369 = int(clamp(_463.x + 0.5f, -2147483648.0f, 2147483520.0f));
        _372++;
        continue;
    }
    return dot(_367, 0.25f.xxxx);
}

void frag_main()
{
    float _617 = 0.0f;
    float _619 = 0.0f;
    int _620 = 0;
    uint2 _660 = uint2(4294967295u, 4294967295u);
    _10 _598 = { gl_FragCoord, _602, _604, _606, _608 };
    float2 _624 = _598._m1.zw * 0.5f;
    float2 _630 = _598._m0.xy - (_598._m1.xy + _624);
    float4 _641 = clamp(_598._m3, 0.0f.xxxx, max(min(_598._m1.z, _598._m1.w), 0.0f).xxxx);
    float _644 = _630.y - _624.y;
    float _647 = _630.y + _624.y;
    float _649 = clamp((-3.0f) * _598._m4.x, _644, _647);
    float _653 = (clamp(3.0f * _598._m4.x, _644, _647) - _649) / 4.0f;
    _617 = _649 + (_653 * 0.5f);
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _660.x, uint2(0u, 0u).y == _660.y)))
        {
            break;
        }
        _660 -= uint2(uint(_660.y == 0u), 1u);
        if (!(_620 < 4))
        {
            break;
        }
        _619 += ((_563(_630.x, _630.y - _617, _598._m4.x, _641, _624) * _487(_617, _598._m4.x)) * _653);
        _617 += _653;
        _620++;
        continue;
    }
    _619 = clamp(_619, 0.0f, 1.0f) * _357(_598._m0.xy, _598._m4.y);
    _610 = float4(_598._m2.xyz, _598._m2.w * _619);
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _602 = stage_input._602;
    _604 = stage_input._604;
    _606 = stage_input._606;
    _608 = stage_input._608;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._610 = _610;
    return stage_output;
}
