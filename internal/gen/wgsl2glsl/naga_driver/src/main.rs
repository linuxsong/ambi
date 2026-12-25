use std::collections::{BTreeMap, BTreeSet};
use std::env;
use std::fmt::Write as _;
use std::fs;
use std::io::{self, Read};
use std::process;

use naga::back::glsl;
use naga::compact::{compact, KeepUnused};
use naga::proc::{BoundsCheckPolicies, BoundsCheckPolicy, Layouter, ResolveContext, TypeResolution};
use naga::valid::{Capabilities, ValidationFlags, Validator};
use naga::{
    Arena, BinaryOperator, Binding, Block, Expression, Function, GlobalVariable, Handle,
    ImageClass, ImageDimension, ImageQuery, Literal, MathFunction, Module, Range, SampleLevel,
    Scalar, ScalarKind, ShaderStage, Span, Statement, Type, TypeInner, VectorSize,
};

struct PipelineReq {
    key: String,
    vs_entry: String,
    fs_entry: String,
}

struct UniformFieldOut {
    name: String,
    offset: u32,
    size: u32,
}

struct UniformBlockOut {
    group: u32,
    binding: u32,
    block_name: String,
    binding_point: usize,
    min_byte_size: u32,
    in_vertex: bool,
    in_fragment: bool,
    fields: Vec<UniformFieldOut>,
}

struct SamplerOut {
    group: u32,
    binding: u32,
    sampler_group: i64,
    sampler_binding: i64,
    uniform_name: String,
    needs_sampler: bool,
    in_vertex: bool,
    in_fragment: bool,
}

struct VertexAttribOut {
    location: u32,
    name: String,
    wgsl_name: String,
    components: u32,
    scalar_type: String,
}

struct FragmentOutputOut {
    location: u32,
    name: String,
}

struct ProgramOut {
    key: String,
    vertex_entry: String,
    fragment_entry: String,
    vertex_glsl: String,
    fragment_glsl: String,
    uniform_blocks: Vec<UniformBlockOut>,
    samplers: Vec<SamplerOut>,
    vertex_attribs: Vec<VertexAttribOut>,
    fragment_outputs: Vec<FragmentOutputOut>,
}

struct StageOutput {
    module: Module,
    glsl: String,
    info: glsl::ReflectionInfo,
}

#[derive(Clone, Copy, Debug)]
struct ClampTarget {
    image: Handle<Expression>,
    coordinate: Handle<Expression>,
    level: Handle<Expression>,
    coord_kind: ScalarKind,
}

fn main() {
    if let Err(err) = run() {
        eprintln!("naga_driver: {err}");
        process::exit(1);
    }
}

fn run() -> Result<(), String> {
    let args: Vec<String> = env::args().skip(1).collect();
    if args.len() < 2 {
        return Err("usage: naga_driver <wgsl-path|-> <key=vs:fs>...".to_string());
    }
    let wgsl = if args[0] == "-" {
        let mut buf = String::new();
        io::stdin()
            .read_to_string(&mut buf)
            .map_err(|e| format!("read stdin: {e}"))?;
        buf
    } else {
        fs::read_to_string(&args[0]).map_err(|e| format!("read {}: {e}", args[0]))?
    };

    let mut reqs = Vec::with_capacity(args.len() - 1);
    for arg in &args[1..] {
        reqs.push(parse_req(arg)?);
    }

    let programs = transpile_all(&wgsl, &reqs)?;
    print!("{}", encode_programs_json(&programs));
    Ok(())
}

fn parse_req(raw: &str) -> Result<PipelineReq, String> {
    let (key, pair) = raw
        .split_once('=')
        .ok_or_else(|| format!("invalid pipeline arg {raw:?}: expected key=vs:fs"))?;
    let (vs, fs) = pair
        .split_once(':')
        .ok_or_else(|| format!("invalid pipeline arg {raw:?}: expected key=vs:fs"))?;
    if key.is_empty() || vs.is_empty() || fs.is_empty() {
        return Err(format!("invalid pipeline arg {raw:?}: empty component"));
    }
    Ok(PipelineReq {
        key: key.to_string(),
        vs_entry: vs.to_string(),
        fs_entry: fs.to_string(),
    })
}

fn validate_module(module: &Module) -> Result<naga::valid::ModuleInfo, String> {
    Validator::new(ValidationFlags::all(), Capabilities::empty())
        .validate(module)
        .map_err(|e| format!("validation failed: {e}"))
}

fn transpile_all(wgsl: &str, reqs: &[PipelineReq]) -> Result<Vec<ProgramOut>, String> {
    let base = naga::front::wgsl::parse_str(wgsl).map_err(|e| format!("parse WGSL: {e}"))?;
    validate_module(&base)?;

    let mut out = Vec::with_capacity(reqs.len());
    for req in reqs {
        out.push(transpile_pipeline(&base, req)?);
    }
    out.sort_by(|a, b| a.key.cmp(&b.key));
    Ok(out)
}

fn transpile_pipeline(base: &Module, req: &PipelineReq) -> Result<ProgramOut, String> {
    let vs = compile_stage(base, ShaderStage::Vertex, &req.vs_entry)?;
    let fs = compile_stage(base, ShaderStage::Fragment, &req.fs_entry)?;

    let vs_ep = &vs.module.entry_points[0];
    let fs_ep = &fs.module.entry_points[0];

    let uniform_blocks = collect_uniform_blocks(&vs, &fs)?;
    let samplers = collect_samplers(&vs, &fs)?;
    let vertex_attribs = collect_vertex_attribs(&vs, &vs_ep.function)?;
    let fragment_outputs = collect_fragment_outputs(&fs, &fs_ep.function)?;

    Ok(ProgramOut {
        key: req.key.clone(),
        vertex_entry: req.vs_entry.clone(),
        fragment_entry: req.fs_entry.clone(),
        vertex_glsl: vs.glsl,
        fragment_glsl: fs.glsl,
        uniform_blocks,
        samplers,
        vertex_attribs,
        fragment_outputs,
    })
}

