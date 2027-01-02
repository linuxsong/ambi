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
static float4 _808;
static float4 _810;
static float4 _812;
static float4 _814;
static float4 _816;
static float4 _818;
static float4 _820;
static float4 _822;
static float4 _824;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _808 : TEXCOORD0;
    nointerpolation float4 _810 : TEXCOORD1;
    nointerpolation float4 _812 : TEXCOORD2;
    nointerpolation float4 _814 : TEXCOORD3;
    nointerpolation float4 _816 : TEXCOORD4;
    nointerpolation float4 _818 : TEXCOORD5;
    nointerpolation float4 _820 : TEXCOORD6;
    nointerpolation float4 _822 : TEXCOORD7;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _824 : SV_Target0;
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

float _557(float _553, float _554, float _555, float _556)
{
    return length(float2(_553, max(max(_555 - _554, _554 - _556), 0.0f)));
}

float _574(float _567, float _568, float2 _569, bool _570, bool _571, bool _572, bool _573)
{
    bool _576 = false;
    if (!_570)
    {
        return 1000000000.0f;
    }
    if (!_571)
    {
        return _557(_567, _568, _569.x, _569.y);
    }
    if (_572)
    {
        return _567;
    }
    if (_573)
    {
        _576 = _567 < 0.0f;
    }
    else
    {
        _576 = false;
    }
    if (_576)
    {
        return -_567;
    }
    return 1000000000.0f;
}

float _633(float _632)
{
    float _635 = abs(_632);
    if (_635 <= 0.040449999272823333740234375f)
    {
        return sign(_632) * (_635 / 12.9200000762939453125f);
    }
    return sign(_632) * pow((_635 + 0.054999999701976776123046875f) / 1.05499994754791259765625f, 2.400000095367431640625f);
}

float _601(float _600)
{
    float _609 = max(_600, 0.0f);
    if (_609 <= 0.040449999272823333740234375f)
    {
        return _609 / 12.9200000762939453125f;
    }
    return pow((_609 + 0.054999999701976776123046875f) / 1.05499994754791259765625f, 2.400000095367431640625f);
}

float _619(float _618)
{
    float _623 = clamp(_618, 0.0f, 1.0f);
    if (_623 <= 0.003130800090730190277099609375f)
    {
        return _623 * 12.9200000762939453125f;
    }
    return (1.05499994754791259765625f * pow(_623, 0.4166666567325592041015625f)) - 0.054999999701976776123046875f;
}

float4 _650(float4 _648, uint _649)
{
    bool _669 = false;
    float3 _671 = 0.0f.xxx;
    float3 _674 = 0.0f.xxx;
    if (_649 == 0u)
    {
        return _648;
    }
    if (!(_648.w > 0.0f))
    {
        return 0.0f.xxxx;
    }
    if (!(_649 == 3u))
    {
        _669 = _649 == 4u;
    }
    else
    {
        _669 = true;
    }
    if (_669)
    {
        float3 _697 = _648.xyz / _648.w.xxx;
        float3 _704 = float3(_633(_697.x), _633(_697.y), _633(_697.z));
        _671 = _704;
        if (_649 == 4u)
        {
            _671 = float3((1.22494018077850341796875f * _704.x) - (0.22494018077850341796875f * _704.y), ((-0.0420569516718387603759765625f) * _704.x) + (1.04205691814422607421875f * _704.y), (((-0.01963754929602146148681640625f) * _704.x) - (0.07863605022430419921875f * _704.y)) + (1.09827363491058349609375f * _704.z));
        }
        return float4(_671 * _648.w, _648.w);
    }
    float3 _735 = _648.xyz / _648.w.xxx;
    float3 _742 = float3(_601(_735.x), _601(_735.y), _601(_735.z));
    _674 = _742;
    if (_649 == 1u)
    {
        _674 = float3((0.82246196269989013671875f * _742.x) + (0.17753803730010986328125f * _742.y), (0.03319419920444488525390625f * _742.x) + (0.96680581569671630859375f * _742.y), ((0.01708262972533702850341796875f * _742.x) + (0.0723974406719207763671875f * _742.y)) + (0.91051995754241943359375f * _742.z));
    }
    else
    {
        if (_649 == 2u)
        {
            _674 = float3((1.22494018077850341796875f * _742.x) - (0.22494018077850341796875f * _742.y), ((-0.0420569516718387603759765625f) * _742.x) + (1.04205691814422607421875f * _742.y), (((-0.01963754929602146148681640625f) * _742.x) - (0.07863605022430419921875f * _742.y)) + (1.09827363491058349609375f * _742.z));
        }
        else
        {
            return _648;
        }
    }
    return float4(float3(_619(_674.x), _619(_674.y), _619(_674.z)) * _648.w, _648.w);
}

