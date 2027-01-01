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
static float4 _722;
static float4 _724;
static float4 _726;
static float4 _728;
static float4 _730;
static float4 _732;
static float4 _734;
static float4 _736;
static float4 _738;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _722 : TEXCOORD0;
    nointerpolation float4 _724 : TEXCOORD1;
    nointerpolation float4 _726 : TEXCOORD2;
    nointerpolation float4 _728 : TEXCOORD3;
    nointerpolation float4 _730 : TEXCOORD4;
    nointerpolation float4 _732 : TEXCOORD5;
    nointerpolation float4 _734 : TEXCOORD6;
    nointerpolation float4 _736 : TEXCOORD7;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _738 : SV_Target0;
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

float _471(float _467, float _468, float _469, float _470)
{
    return length(float2(_467, max(max(_469 - _468, _468 - _470), 0.0f)));
}

float _488(float _481, float _482, float2 _483, bool _484, bool _485, bool _486, bool _487)
{
    bool _490 = false;
    if (!_484)
    {
        return 1000000000.0f;
    }
    if (!_485)
    {
        return _471(_481, _482, _483.x, _483.y);
    }
    if (_486)
    {
        return _481;
    }
    if (_487)
    {
        _490 = _481 < 0.0f;
    }
    else
    {
        _490 = false;
    }
    if (_490)
    {
        return -_481;
    }
    return 1000000000.0f;
}

float _547(float _546)
{
    float _549 = abs(_546);
    if (_549 <= 0.040449999272823333740234375f)
    {
        return sign(_546) * (_549 / 12.9200000762939453125f);
    }
    return sign(_546) * pow((_549 + 0.054999999701976776123046875f) / 1.05499994754791259765625f, 2.400000095367431640625f);
}

float _515(float _514)
{
    float _523 = max(_514, 0.0f);
    if (_523 <= 0.040449999272823333740234375f)
    {
        return _523 / 12.9200000762939453125f;
    }
    return pow((_523 + 0.054999999701976776123046875f) / 1.05499994754791259765625f, 2.400000095367431640625f);
}

float _533(float _532)
{
    float _537 = clamp(_532, 0.0f, 1.0f);
    if (_537 <= 0.003130800090730190277099609375f)
    {
        return _537 * 12.9200000762939453125f;
    }
    return (1.05499994754791259765625f * pow(_537, 0.4166666567325592041015625f)) - 0.054999999701976776123046875f;
}