fn compile_stage(base: &Module, stage: ShaderStage, entry: &str) -> Result<StageOutput, String> {
    let mut stage_mod = base.clone();
    stage_mod
        .entry_points
        .retain(|ep| ep.stage == stage && ep.name == entry);
    if stage_mod.entry_points.len() != 1 {
        return Err(format!("entry point {entry:?} ({stage:?}) not found"));
    }
    compact(&mut stage_mod, KeepUnused::No);
    // Validate first so expression types and IR invariants are confirmed before rewriting.
    validate_module(&stage_mod)?;
    clamp_module_image_loads(&mut stage_mod)?;
    let info = validate_module(&stage_mod)?;

    let options = glsl::Options {
        version: glsl::Version::Embedded {
            version: 300,
            is_webgl: true,
        },
        writer_flags: glsl::WriterFlags::empty(),
        binding_map: BTreeMap::new(),
        zero_initialize_workgroup_memory: false,
    };
    let pipeline_options = glsl::PipelineOptions {
        shader_stage: stage,
        entry_point: entry.to_string(),
        multiview: None,
    };
    let policies = BoundsCheckPolicies {
        index: BoundsCheckPolicy::Restrict,
        buffer: BoundsCheckPolicy::Restrict,
        image_load: BoundsCheckPolicy::Unchecked,
        binding_array: BoundsCheckPolicy::Unchecked,
    };

    let mut glsl_out = String::new();
    let mut writer = glsl::Writer::new(
        &mut glsl_out,
        &stage_mod,
        &info,
        &options,
        &pipeline_options,
        policies,
    )
    .map_err(|e| format!("init GLSL writer for {entry}: {e}"))?;
    let refl = writer
        .write()
        .map_err(|e| format!("write GLSL for {entry}: {e}"))?;

    Ok(StageOutput {
        module: stage_mod,
        glsl: glsl_out,
        info: refl,
    })
}

// --- ImageLoad coordinate clamping (supports GlobalVariable + FunctionArgument, i32 + u32) ---

fn clamp_module_image_loads(module: &mut Module) -> Result<(), String> {
    let mut func_targets: Vec<(Handle<Function>, BTreeMap<Handle<Expression>, ClampTarget>)> =
        Vec::new();
    let mut needs_i32 = false;
    let mut needs_u32 = false;

    for (fh, fun) in module.functions.iter() {
        let targets = collect_clamp_targets(module, fun)?;
        for t in targets.values() {
            match t.coord_kind {
                ScalarKind::Sint => needs_i32 = true,
                ScalarKind::Uint => needs_u32 = true,
                _ => {}
            }
        }
        if !targets.is_empty() {
            func_targets.push((fh, targets));
        }
    }

    let mut ep_targets: Vec<(usize, BTreeMap<Handle<Expression>, ClampTarget>)> = Vec::new();
    for (idx, ep) in module.entry_points.iter().enumerate() {
        let targets = collect_clamp_targets(module, &ep.function)?;
        for t in targets.values() {
            match t.coord_kind {
                ScalarKind::Sint => needs_i32 = true,
                ScalarKind::Uint => needs_u32 = true,
                _ => {}
            }
        }
        if !targets.is_empty() {
            ep_targets.push((idx, targets));
        }
    }

    if !needs_i32 && !needs_u32 {
        return Ok(());
    }

    let vec2_i32_ty = if needs_i32 {
        Some(module.types.insert(
            Type {
                name: None,
                inner: TypeInner::Vector {
                    size: VectorSize::Bi,
                    scalar: Scalar::I32,
                },
            },
            Span::UNDEFINED,
        ))
    } else {
        None
    };
    let vec2_u32_ty = if needs_u32 {
        Some(module.types.insert(
            Type {
                name: None,
                inner: TypeInner::Vector {
                    size: VectorSize::Bi,
                    scalar: Scalar::U32,
                },
            },
            Span::UNDEFINED,
        ))
    } else {
        None
    };

    for (fh, targets) in func_targets {
        let mut fun = module.functions[fh].clone();
        rewrite_function_image_loads(&mut fun, &targets, vec2_i32_ty, vec2_u32_ty)?;
        module.functions[fh] = fun;
    }
    for (idx, targets) in ep_targets {
        rewrite_function_image_loads(
            &mut module.entry_points[idx].function,
            &targets,
            vec2_i32_ty,
            vec2_u32_ty,
        )?;
    }
    Ok(())
}

