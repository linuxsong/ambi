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
static float2 _554;
static float2 _557;
static float4 _559;
static float4 _561;
static float4 _563;
static float _565;
static float4 _568;

struct SPIRV_Cross_Input
{
    float2 _554 : TEXCOORD0;
    float2 _557 : TEXCOORD1;
    nointerpolation float4 _559 : TEXCOORD2;
    nointerpolation float4 _561 : TEXCOORD3;
    nointerpolation float4 _563 : TEXCOORD4;
    nointerpolation float _565 : TEXCOORD5;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _568 : SV_Target0;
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
    float4 _178 = float4(_156, _155);
    bool _181 = all(bool4(_178.x > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).x, _178.y > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).y, _178.z > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).z, _178.w > float4(9.9999997473787516355514526367188e-06f, 9.9999997473787516355514526367188e-06f, 0.0f, 0.0f).w));
    float2 _185 = min(_156, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _187 = _181.xx;
    float2 _186 = float2(_187.x ? _185.x : 1.0f.xx.x, _187.y ? _185.y : 1.0f.xx.y);
    float2 _188 = min(_155, 3.3999999521443642490773241379936e+38f.xx);
    bool2 _190 = _181.xx;
    float2 _189 = float2(_190.x ? _188.x : 1.0f.xx.x, _190.y ? _188.y : 1.0f.xx.y);
    float _193 = min(_186.x, _186.y);
    bool2 _194 = bool2(_189.x > 1267650600228229401496703205376.0f.xx.x, _189.y > 1267650600228229401496703205376.0f.xx.y);
    bool2 _195 = bool2(_186.x < 1048576.0f.xx.x, _186.y < 1048576.0f.xx.y);
    bool _197 = any(bool2(_194.x && _195.x, _194.y && _195.y));
    float _198 = _197 ? 2.3283064365386962890625e-10f : 1.0f;
    float2 _200 = (_189 * _198) / _186;
    float _201 = _19(_200);
    float2 _203 = _193.xx / _186;
    float _205 = _19(_200 * _203);
    bool _207 = _181 ? (_205 > 0.0f) : false;
    bool _211 = _200.x >= _200.y;
    float _214 = _211 ? _200.x : _200.y;
    float _217 = _211 ? _200.y : _200.x;
    float _243 = (((!_197) && (_214 >= 0.5f)) && (_214 <= 2.0f)) ? ((_211 ? ((_189.x - _186.x) * _203.x) : ((_189.y - _186.y) * _203.y)) + (_217 * ((_217 / max(_201 + _214, 1.0f)) * _193))) : ((_201 - _198) * (_193 / _198));
    return _207 ? max(_157, any(bool2(_155.x > 3.3999999521443642490773241379936e+38f.xx.x, _155.y > 3.3999999521443642490773241379936e+38f.xx.y)) ? 3.3999999521443642490773241379936e+38f : ((_243 == 0.0f) ? 0.0f : (_243 * (_201 / (_207 ? _205 : 1.0f))))) : _157;
}

