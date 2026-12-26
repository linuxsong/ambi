struct _12
{
    float4 _m0;
    float4 _m1;
    float4 _m2;
    float4 _m3;
    float4 _m4;
    float3 _m5;
    float3 _m6;
    float3 _m7;
};

Texture2D<float4> _15 : register(t1);
Texture2D<float4> _17 : register(t0);
SamplerState _18 : register(s1);

static float4 gl_FragCoord;
static float4 _514;
static float4 _516;
static float4 _518;
static float4 _520;
static float3 _522;
static float3 _525;
static float3 _527;
static float4 _529;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _514 : TEXCOORD0;
    nointerpolation float4 _516 : TEXCOORD1;
    nointerpolation float4 _518 : TEXCOORD2;
    nointerpolation float4 _520 : TEXCOORD3;
    nointerpolation float3 _522 : TEXCOORD4;
    nointerpolation float3 _525 : TEXCOORD5;
    nointerpolation float3 _527 : TEXCOORD6;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _529 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float2 _491(float4 _489, float2 _490)
{
    return float2((_489.x * _490.x) + (_489.y * _490.y), (_489.z * _490.x) + (_489.w * _490.y));
}

int _331(int _333, int _334)
{
    return _333 / (((_334 == 0) || ((_333 == int(0x80000000)) && (_334 == (-1)))) ? 1 : _334);
}

int _347(int _348, int _349)
{
    return _348 - (((_349 == 0) || ((_348 == int(0x80000000)) && (_349 == (-1)))) ? 1 : _349) * (_348 / (((_349 == 0) || ((_348 == int(0x80000000)) && (_349 == (-1)))) ? 1 : _349));
}

