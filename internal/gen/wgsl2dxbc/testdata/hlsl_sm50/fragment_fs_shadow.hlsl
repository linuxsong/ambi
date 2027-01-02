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
static float4 _627;
static float4 _629;
static float4 _631;
static float4 _633;
static float4 _635;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _627 : TEXCOORD0;
    nointerpolation float4 _629 : TEXCOORD1;
    nointerpolation float4 _631 : TEXCOORD2;
    nointerpolation float4 _633 : TEXCOORD3;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _635 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float _559(float _555, float _556, float _557, float _558)
{
    if (_555 < _557)
    {
        float _565 = _557 - _555;
        return _557 - sqrt(max(0.0f, (_557 * _557) - (_565 * _565)));
    }
    if (_556 < _558)
    {
        float _575 = _558 - _556;
        return _558 - sqrt(max(0.0f, (_558 * _558) - (_575 * _575)));
    }
    return 0.0f;
}

float2 _527(float2 _526)
{
    float2 _539 = sign(_526);
    float2 _541 = min(abs(_526), 8.0f.xx);
    float2 _549 = 1.0f.xx + ((0.2783930003643035888671875f.xx + ((0.23038899898529052734375f.xx + ((0.0009720000089146196842193603515625f.xx + (_541 * 0.07810799777507781982421875f)) * _541)) * _541)) * _541);
    float2 _550 = _549 * _549;
    return _539 - (_539 / (_550 * _550));
}

float _588(float _583, float _584, float _585, float4 _586, float2 _587)
{
    float _594 = _584 + _587.y;
    float _596 = _587.y - _584;
    float _602 = (-_587.x) + _559(_594, _596, _586.x, _586.w);
    float _607 = _587.x - _559(_594, _596, _586.y, _586.z);
    if (_607 <= _602)
    {
        return 0.0f;
    }
    float2 _618 = 0.5f.xx + (_527(float2(_583 - _607, _583 - _602) * (0.707106769084930419921875f / _585)) * 0.5f);
    return _618.y - _618.x;
}

float _512(float _510, float _511)
{
    return exp((-(_510 * _510)) / ((2.0f * _511) * _511)) / (2.5066282749176025390625f * _511);
}

float _18(float2 _17)
{
    float2 _28 = abs(_17);
    float _31 = max(_28.x, _28.y);
    return length(_28 * ((_31 < 1.3877787807814456755295395851135e-17f) ? 79228162514264337593543950336.0f : ((_31 > 72057594037927936.0f) ? 8.4703294725430033906832250067964e-22f : 1.0f))) * ((_31 < 1.3877787807814456755295395851135e-17f) ? 1.2621774483536188886587657044525e-29f : ((_31 > 72057594037927936.0f) ? 1180591620717411303424.0f : 1.0f));
}

