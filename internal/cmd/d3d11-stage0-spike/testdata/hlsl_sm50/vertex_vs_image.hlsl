struct _6
{
    float2 _m0;
    float2 _m1;
};

struct _12
{
    float4 _m0;
    float4 _m1;
    float4 _m2;
    float4 _m3;
    float4 _m4;
    float4 _m5;
    float4 _m6;
};

static const float2 _28[6] = { 0.0f.xx, float2(1.0f, 0.0f), float2(0.0f, 1.0f), float2(0.0f, 1.0f), float2(1.0f, 0.0f), 1.0f.xx };
static const _12 _108 = { 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx, 0.0f.xxxx };

cbuffer _16_15 : register(b0)
{
    _6 _15_m0 : packoffset(c0);
};


static float4 gl_Position;
static int gl_VertexIndex;
static float4 _66;
static float4 _69;
static float4 _71;
static float4 _73;
static float4 _75;
static float4 _77;
static float4 _81;
static float4 _82;
static float4 _83;
static float4 _84;
static float4 _85;
static float4 _86;

struct SPIRV_Cross_Input
{
    float4 _66 : TEXCOORD0;
    float4 _69 : TEXCOORD1;
    float4 _71 : TEXCOORD2;
    float4 _73 : TEXCOORD3;
    float4 _75 : TEXCOORD4;
    float4 _77 : TEXCOORD5;
    uint gl_VertexIndex : SV_VertexID;
};

struct SPIRV_Cross_Output
{
    nointerpolation float4 _81 : TEXCOORD0;
    nointerpolation float4 _82 : TEXCOORD1;
    nointerpolation float4 _83 : TEXCOORD2;
    nointerpolation float4 _84 : TEXCOORD3;
    nointerpolation float4 _85 : TEXCOORD4;
    nointerpolation float4 _86 : TEXCOORD5;
    float4 gl_Position : SV_Position;
};

float2 _20(uint _19)
{
    return _28[min(_19, 5u)];
}

float4 _39(float2 _38)
{
    return float4(((_38.x / _15_m0._m0.x) * 2.0f) - 1.0f, 1.0f - ((_38.y / _15_m0._m0.y) * 2.0f), 0.0f, 1.0f);
}

