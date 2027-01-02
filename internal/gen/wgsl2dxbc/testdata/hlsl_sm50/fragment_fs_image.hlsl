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
static float4 _769;
static float4 _771;
static float4 _773;
static float4 _775;
static float4 _777;
static float4 _779;
static float4 _781;
static float4 _783;
static float4 _785;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _769 : TEXCOORD0;
    nointerpolation float4 _771 : TEXCOORD1;
    nointerpolation float4 _773 : TEXCOORD2;
    nointerpolation float4 _775 : TEXCOORD3;
    nointerpolation float4 _777 : TEXCOORD4;
    nointerpolation float4 _779 : TEXCOORD5;
    nointerpolation float4 _781 : TEXCOORD6;
    nointerpolation float4 _783 : TEXCOORD7;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _785 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float _23(float2 _22)
{
    float2 _33 = abs(_22);
    float _36 = max(_33.x, _33.y);
    return length(_33 * ((_36 < 1.3877787807814456755295395851135e-17f) ? 79228162514264337593543950336.0f : ((_36 > 72057594037927936.0f) ? 8.4703294725430033906832250067964e-22f : 1.0f))) * ((_36 < 1.3877787807814456755295395851135e-17f) ? 1.2621774483536188886587657044525e-29f : ((_36 > 72057594037927936.0f) ? 1180591620717411303424.0f : 1.0f));
}

float _52(float2 _49, float2 _50, float4 _51)
{
    float _58 = 0.0f;
    float4 _67 = clamp(_51, 0.0f.xxxx, max(min(_50.x, _50.y), 0.0f).xxxx);
    float2 _70 = max(-_49, _49 - _50);
    _58 = _23(max(_70, 0.0f.xx)) + min(max(_70.x, _70.y), 0.0f);
    float2 _80 = _67.x.xx - _49;
    float3 _84 = float3(_67.x, _80);
    _58 = all(bool3(_84.x > 0.0f.xxx.x, _84.y > 0.0f.xxx.y, _84.z > 0.0f.xxx.z)) ? max(_58, _23(_80) - _67.x) : _58;
    float2 _103 = float2(_49.x - (_50.x - _67.y), _67.y - _49.y);
    float3 _107 = float3(_67.y, _103);
    _58 = all(bool3(_107.x > 0.0f.xxx.x, _107.y > 0.0f.xxx.y, _107.z > 0.0f.xxx.z)) ? max(_58, _23(_103) - _67.y) : _58;
    float2 _120 = _49 - (_50 - _67.z.xx);
    float3 _124 = float3(_67.z, _120);
    _58 = all(bool3(_124.x > 0.0f.xxx.x, _124.y > 0.0f.xxx.y, _124.z > 0.0f.xxx.z)) ? max(_58, _23(_120) - _67.z) : _58;
    float2 _142 = float2(_67.w - _49.x, _49.y - (_50.y - _67.w));
    float3 _146 = float3(_67.w, _142);
    _58 = all(bool3(_146.x > 0.0f.xxx.x, _146.y > 0.0f.xxx.y, _146.z > 0.0f.xxx.z)) ? max(_58, _23(_142) - _67.w) : _58;
    return _58;
}

float _518(float _514, float _515, float _516, float _517)
{
    return length(float2(_514, max(max(_516 - _515, _515 - _517), 0.0f)));
}

float _535(float _528, float _529, float2 _530, bool _531, bool _532, bool _533, bool _534)
{
    bool _537 = false;
    if (!_531)
    {
        return 1000000000.0f;
    }
    if (!_532)
    {
        return _518(_528, _529, _530.x, _530.y);
    }
    if (_533)
    {
        return _528;
    }
    if (_534)
    {
        _537 = _528 < 0.0f;
    }
    else
    {
        _537 = false;
    }
    if (_537)
    {
        return -_528;
    }
    return 1000000000.0f;
}

float _594(float _593)
{
    float _596 = abs(_593);
    if (_596 <= 0.040449999272823333740234375f)
    {
        return sign(_593) * (_596 / 12.9200000762939453125f);
    }
    return sign(_593) * pow((_596 + 0.054999999701976776123046875f) / 1.05499994754791259765625f, 2.400000095367431640625f);
}

