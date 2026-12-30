struct _13
{
    float4 _m0;
    float4 _m1;
    float4 _m2;
    float4 _m3;
    float4 _m4;
    float4 _m5;
    float4 _m6;
    float4 _m7;
    float4 _m8;
};

Texture2D<float4> _16 : register(t1);
Texture2D<float4> _18 : register(t0);
SamplerState _19 : register(s1);

static float4 gl_FragCoord;
static float4 _675;
static float4 _677;
static float4 _679;
static float4 _681;
static float4 _683;
static float4 _685;
static float4 _687;
static float4 _689;
static float4 _691;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _675 : TEXCOORD0;
    nointerpolation float4 _677 : TEXCOORD1;
    nointerpolation float4 _679 : TEXCOORD2;
    nointerpolation float4 _681 : TEXCOORD3;
    nointerpolation float4 _683 : TEXCOORD4;
    nointerpolation float4 _685 : TEXCOORD5;
    nointerpolation float4 _687 : TEXCOORD6;
    nointerpolation float4 _689 : TEXCOORD7;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _691 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float _25(float2 _22, float2 _23, float4 _24)
{
    float _31 = 0.0f;
    float4 _40 = clamp(_24, 0.0f.xxxx, max(min(_23.x, _23.y), 0.0f).xxxx);
    float2 _43 = max(-_22, _22 - _23);
    _31 = length(max(_43, 0.0f.xx)) + min(max(_43.x, _43.y), 0.0f);
    float2 _53 = _40.x.xx - _22;
    float3 _57 = float3(_40.x, _53);
    _31 = all(bool3(_57.x > 0.0f.xxx.x, _57.y > 0.0f.xxx.y, _57.z > 0.0f.xxx.z)) ? max(_31, length(_53) - _40.x) : _31;
    float2 _76 = float2(_22.x - (_23.x - _40.y), _40.y - _22.y);
    float3 _80 = float3(_40.y, _76);
    _31 = all(bool3(_80.x > 0.0f.xxx.x, _80.y > 0.0f.xxx.y, _80.z > 0.0f.xxx.z)) ? max(_31, length(_76) - _40.y) : _31;
    float2 _93 = _22 - (_23 - _40.z.xx);
    float3 _97 = float3(_40.z, _93);
    _31 = all(bool3(_97.x > 0.0f.xxx.x, _97.y > 0.0f.xxx.y, _97.z > 0.0f.xxx.z)) ? max(_31, length(_93) - _40.z) : _31;
    float2 _115 = float2(_40.w - _22.x, _22.y - (_23.y - _40.w));
    float3 _119 = float3(_40.w, _115);
    _31 = all(bool3(_119.x > 0.0f.xxx.x, _119.y > 0.0f.xxx.y, _119.z > 0.0f.xxx.z)) ? max(_31, length(_115) - _40.w) : _31;
    return _31;
}

float _493(float _489, float _490, float _491, float _492)
{
    return length(float2(_489, max(max(_491 - _490, _490 - _492), 0.0f)));
}

float _510(float _503, float _504, float2 _505, bool _506, bool _507, bool _508, bool _509)
{
    bool _512 = false;
    if (!_506)
    {
        return 1000000000.0f;
    }
    if (!_507)
    {
        return _493(_503, _504, _505.x, _505.y);
    }
    if (_508)
    {
        return _503;
    }
    if (_509)
    {
        _512 = _503 < 0.0f;
    }
    else
    {
        _512 = false;
    }
    if (_512)
    {
        return -_503;
    }
    return 1000000000.0f;
}

float _537(float _536)
{
    float _545 = max(_536, 0.0f);
    if (_545 <= 0.040449999272823333740234375f)
    {
        return _545 / 12.9200000762939453125f;
    }
    return pow((_545 + 0.054999999701976776123046875f) / 1.05499994754791259765625f, 2.400000095367431640625f);
}

float _555(float _554)
{
    float _559 = clamp(_554, 0.0f, 1.0f);
    if (_559 <= 0.003130800090730190277099609375f)
    {
        return _559 * 12.9200000762939453125f;
    }
    return (1.05499994754791259765625f * pow(_559, 0.4166666567325592041015625f)) - 0.054999999701976776123046875f;
}

