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
static float4 _492;
static float4 _494;
static float4 _496;
static float4 _498;
static float3 _500;
static float3 _503;
static float3 _505;
static float4 _507;

struct SPIRV_Cross_Input
{
    nointerpolation float4 _492 : TEXCOORD0;
    nointerpolation float4 _494 : TEXCOORD1;
    nointerpolation float4 _496 : TEXCOORD2;
    nointerpolation float4 _498 : TEXCOORD3;
    nointerpolation float3 _500 : TEXCOORD4;
    nointerpolation float3 _503 : TEXCOORD5;
    nointerpolation float3 _505 : TEXCOORD6;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _507 : SV_Target0;
};

uint2 spvTextureSize(Texture2D<float4> Tex, uint Level, out uint Param)
{
    uint2 ret;
    Tex.GetDimensions(Level, ret.x, ret.y, Param);
    return ret;
}

float2 _469(float4 _467, float2 _468)
{
    return float2((_467.x * _468.x) + (_467.y * _468.y), (_467.z * _468.x) + (_467.w * _468.y));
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

float _335(float2 _333, float _334)
{
    float4 _348 = 1.0f.xxxx;
    uint _350 = 0u;
    int _353 = 0;
    uint2 _374 = uint2(4294967295u, 4294967295u);
    if (_334 < (-0.5f))
    {
        return 1.0f;
    }
    _350 = uint(clamp(_334 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _374.x, uint2(0u, 0u).y == _374.y)))
        {
            break;
        }
        _374 -= uint2(uint(_374.y == 0u), 1u);
        if (!(_353 < 32))
        {
            break;
        }
        int _393 = int(_350 >> 6u);
        int _397 = int((_350 & 63u) << 2u);
        int2 _398 = int2(_397, _393);
        int _400;
        spvTextureSize(_16, 0u, _400);
        float4 _409;
        if (uint(0) < uint(int(_400)))
        {
            uint _404_dummy_parameter;
            int2 _404 = int2(spvTextureSize(_16, uint(0), _404_dummy_parameter));
            if (all(bool2(uint(_398.x) < uint(_404.x), uint(_398.y) < uint(_404.y))))
            {
                _409 = _16.Load(int3(_398, 0));
            }
            else
            {
                _409 = 0.0f.xxxx;
            }
        }
        else
        {
            _409 = 0.0f.xxxx;
        }
        int2 _411 = int2(_397 + 1, _393);
        int _412;
        spvTextureSize(_16, 0u, _412);
        float4 _421;
        if (uint(0) < uint(int(_412)))
        {
            uint _416_dummy_parameter;
            int2 _416 = int2(spvTextureSize(_16, uint(0), _416_dummy_parameter));
            if (all(bool2(uint(_411.x) < uint(_416.x), uint(_411.y) < uint(_416.y))))
            {
                _421 = _16.Load(int3(_411, 0));
            }
            else
            {
                _421 = 0.0f.xxxx;
            }
        }
        else
        {
            _421 = 0.0f.xxxx;
        }
        int2 _423 = int2(_397 + 2, _393);
        int _424;
        spvTextureSize(_16, 0u, _424);
        float4 _433;
        if (uint(0) < uint(int(_424)))
        {
            uint _428_dummy_parameter;
            int2 _428 = int2(spvTextureSize(_16, uint(0), _428_dummy_parameter));
            if (all(bool2(uint(_423.x) < uint(_428.x), uint(_423.y) < uint(_428.y))))
            {
                _433 = _16.Load(int3(_423, 0));
            }
            else
            {
                _433 = 0.0f.xxxx;
            }
        }
        else
        {
            _433 = 0.0f.xxxx;
        }
        int2 _435 = int2(_397 + 3, _393);
        int _436;
        spvTextureSize(_16, 0u, _436);
        float4 _445;
        if (uint(0) < uint(int(_436)))
        {
            uint _440_dummy_parameter;
            int2 _440 = int2(spvTextureSize(_16, uint(0), _440_dummy_parameter));
            if (all(bool2(uint(_435.x) < uint(_440.x), uint(_435.y) < uint(_440.y))))
            {
                _445 = _16.Load(int3(_435, 0));
            }
            else
            {
                _445 = 0.0f.xxxx;
            }
        }
        else
        {
            _445 = 0.0f.xxxx;
        }
        _348 = min(_348, _246(_333, _409, _421, _433));
        if (all(bool4(_348.x <= 0.0f.xxxx.x, _348.y <= 0.0f.xxxx.y, _348.z <= 0.0f.xxxx.z, _348.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_445.x < (-0.5f))
        {
            break;
        }
        _350 = uint(clamp(_445.x + 0.5f, 0.0f, 4294967040.0f));
        _353++;
        continue;
    }
    return dot(_348, 0.25f.xxxx);
}

void frag_main()
{
    float4 _520 = 0.0f.xxxx;
    bool _525 = false;
    float2 _517 = 0.0f.xx;
    bool _522 = false;
    _13 _488 = { gl_FragCoord, _492, _494, _496, _498, _500, _503, _505 };
    float2 _532 = _488._m0.xy - _488._m4.xy;
    _517 = _488._m0.xy + (_469(_488._m3, _532) - _532);
    if (_488._m2.w != 0.0f)
    {
        float3 _544 = float3(_532, 1.0f);
        float _546 = dot(_488._m7, _544);
        if (!(_546 > 0.0f))
        {
            _507 = 0.0f.xxxx;
            return;
        }
        _517 = _488._m4.xy + (float2(dot(_488._m5, _544), dot(_488._m6, _544)) / _546.xx);
    }
    float2 _577 = clamp((_517 - _488._m1.xy) + _488._m2.xy, _488._m2.xy - 0.5f.xx, (_488._m2.xy + _488._m1.zw) + 0.5f.xx);
    if (_488._m2.w == 0.0f)
    {
        _522 = all(bool4(_488._m3.x == float4(1.0f, 0.0f, 0.0f, 1.0f).x, _488._m3.y == float4(1.0f, 0.0f, 0.0f, 1.0f).y, _488._m3.z == float4(1.0f, 0.0f, 0.0f, 1.0f).z, _488._m3.w == float4(1.0f, 0.0f, 0.0f, 1.0f).w));
    }
    else
    {
        _522 = false;
    }
    if (_522)
    {
        if (!any(bool2(_517.x < _488._m1.xy.x, _517.y < _488._m1.xy.y)))
        {
            float2 _605 = _488._m1.xy + _488._m1.zw;
            _525 = any(bool2(_517.x >= _605.x, _517.y >= _605.y));
        }
        else
        {
            _525 = true;
        }
        if (_525)
        {
            _507 = 0.0f.xxxx;
            return;
        }
        int2 _617 = int2(clamp(floor(_577), (-2147483648.0f).xx, 2147483520.0f.xx));
        int _618;
        spvTextureSize(_18, 0u, _618);
        float4 _627;
        if (uint(0) < uint(int(_618)))
        {
            uint _622_dummy_parameter;
            int2 _622 = int2(spvTextureSize(_18, uint(0), _622_dummy_parameter));
            if (all(bool2(uint(_617.x) < uint(_622.x), uint(_617.y) < uint(_622.y))))
            {
                _627 = _18.Load(int3(_617, 0));
            }
            else
            {
                _627 = 0.0f.xxxx;
            }
        }
        else
        {
            _627 = 0.0f.xxxx;
        }
        _520 = _627;
    }
    else
    {
        uint _628_dummy_parameter;
        _520 = _18.SampleLevel(_19, _577 / float2(spvTextureSize(_18, 0u, _628_dummy_parameter)), 0.0f);
    }
    _507 = _520 * (_488._m4.z * _335(_488._m0.xy, _488._m4.w));
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _492 = stage_input._492;
    _494 = stage_input._494;
    _496 = stage_input._496;
    _498 = stage_input._498;
    _500 = stage_input._500;
    _503 = stage_input._503;
    _505 = stage_input._505;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._507 = _507;
    return stage_output;
}
