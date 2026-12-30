struct _13
{
    float4 _m0;
    float4 _m1;
    float4 _m2;
    float4 _m3;
    float4 _m4;
    float4 _m5;
    float4 _m6;
};

Texture2D<float4> _16 : register(t1);
Texture2D<float4> _18 : register(t0);
SamplerState _19 : register(s1);

static float4 gl_FragCoord;
static float4 _678;
static float4 _680;
static float4 _682;
static float4 _684;
static float4 _686;
static float4 _688;
static float4 _690;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _678 : TEXCOORD0;
    nointerpolation float4 _680 : TEXCOORD1;
    nointerpolation float4 _682 : TEXCOORD2;
    nointerpolation float4 _684 : TEXCOORD3;
    nointerpolation float4 _686 : TEXCOORD4;
    nointerpolation float4 _688 : TEXCOORD5;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _690 : SV_Target0;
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

float2 _491(float4 _489, float2 _490)
{
    return float2((_489.x * _490.x) + (_489.y * _490.y), (_489.z * _490.x) + (_489.w * _490.y));
}

float _513(float2 _510, float2 _511, float2 _512)
{
    float2 _516 = _512 - _511;
    float _517 = dot(_516, _516);
    if (_517 <= 0.0f)
    {
        return length(_510 - _511);
    }
    return length(_510 - (_511 + (_516 * clamp(dot(_510 - _511, _516) / _517, 0.0f, 1.0f))));
}

float _533(float _532)
{
    float _541 = max(_532, 0.0f);
    if (_541 <= 0.040449999272823333740234375f)
    {
        return _541 / 12.9200000762939453125f;
    }
    return pow((_541 + 0.054999999701976776123046875f) / 1.05499994754791259765625f, 2.400000095367431640625f);
}

float _551(float _550)
{
    float _555 = clamp(_550, 0.0f, 1.0f);
    if (_555 <= 0.003130800090730190277099609375f)
    {
        return _555 * 12.9200000762939453125f;
    }
    return (1.05499994754791259765625f * pow(_555, 0.4166666567325592041015625f)) - 0.054999999701976776123046875f;
}