fn collect_clamp_targets(
    module: &Module,
    fun: &Function,
) -> Result<BTreeMap<Handle<Expression>, ClampTarget>, String> {
    let has_any = fun
        .expressions
        .iter()
        .any(|(_, e)| matches!(e, Expression::ImageLoad { .. }));
    if !has_any {
        return Ok(BTreeMap::new());
    }

    let ctx = ResolveContext::with_locals(module, &fun.local_variables, &fun.arguments);
    let mut resolved: Vec<TypeResolution> = Vec::with_capacity(fun.expressions.len());
    let mut targets = BTreeMap::new();

    for (h, expr) in fun.expressions.iter() {
        let ty = ctx
            .resolve(expr, |prev| Ok(&resolved[prev.index()]))
            .map_err(|e| format!("resolve expression type: {e}"))?;
        if let Expression::ImageLoad {
            image,
            coordinate,
            array_index,
            sample,
            level,
        } = *expr
        {
            if !is_2d_sampled_image_type(resolved[image.index()].inner_with(&module.types)) {
                return Err("unsupported ImageLoad target: only non-arrayed single-sampled 2D sampled textures are supported".to_string());
            }
            if array_index.is_some() || sample.is_some() {
                return Err("unsupported ImageLoad shape: array_index and sample are not supported".to_string());
            }
            let Some(lvl) = level else {
                return Err("unsupported ImageLoad shape: explicit mip level is required".to_string());
            };
            let coord_inner = resolved[coordinate.index()].inner_with(&module.types);
            let coord_kind = match *coord_inner {
                TypeInner::Vector {
                    size: VectorSize::Bi,
                    scalar,
                } if (scalar.kind == ScalarKind::Sint || scalar.kind == ScalarKind::Uint)
                    && scalar.width == 4 =>
                {
                    scalar.kind
                }
                ref other => {
                    return Err(format!("unsupported ImageLoad coordinate type: {other:?}"));
                }
            };
            targets.insert(
                h,
                ClampTarget {
                    image,
                    coordinate,
                    level: lvl,
                    coord_kind,
                },
            );
        }
        resolved.push(ty);
    }
    Ok(targets)
}

fn is_2d_sampled_image_type(inner: &TypeInner) -> bool {
    matches!(
        *inner,
        TypeInner::Image {
            dim: ImageDimension::D2,
            arrayed: false,
            class: ImageClass::Sampled { multi: false, .. },
        }
    )
}

fn rewrite_function_image_loads(
    fun: &mut Function,
    targets: &BTreeMap<Handle<Expression>, ClampTarget>,
    vec2_i32_ty: Option<Handle<Type>>,
    vec2_u32_ty: Option<Handle<Type>>,
) -> Result<(), String> {
    let old_exprs = std::mem::take(&mut fun.expressions);
    let mut new_exprs: Arena<Expression> = Arena::new();

    // Place literals ahead of all original expressions so Statement::Emit ranges stay contiguous.
    let zero_i = vec2_i32_ty
        .map(|_| new_exprs.append(Expression::Literal(Literal::I32(0)), Span::UNDEFINED));
    let one_i = vec2_i32_ty
        .map(|_| new_exprs.append(Expression::Literal(Literal::I32(1)), Span::UNDEFINED));
    let one_u = vec2_u32_ty
        .map(|_| new_exprs.append(Expression::Literal(Literal::U32(1)), Span::UNDEFINED));

    let mut map: BTreeMap<Handle<Expression>, Handle<Expression>> = BTreeMap::new();
    let mut emit_first: BTreeMap<Handle<Expression>, Handle<Expression>> = BTreeMap::new();

    for (old_h, old_expr) in old_exprs.iter() {
        let span = old_exprs.get_span(old_h);
        if let Some(t) = targets.get(&old_h) {
            let image = map[&t.image];
            let coordinate = map[&t.coordinate];
            let level = map[&t.level];
            let (first_new, clamped) = match t.coord_kind {
                ScalarKind::Sint => append_sint_clamp(
                    &mut new_exprs,
                    vec2_i32_ty.expect("vec2<i32> type allocated"),
                    zero_i.expect("i32(0) allocated"),
                    one_i.expect("i32(1) allocated"),
                    image,
                    coordinate,
                    level,
                    span,
                ),
                ScalarKind::Uint => append_uint_clamp(
                    &mut new_exprs,
                    vec2_u32_ty.expect("vec2<u32> type allocated"),
                    one_u.expect("u32(1) allocated"),
                    image,
                    coordinate,
                    level,
                    span,
                ),
                _ => unreachable!("validated in collect_clamp_targets"),
            };
            let new_load = new_exprs.append(
                Expression::ImageLoad {
                    image,
                    coordinate: clamped,
                    array_index: None,
                    sample: None,
                    level: Some(level),
                },
                span,
            );
            emit_first.insert(old_h, first_new);
            map.insert(old_h, new_load);
        } else {
            let mapped = remap_expr(old_expr, &map)?;
            let new_h = new_exprs.append(mapped, span);
            emit_first.insert(old_h, new_h);
            map.insert(old_h, new_h);
        }
    }

    fun.expressions = new_exprs;
    let old_named = std::mem::take(&mut fun.named_expressions);
    fun.named_expressions = old_named
        .into_iter()
        .filter_map(|(h, name)| map.get(&h).map(|&nh| (nh, name)))
        .collect();
    for (_, lv) in fun.local_variables.iter_mut() {
        if let Some(init) = lv.init.as_mut() {
            *init = map[init];
        }
    }
    remap_block(&mut fun.body, &map, &emit_first)
}

#[allow(clippy::too_many_arguments)]
fn append_sint_clamp(
    exprs: &mut Arena<Expression>,
    vec2_i32_ty: Handle<Type>,
    zero_s: Handle<Expression>,
    one_s: Handle<Expression>,
    image: Handle<Expression>,
    coordinate: Handle<Expression>,
    level: Handle<Expression>,
    span: Span,
) -> (Handle<Expression>, Handle<Expression>) {
    let zero_v = exprs.append(
        Expression::Compose {
            ty: vec2_i32_ty,
            components: vec![zero_s, zero_s],
        },
        span,
    );
    let one_v = exprs.append(
        Expression::Compose {
            ty: vec2_i32_ty,
            components: vec![one_s, one_s],
        },
        span,
    );
    let size_u = exprs.append(
        Expression::ImageQuery {
            image,
            query: ImageQuery::Size { level: Some(level) },
        },
        span,
    );
    let size_i = exprs.append(
        Expression::As {
            expr: size_u,
            kind: ScalarKind::Sint,
            convert: Some(4),
        },
        span,
    );
    let max_v = exprs.append(
        Expression::Binary {
            op: BinaryOperator::Subtract,
            left: size_i,
            right: one_v,
        },
        span,
    );
    let clamped = exprs.append(
        Expression::Math {
            fun: MathFunction::Clamp,
            arg: coordinate,
            arg1: Some(zero_v),
            arg2: Some(max_v),
            arg3: None,
        },
        span,
    );
    (zero_v, clamped)
}