float _133(float2 _130, float2 _131, float _132)
{
    float4 _145 = float4(_131, _130);
    bool _148 = all(bool4(_145.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _145.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _145.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _145.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    bool2 _151 = _148.xx;
    float2 _149 = float2(_151.x ? _131.x : 1.0f.xx.x, _151.y ? _131.y : 1.0f.xx.y);
    bool2 _153 = _148.xx;
    float2 _154 = float2(_153.x ? _130.x : 1.0f.xx.x, _153.y ? _130.y : 1.0f.xx.y) / _149;
    float _155 = length(_154);
    float _157 = length(_154 / _149);
    bool _159 = _148 ? (_157 > 0.0f) : false;
    return _159 ? max(_132, ((_155 - 1.0f) * _155) / (_159 ? _157 : 1.0f)) : _132;
}

float _171(float2 _167, float2 _168, float4 _169, float4 _170)
{
    float _174 = 0.0f;
    float2 _179 = _168 - _170.yz;
    float4 _187 = clamp(_169, 0.0f.xxxx, max(min(_168.x, _168.y), 0.0f).xxxx);
    float2 _190 = max(_170.wx - _167, _167 - _179);
    _174 = max(_190.x, _190.y);
    float2 _197 = _187.x.xx - _170.wx;
    _174 = _133((_170.wx - _167) + _197, _197, _174);
    float2 _205 = _187.y.xx - _170.yx;
    _174 = _133(float2(_167.x - _179.x, _170.wx.y - _167.y) + _205, _205, _174);
    float2 _219 = _187.z.xx - _170.yz;
    _174 = _133((_167 - _179) + _219, _219, _174);
    float2 _227 = _187.w.xx - _170.wz;
    _174 = _133(float2(_170.wx.x - _167.x, _167.y - _179.y) + _227, _227, _174);
    return any(bool2(_179.x <= _170.wx.x, _179.y <= _170.wx.y)) ? 1000000000.0f : _174;
}

float _24(float2 _21, float2 _22, float4 _23)
{
    float _30 = 0.0f;
    float4 _39 = clamp(_23, 0.0f.xxxx, max(min(_22.x, _22.y), 0.0f).xxxx);
    float2 _42 = max(-_21, _21 - _22);
    _30 = length(max(_42, 0.0f.xx)) + min(max(_42.x, _42.y), 0.0f);
    float2 _52 = _39.x.xx - _21;
    float3 _56 = float3(_39.x, _52);
    _30 = all(bool3(_56.x > 0.0f.xxx.x, _56.y > 0.0f.xxx.y, _56.z > 0.0f.xxx.z)) ? max(_30, length(_52) - _39.x) : _30;
    float2 _75 = float2(_21.x - (_22.x - _39.y), _39.y - _21.y);
    float3 _79 = float3(_39.y, _75);
    _30 = all(bool3(_79.x > 0.0f.xxx.x, _79.y > 0.0f.xxx.y, _79.z > 0.0f.xxx.z)) ? max(_30, length(_75) - _39.y) : _30;
    float2 _92 = _21 - (_22 - _39.z.xx);
    float3 _96 = float3(_39.z, _92);
    _30 = all(bool3(_96.x > 0.0f.xxx.x, _96.y > 0.0f.xxx.y, _96.z > 0.0f.xxx.z)) ? max(_30, length(_92) - _39.z) : _30;
    float2 _114 = float2(_39.w - _21.x, _21.y - (_22.y - _39.w));
    float3 _118 = float3(_39.w, _114);
    _30 = all(bool3(_118.x > 0.0f.xxx.x, _118.y > 0.0f.xxx.y, _118.z > 0.0f.xxx.z)) ? max(_30, length(_114) - _39.w) : _30;
    return _30;
}

float4 _245(float2 _241, float4 _242, float4 _243, float4 _244)
{
    if (all(bool4(_243.x <= 0.0f.xxxx.x, _243.y <= 0.0f.xxxx.y, _243.z <= 0.0f.xxxx.z, _243.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_244.x > 0.0f.xxxx.x, _244.y > 0.0f.xxxx.y, _244.z > 0.0f.xxxx.z, _244.w > 0.0f.xxxx.w)))
    {
        float2 _271 = _241 - _242.xy;
        float2 _275 = _242.zw - _244.yz;
        if (any(bool2(_275.x <= _244.wx.x, _275.y <= _244.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _282 = max(_244.wx - _271, _271 - _275);
        if (max(_282.x, _282.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_171(_271 + float2(-0.375f, -0.125f), _242.zw, _243, _244), _171(_271 + float2(0.125f, -0.375f), _242.zw, _243, _244), _171(_271 + float2(0.375f, 0.125f), _242.zw, _243, _244), _171(_271 + float2(-0.125f, 0.375f), _242.zw, _243, _244)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _306 = _241 - _242.xy;
    float _308 = _24(_306, _242.zw, _243);
    if (_308 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_308 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_24(_306 + float2(-0.375f, -0.125f), _242.zw, _243), _24(_306 + float2(0.125f, -0.375f), _242.zw, _243), _24(_306 + float2(0.375f, 0.125f), _242.zw, _243), _24(_306 + float2(-0.125f, 0.375f), _242.zw, _243)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _361(float2 _359, float _360)
{
    float4 _371 = 1.0f.xxxx;
    int _373 = 0;
    int _376 = 0;
    uint2 _398 = uint2(4294967295u, 4294967295u);
    if (_360 < (-0.5f))
    {
        return 1.0f;
    }
    _373 = int(clamp(_360 + 0.5f, -2147483648.0f, 2147483520.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _398.x, uint2(0u, 0u).y == _398.y)))
        {
            break;
        }
        _398 -= uint2(uint(_398.y == 0u), 1u);
        if (!(_376 < 32))
        {
            break;
        }
        int _416 = _331(_373, 64);
        int _419 = _347(_373, 64) * 4;
        int2 _420 = int2(_419, _416);
        int _422;
        spvTextureSize(_15, 0u, _422);
        float4 _431;
        if (uint(0) < uint(int(_422)))
        {
            uint _426_dummy_parameter;
            int2 _426 = int2(spvTextureSize(_15, uint(0), _426_dummy_parameter));
            if (all(bool2(uint(_420.x) < uint(_426.x), uint(_420.y) < uint(_426.y))))
            {
                _431 = _15.Load(int3(_420, 0));
            }
            else
            {
                _431 = 0.0f.xxxx;
            }
        }
        else
        {
            _431 = 0.0f.xxxx;
        }
        int2 _433 = int2(_419 + 1, _416);
        int _434;
        spvTextureSize(_15, 0u, _434);
        float4 _443;
        if (uint(0) < uint(int(_434)))
        {
            uint _438_dummy_parameter;
            int2 _438 = int2(spvTextureSize(_15, uint(0), _438_dummy_parameter));
            if (all(bool2(uint(_433.x) < uint(_438.x), uint(_433.y) < uint(_438.y))))
            {
                _443 = _15.Load(int3(_433, 0));
            }
            else
            {
                _443 = 0.0f.xxxx;
            }
        }
        else
        {
            _443 = 0.0f.xxxx;
        }
        int2 _445 = int2(_419 + 2, _416);
        int _446;
        spvTextureSize(_15, 0u, _446);
        float4 _455;
        if (uint(0) < uint(int(_446)))
        {
            uint _450_dummy_parameter;
            int2 _450 = int2(spvTextureSize(_15, uint(0), _450_dummy_parameter));
            if (all(bool2(uint(_445.x) < uint(_450.x), uint(_445.y) < uint(_450.y))))
            {
                _455 = _15.Load(int3(_445, 0));
            }
            else
            {
                _455 = 0.0f.xxxx;
            }
        }
        else
        {
            _455 = 0.0f.xxxx;
        }
        int2 _457 = int2(_419 + 3, _416);
        int _458;
        spvTextureSize(_15, 0u, _458);
        float4 _467;
        if (uint(0) < uint(int(_458)))
        {
            uint _462_dummy_parameter;
            int2 _462 = int2(spvTextureSize(_15, uint(0), _462_dummy_parameter));
            if (all(bool2(uint(_457.x) < uint(_462.x), uint(_457.y) < uint(_462.y))))
            {
                _467 = _15.Load(int3(_457, 0));
            }
            else
            {
                _467 = 0.0f.xxxx;
            }
        }
        else
        {
            _467 = 0.0f.xxxx;
        }
        _371 = min(_371, _245(_359, _431, _443, _455));
        if (all(bool4(_371.x <= 0.0f.xxxx.x, _371.y <= 0.0f.xxxx.y, _371.z <= 0.0f.xxxx.z, _371.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_467.x < (-0.5f))
        {
            break;
        }
        _373 = int(clamp(_467.x + 0.5f, -2147483648.0f, 2147483520.0f));
        _376++;
        continue;
    }
    return dot(_371, 0.25f.xxxx);
}

void frag_main()
{
    float4 _542 = 0.0f.xxxx;
    bool _547 = false;
    float2 _539 = 0.0f.xx;
    bool _544 = false;
    _12 _510 = { gl_FragCoord, _514, _516, _518, _520, _522, _525, _527 };
    float2 _554 = _510._m0.xy - _510._m4.xy;
    _539 = _510._m0.xy + (_491(_510._m3, _554) - _554);
    if (_510._m2.w != 0.0f)
    {
        float3 _566 = float3(_554, 1.0f);
        float _568 = dot(_510._m7, _566);
        if (!(_568 > 0.0f))
        {
            _529 = 0.0f.xxxx;
            return;
        }
        _539 = _510._m4.xy + (float2(dot(_510._m5, _566), dot(_510._m6, _566)) / _568.xx);
    }
    float2 _599 = clamp((_539 - _510._m1.xy) + _510._m2.xy, _510._m2.xy - 0.5f.xx, (_510._m2.xy + _510._m1.zw) + 0.5f.xx);
    if (_510._m2.w == 0.0f)
    {
        _544 = all(bool4(_510._m3.x == float4(1.0f, 0.0f, 0.0f, 1.0f).x, _510._m3.y == float4(1.0f, 0.0f, 0.0f, 1.0f).y, _510._m3.z == float4(1.0f, 0.0f, 0.0f, 1.0f).z, _510._m3.w == float4(1.0f, 0.0f, 0.0f, 1.0f).w));
    }
    else
    {
        _544 = false;
    }
    if (_544)
    {
        if (!any(bool2(_539.x < _510._m1.xy.x, _539.y < _510._m1.xy.y)))
        {
            float2 _627 = _510._m1.xy + _510._m1.zw;
            _547 = any(bool2(_539.x >= _627.x, _539.y >= _627.y));
        }
        else
        {
            _547 = true;
        }
        if (_547)
        {
            _529 = 0.0f.xxxx;
            return;
        }
        int2 _637 = int2(clamp(floor(_599), (-2147483648.0f).xx, 2147483520.0f.xx));
        int _638;
        spvTextureSize(_17, 0u, _638);
        float4 _647;
        if (uint(0) < uint(int(_638)))
        {
            uint _642_dummy_parameter;
            int2 _642 = int2(spvTextureSize(_17, uint(0), _642_dummy_parameter));
            if (all(bool2(uint(_637.x) < uint(_642.x), uint(_637.y) < uint(_642.y))))
            {
                _647 = _17.Load(int3(_637, 0));
            }
            else
            {
                _647 = 0.0f.xxxx;
            }
        }
        else
        {
            _647 = 0.0f.xxxx;
        }
        _542 = _647;
    }
    else
    {
        uint _648_dummy_parameter;
        _542 = _17.SampleLevel(_18, _599 / float2(spvTextureSize(_17, 0u, _648_dummy_parameter)), 0.0f);
    }
    _529 = _542 * (_510._m4.z * _361(_510._m0.xy, _510._m4.w));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _514 = stage_input._514;
    _516 = stage_input._516;
    _518 = stage_input._518;
    _520 = stage_input._520;
    _522 = stage_input._522;
    _525 = stage_input._525;
    _527 = stage_input._527;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._529 = _529;
    return stage_output;
}