float4 _566(float4 _564, uint _565)
{
    bool _584 = false;
    float3 _587 = 0.0f.xxx;
    if (!(_565 == 0u))
    {
        _584 = !(_564.w > 0.0f);
    }
    else
    {
        _584 = true;
    }
    if (_584)
    {
        return _564;
    }
    float3 _605 = _564.xyz / _564.w.xxx;
    float3 _612 = float3(_533(_605.x), _533(_605.y), _533(_605.z));
    _587 = _612;
    if (_565 == 1u)
    {
        _587 = float3((0.82246196269989013671875f * _612.x) + (0.17753803730010986328125f * _612.y), (0.03319419920444488525390625f * _612.x) + (0.96680581569671630859375f * _612.y), ((0.01708262972533702850341796875f * _612.x) + (0.0723974406719207763671875f * _612.y)) + (0.91051995754241943359375f * _612.z));
    }
    else
    {
        if (_565 == 2u)
        {
            _587 = float3((1.22494018077850341796875f * _612.x) - (0.22494018077850341796875f * _612.y), ((-0.0420569516718387603759765625f) * _612.x) + (1.04205691814422607421875f * _612.y), (((-0.01963754929602146148681640625f) * _612.x) - (0.07863605022430419921875f * _612.y)) + (1.09827363491058349609375f * _612.z));
        }
        else
        {
            return _564;
        }
    }
    return float4(float3(_551(_587.x), _551(_587.y), _551(_587.z)) * _564.w, _564.w);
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
    float4 _728 = 0.0f.xxxx;
    bool _722 = false;
    bool _716 = false;
    bool _710 = false;
    float2 _703 = 0.0f.xx;
    bool _724 = false;
    bool _718 = false;
    bool _712 = false;
    float _706 = 0.0f;
    bool _726 = false;
    bool _720 = false;
    bool _714 = false;
    bool _708 = false;
    _13 _674 = { gl_FragCoord, _678, _680, _682, _684, _686, _688 };
    uint _735 = uint(clamp(_674._m3.z, 0.0f, 4294967040.0f));
    uint _739 = (_735 >> 6u) & 15u;
    if (!((_735 & 32u) != 0u))
    {
        _703 = _674._m0.xy - _674._m1.xy;
        _706 = clamp(0.5f - _25(_703, _674._m1.zw, _674._m2), 0.0f, 1.0f);
    }
    else
    {
        _703 = _491(_674._m6, _674._m0.xy - _674._m1.xy);
        uint _763 = _735 & 15u;
        if (!((_763 & 1u) == 0u))
        {
            _708 = _703.x >= _674._m2.x;
        }
        else
        {
            _708 = true;
        }
        if (_708)
        {
            if (!((_763 & 2u) == 0u))
            {
                _712 = _703.x < _674._m2.z;
            }
            else
            {
                _712 = true;
            }
            _710 = _712;
        }
        else
        {
            _710 = false;
        }
        if (_710)
        {
            if (!((_763 & 4u) == 0u))
            {
                _716 = _703.y >= _674._m2.y;
            }
            else
            {
                _716 = true;
            }
            _714 = _716;
        }
        else
        {
            _714 = false;
        }
        if (_714)
        {
            if (!((_763 & 8u) == 0u))
            {
                _720 = _703.y < _674._m2.w;
            }
            else
            {
                _720 = true;
            }
            _718 = _720;
        }
        else
        {
            _718 = false;
        }
        if (!_718)
        {
            _690 = 0.0f.xxxx;
            return;
        }
        float _837 = (_674._m6.x * _674._m6.w) - (_674._m6.y * _674._m6.z);
        if (!(abs(_837) > 0.0f))
        {
            _690 = 0.0f.xxxx;
            return;
        }
        float4 _855 = float4(_674._m6.w, -_674._m6.y, -_674._m6.z, _674._m6.x) / _837.xxxx;
        float2 _864 = _674._m1.xy + (float2(_855.xz) * _674._m1.z);
        float2 _871 = _674._m1.xy + (float2(_855.yw) * _674._m1.w);
        float2 _873 = _864 + (_871 - _674._m1.xy);
        float _882 = min(min(_513(_674._m0.xy, _674._m1.xy, _864), _513(_674._m0.xy, _864, _873)), min(_513(_674._m0.xy, _873, _871), _513(_674._m0.xy, _871, _674._m1.xy)));
        float _884 = (_837 > 0.0f) ? 1.0f : (-1.0f);
        float2 _885 = _864 - _674._m1.xy;
        float2 _886 = _873 - _864;
        float2 _887 = _871 - _873;
        float2 _888 = _674._m1.xy - _871;
        if ((_884 * ((_885.x * (_674._m0.xy.y - _674._m1.xy.y)) - (_885.y * (_674._m0.xy.x - _674._m1.xy.x)))) >= 0.0f)
        {
            _722 = (_884 * ((_886.x * (_674._m0.xy.y - _864.y)) - (_886.y * (_674._m0.xy.x - _864.x)))) >= 0.0f;
        }
        else
        {
            _722 = false;
        }
        if (_722)
        {
            _724 = (_884 * ((_887.x * (_674._m0.xy.y - _873.y)) - (_887.y * (_674._m0.xy.x - _873.x)))) >= 0.0f;
        }
        else
        {
            _724 = false;
        }
        if (_724)
        {
            _726 = (_884 * ((_888.x * (_674._m0.xy.y - _871.y)) - (_888.y * (_674._m0.xy.x - _871.x)))) >= 0.0f;
        }
        else
        {
            _726 = false;
        }
        _706 = clamp(0.5f - (_726 ? (-_882) : _882), 0.0f, 1.0f);
    }
    _728 = _18.SampleLevel(_19, clamp(_674._m4.xy + ((_703 / _674._m1.zw) * (_674._m4.zw - _674._m4.xy)), _674._m5.xy, _674._m5.zw), 0.0f);
    if (_739 != 0u)
    {
        _728 = _566(_728, _739);
    }
    _690 = _728 * ((_706 * _674._m3.x) * _362(_674._m0.xy, _674._m3.y));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _678 = stage_input._678;
    _680 = stage_input._680;
    _682 = stage_input._682;
    _684 = stage_input._684;
    _686 = stage_input._686;
    _688 = stage_input._688;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._690 = _690;
    return stage_output;
}