fn append_uint_clamp(
    exprs: &mut Arena<Expression>,
    vec2_u32_ty: Handle<Type>,
    one_u: Handle<Expression>,
    image: Handle<Expression>,
    coordinate: Handle<Expression>,
    level: Handle<Expression>,
    span: Span,
) -> (Handle<Expression>, Handle<Expression>) {
    let one_v = exprs.append(
        Expression::Compose {
            ty: vec2_u32_ty,
            components: vec![one_u, one_u],
        },
        span,
    );
    let size_u = exprs.append(
        Expression::ImageQuery {
            image,
            query: ImageQuery::Size { level: Some(level) },
        },
        span,
    );
    let max_v = exprs.append(
        Expression::Binary {
            op: BinaryOperator::Subtract,
            left: size_u,
            right: one_v,
        },
        span,
    );
    let clamped = exprs.append(
        Expression::Math {
            fun: MathFunction::Min,
            arg: coordinate,
            arg1: Some(max_v),
            arg2: None,
            arg3: None,
        },
        span,
    );
    (one_v, clamped)
}

fn remap_expr(
    expr: &Expression,
    map: &BTreeMap<Handle<Expression>, Handle<Expression>>,
) -> Result<Expression, String> {
    let m = |h: Handle<Expression>| map[&h];
    let mapped = match expr.clone() {
        Expression::Compose { ty, components } => Expression::Compose {
            ty,
            components: components.into_iter().map(m).collect(),
        },
        Expression::Access { base, index } => Expression::Access {
            base: m(base),
            index: m(index),
        },
        Expression::AccessIndex { base, index } => Expression::AccessIndex {
            base: m(base),
            index,
        },
        Expression::Splat { size, value } => Expression::Splat {
            size,
            value: m(value),
        },
        Expression::Swizzle {
            size,
            vector,
            pattern,
        } => Expression::Swizzle {
            size,
            vector: m(vector),
            pattern,
        },
        Expression::Load { pointer } => Expression::Load {
            pointer: m(pointer),
        },
        Expression::ImageSample {
            image,
            sampler,
            gather,
            coordinate,
            array_index,
            offset,
            level,
            depth_ref,
            clamp_to_edge,
        } => Expression::ImageSample {
            image: m(image),
            sampler: m(sampler),
            gather,
            coordinate: m(coordinate),
            array_index: array_index.map(m),
            offset: offset.map(m),
            level: match level {
                SampleLevel::Exact(e) => SampleLevel::Exact(m(e)),
                SampleLevel::Bias(e) => SampleLevel::Bias(m(e)),
                SampleLevel::Gradient { x, y } => SampleLevel::Gradient { x: m(x), y: m(y) },
                other => other,
            },
            depth_ref: depth_ref.map(m),
            clamp_to_edge,
        },
        Expression::ImageLoad {
            image,
            coordinate,
            array_index,
            sample,
            level,
        } => Expression::ImageLoad {
            image: m(image),
            coordinate: m(coordinate),
            array_index: array_index.map(m),
            sample: sample.map(m),
            level: level.map(m),
        },
        Expression::ImageQuery { image, query } => Expression::ImageQuery {
            image: m(image),
            query: match query {
                ImageQuery::Size { level } => ImageQuery::Size {
                    level: level.map(m),
                },
                other => other,
            },
        },
        Expression::Unary { op, expr } => Expression::Unary { op, expr: m(expr) },
        Expression::Binary { op, left, right } => Expression::Binary {
            op,
            left: m(left),
            right: m(right),
        },
        Expression::Select {
            condition,
            accept,
            reject,
        } => Expression::Select {
            condition: m(condition),
            accept: m(accept),
            reject: m(reject),
        },
        Expression::Derivative { axis, ctrl, expr } => Expression::Derivative {
            axis,
            ctrl,
            expr: m(expr),
        },
        Expression::Relational { fun, argument } => Expression::Relational {
            fun,
            argument: m(argument),
        },
        Expression::Math {
            fun,
            arg,
            arg1,
            arg2,
            arg3,
        } => Expression::Math {
            fun,
            arg: m(arg),
            arg1: arg1.map(m),
            arg2: arg2.map(m),
            arg3: arg3.map(m),
        },
        Expression::As {
            expr,
            kind,
            convert,
        } => Expression::As {
            expr: m(expr),
            kind,
            convert,
        },
        Expression::ArrayLength(e) => Expression::ArrayLength(m(e)),
        // Explicit allowlist of expression variants holding no Expression handles.
        other @ (Expression::Literal(_)
        | Expression::Constant(_)
        | Expression::Override(_)
        | Expression::ZeroValue(_)
        | Expression::FunctionArgument(_)
        | Expression::GlobalVariable(_)
        | Expression::LocalVariable(_)
        | Expression::CallResult(_)
        | Expression::SubgroupBallotResult
        | Expression::WorkGroupUniformLoadResult { .. }) => other,
        other => {
            return Err(format!(
                "unsupported expression variant during ImageLoad rewrite: {other:?}"
            ));
        }
    };
    Ok(mapped)
}

