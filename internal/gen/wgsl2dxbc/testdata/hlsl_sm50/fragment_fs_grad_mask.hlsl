struct _11
{
    float4 _m0;
    float2 _m1;
    float2 _m2;
    float4 _m3;
    float4 _m4;
    float4 _m5;
    float _m6;
};

Texture2D<float4> _14 : register(t1);
Texture2D<float4> _16 : register(t0);

static float4 gl_FragCoord;
static float2 _515;
static float2 _518;
static float4 _520;
static float4 _522;
static float4 _524;
static float _526;
static float4 _529;

struct SPIRV_Cross_Input
{
    float2 _515 : TEXCOORD0;
    float2 _518 : TEXCOORD1;
    nointerpolation float4 _520 : TEXCOORD2;
    nointerpolation float4 _522 : TEXCOORD3;
    nointerpolation float4 _524 : TEXCOORD4;
    nointerpolation float _526 : TEXCOORD5;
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

float _19(float2 _18)
{
    float2 _29 = abs(_18);
    float _32 = max(_29.x, _29.y);
    return length(_29 * ((_32 < 1.3877787807814456755295395851135e-17f) ? 79228162514264337593543950336.0f : ((_32 > 72057594037927936.0f) ? 8.4703294725430033906832250067964e-22f : 1.0f))) * ((_32 < 1.3877787807814456755295395851135e-17f) ? 1.2621774483536188886587657044525e-29f : ((_32 > 72057594037927936.0f) ? 1180591620717411303424.0f : 1.0f));
}

float _158(float2 _155, float2 _156, float _157)
{
    float4 _173 = float4(_156, _155);
    bool _176 = all(bool4(_173.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _173.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _173.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _173.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    float2 _177 = min(_156, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _180 = _176.xx;
    float2 _178 = float2(_180.x ? _177.x : 1.0f.xx.x, _180.y ? _177.y : 1.0f.xx.y);
    float2 _181 = min(_155, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _183 = _176.xx;
    float _186 = min(_178.x, _178.y);
    float2 _188 = _186.xx / _178;
    float2 _189 = float2(_183.x ? _181.x : 1.0f.xx.x, _183.y ? _181.y : 1.0f.xx.y) * _188;
    float _195 = (max(_189.x, _189.y) > 8.5070591730234615865843651857942e+37f) ? 0.5f : 1.0f;
    float _197 = _19(_189 * _195);
    float _199 = _19((_189 * _188) * _195);
    bool _201 = _176 ? (_199 > 0.0f) : false;
    float _204 = _197 - (_186 * _195);
    return _201 ? max(_157, (_204 == 0.0f) ? 0.0f : ((_204 / _195) * (_197 / (_201 ? _199 : 1.0f)))) : _157;
}

float _217(float2 _213, float2 _214, float4 _215, float4 _216)
{
    float _220 = 0.0f;
    float2 _225 = _214 - _216.yz;
    float4 _233 = clamp(_215, 0.0f.xxxx, max(min(_214.x, _214.y), 0.0f).xxxx);
    float2 _236 = max(_216.wx - _213, _213 - _225);
    _220 = max(_236.x, _236.y);
    float2 _243 = _233.x.xx - _216.wx;
    _220 = _158((_216.wx - _213) + _243, _243, _220);
    float2 _251 = _233.y.xx - _216.yx;
    _220 = _158(float2(_213.x - _225.x, _216.wx.y - _213.y) + _251, _251, _220);
    float2 _265 = _233.z.xx - _216.yz;
    _220 = _158((_213 - _225) + _265, _265, _220);
    float2 _273 = _233.w.xx - _216.wz;
    _220 = _158(float2(_216.wx.x - _213.x, _213.y - _225.y) + _273, _273, _220);
    return any(bool2(_225.x <= _216.wx.x, _225.y <= _216.wx.y)) ? 1000000000.0f : _220;
}

float _49(float2 _46, float2 _47, float4 _48)
{
    float _55 = 0.0f;
    float4 _64 = clamp(_48, 0.0f.xxxx, max(min(_47.x, _47.y), 0.0f).xxxx);
    float2 _67 = max(-_46, _46 - _47);
    _55 = _19(max(_67, 0.0f.xx)) + min(max(_67.x, _67.y), 0.0f);
    float2 _77 = _64.x.xx - _46;
    float3 _81 = float3(_64.x, _77);
    _55 = all(bool3(_81.x > 0.0f.xxx.x, _81.y > 0.0f.xxx.y, _81.z > 0.0f.xxx.z)) ? max(_55, _19(_77) - _64.x) : _55;
    float2 _100 = float2(_46.x - (_47.x - _64.y), _64.y - _46.y);
    float3 _104 = float3(_64.y, _100);
    _55 = all(bool3(_104.x > 0.0f.xxx.x, _104.y > 0.0f.xxx.y, _104.z > 0.0f.xxx.z)) ? max(_55, _19(_100) - _64.y) : _55;
    float2 _117 = _46 - (_47 - _64.z.xx);
    float3 _121 = float3(_64.z, _117);
    _55 = all(bool3(_121.x > 0.0f.xxx.x, _121.y > 0.0f.xxx.y, _121.z > 0.0f.xxx.z)) ? max(_55, _19(_117) - _64.z) : _55;
    float2 _139 = float2(_64.w - _46.x, _46.y - (_47.y - _64.w));
    float3 _143 = float3(_64.w, _139);
    _55 = all(bool3(_143.x > 0.0f.xxx.x, _143.y > 0.0f.xxx.y, _143.z > 0.0f.xxx.z)) ? max(_55, _19(_139) - _64.w) : _55;
    return _55;
}

float4 _291(float2 _287, float4 _288, float4 _289, float4 _290)
{
    if (all(bool4(_289.x <= 0.0f.xxxx.x, _289.y <= 0.0f.xxxx.y, _289.z <= 0.0f.xxxx.z, _289.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_290.x > 0.0f.xxxx.x, _290.y > 0.0f.xxxx.y, _290.z > 0.0f.xxxx.z, _290.w > 0.0f.xxxx.w)))
    {
        float2 _316 = _287 - _288.xy;
        float2 _320 = _288.zw - _290.yz;
        if (any(bool2(_320.x <= _290.wx.x, _320.y <= _290.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _327 = max(_290.wx - _316, _316 - _320);
        if (max(_327.x, _327.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_217(_316 + float2(-0.375f, -0.125f), _288.zw, _289, _290), _217(_316 + float2(0.125f, -0.375f), _288.zw, _289, _290), _217(_316 + float2(0.375f, 0.125f), _288.zw, _289, _290), _217(_316 + float2(-0.125f, 0.375f), _288.zw, _289, _290)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _351 = _287 - _288.xy;
    float _353 = _49(_351, _288.zw, _289);
    if (_353 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_353 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_49(_351 + float2(-0.375f, -0.125f), _288.zw, _289), _49(_351 + float2(0.125f, -0.375f), _288.zw, _289), _49(_351 + float2(0.375f, 0.125f), _288.zw, _289), _49(_351 + float2(-0.125f, 0.375f), _288.zw, _289)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _379(float2 _377, float _378)
{
    float4 _392 = 1.0f.xxxx;
    uint _394 = 0u;
    int _397 = 0;
    uint2 _418 = uint2(4294967295u, 4294967295u);
    if (_378 < (-0.5f))
    {
        return 1.0f;
    }
    _394 = uint(clamp(_378 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _418.x, uint2(0u, 0u).y == _418.y)))
        {
            break;
        }
        _418 -= uint2(uint(_418.y == 0u), 1u);
        if (!(_397 < 32))
        {
            break;
        }
        int _437 = int(_394 >> 6u);
        int _441 = int((_394 & 63u) << 2u);
        int2 _442 = int2(_441, _437);
        int _444;
        spvTextureSize(_14, 0u, _444);
        float4 _453;
        if (uint(0) < uint(int(_444)))
        {
            uint _448_dummy_parameter;
            int2 _448 = int2(spvTextureSize(_14, uint(0), _448_dummy_parameter));
            if (all(bool2(uint(_442.x) < uint(_448.x), uint(_442.y) < uint(_448.y))))
            {
                _453 = _14.Load(int3(_442, 0));
            }
            else
            {
                _453 = 0.0f.xxxx;
            }
        }
        else
        {
            _453 = 0.0f.xxxx;
        }
        int2 _455 = int2(_441 + 1, _437);
        int _456;
        spvTextureSize(_14, 0u, _456);
        float4 _465;
        if (uint(0) < uint(int(_456)))
        {
            uint _460_dummy_parameter;
            int2 _460 = int2(spvTextureSize(_14, uint(0), _460_dummy_parameter));
            if (all(bool2(uint(_455.x) < uint(_460.x), uint(_455.y) < uint(_460.y))))
            {
                _465 = _14.Load(int3(_455, 0));
            }
            else
            {
                _465 = 0.0f.xxxx;
            }
        }
        else
        {
            _465 = 0.0f.xxxx;
        }
        int2 _467 = int2(_441 + 2, _437);
        int _468;
        spvTextureSize(_14, 0u, _468);
        float4 _477;
        if (uint(0) < uint(int(_468)))
        {
            uint _472_dummy_parameter;
            int2 _472 = int2(spvTextureSize(_14, uint(0), _472_dummy_parameter));
            if (all(bool2(uint(_467.x) < uint(_472.x), uint(_467.y) < uint(_472.y))))
            {
                _477 = _14.Load(int3(_467, 0));
            }
            else
            {
                _477 = 0.0f.xxxx;
            }
        }
        else
        {
            _477 = 0.0f.xxxx;
        }
        int2 _479 = int2(_441 + 3, _437);
        int _480;
        spvTextureSize(_14, 0u, _480);
        float4 _489;
        if (uint(0) < uint(int(_480)))
        {
            uint _484_dummy_parameter;
            int2 _484 = int2(spvTextureSize(_14, uint(0), _484_dummy_parameter));
            if (all(bool2(uint(_479.x) < uint(_484.x), uint(_479.y) < uint(_484.y))))
            {
                _489 = _14.Load(int3(_479, 0));
            }
            else
            {
                _489 = 0.0f.xxxx;
            }
        }
        else
        {
            _489 = 0.0f.xxxx;
        }
        _392 = min(_392, _291(_377, _453, _465, _477));
        if (all(bool4(_392.x <= 0.0f.xxxx.x, _392.y <= 0.0f.xxxx.y, _392.z <= 0.0f.xxxx.z, _392.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_489.x < (-0.5f))
        {
            break;
        }
        _394 = uint(clamp(_489.x + 0.5f, 0.0f, 4294967040.0f));
        _397++;
        continue;
    }
    return dot(_392, 0.25f.xxxx);
}

void frag_main()
{
    _11 _511 = { gl_FragCoord, _515, _518, _520, _522, _524, _526 };
    int2 _543 = int2(clamp(floor(_511._m1), (-2147483648.0f).xx, 2147483520.0f.xx));
    int _544;
    spvTextureSize(_16, 0u, _544);
    float4 _553;
    if (uint(0) < uint(int(_544)))
    {
        uint _548_dummy_parameter;
        int2 _548 = int2(spvTextureSize(_16, uint(0), _548_dummy_parameter));
        if (all(bool2(uint(_543.x) < uint(_548.x), uint(_543.y) < uint(_548.y))))
        {
            _553 = _16.Load(int3(_543, 0));
        }
        else
        {
            _553 = 0.0f.xxxx;
        }
    }
    else
    {
        _553 = 0.0f.xxxx;
    }
    _529 = lerp(_511._m4, _511._m5, clamp((_511._m3.x + (_511._m2.x * _511._m3.y)) + (_511._m2.y * _511._m3.z), 0.0f, 1.0f).xxxx) * ((_553.x * _511._m3.w) * _379(_511._m0.xy, _511._m6));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _515 = stage_input._515;
    _518 = stage_input._518;
    _520 = stage_input._520;
    _522 = stage_input._522;
    _524 = stage_input._524;
    _526 = stage_input._526;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._529 = _529;
    return stage_output;
}