void vert_main()
{
    _12 _106 = _108;
    bool _109 = false;
    bool _112 = false;
    _106._m3 = float4(_71.xyz, 1.0f);
    if (!((uint(clamp(_71.z, 0.0f, 4294967040.0f)) & 32u) != 0u))
    {
        _106._m0 = _39((_66.xy - 1.0f.xx) + (_20(uint(gl_VertexIndex)) * (_66.zw + 2.0f.xx)));
        _106._m6 = float4(1.0f, 0.0f, 0.0f, 1.0f);
    }
    else
    {
        float _147 = (_77.x * _77.w) - (_77.y * _77.z);
        if (abs(_147) < 1.1920928955078125e-07f)
        {
            _106._m0 = float4(2.0f, 2.0f, 0.0f, 1.0f);
            _106._m6 = float4(1.0f, 0.0f, 0.0f, 1.0f);
            _106._m3 = float4(_71.xyz, 0.0f);
        }
        else
        {
            float4 _166 = float4(_77.w, -_77.y, -_77.z, _77.x) / _147.xxxx;
            float _168 = length(_166.xy);
            float _170 = length(_166.zw);
            uint _174 = uint(clamp(_71.z, 0.0f, 4294967040.0f)) & 15u;
            float _181 = ((_174 & 1u) != 0u) ? _69.x : min(_69.x, -_168);
            float _189 = ((_174 & 2u) != 0u) ? _69.z : max(_69.z, _66.z + _168);
            float _196 = ((_174 & 4u) != 0u) ? _69.y : min(_69.y, -_170);
            float _204 = ((_174 & 8u) != 0u) ? _69.w : max(_69.w, _66.w + _170);
            float2 _207 = float2(_77.xz);
            float2 _210 = float2(_77.yw);
            float2 _215 = (_66.xy + (_207 * _181)) + (_210 * _196);
            float2 _220 = (_66.xy + (_207 * _189)) + (_210 * _196);
            float2 _225 = (_66.xy + (_207 * _181)) + (_210 * _204);
            float2 _230 = (_66.xy + (_207 * _189)) + (_210 * _204);
            float4 _238 = float4(_166.w, -_166.y, -_166.z, _166.x) * _147;
            float2 _245 = _66.xy + (float2(_238.xz) * _66.z);
            float2 _251 = _66.xy + (float2(_238.yw) * _66.w);
            float2 _253 = _245 + (_251 - _66.xy);
            float2 _284 = max(2.0f.xx, float2((2.3841886331865680404007434844971e-07f * ((abs(_66.x) + (abs(_238.x) * _66.z)) + (abs(_238.y) * _66.w))) + 1.0000000031710768509710513471353e-30f, (2.3841886331865680404007434844971e-07f * ((abs(_66.y) + (abs(_238.z) * _66.z)) + (abs(_238.w) * _66.w))) + 1.0000000031710768509710513471353e-30f) * 1.00000095367431640625f);
            float2 _288 = min(min(_66.xy, _245), min(_251, _253)) - _284;
            float2 _292 = max(max(_66.xy, _245), max(_251, _253)) + _284;
            float2 _293 = max(_288, 0.0f.xx);
            float2 _296 = min(_292, _15_m0._m0);
            bool _299 = all(bool2(_293.x <= _296.x, _293.y <= _296.y));
            float _309 = _299 ? max(abs(_293.x - _66.x), abs(_296.x - _66.x)) : 0.0f;
            float _319 = _299 ? max(abs(_293.y - _66.y), abs(_296.y - _66.y)) : 0.0f;
            float _320 = max(_309, _319);
            float _322 = abs(_77.x);
            float _324 = abs(_77.y);
            float _326 = abs(_77.z);
            float _328 = abs(_77.w);
            float _330 = abs(_166.x);
            float _332 = abs(_166.y);
            float _334 = abs(_166.z);
            float _336 = abs(_166.w);
            float _341 = (2.3841886331865680404007434844971e-07f * ((_330 * _309) + (_332 * _319))) + 1.0000000031710768509710513471353e-30f;
            float _346 = (2.3841886331865680404007434844971e-07f * ((_334 * _309) + (_336 * _319))) + 1.0000000031710768509710513471353e-30f;
            float _409 = max(abs(_181), abs(_189));
            float _412 = max(abs(_196), abs(_204));
            float _435 = ((((_322 * _341) + (_324 * _346)) + (((((abs(((_77.x * _166.x) + (_77.y * _166.z)) - 1.0f) + (2.3841886331865680404007434844971e-07f * (((_322 * _330) + (_324 * _334)) + 1.0f))) + abs((_77.x * _166.y) + (_77.y * _166.w))) + (2.3841886331865680404007434844971e-07f * ((_322 * _332) + (_324 * _336)))) + 1.0000000031710768509710513471353e-30f) * _320)) + ((2.3841886331865680404007434844971e-07f * ((abs(_66.x) + (_322 * _409)) + (_324 * _412))) + 1.0000000031710768509710513471353e-30f)) * 1.00000095367431640625f;
            float _442 = ((((_326 * _341) + (_328 * _346)) + (((((abs((_77.z * _166.x) + (_77.w * _166.z)) + (2.3841886331865680404007434844971e-07f * ((_326 * _330) + (_328 * _334)))) + abs(((_77.z * _166.y) + (_77.w * _166.w)) - 1.0f)) + (2.3841886331865680404007434844971e-07f * (((_326 * _332) + (_328 * _336)) + 1.0f))) + 1.0000000031710768509710513471353e-30f) * _320)) + ((2.3841886331865680404007434844971e-07f * ((abs(_66.y) + (_326 * _409)) + (_328 * _412))) + 1.0000000031710768509710513471353e-30f)) * 1.00000095367431640625f;
            float2 _443 = _292 - _288;
            if (_435 >= 0.0f)
            {
                _109 = _435 < 1000000015047466219876688855040.0f;
            }
            else
            {
                _109 = false;
            }
            if (_442 >= 0.0f)
            {
                _112 = _442 < 1000000015047466219876688855040.0f;
            }
            else
            {
                _112 = false;
            }
            float2 _461 = max(1.0f.xx, float2(_109 ? _435 : _443.x, _112 ? _442 : _443.y));
            float2 _466 = max(min(min(_215, _220), min(_225, _230)) - _461, _288);
            _106._m0 = _39(_466 + (_20(uint(gl_VertexIndex)) * (min(max(max(_215, _220), max(_225, _230)) + _461, _292) - _466)));
            _106._m6 = _166;
            _106._m3 = float4(_71.xyz, _147);
        }
    }
    _106._m1 = _66;
    _106._m2 = _69;
    _106._m4 = _73;
    _106._m5 = _75;
    gl_Position = _106._m0;
    _81 = _106._m1;
    _82 = _106._m2;
    _83 = _106._m3;
    _84 = _106._m4;
    _85 = _106._m5;
    _86 = _106._m6;
}

SPIRV_Cross_Output main(SPIRV_Cross_Input stage_input)
{
    gl_VertexIndex = int(stage_input.gl_VertexIndex);
    _66 = stage_input._66;
    _69 = stage_input._69;
    _71 = stage_input._71;
    _73 = stage_input._73;
    _75 = stage_input._75;
    _77 = stage_input._77;
    vert_main();
    SPIRV_Cross_Output stage_output;
    stage_output.gl_Position = gl_Position;
    stage_output._81 = _81;
    stage_output._82 = _82;
    stage_output._83 = _83;
    stage_output._84 = _84;
    stage_output._85 = _85;
    stage_output._86 = _86;
    return stage_output;
}
