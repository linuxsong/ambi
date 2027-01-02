struct _13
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

Texture2D<float4> _16 : register(t1);
Texture2D<float4> _18 : register(t0);
SamplerState _19 : register(s1);

static float4 gl_FragCoord;
static float4 _578;
static float4 _580;
static float4 _582;
static float4 _584;
static float3 _586;
static float3 _589;
static float3 _591;
static float4 _593;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _578 : TEXCOORD0;
    nointerpolation float4 _580 : TEXCOORD1;
    nointerpolation float4 _582 : TEXCOORD2;
    nointerpolation float4 _584 : TEXCOORD3;
    nointerpolation float3 _586 : TEXCOORD4;
    nointerpolation float3 _589 : TEXCOORD5;
    nointerpolation float3 _591 : TEXCOORD6;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _593 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float2 _555(float4 _553, float2 _554)
{
    return float2((_553.x * _554.x) + (_553.y * _554.y), (_553.z * _554.x) + (_553.w * _554.y));
}

float _23(float2 _22)
{
    float2 _33 = abs(_22);
    float _36 = max(_33.x, _33.y);
    return length(_33 * ((_36 < 1.3877787807814456755295395851135e-17f) ? 79228162514264337593543950336.0f : ((_36 > 72057594037927936.0f) ? 8.4703294725430033906832250067964e-22f : 1.0f))) * ((_36 < 1.3877787807814456755295395851135e-17f) ? 1.2621774483536188886587657044525e-29f : ((_36 > 72057594037927936.0f) ? 1180591620717411303424.0f : 1.0f));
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
    float4 _606 = 0.0f.xxxx;
    bool _611 = false;
    float2 _603 = 0.0f.xx;
    bool _608 = false;
    _13 _574 = { gl_FragCoord, _578, _580, _582, _584, _586, _589, _591 };
    float2 _618 = _574._m0.xy - _574._m4.xy;
    _603 = _574._m0.xy + (_555(_574._m3, _618) - _618);
    if (_574._m2.w != 0.0f)
    {
        float3 _630 = float3(_618, 1.0f);
        float _632 = dot(_574._m7, _630);
        if (!(_632 > 0.0f))
        {
            _593 = 0.0f.xxxx;
            return;
        }
        _603 = _574._m4.xy + (float2(dot(_574._m5, _630), dot(_574._m6, _630)) / _632.xx);
    }
    float2 _663 = clamp((_603 - _574._m1.xy) + _574._m2.xy, _574._m2.xy - 0.5f.xx, (_574._m2.xy + _574._m1.zw) + 0.5f.xx);
    if (_574._m2.w == 0.0f)
    {
        _608 = all(bool4(_574._m3.x == float4(1.0f, 0.0f, 0.0f, 1.0f).x, _574._m3.y == float4(1.0f, 0.0f, 0.0f, 1.0f).y, _574._m3.z == float4(1.0f, 0.0f, 0.0f, 1.0f).z, _574._m3.w == float4(1.0f, 0.0f, 0.0f, 1.0f).w));
    }
    else
    {
        _608 = false;
    }
    if (_608)
    {
        if (!any(bool2(_603.x < _574._m1.xy.x, _603.y < _574._m1.xy.y)))
        {
            float2 _691 = _574._m1.xy + _574._m1.zw;
            _611 = any(bool2(_603.x >= _691.x, _603.y >= _691.y));
        }
        else
        {
            _611 = true;
        }
        if (_611)
        {
            _593 = 0.0f.xxxx;
            return;
        }
        int2 _703 = int2(clamp(floor(_663), (-2147483648.0f).xx, 2147483520.0f.xx));
        int _704;
        spvTextureSize(_18, 0u, _704);
        float4 _713;
        if (uint(0) < uint(int(_704)))
        {
            uint _708_dummy_parameter;
            int2 _708 = int2(spvTextureSize(_18, uint(0), _708_dummy_parameter));
            if (all(bool2(uint(_703.x) < uint(_708.x), uint(_703.y) < uint(_708.y))))
            {
                _713 = _18.Load(int3(_703, 0));
            }
            else
            {
                _713 = 0.0f.xxxx;
            }
        }
        else
        {
            _713 = 0.0f.xxxx;
        }
        _606 = _713;
    }
    else
    {
        uint _714_dummy_parameter;
        _606 = _18.SampleLevel(_19, _663 / float2(spvTextureSize(_18, 0u, _714_dummy_parameter)), 0.0f);
    }
    _593 = _606 * (_574._m4.z * _421(_574._m0.xy, _574._m4.w));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _578 = stage_input._578;
    _580 = stage_input._580;
    _582 = stage_input._582;
    _584 = stage_input._584;
    _586 = stage_input._586;
    _589 = stage_input._589;
    _591 = stage_input._591;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._593 = _593;
    return stage_output;
}
