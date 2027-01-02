struct _11
{
    float4 _m0;
    float2 _m1;
    float2 _m2;
    float4 _m3;
    float4 _m4;
    float4 _m5;
    float4 _m6;
    float4 _m7;
};

Texture2D<float4> _14 : register(t1);

static float4 gl_FragCoord;
static float2 _536;
static float2 _539;
static float4 _541;
static float4 _543;
static float4 _545;
static float4 _547;
static float4 _549;
static float4 _551;

struct SPIRV_Cross_Input
{
    float2 _536 : TEXCOORD0;
    nointerpolation float2 _539 : TEXCOORD1;
    nointerpolation float4 _541 : TEXCOORD2;
    nointerpolation float4 _543 : TEXCOORD3;
    nointerpolation float4 _545 : TEXCOORD4;
    nointerpolation float4 _547 : TEXCOORD5;
    nointerpolation float4 _549 : TEXCOORD6;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _551 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float _18(float2 _17)
{
    float2 _28 = abs(_17);
    float _31 = max(_28.x, _28.y);
    return length(_28 * ((_31 < 1.3877787807814456755295395851135e-17f) ? 79228162514264337593543950336.0f : ((_31 > 72057594037927936.0f) ? 8.4703294725430033906832250067964e-22f : 1.0f))) * ((_31 < 1.3877787807814456755295395851135e-17f) ? 1.2621774483536188886587657044525e-29f : ((_31 > 72057594037927936.0f) ? 1180591620717411303424.0f : 1.0f));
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

float _290(float2 _286, float4 _287, float4 _288, float4 _289)
{
    return _216(_286 - _287.xy, _287.zw, _288, _289);
}

float _302(float2 _298, float4 _299, float4 _300, float4 _301)
{
    return clamp(0.5f - _290(_298, _299, _300, _301), 0.0f, 1.0f);
}

float4 _312(float2 _308, float4 _309, float4 _310, float4 _311)
{
    if (all(bool4(_310.x <= 0.0f.xxxx.x, _310.y <= 0.0f.xxxx.y, _310.z <= 0.0f.xxxx.z, _310.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_311.x > 0.0f.xxxx.x, _311.y > 0.0f.xxxx.y, _311.z > 0.0f.xxxx.z, _311.w > 0.0f.xxxx.w)))
    {
        float2 _337 = _308 - _309.xy;
        float2 _341 = _309.zw - _311.yz;
        if (any(bool2(_341.x <= _311.wx.x, _341.y <= _311.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _348 = max(_311.wx - _337, _337 - _341);
        if (max(_348.x, _348.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_216(_337 + float2(-0.375f, -0.125f), _309.zw, _310, _311), _216(_337 + float2(0.125f, -0.375f), _309.zw, _310, _311), _216(_337 + float2(0.375f, 0.125f), _309.zw, _310, _311), _216(_337 + float2(-0.125f, 0.375f), _309.zw, _310, _311)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _372 = _308 - _309.xy;
    float _374 = _48(_372, _309.zw, _310);
    if (_374 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_374 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_48(_372 + float2(-0.375f, -0.125f), _309.zw, _310), _48(_372 + float2(0.125f, -0.375f), _309.zw, _310), _48(_372 + float2(0.375f, 0.125f), _309.zw, _310), _48(_372 + float2(-0.125f, 0.375f), _309.zw, _310)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _400(float2 _398, float _399)
{
    float4 _413 = 1.0f.xxxx;
    uint _415 = 0u;
    int _418 = 0;
    uint2 _439 = uint2(4294967295u, 4294967295u);
    if (_399 < (-0.5f))
    {
        return 1.0f;
    }
    _415 = uint(clamp(_399 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _439.x, uint2(0u, 0u).y == _439.y)))
        {
            break;
        }
        _439 -= uint2(uint(_439.y == 0u), 1u);
        if (!(_418 < 32))
        {
            break;
        }
        int _458 = int(_415 >> 6u);
        int _462 = int((_415 & 63u) << 2u);
        int2 _463 = int2(_462, _458);
        int _465;
        spvTextureSize(_14, 0u, _465);
        float4 _474;
        if (uint(0) < uint(int(_465)))
        {
            uint _469_dummy_parameter;
            int2 _469 = int2(spvTextureSize(_14, uint(0), _469_dummy_parameter));
            if (all(bool2(uint(_463.x) < uint(_469.x), uint(_463.y) < uint(_469.y))))
            {
                _474 = _14.Load(int3(_463, 0));
            }
            else
            {
                _474 = 0.0f.xxxx;
            }
        }
        else
        {
            _474 = 0.0f.xxxx;
        }
        int2 _476 = int2(_462 + 1, _458);
        int _477;
        spvTextureSize(_14, 0u, _477);
        float4 _486;
        if (uint(0) < uint(int(_477)))
        {
            uint _481_dummy_parameter;
            int2 _481 = int2(spvTextureSize(_14, uint(0), _481_dummy_parameter));
            if (all(bool2(uint(_476.x) < uint(_481.x), uint(_476.y) < uint(_481.y))))
            {
                _486 = _14.Load(int3(_476, 0));
            }
            else
            {
                _486 = 0.0f.xxxx;
            }
        }
        else
        {
            _486 = 0.0f.xxxx;
        }
        int2 _488 = int2(_462 + 2, _458);
        int _489;
        spvTextureSize(_14, 0u, _489);
        float4 _498;
        if (uint(0) < uint(int(_489)))
        {
            uint _493_dummy_parameter;
            int2 _493 = int2(spvTextureSize(_14, uint(0), _493_dummy_parameter));
            if (all(bool2(uint(_488.x) < uint(_493.x), uint(_488.y) < uint(_493.y))))
            {
                _498 = _14.Load(int3(_488, 0));
            }
            else
            {
                _498 = 0.0f.xxxx;
            }
        }
        else
        {
            _498 = 0.0f.xxxx;
        }
        int2 _500 = int2(_462 + 3, _458);
        int _501;
        spvTextureSize(_14, 0u, _501);
        float4 _510;
        if (uint(0) < uint(int(_501)))
        {
            uint _505_dummy_parameter;
            int2 _505 = int2(spvTextureSize(_14, uint(0), _505_dummy_parameter));
            if (all(bool2(uint(_500.x) < uint(_505.x), uint(_500.y) < uint(_505.y))))
            {
                _510 = _14.Load(int3(_500, 0));
            }
            else
            {
                _510 = 0.0f.xxxx;
            }
        }
        else
        {
            _510 = 0.0f.xxxx;
        }
        _413 = min(_413, _312(_398, _474, _486, _498));
        if (all(bool4(_413.x <= 0.0f.xxxx.x, _413.y <= 0.0f.xxxx.y, _413.z <= 0.0f.xxxx.z, _413.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_510.x < (-0.5f))
        {
            break;
        }
        _415 = uint(clamp(_510.x + 0.5f, 0.0f, 4294967040.0f));
        _418++;
        continue;
    }
    return dot(_413, 0.25f.xxxx);
}

void frag_main()
{
    float _561 = 1.0f;
    float _564 = 0.0f;
    float _559 = 0.0f;
    float _562 = 0.0f;
    _11 _532 = { gl_FragCoord, _536, _539, _541, _543, _545, _547, _549 };
    if (_532._m6.x >= 2.0f)
    {
        float2 _579 = abs(_532._m0.xy - _532._m6.zw);
        float _582 = max(_579.x, _579.y);
        float _585 = min(_579.x, _579.y);
        _562 = -_532._m2.x;
        if (_582 > 0.0f)
        {
            _562 = (_582 - _532._m2.x) + ((_585 * _585) / (sqrt((_582 * _582) + (_585 * _585)) + _582));
        }
        _559 = clamp(0.5f - _562, 0.0f, 1.0f);
        if (_532._m6.x >= 3.0f)
        {
            if ((_532._m2.x - _532._m7.x) > 0.0f)
            {
                _564 = clamp(0.5f - (_562 + _532._m7.x), 0.0f, 1.0f);
            }
            _561 = min(_559, _564) / max(_559, 9.9999999392252902907785028219223e-09f);
        }
    }
    else
    {
        float2 _626 = _532._m2 * 2.0f;
        _559 = clamp(0.5f - _48(_532._m1 + _532._m2, _626, _532._m5), 0.0f, 1.0f);
        if (_532._m6.x > 0.0f)
        {
            _561 = min(_559, _302(_532._m1, float4(-_532._m2, _626), _532._m5, _532._m7)) / max(_559, 9.9999999392252902907785028219223e-09f);
        }
    }
    float _667 = lerp(_532._m4.w, _532._m3.w, _561);
    float _674 = _559 * _400(_532._m0.xy, _532._m6.y);
    if ((_667 * _674) <= 0.0f)
    {
        _551 = 0.0f.xxxx;
        return;
    }
    _551 = float4(lerp(_532._m4.xyz * _532._m4.w, _532._m3.xyz * _532._m3.w, _561.xxx) / _667.xxx, _667 * _674);
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _536 = stage_input._536;
    _539 = stage_input._539;
    _541 = stage_input._541;
    _543 = stage_input._543;
    _545 = stage_input._545;
    _547 = stage_input._547;
    _549 = stage_input._549;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._551 = _551;
    return stage_output;
}