float _157(float2 _154, float2 _155, float _156)
{
    float4 _172 = float4(_155, _154);
    bool _175 = all(bool4(_172.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _172.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _172.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _172.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    float2 _176 = min(_155, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _179 = _175.xx;
    float2 _177 = float2(_179.x ? _176.x : 1.0f.xx.x, _179.y ? _176.y : 1.0f.xx.y);
    float2 _180 = min(_154, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _182 = _175.xx;
    float _185 = min(_177.x, _177.y);
    float2 _187 = _185.xx / _177;
    float2 _188 = float2(_182.x ? _180.x : 1.0f.xx.x, _182.y ? _180.y : 1.0f.xx.y) * _187;
    float _194 = (max(_188.x, _188.y) > 8.5070591730234615865843651857942e+37f) ? 0.5f : 1.0f;
    float _196 = _18(_188 * _194);
    float _198 = _18((_188 * _187) * _194);
    bool _200 = _175 ? (_198 > 0.0f) : false;
    float _203 = _196 - (_185 * _194);
    return _200 ? max(_156, (_203 == 0.0f) ? 0.0f : ((_203 / _194) * (_196 / (_200 ? _198 : 1.0f)))) : _156;
}

float _216(float2 _212, float2 _213, float4 _214, float4 _215)
{
    float _219 = 0.0f;
    float2 _224 = _213 - _215.yz;
    float4 _232 = clamp(_214, 0.0f.xxxx, max(min(_213.x, _213.y), 0.0f).xxxx);
    float2 _235 = max(_215.wx - _212, _212 - _224);
    _219 = max(_235.x, _235.y);
    float2 _242 = _232.x.xx - _215.wx;
    _219 = _157((_215.wx - _212) + _242, _242, _219);
    float2 _250 = _232.y.xx - _215.yx;
    _219 = _157(float2(_212.x - _224.x, _215.wx.y - _212.y) + _250, _250, _219);
    float2 _264 = _232.z.xx - _215.yz;
    _219 = _157((_212 - _224) + _264, _264, _219);
    float2 _272 = _232.w.xx - _215.wz;
    _219 = _157(float2(_215.wx.x - _212.x, _212.y - _224.y) + _272, _272, _219);
    return any(bool2(_224.x <= _215.wx.x, _224.y <= _215.wx.y)) ? 1000000000.0f : _219;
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

float4 _290(float2 _286, float4 _287, float4 _288, float4 _289)
{
    if (all(bool4(_288.x <= 0.0f.xxxx.x, _288.y <= 0.0f.xxxx.y, _288.z <= 0.0f.xxxx.z, _288.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_289.x > 0.0f.xxxx.x, _289.y > 0.0f.xxxx.y, _289.z > 0.0f.xxxx.z, _289.w > 0.0f.xxxx.w)))
    {
        float2 _315 = _286 - _287.xy;
        float2 _319 = _287.zw - _289.yz;
        if (any(bool2(_319.x <= _289.wx.x, _319.y <= _289.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _326 = max(_289.wx - _315, _315 - _319);
        if (max(_326.x, _326.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_216(_315 + float2(-0.375f, -0.125f), _287.zw, _288, _289), _216(_315 + float2(0.125f, -0.375f), _287.zw, _288, _289), _216(_315 + float2(0.375f, 0.125f), _287.zw, _288, _289), _216(_315 + float2(-0.125f, 0.375f), _287.zw, _288, _289)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _350 = _286 - _287.xy;
    float _352 = _48(_350, _287.zw, _288);
    if (_352 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_352 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_48(_350 + float2(-0.375f, -0.125f), _287.zw, _288), _48(_350 + float2(0.125f, -0.375f), _287.zw, _288), _48(_350 + float2(0.375f, 0.125f), _287.zw, _288), _48(_350 + float2(-0.125f, 0.375f), _287.zw, _288)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _378(float2 _376, float _377)
{
    float4 _391 = 1.0f.xxxx;
    uint _393 = 0u;
    int _396 = 0;
    uint2 _417 = uint2(4294967295u, 4294967295u);
    if (_377 < (-0.5f))
    {
        return 1.0f;
    }
    _393 = uint(clamp(_377 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _417.x, uint2(0u, 0u).y == _417.y)))
        {
            break;
        }
        _417 -= uint2(uint(_417.y == 0u), 1u);
        if (!(_396 < 32))
        {
            break;
        }
        int _436 = int(_393 >> 6u);
        int _440 = int((_393 & 63u) << 2u);
        int2 _441 = int2(_440, _436);
        int _443;
        spvTextureSize(_14, 0u, _443);
        float4 _452;
        if (uint(0) < uint(int(_443)))
        {
            uint _447_dummy_parameter;
            int2 _447 = int2(spvTextureSize(_14, uint(0), _447_dummy_parameter));
            if (all(bool2(uint(_441.x) < uint(_447.x), uint(_441.y) < uint(_447.y))))
            {
                _452 = _14.Load(int3(_441, 0));
            }
            else
            {
                _452 = 0.0f.xxxx;
            }
        }
        else
        {
            _452 = 0.0f.xxxx;
        }
        int2 _454 = int2(_440 + 1, _436);
        int _455;
        spvTextureSize(_14, 0u, _455);
        float4 _464;
        if (uint(0) < uint(int(_455)))
        {
            uint _459_dummy_parameter;
            int2 _459 = int2(spvTextureSize(_14, uint(0), _459_dummy_parameter));
            if (all(bool2(uint(_454.x) < uint(_459.x), uint(_454.y) < uint(_459.y))))
            {
                _464 = _14.Load(int3(_454, 0));
            }
            else
            {
                _464 = 0.0f.xxxx;
            }
        }
        else
        {
            _464 = 0.0f.xxxx;
        }
        int2 _466 = int2(_440 + 2, _436);
        int _467;
        spvTextureSize(_14, 0u, _467);
        float4 _476;
        if (uint(0) < uint(int(_467)))
        {
            uint _471_dummy_parameter;
            int2 _471 = int2(spvTextureSize(_14, uint(0), _471_dummy_parameter));
            if (all(bool2(uint(_466.x) < uint(_471.x), uint(_466.y) < uint(_471.y))))
            {
                _476 = _14.Load(int3(_466, 0));
            }
            else
            {
                _476 = 0.0f.xxxx;
            }
        }
        else
        {
            _476 = 0.0f.xxxx;
        }
        int2 _478 = int2(_440 + 3, _436);
        int _479;
        spvTextureSize(_14, 0u, _479);
        float4 _488;
        if (uint(0) < uint(int(_479)))
        {
            uint _483_dummy_parameter;
            int2 _483 = int2(spvTextureSize(_14, uint(0), _483_dummy_parameter));
            if (all(bool2(uint(_478.x) < uint(_483.x), uint(_478.y) < uint(_483.y))))
            {
                _488 = _14.Load(int3(_478, 0));
            }
            else
            {
                _488 = 0.0f.xxxx;
            }
        }
        else
        {
            _488 = 0.0f.xxxx;
        }
        _391 = min(_391, _290(_376, _452, _464, _476));
        if (all(bool4(_391.x <= 0.0f.xxxx.x, _391.y <= 0.0f.xxxx.y, _391.z <= 0.0f.xxxx.z, _391.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_488.x < (-0.5f))
        {
            break;
        }
        _393 = uint(clamp(_488.x + 0.5f, 0.0f, 4294967040.0f));
        _396++;
        continue;
    }
    return dot(_391, 0.25f.xxxx);
}

void frag_main()
{
    float _643 = 0.0f;
    float _645 = 0.0f;
    int _646 = 0;
    uint2 _686 = uint2(4294967295u, 4294967295u);
    _11 _623 = { gl_FragCoord, _627, _629, _631, _633 };
    float2 _650 = _623._m1.zw * 0.5f;
    float2 _656 = _623._m0.xy - (_623._m1.xy + _650);
    float4 _667 = clamp(_623._m3, 0.0f.xxxx, max(min(_623._m1.z, _623._m1.w), 0.0f).xxxx);
    float _670 = _656.y - _650.y;
    float _673 = _656.y + _650.y;
    float _675 = clamp((-3.0f) * _623._m4.x, _670, _673);
    float _679 = (clamp(3.0f * _623._m4.x, _670, _673) - _675) / 4.0f;
    _643 = _675 + (_679 * 0.5f);
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _686.x, uint2(0u, 0u).y == _686.y)))
        {
            break;
        }
        _686 -= uint2(uint(_686.y == 0u), 1u);
        if (!(_646 < 4))
        {
            break;
        }
        _645 += ((_588(_656.x, _656.y - _643, _623._m4.x, _667, _650) * _512(_643, _623._m4.x)) * _679);
        _643 += _679;
        _646++;
        continue;
    }
    _645 = clamp(_645, 0.0f, 1.0f) * _378(_623._m0.xy, _623._m4.y);
    _635 = float4(_623._m2.xyz, _623._m2.w * _645);
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _627 = stage_input._627;
    _629 = stage_input._629;
    _631 = stage_input._631;
    _633 = stage_input._633;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._635 = _635;
    return stage_output;
}