float4 _570(float4 _568, uint _569)
{
    float3 _587 = 0.0f.xxx;
    if (_569 == 0u)
    {
        return _568;
    }
    if (!(_568.w > 0.0f))
    {
        return 0.0f.xxxx;
    }
    float3 _602 = _568.xyz / _568.w.xxx;
    float3 _609 = float3(_537(_602.x), _537(_602.y), _537(_602.z));
    _587 = _609;
    if (_569 == 1u)
    {
        _587 = float3((0.82246196269989013671875f * _609.x) + (0.17753803730010986328125f * _609.y), (0.03319419920444488525390625f * _609.x) + (0.96680581569671630859375f * _609.y), ((0.01708262972533702850341796875f * _609.x) + (0.0723974406719207763671875f * _609.y)) + (0.91051995754241943359375f * _609.z));
    }
    else
    {
        if (_569 == 2u)
        {
            _587 = float3((1.22494018077850341796875f * _609.x) - (0.22494018077850341796875f * _609.y), ((-0.0420569516718387603759765625f) * _609.x) + (1.04205691814422607421875f * _609.y), (((-0.01963754929602146148681640625f) * _609.x) - (0.07863605022430419921875f * _609.y)) + (1.09827363491058349609375f * _609.z));
        }
        else
        {
            return _568;
        }
    }
    return float4(float3(_555(_587.x), _555(_587.y), _555(_587.z)) * _568.w, _568.w);
}

int _332(int _334, int _335)
{
    return _334 / (((_335 == 0) || ((_334 == int(0x80000000)) && (_335 == (-1)))) ? 1 : _335);
}

int _348(int _349, int _350)
{
    return _349 - (((_350 == 0) || ((_349 == int(0x80000000)) && (_350 == (-1)))) ? 1 : _350) * (_349 / (((_350 == 0) || ((_349 == int(0x80000000)) && (_350 == (-1)))) ? 1 : _350));
}