float _256(float2 _252, float2 _253, float4 _254, float4 _255)
{
    float _259 = 0.0f;
    float2 _264 = _253 - _255.yz;
    float4 _272 = clamp(_254, 0.0f.xxxx, max(min(_253.x, _253.y), 0.0f).xxxx);
    float2 _275 = max(_255.wx - _252, _252 - _264);
    _259 = max(_275.x, _275.y);
    float2 _282 = _272.x.xx - _255.wx;
    _259 = _158((_255.wx - _252) + _282, _282, _259);
    float2 _290 = _272.y.xx - _255.yx;
    _259 = _158(float2(_252.x - _264.x, _255.wx.y - _252.y) + _290, _290, _259);
    float2 _304 = _272.z.xx - _255.yz;
    _259 = _158((_252 - _264) + _304, _304, _259);
    float2 _312 = _272.w.xx - _255.wz;
    _259 = _158(float2(_255.wx.x - _252.x, _252.y - _264.y) + _312, _312, _259);
    return any(bool2(_264.x <= _255.wx.x, _264.y <= _255.wx.y)) ? 1000000000.0f : _259;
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

float4 _330(float2 _326, float4 _327, float4 _328, float4 _329)
{
    if (all(bool4(_328.x <= 0.0f.xxxx.x, _328.y <= 0.0f.xxxx.y, _328.z <= 0.0f.xxxx.z, _328.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_329.x > 0.0f.xxxx.x, _329.y > 0.0f.xxxx.y, _329.z > 0.0f.xxxx.z, _329.w > 0.0f.xxxx.w)))
    {
        float2 _355 = _326 - _327.xy;
        float2 _359 = _327.zw - _329.yz;
        if (any(bool2(_359.x <= _329.wx.x, _359.y <= _329.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _366 = max(_329.wx - _355, _355 - _359);
        if (max(_366.x, _366.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_256(_355 + float2(-0.375f, -0.125f), _327.zw, _328, _329), _256(_355 + float2(0.125f, -0.375f), _327.zw, _328, _329), _256(_355 + float2(0.375f, 0.125f), _327.zw, _328, _329), _256(_355 + float2(-0.125f, 0.375f), _327.zw, _328, _329)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _390 = _326 - _327.xy;
    float _392 = _49(_390, _327.zw, _328);
    if (_392 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_392 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_49(_390 + float2(-0.375f, -0.125f), _327.zw, _328), _49(_390 + float2(0.125f, -0.375f), _327.zw, _328), _49(_390 + float2(0.375f, 0.125f), _327.zw, _328), _49(_390 + float2(-0.125f, 0.375f), _327.zw, _328)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _418(float2 _416, float _417)
{
    float4 _431 = 1.0f.xxxx;
    uint _433 = 0u;
    int _436 = 0;
    uint2 _457 = uint2(4294967295u, 4294967295u);
    if (_417 < (-0.5f))
    {
        return 1.0f;
    }
    _433 = uint(clamp(_417 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _457.x, uint2(0u, 0u).y == _457.y)))
        {
            break;
        }
        _457 -= uint2(uint(_457.y == 0u), 1u);
        if (!(_436 < 32))
        {
            break;
        }
        int _476 = int(_433 >> 6u);
        int _480 = int((_433 & 63u) << 2u);
        int2 _481 = int2(_480, _476);
        int _483;
        spvTextureSize(_14, 0u, _483);
        float4 _492;
        if (uint(0) < uint(int(_483)))
        {
            uint _487_dummy_parameter;
            int2 _487 = int2(spvTextureSize(_14, uint(0), _487_dummy_parameter));
            if (all(bool2(uint(_481.x) < uint(_487.x), uint(_481.y) < uint(_487.y))))
            {
                _492 = _14.Load(int3(_481, 0));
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
        int2 _494 = int2(_480 + 1, _476);
        int _495;
        spvTextureSize(_14, 0u, _495);
        float4 _504;
        if (uint(0) < uint(int(_495)))
        {
            uint _499_dummy_parameter;
            int2 _499 = int2(spvTextureSize(_14, uint(0), _499_dummy_parameter));
            if (all(bool2(uint(_494.x) < uint(_499.x), uint(_494.y) < uint(_499.y))))
            {
                _504 = _14.Load(int3(_494, 0));
            }
            else
            {
                _504 = 0.0f.xxxx;
            }
        }
        else
        {
            _504 = 0.0f.xxxx;
        }
        int2 _506 = int2(_480 + 2, _476);
        int _507;
        spvTextureSize(_14, 0u, _507);
        float4 _516;
        if (uint(0) < uint(int(_507)))
        {
            uint _511_dummy_parameter;
            int2 _511 = int2(spvTextureSize(_14, uint(0), _511_dummy_parameter));
            if (all(bool2(uint(_506.x) < uint(_511.x), uint(_506.y) < uint(_511.y))))
            {
                _516 = _14.Load(int3(_506, 0));
            }
            else
            {
                _516 = 0.0f.xxxx;
            }
        }
        else
        {
            _516 = 0.0f.xxxx;
        }
        int2 _518 = int2(_480 + 3, _476);
        int _519;
        spvTextureSize(_14, 0u, _519);
        float4 _528;
        if (uint(0) < uint(int(_519)))
        {
            uint _523_dummy_parameter;
            int2 _523 = int2(spvTextureSize(_14, uint(0), _523_dummy_parameter));
            if (all(bool2(uint(_518.x) < uint(_523.x), uint(_518.y) < uint(_523.y))))
            {
                _528 = _14.Load(int3(_518, 0));
            }
            else
            {
                _528 = 0.0f.xxxx;
            }
        }
        else
        {
            _528 = 0.0f.xxxx;
        }
        _431 = min(_431, _330(_416, _492, _504, _516));
        if (all(bool4(_431.x <= 0.0f.xxxx.x, _431.y <= 0.0f.xxxx.y, _431.z <= 0.0f.xxxx.z, _431.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_528.x < (-0.5f))
        {
            break;
        }
        _433 = uint(clamp(_528.x + 0.5f, 0.0f, 4294967040.0f));
        _436++;
        continue;
    }
    return dot(_431, 0.25f.xxxx);
}

void frag_main()
{
    _11 _550 = { gl_FragCoord, _554, _557, _559, _561, _563, _565 };
    int2 _582 = int2(clamp(floor(_550._m1), (-2147483648.0f).xx, 2147483520.0f.xx));
    int _583;
    spvTextureSize(_16, 0u, _583);
    float4 _592;
    if (uint(0) < uint(int(_583)))
    {
        uint _587_dummy_parameter;
        int2 _587 = int2(spvTextureSize(_16, uint(0), _587_dummy_parameter));
        if (all(bool2(uint(_582.x) < uint(_587.x), uint(_582.y) < uint(_587.y))))
        {
            _592 = _16.Load(int3(_582, 0));
        }
        else
        {
            _592 = 0.0f.xxxx;
        }
    }
    else
    {
        _592 = 0.0f.xxxx;
    }
    _568 = lerp(_550._m4, _550._m5, clamp((_550._m3.x + (_550._m2.x * _550._m3.y)) + (_550._m2.y * _550._m3.z), 0.0f, 1.0f).xxxx) * ((_592.x * _550._m3.w) * _418(_550._m0.xy, _550._m6));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _554 = stage_input._554;
    _557 = stage_input._557;
    _559 = stage_input._559;
    _561 = stage_input._561;
    _563 = stage_input._563;
    _565 = stage_input._565;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._568 = _568;
    return stage_output;
}