float4 _564(float4 _562, uint _563)
{
    bool _583 = false;
    float3 _585 = 0.0f.xxx;
    float3 _588 = 0.0f.xxx;
    if (_563 == 0u)
    {
        return _562;
    }
    if (!(_562.w > 0.0f))
    {
        return 0.0f.xxxx;
    }
    if (!(_563 == 3u))
    {
        _583 = _563 == 4u;
    }
    else
    {
        _583 = true;
    }
    if (_583)
    {
        float3 _611 = _562.xyz / _562.w.xxx;
        float3 _618 = float3(_547(_611.x), _547(_611.y), _547(_611.z));
        _585 = _618;
        if (_563 == 4u)
        {
            _585 = float3((1.22494018077850341796875f * _618.x) - (0.22494018077850341796875f * _618.y), ((-0.0420569516718387603759765625f) * _618.x) + (1.04205691814422607421875f * _618.y), (((-0.01963754929602146148681640625f) * _618.x) - (0.07863605022430419921875f * _618.y)) + (1.09827363491058349609375f * _618.z));
        }
        return float4(_585 * _562.w, _562.w);
    }
    float3 _649 = _562.xyz / _562.w.xxx;
    float3 _656 = float3(_515(_649.x), _515(_649.y), _515(_649.z));
    _588 = _656;
    if (_563 == 1u)
    {
        _588 = float3((0.82246196269989013671875f * _656.x) + (0.17753803730010986328125f * _656.y), (0.03319419920444488525390625f * _656.x) + (0.96680581569671630859375f * _656.y), ((0.01708262972533702850341796875f * _656.x) + (0.0723974406719207763671875f * _656.y)) + (0.91051995754241943359375f * _656.z));
    }
    else
    {
        if (_563 == 2u)
        {
            _588 = float3((1.22494018077850341796875f * _656.x) - (0.22494018077850341796875f * _656.y), ((-0.0420569516718387603759765625f) * _656.x) + (1.04205691814422607421875f * _656.y), (((-0.01963754929602146148681640625f) * _656.x) - (0.07863605022430419921875f * _656.y)) + (1.09827363491058349609375f * _656.z));
        }
        else
        {
            return _562;
        }
    }
    return float4(float3(_533(_588.x), _533(_588.y), _533(_588.z)) * _562.w, _562.w);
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

float _335(float2 _333, float _334)
{
    float4 _348 = 1.0f.xxxx;
    uint _350 = 0u;
    int _353 = 0;
    uint2 _374 = uint2(4294967295u, 4294967295u);
    if (_334 < (-0.5f))
    {
        return 1.0f;
    }
    _350 = uint(clamp(_334 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _374.x, uint2(0u, 0u).y == _374.y)))
        {
            break;
        }
        _374 -= uint2(uint(_374.y == 0u), 1u);
        if (!(_353 < 32))
        {
            break;
        }
        int _393 = int(_350 >> 6u);
        int _397 = int((_350 & 63u) << 2u);
        int2 _398 = int2(_397, _393);
        int _400;
        spvTextureSize(_16, 0u, _400);
        float4 _409;
        if (uint(0) < uint(int(_400)))
        {
            uint _404_dummy_parameter;
            int2 _404 = int2(spvTextureSize(_16, uint(0), _404_dummy_parameter));
            if (all(bool2(uint(_398.x) < uint(_404.x), uint(_398.y) < uint(_404.y))))
            {
                _409 = _16.Load(int3(_398, 0));
            }
            else
            {
                _409 = 0.0f.xxxx;
            }
        }
        else
        {
            _409 = 0.0f.xxxx;
        }
        int2 _411 = int2(_397 + 1, _393);
        int _412;
        spvTextureSize(_16, 0u, _412);
        float4 _421;
        if (uint(0) < uint(int(_412)))
        {
            uint _416_dummy_parameter;
            int2 _416 = int2(spvTextureSize(_16, uint(0), _416_dummy_parameter));
            if (all(bool2(uint(_411.x) < uint(_416.x), uint(_411.y) < uint(_416.y))))
            {
                _421 = _16.Load(int3(_411, 0));
            }
            else
            {
                _421 = 0.0f.xxxx;
            }
        }
        else
        {
            _421 = 0.0f.xxxx;
        }
        int2 _423 = int2(_397 + 2, _393);
        int _424;
        spvTextureSize(_16, 0u, _424);
        float4 _433;
        if (uint(0) < uint(int(_424)))
        {
            uint _428_dummy_parameter;
            int2 _428 = int2(spvTextureSize(_16, uint(0), _428_dummy_parameter));
            if (all(bool2(uint(_423.x) < uint(_428.x), uint(_423.y) < uint(_428.y))))
            {
                _433 = _16.Load(int3(_423, 0));
            }
            else
            {
                _433 = 0.0f.xxxx;
            }
        }
        else
        {
            _433 = 0.0f.xxxx;
        }
        int2 _435 = int2(_397 + 3, _393);
        int _436;
        spvTextureSize(_16, 0u, _436);
        float4 _445;
        if (uint(0) < uint(int(_436)))
        {
            uint _440_dummy_parameter;
            int2 _440 = int2(spvTextureSize(_16, uint(0), _440_dummy_parameter));
            if (all(bool2(uint(_435.x) < uint(_440.x), uint(_435.y) < uint(_440.y))))
            {
                _445 = _16.Load(int3(_435, 0));
            }
            else
            {
                _445 = 0.0f.xxxx;
            }
        }
        else
        {
            _445 = 0.0f.xxxx;
        }
        _348 = min(_348, _246(_333, _409, _421, _433));
        if (all(bool4(_348.x <= 0.0f.xxxx.x, _348.y <= 0.0f.xxxx.y, _348.z <= 0.0f.xxxx.z, _348.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_445.x < (-0.5f))
        {
            break;
        }
        _350 = uint(clamp(_445.x + 0.5f, 0.0f, 4294967040.0f));
        _353++;
        continue;
    }
    return dot(_348, 0.25f.xxxx);
}

void frag_main()
{
    bool _783 = false;
    bool _777 = false;
    bool _771 = false;
    bool _765 = false;
    bool _759 = false;
    float2 _752 = 0.0f.xx;
    float4 _787 = 0.0f.xxxx;
    bool _781 = false;
    bool _775 = false;
    bool _769 = false;
    bool _763 = false;
    bool _757 = false;
    float _750 = 0.0f;
    bool _785 = false;
    bool _779 = false;
    bool _773 = false;
    bool _767 = false;
    bool _761 = false;
    bool _755 = false;
    _13 _718 = { gl_FragCoord, _722, _724, _726, _728, _730, _732, _734, _736 };
    uint _793 = uint(clamp(_718._m5.z, 0.0f, 4294967040.0f));
    uint _797 = (_793 >> 6u) & 15u;
    if (!((_793 & 32u) != 0u))
    {
        float2 _806 = _718._m0.xy - _718._m1.xy;
        _750 = clamp(0.5f - _25(_806, _718._m1.zw, _718._m2), 0.0f, 1.0f);
        _752 = _718._m6.xy + ((_806 / _718._m1.zw) * (_718._m6.zw - _718._m6.xy));
    }
    else
    {
        if ((_793 & 16384u) != 0u)
        {
            _738 = 0.0f.xxxx;
            return;
        }
        uint _829 = _793 & 15u;
        uint _831 = (_793 >> 10u) & 15u;
        float2 _836 = _718._m0.xy - _718._m6.zw;
        float _849 = dot(_718._m1.xy, _836);
        float _850 = dot(_718._m1.zw, _836);
        float2 _865 = float2(_718._m3.w, _718._m4.x);
        if (!((_829 & 1u) == 0u))
        {
            _755 = _849 >= _718._m2.x;
        }
        else
        {
            _755 = true;
        }
        if (_755)
        {
            if (!((_829 & 2u) == 0u))
            {
                _759 = _849 < _718._m2.w;
            }
            else
            {
                _759 = true;
            }
            _757 = _759;
        }
        else
        {
            _757 = false;
        }
        if (_757)
        {
            if (!((_829 & 4u) == 0u))
            {
                _763 = _850 >= _718._m3.z;
            }
            else
            {
                _763 = true;
            }
            _761 = _763;
        }
        else
        {
            _761 = false;
        }
        if (_761)
        {
            if (!((_829 & 8u) == 0u))
            {
                _767 = _850 < _718._m4.y;
            }
            else
            {
                _767 = true;
            }
            _765 = _767;
        }
        else
        {
            _765 = false;
        }
        if (!_765)
        {
            _738 = 0.0f.xxxx;
            return;
        }
        float _917 = dot(float2(-_718._m1.xy.y, _718._m1.xy.x), _836);
        float _918 = dot(float2(-_718._m1.zw.y, _718._m1.zw.x), _836);
        float _923 = _849 - (((_829 & 1u) == 0u) ? _718._m2.x : _718._m2.yz.x);
        float _928 = (((_829 & 2u) == 0u) ? _718._m2.w : _718._m3.xy.x) - _849;
        float _933 = _850 - (((_829 & 4u) == 0u) ? _718._m3.z : _865.x);
        float _938 = (((_829 & 8u) == 0u) ? _718._m4.y : _718._m4.zw.x) - _850;
        if (!((_831 & 1u) == 0u))
        {
            _769 = _923 >= 0.0f;
        }
        else
        {
            _769 = true;
        }
        if (!((_831 & 2u) == 0u))
        {
            _771 = _928 >= 0.0f;
        }
        else
        {
            _771 = true;
        }
        if (!((_831 & 4u) == 0u))
        {
            _773 = _933 >= 0.0f;
        }
        else
        {
            _773 = true;
        }
        if (!((_831 & 8u) == 0u))
        {
            _775 = _938 >= 0.0f;
        }
        else
        {
            _775 = true;
        }
        if (_769)
        {
            _777 = _771;
        }
        else
        {
            _777 = false;
        }
        if (_777)
        {
            _779 = _773;
        }
        else
        {
            _779 = false;
        }
        if (_779)
        {
            _781 = _775;
        }
        else
        {
            _781 = false;
        }
        if (_769)
        {
            _783 = _771;
        }
        else
        {
            _783 = false;
        }
        if (_773)
        {
            _785 = _775;
        }
        else
        {
            _785 = false;
        }
        float _1013 = min(min(_488(_923, _917, _718._m2.yz, (_831 & 1u) != 0u, (_829 & 1u) != 0u, _781, _785), _488(_928, _917, _718._m3.xy, (_831 & 2u) != 0u, (_829 & 2u) != 0u, _781, _785)), min(_488(_933, _918, _865, (_831 & 4u) != 0u, (_829 & 4u) != 0u, _781, _783), _488(_938, _918, _718._m4.zw, (_831 & 8u) != 0u, (_829 & 8u) != 0u, _781, _783)));
        _750 = clamp(0.5f - (_781 ? (-_1013) : _1013), 0.0f, 1.0f);
        _752 = _718._m6.xy + float2(dot(_718._m8.xy, _836), dot(_718._m8.zw, _836));
    }
    _787 = _18.SampleLevel(_19, clamp(_752, _718._m7.xy, _718._m7.zw), 0.0f);
    if (_797 != 0u)
    {
        _787 = _564(_787, _797);
    }
    _738 = _787 * ((_750 * _718._m5.x) * _335(_718._m0.xy, _718._m5.y));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _722 = stage_input._722;
    _724 = stage_input._724;
    _726 = stage_input._726;
    _728 = stage_input._728;
    _730 = stage_input._730;
    _732 = stage_input._732;
    _734 = stage_input._734;
    _736 = stage_input._736;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._738 = _738;
    return stage_output;
}