fn remap_block(
    block: &mut Block,
    map: &BTreeMap<Handle<Expression>, Handle<Expression>>,
    emit_first: &BTreeMap<Handle<Expression>, Handle<Expression>>,
) -> Result<(), String> {
    let m = |h: Handle<Expression>| map[&h];
    let old = std::mem::take(block);
    let mut out = Block::with_capacity(old.len());
    for (stmt, span) in old.span_into_iter() {
        let mapped = match stmt {
            Statement::Emit(range) => match range.first_and_last() {
                Some((first, last)) => {
                    Statement::Emit(Range::new_from_bounds(emit_first[&first], map[&last]))
                }
                None => continue,
            },
            Statement::Block(mut inner) => {
                remap_block(&mut inner, map, emit_first)?;
                Statement::Block(inner)
            }
            Statement::If {
                condition,
                mut accept,
                mut reject,
            } => {
                remap_block(&mut accept, map, emit_first)?;
                remap_block(&mut reject, map, emit_first)?;
                Statement::If {
                    condition: m(condition),
                    accept,
                    reject,
                }
            }
            Statement::Switch {
                selector,
                mut cases,
            } => {
                for case in &mut cases {
                    remap_block(&mut case.body, map, emit_first)?;
                }
                Statement::Switch {
                    selector: m(selector),
                    cases,
                }
            }
            Statement::Loop {
                mut body,
                mut continuing,
                break_if,
            } => {
                remap_block(&mut body, map, emit_first)?;
                remap_block(&mut continuing, map, emit_first)?;
                Statement::Loop {
                    body,
                    continuing,
                    break_if: break_if.map(m),
                }
            }
            Statement::Store { pointer, value } => Statement::Store {
                pointer: m(pointer),
                value: m(value),
            },
            Statement::ImageStore {
                image,
                coordinate,
                array_index,
                value,
            } => Statement::ImageStore {
                image: m(image),
                coordinate: m(coordinate),
                array_index: array_index.map(m),
                value: m(value),
            },
            Statement::Call {
                function,
                arguments,
                result,
            } => Statement::Call {
                function,
                arguments: arguments.into_iter().map(m).collect(),
                result: result.map(m),
            },
            Statement::Return { value } => Statement::Return {
                value: value.map(m),
            },
            other @ (Statement::Break
            | Statement::Continue
            | Statement::Kill
            | Statement::ControlBarrier(_)
            | Statement::MemoryBarrier(_)) => other,
            other => {
                return Err(format!(
                    "unsupported statement variant during ImageLoad rewrite: {other:?}"
                ));
            }
        };
        out.push(mapped, span);
    }
    *block = out;
    Ok(())
}

// --- Reflection extraction ---
// Note: naga 29.0.3 natively rejects @interpolate(flat, first) in back/glsl/conv.rs
// (FirstSamplingNotSupported), so no custom vertex_index taint analyzer is needed.

fn collect_uniform_blocks(
    vs: &StageOutput,
    fs: &StageOutput,
) -> Result<Vec<UniformBlockOut>, String> {
    // Collect all (group, binding) pairs first so bindingPoint assignment is strictly deterministic.
    let mut slots: BTreeSet<(u32, u32)> = BTreeSet::new();
    for stage in [vs, fs] {
        for &gv_h in stage.info.uniforms.keys() {
            let gv = &stage.module.global_variables[gv_h];
            let Some(ref rb) = gv.binding else {
                return Err(format!("uniform {:?} missing @group/@binding", gv.name));
            };
            slots.insert((rb.group, rb.binding));
        }
    }
    let bp_map: BTreeMap<(u32, u32), usize> = slots
        .into_iter()
        .enumerate()
        .map(|(idx, slot)| (slot, idx))
        .collect();

    let mut blocks: BTreeMap<(u32, u32, String), UniformBlockOut> = BTreeMap::new();
    for (is_vs, stage) in [(true, vs), (false, fs)] {
        let mut layouter = Layouter::default();
        layouter
            .update(stage.module.to_ctx())
            .map_err(|e| format!("compute layout: {e}"))?;
        let mut items: Vec<(u32, u32, Handle<GlobalVariable>, &String)> = Vec::new();
        for (&gv_h, block_name) in &stage.info.uniforms {
            let gv = &stage.module.global_variables[gv_h];
            let Some(ref rb) = gv.binding else {
                return Err(format!("uniform {:?} missing @group/@binding", gv.name));
            };
            items.push((rb.group, rb.binding, gv_h, block_name));
        }
        items.sort_by_key(|(g, b, _, name)| (*g, *b, (*name).clone()));

        for (group, binding, gv_h, block_name) in items {
            let gv = &stage.module.global_variables[gv_h];
            let ty_layout = layouter[gv.ty];
            let min_byte_size = round_up_16(ty_layout.size);
            let mut fields = Vec::new();
            if let TypeInner::Struct { ref members, .. } = stage.module.types[gv.ty].inner {
                for m in members {
                    let fname = m
                        .name
                        .clone()
                        .ok_or_else(|| format!("uniform block {block_name} has unnamed field"))?;
                    fields.push(UniformFieldOut {
                        name: fname,
                        offset: m.offset,
                        size: layouter[m.ty].size,
                    });
                }
            }
            let bp = bp_map[&(group, binding)];
            let key = (group, binding, block_name.clone());
            if let Some(existing) = blocks.get_mut(&key) {
                if existing.min_byte_size != min_byte_size {
                    return Err(format!(
                        "uniform block {block_name} @group({group}) @binding({binding}) size mismatch across stages: {} vs {min_byte_size}",
                        existing.min_byte_size
                    ));
                }
                existing.in_vertex |= is_vs;
                existing.in_fragment |= !is_vs;
            } else {
                blocks.insert(
                    key,
                    UniformBlockOut {
                        group,
                        binding,
                        block_name: block_name.clone(),
                        binding_point: bp,
                        min_byte_size,
                        in_vertex: is_vs,
                        in_fragment: !is_vs,
                        fields,
                    },
                );
            }
        }
    }
    Ok(blocks.into_values().collect())
}