float _562(float _561)
{
    float _570 = max(_561, 0.0f);
    if (_570 <= 0.040449999272823333740234375f)
    {
        return _570 / 12.9200000762939453125f;
    }
    return pow((_570 + 0.054999999701976776123046875f) / 1.05499994754791259765625f, 2.400000095367431640625f);
}

float _580(float _579)
{
    float _584 = clamp(_579, 0.0f, 1.0f);
    if (_584 <= 0.003130800090730190277099609375f)
    {
        return _584 * 12.9200000762939453125f;
    }
    return (1.05499994754791259765625f * pow(_584, 0.4166666567325592041015625f)) - 0.054999999701976776123046875f;
}

float4 _611(float4 _609, uint _610)
{
    bool _630 = false;
    float3 _632 = 0.0f.xxx;
    float3 _635 = 0.0f.xxx;
    if (_610 == 0u)
    {
        return _609;
    }
    if (!(_609.w > 0.0f))
    {
        return 0.0f.xxxx;
    }
    if (!(_610 == 3u))
    {
        _630 = _610 == 4u;
    }
    else
    {
        _630 = true;
    }
    if (_630)
    {
        float3 _658 = _609.xyz / _609.w.xxx;
        float3 _665 = float3(_594(_658.x), _594(_658.y), _594(_658.z));
        _632 = _665;
        if (_610 == 4u)
        {
            _632 = float3((1.22494018077850341796875f * _665.x) - (0.22494018077850341796875f * _665.y), ((-0.0420569516718387603759765625f) * _665.x) + (1.04205691814422607421875f * _665.y), (((-0.01963754929602146148681640625f) * _665.x) - (0.07863605022430419921875f * _665.y)) + (1.09827363491058349609375f * _665.z));
        }
        return float4(_632 * _609.w, _609.w);
    }
    float3 _696 = _609.xyz / _609.w.xxx;
    float3 _703 = float3(_562(_696.x), _562(_696.y), _562(_696.z));
    _635 = _703;
    if (_610 == 1u)
    {
        _635 = float3((0.82246196269989013671875f * _703.x) + (0.17753803730010986328125f * _703.y), (0.03319419920444488525390625f * _703.x) + (0.96680581569671630859375f * _703.y), ((0.01708262972533702850341796875f * _703.x) + (0.0723974406719207763671875f * _703.y)) + (0.91051995754241943359375f * _703.z));
    }
    else
    {
        if (_610 == 2u)
        {
            _635 = float3((1.22494018077850341796875f * _703.x) - (0.22494018077850341796875f * _703.y), ((-0.0420569516718387603759765625f) * _703.x) + (1.04205691814422607421875f * _703.y), (((-0.01963754929602146148681640625f) * _703.x) - (0.07863605022430419921875f * _703.y)) + (1.09827363491058349609375f * _703.z));
        }
        else
        {
            return _609;
        }
    }
    return float4(float3(_580(_635.x), _580(_635.y), _580(_635.z)) * _609.w, _609.w);
}