float _161(float2 _158, float2 _159, float _160)
{
    float4 _181 = float4(_159, _158);
    bool _184 = all(bool4(_181.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _181.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _181.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _181.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    float2 _188 = min(_159, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _190 = _184.xx;
    float2 _189 = float2(_190.x ? _188.x : 1.0f.xx.x, _190.y ? _188.y : 1.0f.xx.y);
    float2 _191 = min(_158, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _193 = _184.xx;
    float2 _192 = float2(_193.x ? _191.x : 1.0f.xx.x, _193.y ? _191.y : 1.0f.xx.y);
    float _196 = min(_189.x, _189.y);
    bool2 _197 = bool2(_192.x > 1267650600228229401496703205376.0f.xx.x, _192.y > 1267650600228229401496703205376.0f.xx.y);
    bool2 _198 = bool2(_189.x < 1048576.0f.xx.x, _189.y < 1048576.0f.xx.y);
    bool _200 = any(bool2(_197.x && _198.x, _197.y && _198.y));
    float _201 = _200 ? 2.3283064365386962890625e-10f : 1.0f;
    float2 _203 = (_192 * _201) / _189;
    float _204 = _23(_203);
    float2 _206 = _196.xx / _189;
    float _208 = _23(_203 * _206);
    bool _210 = _184 ? (_208 > 0.0f) : false;
    bool _214 = _203.x >= _203.y;
    float _217 = _214 ? _203.x : _203.y;
    float _220 = _214 ? _203.y : _203.x;
    float _246 = (((!_200) && (_217 >= 0.5f)) && (_217 <= 2.0f)) ? ((_214 ? ((_192.x - _189.x) * _206.x) : ((_192.y - _189.y) * _206.y)) + (_220 * ((_220 / max(_204 + _217, 1.0f)) * _196))) : ((_204 - _201) * (_196 / _201));
    return _210 ? max(_160, any(bool2(_158.x > 3.3999999521443642490773241379936e+38f.xx.x, _158.y > 3.3999999521443642490773241379936e+38f.xx.y)) ? 3.3999999521443642490773241379936e+38f : ((_246 == 0.0f) ? 0.0f : (_246 * (_204 / (_210 ? _208 : 1.0f))))) : _160;
}

float _259(float2 _255, float2 _256, float4 _257, float4 _258)
{
    float _262 = 0.0f;
    float2 _267 = _256 - _258.yz;
    float4 _275 = clamp(_257, 0.0f.xxxx, max(min(_256.x, _256.y), 0.0f).xxxx);
    float2 _278 = max(_258.wx - _255, _255 - _267);
    _262 = max(_278.x, _278.y);
    float2 _285 = _275.x.xx - _258.wx;
    _262 = _161((_258.wx - _255) + _285, _285, _262);
    float2 _293 = _275.y.xx - _258.yx;
    _262 = _161(float2(_255.x - _267.x, _258.wx.y - _255.y) + _293, _293, _262);
    float2 _307 = _275.z.xx - _258.yz;
    _262 = _161((_255 - _267) + _307, _307, _262);
    float2 _315 = _275.w.xx - _258.wz;
    _262 = _161(float2(_258.wx.x - _255.x, _255.y - _267.y) + _315, _315, _262);
    return any(bool2(_267.x <= _258.wx.x, _267.y <= _258.wx.y)) ? 1000000000.0f : _262;
}

float4 _333(float2 _329, float4 _330, float4 _331, float4 _332)
{
    if (all(bool4(_331.x <= 0.0f.xxxx.x, _331.y <= 0.0f.xxxx.y, _331.z <= 0.0f.xxxx.z, _331.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_332.x > 0.0f.xxxx.x, _332.y > 0.0f.xxxx.y, _332.z > 0.0f.xxxx.z, _332.w > 0.0f.xxxx.w)))
    {
        float2 _358 = _329 - _330.xy;
        float2 _362 = _330.zw - _332.yz;
        if (any(bool2(_362.x <= _332.wx.x, _362.y <= _332.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _369 = max(_332.wx - _358, _358 - _362);
        if (max(_369.x, _369.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_259(_358 + float2(-0.375f, -0.125f), _330.zw, _331, _332), _259(_358 + float2(0.125f, -0.375f), _330.zw, _331, _332), _259(_358 + float2(0.375f, 0.125f), _330.zw, _331, _332), _259(_358 + float2(-0.125f, 0.375f), _330.zw, _331, _332)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _393 = _329 - _330.xy;
    float _395 = _52(_393, _330.zw, _331);
    if (_395 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_395 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_52(_393 + float2(-0.375f, -0.125f), _330.zw, _331), _52(_393 + float2(0.125f, -0.375f), _330.zw, _331), _52(_393 + float2(0.375f, 0.125f), _330.zw, _331), _52(_393 + float2(-0.125f, 0.375f), _330.zw, _331)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _421(float2 _419, float _420)
{
    float4 _434 = 1.0f.xxxx;
    uint _436 = 0u;
    int _439 = 0;
    uint2 _460 = uint2(4294967295u, 4294967295u);
    if (_420 < (-0.5f))
    {
        return 1.0f;
    }
    _436 = uint(clamp(_420 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _460.x, uint2(0u, 0u).y == _460.y)))
        {
            break;
        }
        _460 -= uint2(uint(_460.y == 0u), 1u);
        if (!(_439 < 32))
        {
            break;
        }
        int _479 = int(_436 >> 6u);
        int _483 = int((_436 & 63u) << 2u);
        int2 _484 = int2(_483, _479);
        int _486;
        spvTextureSize(_16, 0u, _486);
        float4 _495;
        if (uint(0) < uint(int(_486)))
        {
            uint _490_dummy_parameter;
            int2 _490 = int2(spvTextureSize(_16, uint(0), _490_dummy_parameter));
            if (all(bool2(uint(_484.x) < uint(_490.x), uint(_484.y) < uint(_490.y))))
            {
                _495 = _16.Load(int3(_484, 0));
            }
            else
            {
                _495 = 0.0f.xxxx;
            }
        }
        else
        {
            _495 = 0.0f.xxxx;
        }
        int2 _497 = int2(_483 + 1, _479);
        int _498;
        spvTextureSize(_16, 0u, _498);
        float4 _507;
        if (uint(0) < uint(int(_498)))
        {
            uint _502_dummy_parameter;
            int2 _502 = int2(spvTextureSize(_16, uint(0), _502_dummy_parameter));
            if (all(bool2(uint(_497.x) < uint(_502.x), uint(_497.y) < uint(_502.y))))
            {
                _507 = _16.Load(int3(_497, 0));
            }
            else
            {
                _507 = 0.0f.xxxx;
            }
        }
        else
        {
            _507 = 0.0f.xxxx;
        }
        int2 _509 = int2(_483 + 2, _479);
        int _510;
        spvTextureSize(_16, 0u, _510);
        float4 _519;
        if (uint(0) < uint(int(_510)))
        {
            uint _514_dummy_parameter;
            int2 _514 = int2(spvTextureSize(_16, uint(0), _514_dummy_parameter));
            if (all(bool2(uint(_509.x) < uint(_514.x), uint(_509.y) < uint(_514.y))))
            {
                _519 = _16.Load(int3(_509, 0));
            }
            else
            {
                _519 = 0.0f.xxxx;
            }
        }
        else
        {
            _519 = 0.0f.xxxx;
        }
        int2 _521 = int2(_483 + 3, _479);
        int _522;
        spvTextureSize(_16, 0u, _522);
        float4 _531;
        if (uint(0) < uint(int(_522)))
        {
            uint _526_dummy_parameter;
            int2 _526 = int2(spvTextureSize(_16, uint(0), _526_dummy_parameter));
            if (all(bool2(uint(_521.x) < uint(_526.x), uint(_521.y) < uint(_526.y))))
            {
                _531 = _16.Load(int3(_521, 0));
            }
            else
            {
                _531 = 0.0f.xxxx;
            }
        }
        else
        {
            _531 = 0.0f.xxxx;
        }
        _434 = min(_434, _333(_419, _495, _507, _519));
        if (all(bool4(_434.x <= 0.0f.xxxx.x, _434.y <= 0.0f.xxxx.y, _434.z <= 0.0f.xxxx.z, _434.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_531.x < (-0.5f))
        {
            break;
        }
        _436 = uint(clamp(_531.x + 0.5f, 0.0f, 4294967040.0f));
        _439++;
        continue;
    }
    return dot(_434, 0.25f.xxxx);
}

void frag_main()
{
    bool _869 = false;
    bool _863 = false;
    bool _857 = false;
    bool _851 = false;
    bool _845 = false;
    float2 _838 = 0.0f.xx;
    float4 _873 = 0.0f.xxxx;
    bool _867 = false;
    bool _861 = false;
    bool _855 = false;
    bool _849 = false;
    bool _843 = false;
    float _836 = 0.0f;
    bool _871 = false;
    bool _865 = false;
    bool _859 = false;
    bool _853 = false;
    bool _847 = false;
    bool _841 = false;
    _13 _804 = { gl_FragCoord, _808, _810, _812, _814, _816, _818, _820, _822 };
    uint _879 = uint(clamp(_804._m5.z, 0.0f, 4294967040.0f));
    uint _883 = (_879 >> 6u) & 15u;
    if (!((_879 & 32u) != 0u))
    {
        float2 _892 = _804._m0.xy - _804._m1.xy;
        _836 = clamp(0.5f - _52(_892, _804._m1.zw, _804._m2), 0.0f, 1.0f);
        _838 = _804._m6.xy + ((_892 / _804._m1.zw) * (_804._m6.zw - _804._m6.xy));
    }
    else
    {
        if ((_879 & 16384u) != 0u)
        {
            _824 = 0.0f.xxxx;
            return;
        }
        uint _915 = _879 & 15u;
        uint _917 = (_879 >> 10u) & 15u;
        float2 _922 = _804._m0.xy - _804._m6.zw;
        float _935 = dot(_804._m1.xy, _922);
        float _936 = dot(_804._m1.zw, _922);
        float2 _951 = float2(_804._m3.w, _804._m4.x);
        if (!((_915 & 1u) == 0u))
        {
            _841 = _935 >= _804._m2.x;
        }
        else
        {
            _841 = true;
        }
        if (_841)
        {
            if (!((_915 & 2u) == 0u))
            {
                _845 = _935 < _804._m2.w;
            }
            else
            {
                _845 = true;
            }
            _843 = _845;
        }
        else
        {
            _843 = false;
        }
        if (_843)
        {
            if (!((_915 & 4u) == 0u))
            {
                _849 = _936 >= _804._m3.z;
            }
            else
            {
                _849 = true;
            }
            _847 = _849;
        }
        else
        {
            _847 = false;
        }
        if (_847)
        {
            if (!((_915 & 8u) == 0u))
            {
                _853 = _936 < _804._m4.y;
            }
            else
            {
                _853 = true;
            }
            _851 = _853;
        }
        else
        {
            _851 = false;
        }
        if (!_851)
        {
            _824 = 0.0f.xxxx;
            return;
        }
        float _1003 = dot(float2(-_804._m1.xy.y, _804._m1.xy.x), _922);
        float _1004 = dot(float2(-_804._m1.zw.y, _804._m1.zw.x), _922);
        float _1009 = _935 - (((_915 & 1u) == 0u) ? _804._m2.x : _804._m2.yz.x);
        float _1014 = (((_915 & 2u) == 0u) ? _804._m2.w : _804._m3.xy.x) - _935;
        float _1019 = _936 - (((_915 & 4u) == 0u) ? _804._m3.z : _951.x);
        float _1024 = (((_915 & 8u) == 0u) ? _804._m4.y : _804._m4.zw.x) - _936;
        if (!((_917 & 1u) == 0u))
        {
            _855 = _1009 >= 0.0f;
        }
        else
        {
            _855 = true;
        }
        if (!((_917 & 2u) == 0u))
        {
            _857 = _1014 >= 0.0f;
        }
        else
        {
            _857 = true;
        }
        if (!((_917 & 4u) == 0u))
        {
            _859 = _1019 >= 0.0f;
        }
        else
        {
            _859 = true;
        }
        if (!((_917 & 8u) == 0u))
        {
            _861 = _1024 >= 0.0f;
        }
        else
        {
            _861 = true;
        }
        if (_855)
        {
            _863 = _857;
        }
        else
        {
            _863 = false;
        }
        if (_863)
        {
            _865 = _859;
        }
        else
        {
            _865 = false;
        }
        if (_865)
        {
            _867 = _861;
        }
        else
        {
            _867 = false;
        }
        if (_855)
        {
            _869 = _857;
        }
        else
        {
            _869 = false;
        }
        if (_859)
        {
            _871 = _861;
        }
        else
        {
            _871 = false;
        }
        float _1099 = min(min(_574(_1009, _1003, _804._m2.yz, (_917 & 1u) != 0u, (_915 & 1u) != 0u, _867, _871), _574(_1014, _1003, _804._m3.xy, (_917 & 2u) != 0u, (_915 & 2u) != 0u, _867, _871)), min(_574(_1019, _1004, _951, (_917 & 4u) != 0u, (_915 & 4u) != 0u, _867, _869), _574(_1024, _1004, _804._m4.zw, (_917 & 8u) != 0u, (_915 & 8u) != 0u, _867, _869)));
        _836 = clamp(0.5f - (_867 ? (-_1099) : _1099), 0.0f, 1.0f);
        _838 = _804._m6.xy + float2(dot(_804._m8.xy, _922), dot(_804._m8.zw, _922));
    }
    _873 = _18.SampleLevel(_19, clamp(_838, _804._m7.xy, _804._m7.zw), 0.0f);
    if (_883 != 0u)
    {
        _873 = _650(_873, _883);
    }
    _824 = _873 * ((_836 * _804._m5.x) * _421(_804._m0.xy, _804._m5.y));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _808 = stage_input._808;
    _810 = stage_input._810;
    _812 = stage_input._812;
    _814 = stage_input._814;
    _816 = stage_input._816;
    _818 = stage_input._818;
    _820 = stage_input._820;
    _822 = stage_input._822;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._824 = _824;
    return stage_output;
}