fn round_up_16(n: u32) -> u32 {
    n.div_ceil(16) * 16
}

// A single texture sampled in both VS and FS (or with multiple samplers in the
// same stage) within one pipeline is not supported (fail-closed).
fn collect_samplers(vs: &StageOutput, fs: &StageOutput) -> Result<Vec<SamplerOut>, String> {
    let mut out_map: BTreeMap<(u32, u32), SamplerOut> = BTreeMap::new();
    for (is_vs, stage) in [(true, vs), (false, fs)] {
        let mut entries: Vec<(&String, &glsl::TextureMapping)> =
            stage.info.texture_mapping.iter().collect();
        entries.sort_by(|a, b| a.0.cmp(b.0));

        for (uniform_name, mapping) in entries {
            let tex_gv = &stage.module.global_variables[mapping.texture];
            let Some(ref trb) = tex_gv.binding else {
                return Err(format!("texture {:?} missing @group/@binding", tex_gv.name));
            };
            let (sg, sb, needs_sampler) = if let Some(sh) = mapping.sampler {
                let s_gv = &stage.module.global_variables[sh];
                let Some(ref srb) = s_gv.binding else {
                    return Err(format!("sampler {:?} missing @group/@binding", s_gv.name));
                };
                (srb.group as i64, srb.binding as i64, true)
            } else {
                (-1, -1, false)
            };
            let key = (trb.group, trb.binding);
            if let Some(prev) = out_map.get(&key) {
                if prev.in_vertex == is_vs && prev.in_fragment == !is_vs {
                    return Err(format!(
                        "texture @group({}) @binding({}) sampled with multiple samplers in the same stage is not supported",
                        trb.group, trb.binding
                    ));
                }
                return Err(format!(
                    "texture @group({}) @binding({}) sampled across both vertex and fragment stages is not supported",
                    trb.group, trb.binding
                ));
            }
            out_map.insert(
                key,
                SamplerOut {
                    group: trb.group,
                    binding: trb.binding,
                    sampler_group: sg,
                    sampler_binding: sb,
                    uniform_name: uniform_name.clone(),
                    needs_sampler,
                    in_vertex: is_vs,
                    in_fragment: !is_vs,
                },
            );
        }
    }
    Ok(out_map.into_values().collect())
}

fn collect_vertex_attribs(
    vs: &StageOutput,
    vs_fn: &Function,
) -> Result<Vec<VertexAttribOut>, String> {
    let mut out = Vec::new();
    for (arg_idx, arg) in vs_fn.arguments.iter().enumerate() {
        if let TypeInner::Struct { .. } = vs.module.types[arg.ty].inner {
            return Err(format!(
                "struct vertex input at argument {arg_idx} is not supported"
            ));
        }
        let Some(Binding::Location { location, .. }) = arg.binding else {
            continue;
        };
        let (components, scalar_type) = match vs.module.types[arg.ty].inner {
            TypeInner::Scalar(s) => (1, scalar_name(s)?),
            TypeInner::Vector { size, scalar } => (size as u32, scalar_name(scalar)?),
            ref other => {
                return Err(format!(
                    "unsupported vertex attribute type at @location({location}): {other:?}"
                ));
            }
        };
        let name = format!("_p2vs_location{location}");
        let expected_decl = format!("layout(location = {location}) in ");
        if !vs.glsl.contains(&expected_decl) || !vs.glsl.contains(&format!("{name};")) {
            return Err(format!(
                "vertex GLSL missing expected declaration for {name}"
            ));
        }
        out.push(VertexAttribOut {
            location,
            name,
            wgsl_name: arg.name.clone().unwrap_or_default(),
            components,
            scalar_type: scalar_type.to_string(),
        });
    }
    out.sort_by_key(|a| a.location);
    for (i, a) in out.iter().enumerate() {
        if a.location != i as u32 {
            return Err(format!(
                "vertex @location attributes must be contiguous 0..{}, got {}",
                out.len() - 1,
                a.location
            ));
        }
    }
    Ok(out)
}

fn collect_fragment_outputs(
    fs: &StageOutput,
    fs_fn: &Function,
) -> Result<Vec<FragmentOutputOut>, String> {
    let Some(ref res) = fs_fn.result else {
        return Err("fragment entry must return @location(0) vec4<f32>".to_string());
    };
    if !matches!(res.binding, Some(Binding::Location { location: 0, .. })) {
        return Err(
            "fragment entry must return a single @location(0) vec4<f32> (MRT not supported)"
                .to_string(),
        );
    }
    if !matches!(
        fs.module.types[res.ty].inner,
        TypeInner::Vector {
            size: VectorSize::Quad,
            scalar: Scalar::F32,
        }
    ) {
        return Err("fragment entry output must be vec4<f32>".to_string());
    }
    let expected = "layout(location = 0) out vec4 _fs2p_location0;";
    if !fs.glsl.contains(expected) {
        return Err(format!(
            "fragment GLSL missing expected output declaration {expected:?}"
        ));
    }
    Ok(vec![FragmentOutputOut {
        location: 0,
        name: "_fs2p_location0".to_string(),
    }])
}

fn scalar_name(s: Scalar) -> Result<&'static str, String> {
    match (s.kind, s.width) {
        (ScalarKind::Float, 4) => Ok("f32"),
        (ScalarKind::Sint, 4) => Ok("i32"),
        (ScalarKind::Uint, 4) => Ok("u32"),
        _ => Err(format!("unsupported scalar type {s:?}")),
    }
}

