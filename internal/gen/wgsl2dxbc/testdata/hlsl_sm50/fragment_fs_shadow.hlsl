struct _11
{
    float4 _m0;
    float4 _m1;
    float4 _m2;
    float4 _m3;
    float4 _m4;
};

Texture2D<float4> _14 : register(t1);

static float4 gl_FragCoord;
static float4 _665;
static float4 _667;
static float4 _669;
static float4 _671;
static float4 _673;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _665 : TEXCOORD0;
    nointerpolation float4 _667 : TEXCOORD1;
    nointerpolation float4 _669 : TEXCOORD2;
    nointerpolation float4 _671 : TEXCOORD3;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _673 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float _597(float _593, float _594, float _595, float _596)
{
    if (_593 < _595)
    {
        float _603 = _595 - _593;
        return _595 - sqrt(max(0.0f, (_595 * _595) - (_603 * _603)));
    }
    if (_594 < _596)
    {
        float _613 = _596 - _594;
        return _596 - sqrt(max(0.0f, (_596 * _596) - (_613 * _613)));
    }
    return 0.0f;
}

float2 _565(float2 _564)
{
    float2 _577 = sign(_564);
    float2 _579 = min(abs(_564), 8.0f.xx);
    float2 _587 = 1.0f.xx + ((0.2783930003643035888671875f.xx + ((0.23038899898529052734375f.xx + ((0.0009720000089146196842193603515625f.xx + (_579 * 0.07810799777507781982421875f)) * _579)) * _579)) * _579);
    float2 _588 = _587 * _587;
    return _577 - (_577 / (_588 * _588));
}

float _626(float _621, float _622, float _623, float4 _624, float2 _625)
{
    float _632 = _622 + _625.y;
    float _634 = _625.y - _622;
    float _640 = (-_625.x) + _597(_632, _634, _624.x, _624.w);
    float _645 = _625.x - _597(_632, _634, _624.y, _624.z);
    if (_645 <= _640)
    {
        return 0.0f;
    }
    float2 _656 = 0.5f.xx + (_565(float2(_621 - _645, _621 - _640) * (0.707106769084930419921875f / _623)) * 0.5f);
    return _656.y - _656.x;
}

float _551(float _549, float _550)
{
    return exp((-(_549 * _549)) / ((2.0f * _550) * _550)) / (2.5066282749176025390625f * _550);
}

float _18(float2 _17)
{
    float2 _28 = abs(_17);
    float _31 = max(_28.x, _28.y);
    return length(_28 * ((_31 < 1.3877787807814456755295395851135e-17f) ? 79228162514264337593543950336.0f : ((_31 > 72057594037927936.0f) ? 8.4703294725430033906832250067964e-22f : 1.0f))) * ((_31 < 1.3877787807814456755295395851135e-17f) ? 1.2621774483536188886587657044525e-29f : ((_31 > 72057594037927936.0f) ? 1180591620717411303424.0f : 1.0f));
}

