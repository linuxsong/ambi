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
static float4 _539;
static float4 _541;
static float4 _543;
static float4 _545;
static float3 _547;
static float3 _550;
static float3 _552;
static float4 _554;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _539 : TEXCOORD0;
    nointerpolation float4 _541 : TEXCOORD1;
    nointerpolation float4 _543 : TEXCOORD2;
    nointerpolation float4 _545 : TEXCOORD3;
    nointerpolation float3 _547 : TEXCOORD4;
    nointerpolation float3 _550 : TEXCOORD5;
    nointerpolation float3 _552 : TEXCOORD6;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _554 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float2 _516(float4 _514, float2 _515)
{
    return float2((_514.x * _515.x) + (_514.y * _515.y), (_514.z * _515.x) + (_514.w * _515.y));
}

float _23(float2 _22)
{
    float2 _33 = abs(_22);
    float _36 = max(_33.x, _33.y);
    return length(_33 * ((_36 < 1.3877787807814456755295395851135e-17f) ? 79228162514264337593543950336.0f : ((_36 > 72057594037927936.0f) ? 8.4703294725430033906832250067964e-22f : 1.0f))) * ((_36 < 1.3877787807814456755295395851135e-17f) ? 1.2621774483536188886587657044525e-29f : ((_36 > 72057594037927936.0f) ? 1180591620717411303424.0f : 1.0f));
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
    float4 _567 = 0.0f.xxxx;
    bool _572 = false;
    float2 _564 = 0.0f.xx;
    bool _569 = false;
    _13 _535 = { gl_FragCoord, _539, _541, _543, _545, _547, _550, _552 };
    float2 _579 = _535._m0.xy - _535._m4.xy;
    _564 = _535._m0.xy + (_516(_535._m3, _579) - _579);
    if (_535._m2.w != 0.0f)
    {
        float3 _591 = float3(_579, 1.0f);
        float _593 = dot(_535._m7, _591);
        if (!(_593 > 0.0f))
        {
            _554 = 0.0f.xxxx;
            return;
        }
        _564 = _535._m4.xy + (float2(dot(_535._m5, _591), dot(_535._m6, _591)) / _593.xx);
    }
    float2 _624 = clamp((_564 - _535._m1.xy) + _535._m2.xy, _535._m2.xy - 0.5f.xx, (_535._m2.xy + _535._m1.zw) + 0.5f.xx);
    if (_535._m2.w == 0.0f)
    {
        _569 = all(bool4(_535._m3.x == float4(1.0f, 0.0f, 0.0f, 1.0f).x, _535._m3.y == float4(1.0f, 0.0f, 0.0f, 1.0f).y, _535._m3.z == float4(1.0f, 0.0f, 0.0f, 1.0f).z, _535._m3.w == float4(1.0f, 0.0f, 0.0f, 1.0f).w));
    }
    else
    {
        _569 = false;
    }
    if (_569)
    {
        if (!any(bool2(_564.x < _535._m1.xy.x, _564.y < _535._m1.xy.y)))
        {
            float2 _652 = _535._m1.xy + _535._m1.zw;
            _572 = any(bool2(_564.x >= _652.x, _564.y >= _652.y));
        }
        else
        {
            _572 = true;
        }
        if (_572)
        {
            _554 = 0.0f.xxxx;
            return;
        }
        int2 _664 = int2(clamp(floor(_624), (-2147483648.0f).xx, 2147483520.0f.xx));
        int _665;
        spvTextureSize(_18, 0u, _665);
        float4 _674;
        if (uint(0) < uint(int(_665)))
        {
            uint _669_dummy_parameter;
            int2 _669 = int2(spvTextureSize(_18, uint(0), _669_dummy_parameter));
            if (all(bool2(uint(_664.x) < uint(_669.x), uint(_664.y) < uint(_669.y))))
            {
                _674 = _18.Load(int3(_664, 0));
            }
            else
            {
                _674 = 0.0f.xxxx;
            }
        }
        else
        {
            _674 = 0.0f.xxxx;
        }
        _567 = _674;
    }
    else
    {
        uint _675_dummy_parameter;
        _567 = _18.SampleLevel(_19, _624 / float2(spvTextureSize(_18, 0u, _675_dummy_parameter)), 0.0f);
    }
    _554 = _567 * (_535._m4.z * _382(_535._m0.xy, _535._m4.w));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _539 = stage_input._539;
    _541 = stage_input._541;
    _543 = stage_input._543;
    _545 = stage_input._545;
    _547 = stage_input._547;
    _550 = stage_input._550;
    _552 = stage_input._552;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._554 = _554;
    return stage_output;
}