// --- Minimal RFC 8259 JSON encoder (zero extra crates) ---

fn push_json_str(out: &mut String, s: &str) {
    out.push('"');
    for ch in s.chars() {
        match ch {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\u{08}' => out.push_str("\\b"),
            '\u{0c}' => out.push_str("\\f"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => {
                let _ = write!(out, "\\u{:04x}", c as u32);
            }
            c => out.push(c),
        }
    }
    out.push('"');
}

fn encode_programs_json(programs: &[ProgramOut]) -> String {
    let mut out = String::new();
    out.push('[');
    for (i, p) in programs.iter().enumerate() {
        if i > 0 {
            out.push(',');
        }
        out.push_str("{\"key\":");
        push_json_str(&mut out, &p.key);
        out.push_str(",\"vertexEntry\":");
        push_json_str(&mut out, &p.vertex_entry);
        out.push_str(",\"fragmentEntry\":");
        push_json_str(&mut out, &p.fragment_entry);
        out.push_str(",\"vertexGLSL\":");
        push_json_str(&mut out, &p.vertex_glsl);
        out.push_str(",\"fragmentGLSL\":");
        push_json_str(&mut out, &p.fragment_glsl);

        out.push_str(",\"uniformBlocks\":[");
        for (bi, b) in p.uniform_blocks.iter().enumerate() {
            if bi > 0 {
                out.push(',');
            }
            let _ = write!(
                out,
                "{{\"group\":{},\"binding\":{},\"blockName\":",
                b.group, b.binding
            );
            push_json_str(&mut out, &b.block_name);
            let _ = write!(
                out,
                ",\"bindingPoint\":{},\"minByteSize\":{},\"inVertex\":{},\"inFragment\":{},\"fields\":[",
                b.binding_point, b.min_byte_size, b.in_vertex, b.in_fragment
            );
            for (fi, f) in b.fields.iter().enumerate() {
                if fi > 0 {
                    out.push(',');
                }
                out.push_str("{\"name\":");
                push_json_str(&mut out, &f.name);
                let _ = write!(out, ",\"offset\":{},\"size\":{}}}", f.offset, f.size);
            }
            out.push_str("]}");
        }
        out.push(']');

        out.push_str(",\"samplers\":[");
        for (si, s) in p.samplers.iter().enumerate() {
            if si > 0 {
                out.push(',');
            }
            let _ = write!(
                out,
                "{{\"group\":{},\"binding\":{},\"samplerGroup\":{},\"samplerBinding\":{},\"uniformName\":",
                s.group, s.binding, s.sampler_group, s.sampler_binding
            );
            push_json_str(&mut out, &s.uniform_name);
            let _ = write!(
                out,
                ",\"needsSampler\":{},\"inVertex\":{},\"inFragment\":{}}}",
                s.needs_sampler, s.in_vertex, s.in_fragment
            );
        }
        out.push(']');

        out.push_str(",\"vertexAttribs\":[");
        for (ai, a) in p.vertex_attribs.iter().enumerate() {
            if ai > 0 {
                out.push(',');
            }
            let _ = write!(out, "{{\"location\":{},\"name\":", a.location);
            push_json_str(&mut out, &a.name);
            out.push_str(",\"wgslName\":");
            push_json_str(&mut out, &a.wgsl_name);
            let _ = write!(out, ",\"components\":{},\"scalarType\":", a.components);
            push_json_str(&mut out, &a.scalar_type);
            out.push('}');
        }
        out.push(']');

        out.push_str(",\"fragmentOutputs\":[");
        for (oi, o) in p.fragment_outputs.iter().enumerate() {
            if oi > 0 {
                out.push(',');
            }
            let _ = write!(out, "{{\"location\":{},\"name\":", o.location);
            push_json_str(&mut out, &o.name);
            out.push('}');
        }
        out.push_str("]}");
    }
    out.push(']');
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    fn req_one(vs: &str, fs: &str) -> Vec<PipelineReq> {
        vec![PipelineReq {
            key: format!("{vs}:{fs}"),
            vs_entry: vs.to_string(),
            fs_entry: fs.to_string(),
        }]
    }

    #[test]
    fn image_load_clamp_ir_and_glsl() {
        let wgsl = r#"
@group(0) @binding(0) var tex: texture_2d<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out {
    var o: Out;
    o.pos = r;
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return textureLoad(tex, vec2<i32>(3, 4), 0);
}
"#;
        let progs = transpile_all(wgsl, &req_one("vs_t", "fs_t")).expect("transpile should succeed");
        let p = &progs[0];
        assert!(p.fragment_glsl.contains("min(max("), "{}", p.fragment_glsl);
        assert!(p.fragment_glsl.contains("textureSize("), "{}", p.fragment_glsl);
        assert!(p.fragment_glsl.contains("texelFetch("), "{}", p.fragment_glsl);
        assert_eq!(p.samplers.len(), 1);
        assert!(!p.samplers[0].needs_sampler);
        assert!(p.samplers[0].in_fragment);
        assert!(!p.samplers[0].in_vertex);
    }

    #[test]
    fn image_load_clamp_func_param_and_uvec2_coord() {
        let wgsl = r#"
@group(0) @binding(0) var tex: texture_2d<f32>;
fn sample_u(t: texture_2d<f32>, c: vec2<u32>) -> vec4<f32> {
    return textureLoad(t, c, 0);
}
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out {
    var o: Out;
    o.pos = r;
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return sample_u(tex, vec2<u32>(3u, 4u));
}
"#;
        let progs = transpile_all(wgsl, &req_one("vs_t", "fs_t"))
            .expect("uvec2 param textureLoad should succeed");
        let glsl = &progs[0].fragment_glsl;
        assert!(glsl.contains("textureSize("), "{glsl}");
        assert!(glsl.contains("min("), "{glsl}");
        assert!(glsl.contains("texelFetch("), "{glsl}");
    }

    #[test]
    fn reject_flat_first_sampling_and_allow_either() {
        let flat_first = r#"
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) @interpolate(flat, first) idx: u32,
};
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out {
    return Out(r, 1u);
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(f32(in.idx));
}
"#;
        let err = transpile_all(flat_first, &req_one("vs_t", "fs_t"))
            .err()
            .expect("naga must reject @interpolate(flat, first) on GLSL ES 3.00");
        assert!(
            err.to_lowercase().contains("first"),
            "unexpected error for @interpolate(flat, first): {err}"
        );

        let flat_either = flat_first.replace("flat, first", "flat, either");
        transpile_all(&flat_either, &req_one("vs_t", "fs_t"))
            .expect("@interpolate(flat, either) must succeed");

        let flat_default = flat_first.replace("flat, first", "flat");
        transpile_all(&flat_default, &req_one("vs_t", "fs_t"))
            .expect("@interpolate(flat) must succeed");
    }

    #[test]
    fn reject_same_stage_and_cross_stage_sampler_conflicts() {
        let same_stage = r#"
@group(0) @binding(0) var tex: texture_2d<f32>;
@group(0) @binding(1) var s0: sampler;
@group(0) @binding(2) var s1: sampler;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out {
    return Out(r);
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return textureSampleLevel(tex, s0, in.pos.xy, 0.0) + textureSampleLevel(tex, s1, in.pos.xy, 0.0);
}
"#;
        let err_same = transpile_all(same_stage, &req_one("vs_t", "fs_t"))
            .err()
            .expect("same-stage multiple samplers must be rejected");
        assert!(
            err_same.contains("multiple samplers") || err_same.contains("same stage"),
            "err={err_same}"
        );

        let cross_stage = r#"
@group(0) @binding(0) var tex: texture_2d<f32>;
@group(0) @binding(1) var s0: sampler;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out {
    let t = textureSampleLevel(tex, s0, r.xy, 0.0);
    return Out(r + t);
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return textureSampleLevel(tex, s0, in.pos.xy, 0.0);
}
"#;
        let err_cross = transpile_all(cross_stage, &req_one("vs_t", "fs_t"))
            .err()
            .expect("cross-stage shared texture must be rejected");
        assert!(
            err_cross.contains("across both vertex and fragment stages"),
            "err={err_cross}"
        );
    }

    #[test]
    fn reject_mrt_struct_input_and_unsupported_image_load() {
        let mrt = r#"
struct Out { @builtin(position) pos: vec4<f32> };
struct FragOut { @location(0) c0: vec4<f32>, @location(1) c1: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { return Out(r); }
@fragment fn fs_t(in: Out) -> FragOut { return FragOut(vec4<f32>(0.0), vec4<f32>(1.0)); }
"#;
        assert!(transpile_all(mrt, &req_one("vs_t", "fs_t"))
            .err()
            .unwrap()
            .contains("MRT"));

        let struct_vs = r#"
struct VIn { @location(0) r: vec4<f32> };
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(v: VIn) -> Out { return Out(v.r); }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }
"#;
        assert!(transpile_all(struct_vs, &req_one("vs_t", "fs_t"))
            .err()
            .unwrap()
            .contains("struct vertex input"));

        let tex_arr = r#"
@group(0) @binding(0) var tex: texture_2d_array<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { return Out(r); }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return textureLoad(tex, vec2<i32>(0, 0), 0, 0); }
"#;
        assert!(transpile_all(tex_arr, &req_one("vs_t", "fs_t"))
            .err()
            .unwrap()
            .contains("unsupported ImageLoad"));
    }

    #[test]
    fn deterministic_json_output() {
        let wgsl = r#"
struct VP { size: vec2<f32>, pad: vec2<f32> };
@group(0) @binding(0) var<uniform> vp: VP;
@group(0) @binding(1) var tex: texture_2d<f32>;
@group(0) @binding(2) var samp: sampler;
struct Out { @builtin(position) pos: vec4<f32>, @location(0) uv: vec2<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out {
    var o: Out;
    o.pos = vec4<f32>(r.xy / vp.size, 0.0, 1.0);
    o.uv = r.zw;
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return textureSampleLevel(tex, samp, in.uv, 0.0) + vec4<f32>(vp.pad, 0.0, 0.0);
}
"#;
        let a = transpile_all(wgsl, &req_one("vs_t", "fs_t")).unwrap();
        let b = transpile_all(wgsl, &req_one("vs_t", "fs_t")).unwrap();
        let ja = encode_programs_json(&a);
        let jb = encode_programs_json(&b);
        assert_eq!(ja, jb);
        assert!(!ja.contains("usesFragCoord"));
        assert!(!ja.contains("usedInFragment"));
        assert_eq!(a[0].uniform_blocks.len(), 2);
        assert!(a[0].uniform_blocks[0].in_vertex || a[0].uniform_blocks[1].in_vertex);
        assert!(a[0].uniform_blocks[0].in_fragment || a[0].uniform_blocks[1].in_fragment);
        assert_eq!(
            a[0].uniform_blocks[0].binding_point,
            a[0].uniform_blocks[1].binding_point
        );
    }

    #[test]
    fn json_escape_control_chars() {
        let mut s = String::new();
        push_json_str(&mut s, "a\"b\\c\n\r\t\x08\x0c\x01");
        assert_eq!(s, "\"a\\\"b\\\\c\\n\\r\\t\\b\\f\\u0001\"");
    }
}
