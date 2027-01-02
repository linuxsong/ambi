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
static float2 _575;
static float2 _578;
static float4 _580;
static float4 _582;
static float4 _584;
static float4 _586;
static float4 _588;
static float4 _590;

struct SPIRV_Cross_Input
{
    float2 _575 : TEXCOORD0;
    nointerpolation float2 _578 : TEXCOORD1;
    nointerpolation float4 _580 : TEXCOORD2;
    nointerpolation float4 _582 : TEXCOORD3;
    nointerpolation float4 _584 : TEXCOORD4;
    nointerpolation float4 _586 : TEXCOORD5;
    nointerpolation float4 _588 : TEXCOORD6;
    float4 gl_FragCoord : SV_Position;
};

struct SPIRV_Cross_Output
{
    float4 _590 : SV_Target0;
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

float _329(float2 _325, float4 _326, float4 _327, float4 _328)
{
    return _255(_325 - _326.xy, _326.zw, _327, _328);
}

float _341(float2 _337, float4 _338, float4 _339, float4 _340)
{
    return clamp(0.5f - _329(_337, _338, _339, _340), 0.0f, 1.0f);
}

float4 _351(float2 _347, float4 _348, float4 _349, float4 _350)
{
    if (all(bool4(_349.x <= 0.0f.xxxx.x, _349.y <= 0.0f.xxxx.y, _349.z <= 0.0f.xxxx.z, _349.w <= 0.0f.xxxx.w)))
    {
        return 1.0f.xxxx;
    }
    if (any(bool4(_350.x > 0.0f.xxxx.x, _350.y > 0.0f.xxxx.y, _350.z > 0.0f.xxxx.z, _350.w > 0.0f.xxxx.w)))
    {
        float2 _376 = _347 - _348.xy;
        float2 _380 = _348.zw - _350.yz;
        if (any(bool2(_380.x <= _350.wx.x, _380.y <= _350.wx.y)))
        {
            return 0.0f.xxxx;
        }
        float2 _387 = max(_350.wx - _376, _376 - _380);
        if (max(_387.x, _387.y) >= 0.550000011920928955078125f)
        {
            return 0.0f.xxxx;
        }
        return clamp(0.5f.xxxx - (float4(_255(_376 + float2(-0.375f, -0.125f), _348.zw, _349, _350), _255(_376 + float2(0.125f, -0.375f), _348.zw, _349, _350), _255(_376 + float2(0.375f, 0.125f), _348.zw, _349, _350), _255(_376 + float2(-0.125f, 0.375f), _348.zw, _349, _350)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
    }
    float2 _411 = _347 - _348.xy;
    float _413 = _48(_411, _348.zw, _349);
    if (_413 <= (-0.550000011920928955078125f))
    {
        return 1.0f.xxxx;
    }
    if (_413 >= 0.550000011920928955078125f)
    {
        return 0.0f.xxxx;
    }
    return clamp(0.5f.xxxx - (float4(_48(_411 + float2(-0.375f, -0.125f), _348.zw, _349), _48(_411 + float2(0.125f, -0.375f), _348.zw, _349), _48(_411 + float2(0.375f, 0.125f), _348.zw, _349), _48(_411 + float2(-0.125f, 0.375f), _348.zw, _349)) * 4.0f), 0.0f.xxxx, 1.0f.xxxx);
}

float _439(float2 _437, float _438)
{
    float4 _452 = 1.0f.xxxx;
    uint _454 = 0u;
    int _457 = 0;
    uint2 _478 = uint2(4294967295u, 4294967295u);
    if (_438 < (-0.5f))
    {
        return 1.0f;
    }
    _454 = uint(clamp(_438 + 0.5f, 0.0f, 4294967040.0f));
    for (;;)
    {
        if (all(bool2(uint2(0u, 0u).x == _478.x, uint2(0u, 0u).y == _478.y)))
        {
            break;
        }
        _478 -= uint2(uint(_478.y == 0u), 1u);
        if (!(_457 < 32))
        {
            break;
        }
        int _497 = int(_454 >> 6u);
        int _501 = int((_454 & 63u) << 2u);
        int2 _502 = int2(_501, _497);
        int _504;
        spvTextureSize(_14, 0u, _504);
        float4 _513;
        if (uint(0) < uint(int(_504)))
        {
            uint _508_dummy_parameter;
            int2 _508 = int2(spvTextureSize(_14, uint(0), _508_dummy_parameter));
            if (all(bool2(uint(_502.x) < uint(_508.x), uint(_502.y) < uint(_508.y))))
            {
                _513 = _14.Load(int3(_502, 0));
            }
            else
            {
                _513 = 0.0f.xxxx;
            }
        }
        else
        {
            _513 = 0.0f.xxxx;
        }
        int2 _515 = int2(_501 + 1, _497);
        int _516;
        spvTextureSize(_14, 0u, _516);
        float4 _525;
        if (uint(0) < uint(int(_516)))
        {
            uint _520_dummy_parameter;
            int2 _520 = int2(spvTextureSize(_14, uint(0), _520_dummy_parameter));
            if (all(bool2(uint(_515.x) < uint(_520.x), uint(_515.y) < uint(_520.y))))
            {
                _525 = _14.Load(int3(_515, 0));
            }
            else
            {
                _525 = 0.0f.xxxx;
            }
        }
        else
        {
            _525 = 0.0f.xxxx;
        }
        int2 _527 = int2(_501 + 2, _497);
        int _528;
        spvTextureSize(_14, 0u, _528);
        float4 _537;
        if (uint(0) < uint(int(_528)))
        {
            uint _532_dummy_parameter;
            int2 _532 = int2(spvTextureSize(_14, uint(0), _532_dummy_parameter));
            if (all(bool2(uint(_527.x) < uint(_532.x), uint(_527.y) < uint(_532.y))))
            {
                _537 = _14.Load(int3(_527, 0));
            }
            else
            {
                _537 = 0.0f.xxxx;
            }
        }
        else
        {
            _537 = 0.0f.xxxx;
        }
        int2 _539 = int2(_501 + 3, _497);
        int _540;
        spvTextureSize(_14, 0u, _540);
        float4 _549;
        if (uint(0) < uint(int(_540)))
        {
            uint _544_dummy_parameter;
            int2 _544 = int2(spvTextureSize(_14, uint(0), _544_dummy_parameter));
            if (all(bool2(uint(_539.x) < uint(_544.x), uint(_539.y) < uint(_544.y))))
            {
                _549 = _14.Load(int3(_539, 0));
            }
            else
            {
                _549 = 0.0f.xxxx;
            }
        }
        else
        {
            _549 = 0.0f.xxxx;
        }
        _452 = min(_452, _351(_437, _513, _525, _537));
        if (all(bool4(_452.x <= 0.0f.xxxx.x, _452.y <= 0.0f.xxxx.y, _452.z <= 0.0f.xxxx.z, _452.w <= 0.0f.xxxx.w)))
        {
            return 0.0f;
        }
        if (_549.x < (-0.5f))
        {
            break;
        }
        _454 = uint(clamp(_549.x + 0.5f, 0.0f, 4294967040.0f));
        _457++;
        continue;
    }
    return dot(_452, 0.25f.xxxx);
}

void frag_main()
{
    float _599 = 1.0f;
    float _602 = 0.0f;
    float _597 = 0.0f;
    float _600 = 0.0f;
    _11 _571 = { gl_FragCoord, _575, _578, _580, _582, _584, _586, _588 };
    if (_571._m6.x >= 2.0f)
    {
        float2 _617 = abs(_571._m0.xy - _571._m6.zw);
        float _620 = max(_617.x, _617.y);
        float _623 = min(_617.x, _617.y);
        _600 = -_571._m2.x;
        if (_620 > 0.0f)
        {
            _600 = (_620 - _571._m2.x) + ((_623 * _623) / (sqrt((_620 * _620) + (_623 * _623)) + _620));
        }
        _597 = clamp(0.5f - _600, 0.0f, 1.0f);
        if (_571._m6.x >= 3.0f)
        {
            if ((_571._m2.x - _571._m7.x) > 0.0f)
            {
                _602 = clamp(0.5f - (_600 + _571._m7.x), 0.0f, 1.0f);
            }
            _599 = min(_597, _602) / max(_597, 9.9999999392252902907785028219223e-09f);
        }
    }
    else
    {
        float2 _664 = _571._m2 * 2.0f;
        _597 = clamp(0.5f - _48(_571._m1 + _571._m2, _664, _571._m5), 0.0f, 1.0f);
        if (_571._m6.x > 0.0f)
        {
            _599 = min(_597, _341(_571._m1, float4(-_571._m2, _664), _571._m5, _571._m7)) / max(_597, 9.9999999392252902907785028219223e-09f);
        }
    }
    float _705 = lerp(_571._m4.w, _571._m3.w, _599);
    float _712 = _597 * _439(_571._m0.xy, _571._m6.y);
    if ((_705 * _712) <= 0.0f)
    {
        _590 = 0.0f.xxxx;
        return;
    }
    _590 = float4(lerp(_571._m4.xyz * _571._m4.w, _571._m3.xyz * _571._m3.w, _599.xxx) / _705.xxx, _705 * _712);
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_FragCoord = stage_input.gl_FragCoord;
    gl_FragCoord.w = 1.0 / gl_FragCoord.w;
    _575 = stage_input._575;
    _578 = stage_input._578;
    _580 = stage_input._580;
    _582 = stage_input._582;
    _584 = stage_input._584;
    _586 = stage_input._586;
    _588 = stage_input._588;
    frag_main();
    SPIRV_Cross_Output stage_output;
    stage_output._590 = _590;
    return stage_output;
}