float _134(float2 _131, float2 _132, float _133)
{
    float4 _146 = float4(_132, _131);
    bool _149 = all(bool4(_146.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _146.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _146.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _146.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    bool2 _152 = _149.xx;
    float2 _150 = float2(_152.x ? _132.x : 1.0f.xx.x, _152.y ? _132.y : 1.0f.xx.y);
    bool2 _154 = _149.xx;
    float2 _155 = float2(_154.x ? _131.x : 1.0f.xx.x, _154.y ? _131.y : 1.0f.xx.y) / _150;
    float _156 = length(_155);
    float _158 = length(_155 / _150);
    bool _160 = _149 ? (_158 > 0.0f) : false;
    return _160 ? max(_133, ((_156 - 1.0f) * _156) / (_160 ? _158 : 1.0f)) : _133;
}

float _172(float2 _168, float2 _169, float4 _170, float4 _171)
{
    float _175 = 0.0f;
    float2 _180 = _169 - _171.yz;
    float4 _188 = clamp(_170, 0.0f.xxxx, max(min(_169.x, _169.y), 0.0f).xxxx);
    float2 _191 = max(_171.wx - _168, _168 - _180);
    _175 = max(_191.x, _191.y);
    float2 _198 = _188.x.xx - _171.wx;
    _175 = _134((_171.wx - _168) + _198, _198, _175);
    float2 _206 = _188.y.xx - _171.yx;
    _175 = _134(float2(_168.x - _180.x, _171.wx.y - _168.y) + _206, _206, _175);
    float2 _220 = _188.z.xx - _171.yz;
    _175 = _134((_168 - _180) + _220, _220, _175);
    float2 _228 = _188.w.xx - _171.wz;
    _175 = _134(float2(_171.wx.x - _168.x, _168.y - _180.y) + _228, _228, _175);
    return any(bool2(_180.x <= _171.wx.x, _180.y <= _171.wx.y)) ? 1000000000.0f : _175;
}

float4 _246(float2 _242, float4 _243, float4 _244, float4 _245)
{
    if (all(bool4(_244.x <= 0.0f.xxxx.x, _244.y <= 0.0f.xxxx.y, _244.z <= 0.0f.xxxx.z, _244.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_245.x > 0.0f.xxxx.x, _245.y > 0.0f.xxxx.y, _245.z > 0.0f.xxxx.z, _245.w > 0.0f.xxxx.w)))
    {
        float2 _272 = _242 - _243.xy;
        float2 _276 = _243.zw - _245.yz;
        if (any(bool2(_276.x <= _245.wx.x, _276.y <= _245.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _283 = max(_245.wx - _272, _272 - _276);
        if (max(_283.x, _283.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_172(_272 + float2(-0.375f, -0.125f), _243.zw, _244, _245), _172(_272 + float2(0.125f, -0.375f), _243.zw, _244, _245), _172(_272 + float2(0.375f, 0.125f), _243.zw, _244, _245), _172(_272 + float2(-0.125f, 0.375f), _243.zw, _244, _245)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _307 = _242 - _243.xy;
    float _309 = _25(_307, _243.zw, _244);
    if (_309 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_309 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_25(_307 + float2(-0.375f, -0.125f), _243.zw, _244), _25(_307 + float2(0.125f, -0.375f), _243.zw, _244), _25(_307 + float2(0.375f, 0.125f), _243.zw, _244), _25(_307 + float2(-0.125f, 0.375f), _243.zw, _244)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _362(float2 _360, float _361)
{
    float4 _372 = 1.0f.xxxx;
    int _374 = 0;
    int _377 = 0;
    uint2 _398 = uint2(4294967295u, 4294967295u);
    if (_361 < (-0.5f))
    {
        return 1.0f;
    }
    _374 = int(clamp(_361 + 0.5f, -2147483648.0f, 2147483520.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _398.x, uint2(0u, 0u).y == _398.y)))
        {
            break;
        }
        _398 -= uint2(uint(_398.y == 0u), 1u);
        if (!(_377 < 32))
        {
            break;
        }
        int _416 = _332(_374, 64);
        int _419 = _348(_374, 64) * 4;
        int2 _420 = int2(_419, _416);
        int _422;
        spvTextureSize(_16, 0u, _422);
        float4 _431;
        if (uint(0) < uint(int(_422)))
        {
            uint _426_dummy_parameter;
            int2 _426 = int2(spvTextureSize(_16, uint(0), _426_dummy_parameter));
            if (all(bool2(uint(_420.x) < uint(_426.x), uint(_420.y) < uint(_426.y))))
            {
                _431 = _16.Load(int3(_420, 0));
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
        spvTextureSize(_16, 0u, _434);
        float4 _443;
        if (uint(0) < uint(int(_434)))
        {
            uint _438_dummy_parameter;
            int2 _438 = int2(spvTextureSize(_16, uint(0), _438_dummy_parameter));
            if (all(bool2(uint(_433.x) < uint(_438.x), uint(_433.y) < uint(_438.y))))
            {
                _443 = _16.Load(int3(_433, 0));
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
        spvTextureSize(_16, 0u, _446);
        float4 _455;
        if (uint(0) < uint(int(_446)))
        {
            uint _450_dummy_parameter;
            int2 _450 = int2(spvTextureSize(_16, uint(0), _450_dummy_parameter));
            if (all(bool2(uint(_445.x) < uint(_450.x), uint(_445.y) < uint(_450.y))))
            {
                _455 = _16.Load(int3(_445, 0));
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
        spvTextureSize(_16, 0u, _458);
        float4 _467;
        if (uint(0) < uint(int(_458)))
        {
            uint _462_dummy_parameter;
            int2 _462 = int2(spvTextureSize(_16, uint(0), _462_dummy_parameter));
            if (all(bool2(uint(_457.x) < uint(_462.x), uint(_457.y) < uint(_462.y))))
            {
                _467 = _16.Load(int3(_457, 0));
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
        _372 = min(_372, _246(_360, _431, _443, _455));
        if (all(bool4(_372.x <= 0.0f.xxxx.x, _372.y <= 0.0f.xxxx.y, _372.z <= 0.0f.xxxx.z, _372.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_467.x < (-0.5f))
        {
            break;
        }
        _374 = int(clamp(_467.x + 0.5f, -2147483648.0f, 2147483520.0f));
        _377++;
        continue;
    }
    return dot(_372, 0.25f.xxxx);
}

void frag_main()
{
    bool _739 = false;
    bool _733 = false;
    bool _727 = false;
    bool _721 = false;
    bool _715 = false;
    float2 _708 = 0.0f.xx;
    float4 _743 = 0.0f.xxxx;
    bool _737 = false;
    bool _731 = false;
    bool _725 = false;
    bool _719 = false;
    bool _713 = false;
    float _706 = 0.0f;
    bool _741 = false;
    bool _735 = false;
    bool _729 = false;
    bool _723 = false;
    bool _717 = false;
    bool _711 = false;
    _13 _671 = { gl_FragCoord, _675, _677, _679, _681, _683, _685, _687, _689 };
    uint _750 = uint(clamp(_671._m5.z, 0.0f, 4294967040.0f));
    uint _754 = (_750 >> 6u) & 15u;
    if (!((_750 & 32u) != 0u))
    {
        float2 _763 = _671._m0.xy - _671._m1.xy;
        _706 = clamp(0.5f - _25(_763, _671._m1.zw, _671._m2), 0.0f, 1.0f);
        _708 = _671._m6.xy + ((_763 / _671._m1.zw) * (_671._m6.zw - _671._m6.xy));
    }
    else
    {
        if ((_750 & 16384u) != 0u)
        {
            _691 = 0.0f.xxxx;
            return;
        }
        uint _786 = _750 & 15u;
        uint _788 = (_750 >> 10u) & 15u;
        float2 _793 = _671._m0.xy - _671._m6.zw;
        float _806 = dot(_671._m1.xy, _793);
        float _807 = dot(_671._m1.zw, _793);
        float2 _822 = float2(_671._m3.w, _671._m4.x);
        if (!((_786 & 1u) == 0u))
        {
            _711 = _806 >= _671._m2.x;
        }
        else
        {
            _711 = true;
        }
        if (_711)
        {
            if (!((_786 & 2u) == 0u))
            {
                _715 = _806 < _671._m2.w;
            }
            else
            {
                _715 = true;
            }
            _713 = _715;
        }
        else
        {
            _713 = false;
        }
        if (_713)
        {
            if (!((_786 & 4u) == 0u))
            {
                _719 = _807 >= _671._m3.z;
            }
            else
            {
                _719 = true;
            }
            _717 = _719;
        }
        else
        {
            _717 = false;
        }
        if (_717)
        {
            if (!((_786 & 8u) == 0u))
            {
                _723 = _807 < _671._m4.y;
            }
            else
            {
                _723 = true;
            }
            _721 = _723;
        }
        else
        {
            _721 = false;
        }
        if (!_721)
        {
            _691 = 0.0f.xxxx;
            return;
        }
        float _874 = dot(float2(-_671._m1.xy.y, _671._m1.xy.x), _793);
        float _875 = dot(float2(-_671._m1.zw.y, _671._m1.zw.x), _793);
        float _880 = _806 - (((_786 & 1u) == 0u) ? _671._m2.x : _671._m2.yz.x);
        float _885 = (((_786 & 2u) == 0u) ? _671._m2.w : _671._m3.xy.x) - _806;
        float _890 = _807 - (((_786 & 4u) == 0u) ? _671._m3.z : _822.x);
        float _895 = (((_786 & 8u) == 0u) ? _671._m4.y : _671._m4.zw.x) - _807;
        if (!((_788 & 1u) == 0u))
        {
            _725 = _880 >= 0.0f;
        }
        else
        {
            _725 = true;
        }
        if (!((_788 & 2u) == 0u))
        {
            _727 = _885 >= 0.0f;
        }
        else
        {
            _727 = true;
        }
        if (!((_788 & 4u) == 0u))
        {
            _729 = _890 >= 0.0f;
        }
        else
        {
            _729 = true;
        }
        if (!((_788 & 8u) == 0u))
        {
            _731 = _895 >= 0.0f;
        }
        else
        {
            _731 = true;
        }
        if (_725)
        {
            _733 = _727;
        }
        else
        {
            _733 = false;
        }
        if (_733)
        {
            _735 = _729;
        }
        else
        {
            _735 = false;
        }
        if (_735)
        {
            _737 = _731;
        }
        else
        {
            _737 = false;
        }
        if (_725)
        {
            _739 = _727;
        }
        else
        {
            _739 = false;
        }
        if (_729)
        {
            _741 = _731;
        }
        else
        {
            _741 = false;
        }
        float _970 = min(min(_510(_880, _874, _671._m2.yz, (_788 & 1u) != 0u, (_786 & 1u) != 0u, _737, _741), _510(_885, _874, _671._m3.xy, (_788 & 2u) != 0u, (_786 & 2u) != 0u, _737, _741)), min(_510(_890, _875, _822, (_788 & 4u) != 0u, (_786 & 4u) != 0u, _737, _739), _510(_895, _875, _671._m4.zw, (_788 & 8u) != 0u, (_786 & 8u) != 0u, _737, _739)));
        _706 = clamp(0.5f - (_737 ? (-_970) : _970), 0.0f, 1.0f);
        _708 = _671._m6.xy + float2(dot(_671._m8.xy, _793), dot(_671._m8.zw, _793));
    }
    _743 = _18.SampleLevel(_19, clamp(_708, _671._m7.xy, _671._m7.zw), 0.0f);
    if (_754 != 0u)
    {
        _743 = _570(_743, _754);
    }
    _691 = _743 * ((_706 * _671._m5.x) * _362(_671._m0.xy, _671._m5.y));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _675 = stage_input._675;
    _677 = stage_input._677;
    _679 = stage_input._679;
    _681 = stage_input._681;
    _683 = stage_input._683;
    _685 = stage_input._685;
    _687 = stage_input._687;
    _689 = stage_input._689;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._691 = _691;
    return stage_output;
}