float _157(float2 _154, float2 _155, float _156)
{
    float4 _177 = float4(_155, _154);
    bool _180 = all(bool4(_177.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _177.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _177.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _177.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    float2 _184 = min(_155, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _186 = _180.xx;
    float2 _185 = float2(_186.x ? _184.x : 1.0f.xx.x, _186.y ? _184.y : 1.0f.xx.y);
    float2 _187 = min(_154, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _189 = _180.xx;
    float2 _188 = float2(_189.x ? _187.x : 1.0f.xx.x, _189.y ? _187.y : 1.0f.xx.y);
    float _192 = min(_185.x, _185.y);
    bool2 _193 = bool2(_188.x > 1267650600228229401496703205376.0f.xx.x, _188.y > 1267650600228229401496703205376.0f.xx.y);
    bool2 _194 = bool2(_185.x < 1048576.0f.xx.x, _185.y < 1048576.0f.xx.y);
    bool _196 = any(bool2(_193.x && _194.x, _193.y && _194.y));
    float _197 = _196 ? 2.3283064365386962890625e-10f : 1.0f;
    float2 _199 = (_188 * _197) / _185;
    float _200 = _18(_199);
    float2 _202 = _192.xx / _185;
    float _204 = _18(_199 * _202);
    bool _206 = _180 ? (_204 > 0.0f) : false;
    bool _210 = _199.x >= _199.y;
    float _213 = _210 ? _199.x : _199.y;
    float _216 = _210 ? _199.y : _199.x;
    float _242 = (((!_196) && (_213 >= 0.5f)) && (_213 <= 2.0f)) ? ((_210 ? ((_188.x - _185.x) * _202.x) : ((_188.y - _185.y) * _202.y)) + (_216 * ((_216 / max(_200 + _213, 1.0f)) * _192))) : ((_200 - _197) * (_192 / _197));
    return _206 ? max(_156, any(bool2(_154.x > 3.3999999521443642490773241379936e+38f.xx.x, _154.y > 3.3999999521443642490773241379936e+38f.xx.y)) ? 3.3999999521443642490773241379936e+38f : ((_242 == 0.0f) ? 0.0f : (_242 * (_200 / (_206 ? _204 : 1.0f))))) : _156;
}

float _255(float2 _251, float2 _252, float4 _253, float4 _254)
{
    float _258 = 0.0f;
    float2 _263 = _252 - _254.yz;
    float4 _271 = clamp(_253, 0.0f.xxxx, max(min(_252.x, _252.y), 0.0f).xxxx);
    float2 _274 = max(_254.wx - _251, _251 - _263);
    _258 = max(_274.x, _274.y);
    float2 _281 = _271.x.xx - _254.wx;
    _258 = _157((_254.wx - _251) + _281, _281, _258);
    float2 _289 = _271.y.xx - _254.yx;
    _258 = _157(float2(_251.x - _263.x, _254.wx.y - _251.y) + _289, _289, _258);
    float2 _303 = _271.z.xx - _254.yz;
    _258 = _157((_251 - _263) + _303, _303, _258);
    float2 _311 = _271.w.xx - _254.wz;
    _258 = _157(float2(_254.wx.x - _251.x, _251.y - _263.y) + _311, _311, _258);
    return any(bool2(_263.x <= _254.wx.x, _263.y <= _254.wx.y)) ? 1000000000.0f : _258;
}

float _48(float2 _45, float2 _46, float4 _47)
{
    float _54 = 0.0f;
    float4 _63 = clamp(_47, 0.0f.xxxx, max(min(_46.x, _46.y), 0.0f).xxxx);
    float2 _66 = max(-_45, _45 - _46);
    _54 = _18(max(_66, 0.0f.xx)) + min(max(_66.x, _66.y), 0.0f);
    float2 _76 = _63.x.xx - _45;
    float3 _80 = float3(_63.x, _76);
    _54 = all(bool3(_80.x > 0.0f.xxx.x, _80.y > 0.0f.xxx.y, _80.z > 0.0f.xxx.z)) ? max(_54, _18(_76) - _63.x) : _54;
    float2 _99 = float2(_45.x - (_46.x - _63.y), _63.y - _45.y);
    float3 _103 = float3(_63.y, _99);
    _54 = all(bool3(_103.x > 0.0f.xxx.x, _103.y > 0.0f.xxx.y, _103.z > 0.0f.xxx.z)) ? max(_54, _18(_99) - _63.y) : _54;
    float2 _116 = _45 - (_46 - _63.z.xx);
    float3 _120 = float3(_63.z, _116);
    _54 = all(bool3(_120.x > 0.0f.xxx.x, _120.y > 0.0f.xxx.y, _120.z > 0.0f.xxx.z)) ? max(_54, _18(_116) - _63.z) : _54;
    float2 _138 = float2(_63.w - _45.x, _45.y - (_46.y - _63.w));
    float3 _142 = float3(_63.w, _138);
    _54 = all(bool3(_142.x > 0.0f.xxx.x, _142.y > 0.0f.xxx.y, _142.z > 0.0f.xxx.z)) ? max(_54, _18(_138) - _63.w) : _54;
    return _54;
}

float4 _329(float2 _325, float4 _326, float4 _327, float4 _328)
{
    if (all(bool4(_327.x <= 0.0f.xxxx.x, _327.y <= 0.0f.xxxx.y, _327.z <= 0.0f.xxxx.z, _327.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_328.x > 0.0f.xxxx.x, _328.y > 0.0f.xxxx.y, _328.z > 0.0f.xxxx.z, _328.w > 0.0f.xxxx.w)))
    {
        float2 _354 = _325 - _326.xy;
        float2 _358 = _326.zw - _328.yz;
        if (any(bool2(_358.x <= _328.wx.x, _358.y <= _328.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _365 = max(_328.wx - _354, _354 - _358);
        if (max(_365.x, _365.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_255(_354 + float2(-0.375f, -0.125f), _326.zw, _327, _328), _255(_354 + float2(0.125f, -0.375f), _326.zw, _327, _328), _255(_354 + float2(0.375f, 0.125f), _326.zw, _327, _328), _255(_354 + float2(-0.125f, 0.375f), _326.zw, _327, _328)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _389 = _325 - _326.xy;
    float _391 = _48(_389, _326.zw, _327);
    if (_391 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_391 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_48(_389 + float2(-0.375f, -0.125f), _326.zw, _327), _48(_389 + float2(0.125f, -0.375f), _326.zw, _327), _48(_389 + float2(0.375f, 0.125f), _326.zw, _327), _48(_389 + float2(-0.125f, 0.375f), _326.zw, _327)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _417(float2 _415, float _416)
{
    float4 _430 = 1.0f.xxxx;
    uint _432 = 0u;
    int _435 = 0;
    uint2 _456 = uint2(4294967295u, 4294967295u);
    if (_416 < (-0.5f))
    {
        return 1.0f;
    }
    _432 = uint(clamp(_416 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _456.x, uint2(0u, 0u).y == _456.y)))
        {
            break;
        }
        _456 -= uint2(uint(_456.y == 0u), 1u);
        if (!(_435 < 32))
        {
            break;
        }
        int _475 = int(_432 >> 6u);
        int _479 = int((_432 & 63u) << 2u);
        int2 _480 = int2(_479, _475);
        int _482;
        spvTextureSize(_14, 0u, _482);
        float4 _491;
        if (uint(0) < uint(int(_482)))
        {
            uint _486_dummy_parameter;
            int2 _486 = int2(spvTextureSize(_14, uint(0), _486_dummy_parameter));
            if (all(bool2(uint(_480.x) < uint(_486.x), uint(_480.y) < uint(_486.y))))
            {
                _491 = _14.Load(int3(_480, 0));
            }
            else
            {
                _491 = 0.0f.xxxx;
            }
        }
        else
        {
            _491 = 0.0f.xxxx;
        }
        int2 _493 = int2(_479 + 1, _475);
        int _494;
        spvTextureSize(_14, 0u, _494);
        float4 _503;
        if (uint(0) < uint(int(_494)))
        {
            uint _498_dummy_parameter;
            int2 _498 = int2(spvTextureSize(_14, uint(0), _498_dummy_parameter));
            if (all(bool2(uint(_493.x) < uint(_498.x), uint(_493.y) < uint(_498.y))))
            {
                _503 = _14.Load(int3(_493, 0));
            }
            else
            {
                _503 = 0.0f.xxxx;
            }
        }
        else
        {
            _503 = 0.0f.xxxx;
        }
        int2 _505 = int2(_479 + 2, _475);
        int _506;
        spvTextureSize(_14, 0u, _506);
        float4 _515;
        if (uint(0) < uint(int(_506)))
        {
            uint _510_dummy_parameter;
            int2 _510 = int2(spvTextureSize(_14, uint(0), _510_dummy_parameter));
            if (all(bool2(uint(_505.x) < uint(_510.x), uint(_505.y) < uint(_510.y))))
            {
                _515 = _14.Load(int3(_505, 0));
            }
            else
            {
                _515 = 0.0f.xxxx;
            }
        }
        else
        {
            _515 = 0.0f.xxxx;
        }
        int2 _517 = int2(_479 + 3, _475);
        int _518;
        spvTextureSize(_14, 0u, _518);
        float4 _527;
        if (uint(0) < uint(int(_518)))
        {
            uint _522_dummy_parameter;
            int2 _522 = int2(spvTextureSize(_14, uint(0), _522_dummy_parameter));
            if (all(bool2(uint(_517.x) < uint(_522.x), uint(_517.y) < uint(_522.y))))
            {
                _527 = _14.Load(int3(_517, 0));
            }
            else
            {
                _527 = 0.0f.xxxx;
            }
        }
        else
        {
            _527 = 0.0f.xxxx;
        }
        _430 = min(_430, _329(_415, _491, _503, _515));
        if (all(bool4(_430.x <= 0.0f.xxxx.x, _430.y <= 0.0f.xxxx.y, _430.z <= 0.0f.xxxx.z, _430.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_527.x < (-0.5f))
        {
            break;
        }
        _432 = uint(clamp(_527.x + 0.5f, 0.0f, 4294967040.0f));
        _435++;
        continue;
    }
    return dot(_430, 0.25f.xxxx);
}

void frag_main()
{
    float _681 = 0.0f;
    float _683 = 0.0f;
    int _684 = 0;
    uint2 _724 = uint2(4294967295u, 4294967295u);
    _11 _661 = { gl_FragCoord, _665, _667, _669, _671 };
    float2 _688 = _661._m1.zw * 0.5f;
    float2 _694 = _661._m0.xy - (_661._m1.xy + _688);
    float4 _705 = clamp(_661._m3, 0.0f.xxxx, max(min(_661._m1.z, _661._m1.w), 0.0f).xxxx);
    float _708 = _694.y - _688.y;
    float _711 = _694.y + _688.y;
    float _713 = clamp((-3.0f) * _661._m4.x, _708, _711);
    float _717 = (clamp(3.0f * _661._m4.x, _708, _711) - _713) / 4.0f;
    _681 = _713 + (_717 * 0.5f);
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _724.x, uint2(0u, 0u).y == _724.y)))
        {
            break;
        }
        _724 -= uint2(uint(_724.y == 0u), 1u);
        if (!(_684 < 4))
        {
            break;
        }
        _683 += ((_626(_694.x, _694.y - _681, _661._m4.x, _705, _688) * _551(_681, _661._m4.x)) * _717);
        _681 += _717;
        _684++;
        continue;
    }
    _683 = clamp(_683, 0.0f, 1.0f) * _417(_661._m0.xy, _661._m4.y);
    _673 = float4(_661._m2.xyz, _661._m2.w * _683);
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _665 = stage_input._665;
    _667 = stage_input._667;
    _669 = stage_input._669;
    _671 = stage_input._671;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._673 = _673;
    return stage_output;
}