float _161(float2 _158, float2 _159, float _160)
{
    float4 _176 = float4(_159, _158);
    bool _179 = all(bool4(_176.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _176.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _176.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _176.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    float2 _180 = min(_159, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _183 = _179.xx;
    float2 _181 = float2(_183.x ? _180.x : 1.0f.xx.x, _183.y ? _180.y : 1.0f.xx.y);
    float2 _184 = min(_158, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _186 = _179.xx;
    float _189 = min(_181.x, _181.y);
    float2 _191 = _189.xx / _181;
    float2 _192 = float2(_186.x ? _184.x : 1.0f.xx.x, _186.y ? _184.y : 1.0f.xx.y) * _191;
    float _198 = (max(_192.x, _192.y) > 8.5070591730234615865843651857942e+37f) ? 0.5f : 1.0f;
    float _200 = _23(_192 * _198);
    float _202 = _23((_192 * _191) * _198);
    bool _204 = _179 ? (_202 > 0.0f) : false;
    float _207 = _200 - (_189 * _198);
    return _204 ? max(_160, (_207 == 0.0f) ? 0.0f : ((_207 / _198) * (_200 / (_204 ? _202 : 1.0f)))) : _160;
}

float _220(float2 _216, float2 _217, float4 _218, float4 _219)
{
    float _223 = 0.0f;
    float2 _228 = _217 - _219.yz;
    float4 _236 = clamp(_218, 0.0f.xxxx, max(min(_217.x, _217.y), 0.0f).xxxx);
    float2 _239 = max(_219.wx - _216, _216 - _228);
    _223 = max(_239.x, _239.y);
    float2 _246 = _236.x.xx - _219.wx;
    _223 = _161((_219.wx - _216) + _246, _246, _223);
    float2 _254 = _236.y.xx - _219.yx;
    _223 = _161(float2(_216.x - _228.x, _219.wx.y - _216.y) + _254, _254, _223);
    float2 _268 = _236.z.xx - _219.yz;
    _223 = _161((_216 - _228) + _268, _268, _223);
    float2 _276 = _236.w.xx - _219.wz;
    _223 = _161(float2(_219.wx.x - _216.x, _216.y - _228.y) + _276, _276, _223);
    return any(bool2(_228.x <= _219.wx.x, _228.y <= _219.wx.y)) ? 1000000000.0f : _223;
}

float4 _294(float2 _290, float4 _291, float4 _292, float4 _293)
{
    if (all(bool4(_292.x <= 0.0f.xxxx.x, _292.y <= 0.0f.xxxx.y, _292.z <= 0.0f.xxxx.z, _292.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_293.x > 0.0f.xxxx.x, _293.y > 0.0f.xxxx.y, _293.z > 0.0f.xxxx.z, _293.w > 0.0f.xxxx.w)))
    {
        float2 _319 = _290 - _291.xy;
        float2 _323 = _291.zw - _293.yz;
        if (any(bool2(_323.x <= _293.wx.x, _323.y <= _293.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _330 = max(_293.wx - _319, _319 - _323);
        if (max(_330.x, _330.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_220(_319 + float2(-0.375f, -0.125f), _291.zw, _292, _293), _220(_319 + float2(0.125f, -0.375f), _291.zw, _292, _293), _220(_319 + float2(0.375f, 0.125f), _291.zw, _292, _293), _220(_319 + float2(-0.125f, 0.375f), _291.zw, _292, _293)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _354 = _290 - _291.xy;
    float _356 = _52(_354, _291.zw, _292);
    if (_356 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_356 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_52(_354 + float2(-0.375f, -0.125f), _291.zw, _292), _52(_354 + float2(0.125f, -0.375f), _291.zw, _292), _52(_354 + float2(0.375f, 0.125f), _291.zw, _292), _52(_354 + float2(-0.125f, 0.375f), _291.zw, _292)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _382(float2 _380, float _381)
{
    float4 _395 = 1.0f.xxxx;
    uint _397 = 0u;
    int _400 = 0;
    uint2 _421 = uint2(4294967295u, 4294967295u);
    if (_381 < (-0.5f))
    {
        return 1.0f;
    }
    _397 = uint(clamp(_381 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _421.x, uint2(0u, 0u).y == _421.y)))
        {
            break;
        }
        _421 -= uint2(uint(_421.y == 0u), 1u);
        if (!(_400 < 32))
        {
            break;
        }
        int _440 = int(_397 >> 6u);
        int _444 = int((_397 & 63u) << 2u);
        int2 _445 = int2(_444, _440);
        int _447;
        spvTextureSize(_16, 0u, _447);
        float4 _456;
        if (uint(0) < uint(int(_447)))
        {
            uint _451_dummy_parameter;
            int2 _451 = int2(spvTextureSize(_16, uint(0), _451_dummy_parameter));
            if (all(bool2(uint(_445.x) < uint(_451.x), uint(_445.y) < uint(_451.y))))
            {
                _456 = _16.Load(int3(_445, 0));
            }
            else
            {
                _456 = 0.0f.xxxx;
            }
        }
        else
        {
            _456 = 0.0f.xxxx;
        }
        int2 _458 = int2(_444 + 1, _440);
        int _459;
        spvTextureSize(_16, 0u, _459);
        float4 _468;
        if (uint(0) < uint(int(_459)))
        {
            uint _463_dummy_parameter;
            int2 _463 = int2(spvTextureSize(_16, uint(0), _463_dummy_parameter));
            if (all(bool2(uint(_458.x) < uint(_463.x), uint(_458.y) < uint(_463.y))))
            {
                _468 = _16.Load(int3(_458, 0));
            }
            else
            {
                _468 = 0.0f.xxxx;
            }
        }
        else
        {
            _468 = 0.0f.xxxx;
        }
        int2 _470 = int2(_444 + 2, _440);
        int _471;
        spvTextureSize(_16, 0u, _471);
        float4 _480;
        if (uint(0) < uint(int(_471)))
        {
            uint _475_dummy_parameter;
            int2 _475 = int2(spvTextureSize(_16, uint(0), _475_dummy_parameter));
            if (all(bool2(uint(_470.x) < uint(_475.x), uint(_470.y) < uint(_475.y))))
            {
                _480 = _16.Load(int3(_470, 0));
            }
            else
            {
                _480 = 0.0f.xxxx;
            }
        }
        else
        {
            _480 = 0.0f.xxxx;
        }
        int2 _482 = int2(_444 + 3, _440);
        int _483;
        spvTextureSize(_16, 0u, _483);
        float4 _492;
        if (uint(0) < uint(int(_483)))
        {
            uint _487_dummy_parameter;
            int2 _487 = int2(spvTextureSize(_16, uint(0), _487_dummy_parameter));
            if (all(bool2(uint(_482.x) < uint(_487.x), uint(_482.y) < uint(_487.y))))
            {
                _492 = _16.Load(int3(_482, 0));
            }
            else
            {
                _492 = 0.0f.xxxx;
            }
        }
        else
        {
            _492 = 0.0f.xxxx;
        }
        _395 = min(_395, _294(_380, _456, _468, _480));
        if (all(bool4(_395.x <= 0.0f.xxxx.x, _395.y <= 0.0f.xxxx.y, _395.z <= 0.0f.xxxx.z, _395.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_492.x < (-0.5f))
        {
            break;
        }
        _397 = uint(clamp(_492.x + 0.5f, 0.0f, 4294967040.0f));
        _400++;
        continue;
    }
    return dot(_395, 0.25f.xxxx);
}

void frag_main()
{
    bool _830 = false;
    bool _824 = false;
    bool _818 = false;
    bool _812 = false;
    bool _806 = false;
    float2 _799 = 0.0f.xx;
    float4 _834 = 0.0f.xxxx;
    bool _828 = false;
    bool _822 = false;
    bool _816 = false;
    bool _810 = false;
    bool _804 = false;
    float _797 = 0.0f;
    bool _832 = false;
    bool _826 = false;
    bool _820 = false;
    bool _814 = false;
    bool _808 = false;
    bool _802 = false;
    _13 _765 = { gl_FragCoord, _769, _771, _773, _775, _777, _779, _781, _783 };
    uint _840 = uint(clamp(_765._m5.z, 0.0f, 4294967040.0f));
    uint _844 = (_840 >> 6u) & 15u;
    if (!((_840 & 32u) != 0u))
    {
        float2 _853 = _765._m0.xy - _765._m1.xy;
        _797 = clamp(0.5f - _52(_853, _765._m1.zw, _765._m2), 0.0f, 1.0f);
        _799 = _765._m6.xy + ((_853 / _765._m1.zw) * (_765._m6.zw - _765._m6.xy));
    }
    else
    {
        if ((_840 & 16384u) != 0u)
        {
            _785 = 0.0f.xxxx;
            return;
        }
        uint _876 = _840 & 15u;
        uint _878 = (_840 >> 10u) & 15u;
        float2 _883 = _765._m0.xy - _765._m6.zw;
        float _896 = dot(_765._m1.xy, _883);
        float _897 = dot(_765._m1.zw, _883);
        float2 _912 = float2(_765._m3.w, _765._m4.x);
        if (!((_876 & 1u) == 0u))
        {
            _802 = _896 >= _765._m2.x;
        }
        else
        {
            _802 = true;
        }
        if (_802)
        {
            if (!((_876 & 2u) == 0u))
            {
                _806 = _896 < _765._m2.w;
            }
            else
            {
                _806 = true;
            }
            _804 = _806;
        }
        else
        {
            _804 = false;
        }
        if (_804)
        {
            if (!((_876 & 4u) == 0u))
            {
                _810 = _897 >= _765._m3.z;
            }
            else
            {
                _810 = true;
            }
            _808 = _810;
        }
        else
        {
            _808 = false;
        }
        if (_808)
        {
            if (!((_876 & 8u) == 0u))
            {
                _814 = _897 < _765._m4.y;
            }
            else
            {
                _814 = true;
            }
            _812 = _814;
        }
        else
        {
            _812 = false;
        }
        if (!_812)
        {
            _785 = 0.0f.xxxx;
            return;
        }
        float _964 = dot(float2(-_765._m1.xy.y, _765._m1.xy.x), _883);
        float _965 = dot(float2(-_765._m1.zw.y, _765._m1.zw.x), _883);
        float _970 = _896 - (((_876 & 1u) == 0u) ? _765._m2.x : _765._m2.yz.x);
        float _975 = (((_876 & 2u) == 0u) ? _765._m2.w : _765._m3.xy.x) - _896;
        float _980 = _897 - (((_876 & 4u) == 0u) ? _765._m3.z : _912.x);
        float _985 = (((_876 & 8u) == 0u) ? _765._m4.y : _765._m4.zw.x) - _897;
        if (!((_878 & 1u) == 0u))
        {
            _816 = _970 >= 0.0f;
        }
        else
        {
            _816 = true;
        }
        if (!((_878 & 2u) == 0u))
        {
            _818 = _975 >= 0.0f;
        }
        else
        {
            _818 = true;
        }
        if (!((_878 & 4u) == 0u))
        {
            _820 = _980 >= 0.0f;
        }
        else
        {
            _820 = true;
        }
        if (!((_878 & 8u) == 0u))
        {
            _822 = _985 >= 0.0f;
        }
        else
        {
            _822 = true;
        }
        if (_816)
        {
            _824 = _818;
        }
        else
        {
            _824 = false;
        }
        if (_824)
        {
            _826 = _820;
        }
        else
        {
            _826 = false;
        }
        if (_826)
        {
            _828 = _822;
        }
        else
        {
            _828 = false;
        }
        if (_816)
        {
            _830 = _818;
        }
        else
        {
            _830 = false;
        }
        if (_820)
        {
            _832 = _822;
        }
        else
        {
            _832 = false;
        }
        float _1060 = min(min(_535(_970, _964, _765._m2.yz, (_878 & 1u) != 0u, (_876 & 1u) != 0u, _828, _832), _535(_975, _964, _765._m3.xy, (_878 & 2u) != 0u, (_876 & 2u) != 0u, _828, _832)), min(_535(_980, _965, _912, (_878 & 4u) != 0u, (_876 & 4u) != 0u, _828, _830), _535(_985, _965, _765._m4.zw, (_878 & 8u) != 0u, (_876 & 8u) != 0u, _828, _830)));
        _797 = clamp(0.5f - (_828 ? (-_1060) : _1060), 0.0f, 1.0f);
        _799 = _765._m6.xy + float2(dot(_765._m8.xy, _883), dot(_765._m8.zw, _883));
    }
    _834 = _18.SampleLevel(_19, clamp(_799, _765._m7.xy, _765._m7.zw), 0.0f);
    if (_844 != 0u)
    {
        _834 = _611(_834, _844);
    }
    _785 = _834 * ((_797 * _765._m5.x) * _382(_765._m0.xy, _765._m5.y));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _769 = stage_input._769;
    _771 = stage_input._771;
    _773 = stage_input._773;
    _775 = stage_input._775;
    _777 = stage_input._777;
    _779 = stage_input._779;
    _781 = stage_input._781;
    _783 = stage_input._783;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._785 = _785;
    return stage_output;
}
