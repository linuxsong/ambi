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

Texture2D<float4> _14 : register(t1);
Texture2D<float4> _16 : register(t0);

static float4 gl_FragCoord;
static float2 _468;
static float2 _471;
static float4 _473;
static float4 _475;
static float4 _477;
static float _479;
static float4 _482;

struct SPIRV_Cross_Input
{
    float2 _468 : TEXCOORD0;
    float2 _471 : TEXCOORD1;
    nointerpolation float4 _473 : TEXCOORD2;
    nointerpolation float4 _475 : TEXCOORD3;
    nointerpolation float4 _477 : TEXCOORD4;
    nointerpolation float _479 : TEXCOORD5;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _482 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float _131(float2 _128, float2 _129, float _130)
{
    float4 _143 = float4(_129, _128);
    bool _146 = all(bool4(_143.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _143.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _143.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _143.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    bool2 _149 = _146.xx;
    float2 _147 = float2(_149.x ? _129.x : 1.0f.xx.x, _149.y ? _129.y : 1.0f.xx.y);
    bool2 _151 = _146.xx;
    float2 _152 = float2(_151.x ? _128.x : 1.0f.xx.x, _151.y ? _128.y : 1.0f.xx.y) / _147;
    float _153 = length(_152);
    float _155 = length(_152 / _147);
    bool _157 = _146 ? (_155 > 0.0f) : false;
    return _157 ? max(_130, ((_153 - 1.0f) * _153) / (_157 ? _155 : 1.0f)) : _130;
}

float _169(float2 _165, float2 _166, float4 _167, float4 _168)
{
    float _172 = 0.0f;
    float2 _177 = _166 - _168.yz;
    float4 _185 = clamp(_167, 0.0f.xxxx, max(min(_166.x, _166.y), 0.0f).xxxx);
    float2 _188 = max(_168.wx - _165, _165 - _177);
    _172 = max(_188.x, _188.y);
    float2 _195 = _185.x.xx - _168.wx;
    _172 = _131((_168.wx - _165) + _195, _195, _172);
    float2 _203 = _185.y.xx - _168.yx;
    _172 = _131(float2(_165.x - _177.x, _168.wx.y - _165.y) + _203, _203, _172);
    float2 _217 = _185.z.xx - _168.yz;
    _172 = _131((_165 - _177) + _217, _217, _172);
    float2 _225 = _185.w.xx - _168.wz;
    _172 = _131(float2(_168.wx.x - _165.x, _165.y - _177.y) + _225, _225, _172);
    return any(bool2(_177.x <= _168.wx.x, _177.y <= _168.wx.y)) ? 1000000000.0f : _172;
}

float _21(float2 _18, float2 _19, float4 _20)
{
    float _27 = 0.0f;
    float4 _36 = clamp(_20, 0.0f.xxxx, max(min(_19.x, _19.y), 0.0f).xxxx);
    float2 _39 = max(-_18, _18 - _19);
    _27 = length(max(_39, 0.0f.xx)) + min(max(_39.x, _39.y), 0.0f);
    float2 _49 = _36.x.xx - _18;
    float3 _53 = float3(_36.x, _49);
    _27 = all(bool3(_53.x > 0.0f.xxx.x, _53.y > 0.0f.xxx.y, _53.z > 0.0f.xxx.z)) ? max(_27, length(_49) - _36.x) : _27;
    float2 _73 = float2(_18.x - (_19.x - _36.y), _36.y - _18.y);
    float3 _77 = float3(_36.y, _73);
    _27 = all(bool3(_77.x > 0.0f.xxx.x, _77.y > 0.0f.xxx.y, _77.z > 0.0f.xxx.z)) ? max(_27, length(_73) - _36.y) : _27;
    float2 _90 = _18 - (_19 - _36.z.xx);
    float3 _94 = float3(_36.z, _90);
    _27 = all(bool3(_94.x > 0.0f.xxx.x, _94.y > 0.0f.xxx.y, _94.z > 0.0f.xxx.z)) ? max(_27, length(_90) - _36.z) : _27;
    float2 _112 = float2(_36.w - _18.x, _18.y - (_19.y - _36.w));
    float3 _116 = float3(_36.w, _112);
    _27 = all(bool3(_116.x > 0.0f.xxx.x, _116.y > 0.0f.xxx.y, _116.z > 0.0f.xxx.z)) ? max(_27, length(_112) - _36.w) : _27;
    return _27;
}

float4 _243(float2 _239, float4 _240, float4 _241, float4 _242)
{
    if (all(bool4(_241.x <= 0.0f.xxxx.x, _241.y <= 0.0f.xxxx.y, _241.z <= 0.0f.xxxx.z, _241.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_242.x > 0.0f.xxxx.x, _242.y > 0.0f.xxxx.y, _242.z > 0.0f.xxxx.z, _242.w > 0.0f.xxxx.w)))
    {
        float2 _269 = _239 - _240.xy;
        float2 _273 = _240.zw - _242.yz;
        if (any(bool2(_273.x <= _242.wx.x, _273.y <= _242.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _280 = max(_242.wx - _269, _269 - _273);
        if (max(_280.x, _280.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_169(_269 + float2(-0.375f, -0.125f), _240.zw, _241, _242), _169(_269 + float2(0.125f, -0.375f), _240.zw, _241, _242), _169(_269 + float2(0.375f, 0.125f), _240.zw, _241, _242), _169(_269 + float2(-0.125f, 0.375f), _240.zw, _241, _242)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _304 = _239 - _240.xy;
    float _306 = _21(_304, _240.zw, _241);
    if (_306 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_306 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_21(_304 + float2(-0.375f, -0.125f), _240.zw, _241), _21(_304 + float2(0.125f, -0.375f), _240.zw, _241), _21(_304 + float2(0.375f, 0.125f), _240.zw, _241), _21(_304 + float2(-0.125f, 0.375f), _240.zw, _241)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _332(float2 _330, float _331)
{
    float4 _345 = 1.0f.xxxx;
    uint _347 = 0u;
    int _350 = 0;
    uint2 _371 = uint2(4294967295u, 4294967295u);
    if (_331 < (-0.5f))
    {
        return 1.0f;
    }
    _347 = uint(clamp(_331 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _371.x, uint2(0u, 0u).y == _371.y)))
        {
            break;
        }
        _371 -= uint2(uint(_371.y == 0u), 1u);
        if (!(_350 < 32))
        {
            break;
        }
        int _390 = int(_347 >> 6u);
        int _394 = int((_347 & 63u) << 2u);
        int2 _395 = int2(_394, _390);
        int _397;
        spvTextureSize(_14, 0u, _397);
        float4 _406;
        if (uint(0) < uint(int(_397)))
        {
            uint _401_dummy_parameter;
            int2 _401 = int2(spvTextureSize(_14, uint(0), _401_dummy_parameter));
            if (all(bool2(uint(_395.x) < uint(_401.x), uint(_395.y) < uint(_401.y))))
            {
                _406 = _14.Load(int3(_395, 0));
            }
            else
            {
                _406 = 0.0f.xxxx;
            }
        }
        else
        {
            _406 = 0.0f.xxxx;
        }
        int2 _408 = int2(_394 + 1, _390);
        int _409;
        spvTextureSize(_14, 0u, _409);
        float4 _418;
        if (uint(0) < uint(int(_409)))
        {
            uint _413_dummy_parameter;
            int2 _413 = int2(spvTextureSize(_14, uint(0), _413_dummy_parameter));
            if (all(bool2(uint(_408.x) < uint(_413.x), uint(_408.y) < uint(_413.y))))
            {
                _418 = _14.Load(int3(_408, 0));
            }
            else
            {
                _418 = 0.0f.xxxx;
            }
        }
        else
        {
            _418 = 0.0f.xxxx;
        }
        int2 _420 = int2(_394 + 2, _390);
        int _421;
        spvTextureSize(_14, 0u, _421);
        float4 _430;
        if (uint(0) < uint(int(_421)))
        {
            uint _425_dummy_parameter;
            int2 _425 = int2(spvTextureSize(_14, uint(0), _425_dummy_parameter));
            if (all(bool2(uint(_420.x) < uint(_425.x), uint(_420.y) < uint(_425.y))))
            {
                _430 = _14.Load(int3(_420, 0));
            }
            else
            {
                _430 = 0.0f.xxxx;
            }
        }
        else
        {
            _430 = 0.0f.xxxx;
        }
        int2 _432 = int2(_394 + 3, _390);
        int _433;
        spvTextureSize(_14, 0u, _433);
        float4 _442;
        if (uint(0) < uint(int(_433)))
        {
            uint _437_dummy_parameter;
            int2 _437 = int2(spvTextureSize(_14, uint(0), _437_dummy_parameter));
            if (all(bool2(uint(_432.x) < uint(_437.x), uint(_432.y) < uint(_437.y))))
            {
                _442 = _14.Load(int3(_432, 0));
            }
            else
            {
                _442 = 0.0f.xxxx;
            }
        }
        else
        {
            _442 = 0.0f.xxxx;
        }
        _345 = min(_345, _243(_330, _406, _418, _430));
        if (all(bool4(_345.x <= 0.0f.xxxx.x, _345.y <= 0.0f.xxxx.y, _345.z <= 0.0f.xxxx.z, _345.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_442.x < (-0.5f))
        {
            break;
        }
        _347 = uint(clamp(_442.x + 0.5f, 0.0f, 4294967040.0f));
        _350++;
        continue;
    }
    return dot(_345, 0.25f.xxxx);
}

void frag_main()
{
    _11 _464 = { gl_FragCoord, _468, _471, _473, _475, _477, _479 };
    int2 _496 = int2(clamp(floor(_464._m1), (-2147483648.0f).xx, 2147483520.0f.xx));
    int _497;
    spvTextureSize(_16, 0u, _497);
    float4 _506;
    if (uint(0) < uint(int(_497)))
    {
        uint _501_dummy_parameter;
        int2 _501 = int2(spvTextureSize(_16, uint(0), _501_dummy_parameter));
        if (all(bool2(uint(_496.x) < uint(_501.x), uint(_496.y) < uint(_501.y))))
        {
            _506 = _16.Load(int3(_496, 0));
        }
        else
        {
            _506 = 0.0f.xxxx;
        }
    }
    else
    {
        _506 = 0.0f.xxxx;
    }
    _482 = lerp(_464._m4, _464._m5, clamp((_464._m3.x + (_464._m2.x * _464._m3.y)) + (_464._m2.y * _464._m3.z), 0.0f, 1.0f).xxxx) * ((_506.x * _464._m3.w) * _332(_464._m0.xy, _464._m6));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _468 = stage_input._468;
    _471 = stage_input._471;
    _473 = stage_input._473;
    _475 = stage_input._475;
    _477 = stage_input._477;
    _479 = stage_input._479;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._482 = _482;
    return stage_output;
}
