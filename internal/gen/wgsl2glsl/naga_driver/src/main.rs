use std::collections::{BTreeMap, BTreeSet, VecDeque};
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
    AddressSpace, Arena, BinaryOperator, Binding, Block, BuiltIn, Expression, Function,
    GlobalVariable, Handle, ImageClass, ImageDimension, ImageQuery, Interpolation, Literal,
    MathFunction, Module, Range, SampleLevel, Scalar, ScalarKind, ShaderStage, Span, Statement,
    Type, TypeInner, VectorSize,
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
    used_in_fragment: bool,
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
    uses_frag_coord: bool,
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

#[derive(Clone, Copy, Debug, Eq, PartialEq, Ord, PartialOrd)]
enum StorageRoot {
    Local(Handle<naga::LocalVariable>),
    Private(Handle<GlobalVariable>),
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

    check_no_flat_vertex_index(&vs.module, &vs_ep.function)?;

    let (uses_frag_coord, fs_live_locs) = analyze_fragment_inputs(&fs.module, &fs_ep.function)?;
    let vs_live_inputs = analyze_vertex_live_inputs(&vs.module, &vs_ep.function, &fs_live_locs)?;

    let uniform_blocks = collect_uniform_blocks(&vs, &fs)?;
    let samplers = collect_samplers(&vs, &fs)?;
    let vertex_attribs = collect_vertex_attribs(&vs, &vs_ep.function, &vs_live_inputs)?;
    let fragment_outputs = collect_fragment_outputs(&fs, &fs_ep.function)?;

    Ok(ProgramOut {
        key: req.key.clone(),
        vertex_entry: req.vs_entry.clone(),
        fragment_entry: req.fs_entry.clone(),
        vertex_glsl: vs.glsl,
        fragment_glsl: fs.glsl,
        uses_frag_coord,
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

// --- Static IR analysis: usesFragCoord, usedInFragment, flat vertex_index ---

fn collect_live_exprs(fun: &Function) -> BTreeSet<Handle<Expression>> {
    let mut work = VecDeque::new();
    collect_stmt_roots(&fun.body, &mut work);
    let mut live = BTreeSet::new();
    while let Some(h) = work.pop_front() {
        if !live.insert(h) {
            continue;
        }
        push_expr_deps(&fun.expressions[h], &mut work);
    }
    live
}

fn collect_stmt_roots(block: &Block, work: &mut VecDeque<Handle<Expression>>) {
    for stmt in block.iter() {
        match stmt {
            Statement::If {
                condition,
                accept,
                reject,
            } => {
                work.push_back(*condition);
                collect_stmt_roots(accept, work);
                collect_stmt_roots(reject, work);
            }
            Statement::Switch { selector, cases } => {
                work.push_back(*selector);
                for case in cases {
                    collect_stmt_roots(&case.body, work);
                }
            }
            Statement::Loop {
                body,
                continuing,
                break_if,
            } => {
                collect_stmt_roots(body, work);
                collect_stmt_roots(continuing, work);
                if let Some(cond) = break_if {
                    work.push_back(*cond);
                }
            }
            Statement::Block(inner) => collect_stmt_roots(inner, work),
            Statement::Store { pointer, value } => {
                work.push_back(*pointer);
                work.push_back(*value);
            }
            Statement::ImageStore {
                image,
                coordinate,
                array_index,
                value,
            } => {
                work.push_back(*image);
                work.push_back(*coordinate);
                if let Some(ai) = array_index {
                    work.push_back(*ai);
                }
                work.push_back(*value);
            }
            Statement::Call { arguments, .. } => {
                for arg in arguments {
                    work.push_back(*arg);
                }
            }
            Statement::Return { value: Some(v) } => work.push_back(*v),
            _ => {}
        }
    }
}

fn push_expr_deps(expr: &Expression, work: &mut VecDeque<Handle<Expression>>) {
    match expr {
        Expression::Compose { components, .. } => {
            for c in components {
                work.push_back(*c);
            }
        }
        Expression::Access { base, index } => {
            work.push_back(*base);
            work.push_back(*index);
        }
        Expression::AccessIndex { base, .. } => work.push_back(*base),
        Expression::Splat { value, .. } => work.push_back(*value),
        Expression::Swizzle { vector, .. } => work.push_back(*vector),
        Expression::Load { pointer } => work.push_back(*pointer),
        Expression::ImageSample {
            image,
            sampler,
            coordinate,
            array_index,
            level,
            depth_ref,
            offset,
            clamp_to_edge: _,
            gather: _,
        } => {
            work.push_back(*image);
            work.push_back(*sampler);
            work.push_back(*coordinate);
            if let Some(ai) = array_index {
                work.push_back(*ai);
            }
            match level {
                SampleLevel::Exact(e) | SampleLevel::Bias(e) => work.push_back(*e),
                SampleLevel::Gradient { x, y } => {
                    work.push_back(*x);
                    work.push_back(*y);
                }
                _ => {}
            }
            if let Some(dr) = depth_ref {
                work.push_back(*dr);
            }
            if let Some(off) = offset {
                work.push_back(*off);
            }
        }
        Expression::ImageLoad {
            image,
            coordinate,
            array_index,
            sample,
            level,
        } => {
            work.push_back(*image);
            work.push_back(*coordinate);
            if let Some(ai) = array_index {
                work.push_back(*ai);
            }
            if let Some(s) = sample {
                work.push_back(*s);
            }
            if let Some(l) = level {
                work.push_back(*l);
            }
        }
        Expression::ImageQuery { image, query } => {
            work.push_back(*image);
            if let ImageQuery::Size { level: Some(l) } = query {
                work.push_back(*l);
            }
        }
        Expression::Unary { expr, .. } => work.push_back(*expr),
        Expression::Binary { left, right, .. } => {
            work.push_back(*left);
            work.push_back(*right);
        }
        Expression::Select {
            condition,
            accept,
            reject,
        } => {
            work.push_back(*condition);
            work.push_back(*accept);
            work.push_back(*reject);
        }
        Expression::Derivative { expr, .. } => work.push_back(*expr),
        Expression::Relational { argument, .. } => work.push_back(*argument),
        Expression::Math {
            arg,
            arg1,
            arg2,
            arg3,
            ..
        } => {
            work.push_back(*arg);
            if let Some(a) = arg1 {
                work.push_back(*a);
            }
            if let Some(a) = arg2 {
                work.push_back(*a);
            }
            if let Some(a) = arg3 {
                work.push_back(*a);
            }
        }
        Expression::As { expr, .. } => work.push_back(*expr),
        Expression::ArrayLength(e) => work.push_back(*e),
        _ => {}
    }
}

fn collect_pointer_access_indices(
    fun: &Function,
    ptr: Handle<Expression>,
    out: &mut Vec<Handle<Expression>>,
) {
    match fun.expressions[ptr] {
        Expression::Access { base, index } => {
            out.push(index);
            collect_pointer_access_indices(fun, base, out);
        }
        Expression::AccessIndex { base, .. } => {
            collect_pointer_access_indices(fun, base, out);
        }
        _ => {}
    }
}

fn resolve_storage_target(
    module: &Module,
    fun: &Function,
    ptr: Handle<Expression>,
) -> Option<(StorageRoot, Option<u32>, bool)> {
    match fun.expressions[ptr] {
        Expression::LocalVariable(lv) => Some((StorageRoot::Local(lv), None, false)),
        Expression::GlobalVariable(gv) => {
            if module.global_variables[gv].space == AddressSpace::Private {
                Some((StorageRoot::Private(gv), None, false))
            } else {
                None
            }
        }
        Expression::AccessIndex { base, index } => match fun.expressions[base] {
            Expression::LocalVariable(lv) => Some((StorageRoot::Local(lv), Some(index), false)),
            Expression::GlobalVariable(gv)
                if module.global_variables[gv].space == AddressSpace::Private =>
            {
                Some((StorageRoot::Private(gv), Some(index), false))
            }
            _ => resolve_storage_target(module, fun, base),
        },
        Expression::Access { base, .. } => {
            resolve_storage_target(module, fun, base).map(|(root, field, _)| (root, field, true))
        }
        _ => None,
    }
}

fn analyze_fragment_inputs(module: &Module, fs_fn: &Function) -> Result<(bool, BTreeSet<u32>), String> {
    let live = collect_live_exprs(fs_fn);
    let mut uses_frag_coord = false;
    let mut live_locs = BTreeSet::new();
    let mut whole_arg_used = BTreeSet::new();

    for (h, expr) in fs_fn.expressions.iter() {
        if !live.contains(&h) {
            continue;
        }
        match *expr {
            Expression::AccessIndex { base, index } => {
                if let Expression::FunctionArgument(arg_idx) = fs_fn.expressions[base] {
                    if let Some(arg) = fs_fn.arguments.get(arg_idx as usize) {
                        if let TypeInner::Struct { ref members, .. } = module.types[arg.ty].inner {
                            if let Some(m) = members.get(index as usize) {
                                record_fs_binding(&m.binding, &mut uses_frag_coord, &mut live_locs);
                            }
                        }
                    }
                }
            }
            Expression::FunctionArgument(arg_idx) => {
                if let Some(arg) = fs_fn.arguments.get(arg_idx as usize) {
                    if let TypeInner::Struct { .. } = module.types[arg.ty].inner {
                        whole_arg_used.insert((h, arg_idx));
                    } else {
                        record_fs_binding(&arg.binding, &mut uses_frag_coord, &mut live_locs);
                    }
                }
            }
            _ => {}
        }
    }

    let mut arg_consumed_whole = BTreeSet::new();
    for (h, expr) in fs_fn.expressions.iter() {
        if !live.contains(&h) || matches!(expr, Expression::AccessIndex { .. }) {
            continue;
        }
        let mut deps = VecDeque::new();
        push_expr_deps(expr, &mut deps);
        for d in deps {
            if let Some((_, arg_idx)) = whole_arg_used.iter().find(|(wh, _)| *wh == d) {
                arg_consumed_whole.insert(*arg_idx);
            }
        }
    }
    mark_whole_args_from_stmts(&fs_fn.body, &whole_arg_used, &mut arg_consumed_whole);
    for arg_idx in arg_consumed_whole {
        if let Some(arg) = fs_fn.arguments.get(arg_idx as usize) {
            if let TypeInner::Struct { ref members, .. } = module.types[arg.ty].inner {
                for m in members {
                    record_fs_binding(&m.binding, &mut uses_frag_coord, &mut live_locs);
                }
            }
        }
    }

    Ok((uses_frag_coord, live_locs))
}

fn mark_whole_arg(
    h: Handle<Expression>,
    whole_arg_used: &BTreeSet<(Handle<Expression>, u32)>,
    out: &mut BTreeSet<u32>,
) {
    if let Some((_, arg_idx)) = whole_arg_used.iter().find(|(wh, _)| *wh == h) {
        out.insert(*arg_idx);
    }
}

fn mark_whole_args_from_stmts(
    block: &Block,
    whole_arg_used: &BTreeSet<(Handle<Expression>, u32)>,
    out: &mut BTreeSet<u32>,
) {
    for stmt in block.iter() {
        match stmt {
            Statement::If { accept, reject, .. } => {
                mark_whole_args_from_stmts(accept, whole_arg_used, out);
                mark_whole_args_from_stmts(reject, whole_arg_used, out);
            }
            Statement::Switch { cases, .. } => {
                for c in cases {
                    mark_whole_args_from_stmts(&c.body, whole_arg_used, out);
                }
            }
            Statement::Loop {
                body, continuing, ..
            } => {
                mark_whole_args_from_stmts(body, whole_arg_used, out);
                mark_whole_args_from_stmts(continuing, whole_arg_used, out);
            }
            Statement::Block(inner) => mark_whole_args_from_stmts(inner, whole_arg_used, out),
            Statement::Call { arguments, .. } => {
                for a in arguments {
                    mark_whole_arg(*a, whole_arg_used, out);
                }
            }
            Statement::Store { value, .. } => mark_whole_arg(*value, whole_arg_used, out),
            Statement::Return { value: Some(v) } => mark_whole_arg(*v, whole_arg_used, out),
            _ => {}
        }
    }
}

fn record_fs_binding(
    binding: &Option<Binding>,
    uses_frag_coord: &mut bool,
    live_locs: &mut BTreeSet<u32>,
) {
    match binding {
        Some(Binding::BuiltIn(BuiltIn::Position { .. })) => *uses_frag_coord = true,
        Some(Binding::Location { location, .. }) => {
            live_locs.insert(*location);
        }
        _ => {}
    }
}

#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
struct ExitFlow {
    tainted_loop_exit: bool,
    tainted_return: bool,
}

impl ExitFlow {
    fn merge(&mut self, other: ExitFlow) {
        self.tainted_loop_exit |= other.tainted_loop_exit;
        self.tainted_return |= other.tainted_return;
    }

    fn any(self) -> bool {
        self.tainted_loop_exit || self.tainted_return
    }
}

#[derive(Clone, Debug, Default)]
struct LiveExit {
    loop_exit_conds: Vec<Handle<Expression>>,
    return_conds: Vec<Handle<Expression>>,
}

impl LiveExit {
    fn merge(&mut self, other: LiveExit) {
        for c in other.loop_exit_conds {
            if !self.loop_exit_conds.contains(&c) {
                self.loop_exit_conds.push(c);
            }
        }
        for c in other.return_conds {
            if !self.return_conds.contains(&c) {
                self.return_conds.push(c);
            }
        }
    }
}

fn push_unique_conds(dst: &mut Vec<Handle<Expression>>, src: &[Handle<Expression>]) -> bool {
    let mut changed = false;
    for &c in src {
        if !dst.contains(&c) {
            dst.push(c);
            changed = true;
        }
    }
    changed
}

fn resolve_ptr_arg(fun: &Function, ptr: Handle<Expression>) -> Option<usize> {
    match fun.expressions[ptr] {
        Expression::FunctionArgument(idx) => Some(idx as usize),
        Expression::AccessIndex { base, .. } | Expression::Access { base, .. } => {
            resolve_ptr_arg(fun, base)
        }
        _ => None,
    }
}

fn analyze_vertex_live_inputs(
    module: &Module,
    vs_fn: &Function,
    fs_live_locs: &BTreeSet<u32>,
) -> Result<BTreeSet<u32>, String> {
    let mut live_fields: BTreeSet<(StorageRoot, Option<u32>)> = BTreeSet::new();
    let mut live_exprs = BTreeSet::new();
    let mut work_exprs = VecDeque::new();

    let ret_binding = vs_fn.result.as_ref().and_then(|r| r.binding.clone());
    let ret_ty = vs_fn.result.as_ref().map(|r| r.ty);
    let mut ret_members_live = BTreeSet::new();
    if let Some(ty_h) = ret_ty {
        if let TypeInner::Struct { ref members, .. } = module.types[ty_h].inner {
            for (idx, m) in members.iter().enumerate() {
                if is_live_vs_output(&m.binding, fs_live_locs) {
                    ret_members_live.insert(idx as u32);
                }
            }
        }
    }

    let mut ret_vals = Vec::new();
    collect_return_values(&vs_fn.body, &mut ret_vals);
    for rv in ret_vals {
        if is_live_vs_output(&ret_binding, fs_live_locs) {
            work_exprs.push_back(rv);
            continue;
        }
        match vs_fn.expressions[rv] {
            Expression::Load { pointer } => {
                if let Some((root, None, _)) = resolve_storage_target(module, vs_fn, pointer) {
                    for &m in &ret_members_live {
                        live_fields.insert((root, Some(m)));
                    }
                } else {
                    work_exprs.push_back(rv);
                }
            }
            Expression::Compose { ref components, .. } => {
                for &m in &ret_members_live {
                    if let Some(&c) = components.get(m as usize) {
                        work_exprs.push_back(c);
                    }
                }
            }
            _ => work_exprs.push_back(rv),
        }
    }

    let mut live_all = BTreeSet::new();
    loop {
        let prev_exprs = live_exprs.len();
        let prev_fields = live_fields.len();
        let prev_all = live_all.len();

        while let Some(h) = work_exprs.pop_front() {
            if !live_exprs.insert(h) {
                continue;
            }
            match vs_fn.expressions[h] {
                Expression::Load { pointer } => {
                    let mut indices = Vec::new();
                    collect_pointer_access_indices(vs_fn, pointer, &mut indices);
                    for idx_h in indices {
                        enqueue_if_new(idx_h, &live_exprs, &mut work_exprs);
                    }
                    if let Some((root, field, dyn_access)) =
                        resolve_storage_target(module, vs_fn, pointer)
                    {
                        if dyn_access || field.is_none() {
                            live_all.insert(root);
                            live_fields.insert((root, None));
                        } else if let Some(m) = field {
                            live_fields.insert((root, Some(m)));
                        }
                    } else {
                        enqueue_if_new(pointer, &live_exprs, &mut work_exprs);
                    }
                }
                _ => push_expr_deps(&vs_fn.expressions[h], &mut work_exprs),
            }
        }

        collect_live_stmt_deps(
            module,
            vs_fn,
            &vs_fn.body,
            &[],
            &live_fields,
            &live_all,
            &live_exprs,
            &mut work_exprs,
        );

        if work_exprs.is_empty()
            && live_exprs.len() == prev_exprs
            && live_fields.len() == prev_fields
            && live_all.len() == prev_all
        {
            break;
        }
    }

    let mut live_locs = BTreeSet::new();
    for h in live_exprs {
        if let Expression::FunctionArgument(arg_idx) = vs_fn.expressions[h] {
            if let Some(arg) = vs_fn.arguments.get(arg_idx as usize) {
                if let Some(Binding::Location { location, .. }) = arg.binding {
                    live_locs.insert(location);
                }
            }
        }
    }
    Ok(live_locs)
}

fn is_live_vs_output(binding: &Option<Binding>, fs_live_locs: &BTreeSet<u32>) -> bool {
    match binding {
        Some(Binding::BuiltIn(BuiltIn::Position { .. })) => true,
        Some(Binding::Location { location, .. }) => fs_live_locs.contains(location),
        _ => false,
    }
}

fn collect_return_values(block: &Block, out: &mut Vec<Handle<Expression>>) {
    for stmt in block.iter() {
        match stmt {
            Statement::Return { value: Some(v) } => out.push(*v),
            Statement::If { accept, reject, .. } => {
                collect_return_values(accept, out);
                collect_return_values(reject, out);
            }
            Statement::Switch { cases, .. } => {
                for c in cases {
                    collect_return_values(&c.body, out);
                }
            }
            Statement::Loop {
                body, continuing, ..
            } => {
                collect_return_values(body, out);
                collect_return_values(continuing, out);
            }
            Statement::Block(inner) => collect_return_values(inner, out),
            _ => {}
        }
    }
}

fn enqueue_if_new(
    h: Handle<Expression>,
    live_exprs: &BTreeSet<Handle<Expression>>,
    work: &mut VecDeque<Handle<Expression>>,
) {
    if !live_exprs.contains(&h) {
        work.push_back(h);
    }
}

#[allow(clippy::too_many_arguments)]
fn collect_live_stmt_deps(
    module: &Module,
    fun: &Function,
    block: &Block,
    ctrl_conds: &[Handle<Expression>],
    live_fields: &BTreeSet<(StorageRoot, Option<u32>)>,
    live_all: &BTreeSet<StorageRoot>,
    live_exprs: &BTreeSet<Handle<Expression>>,
    work: &mut VecDeque<Handle<Expression>>,
) -> LiveExit {
    let mut seq_conds: Vec<Handle<Expression>> = ctrl_conds.to_vec();
    let mut exit = LiveExit::default();
    for stmt in block.iter() {
        match stmt {
            Statement::Store { pointer, value } => {
                if let Some((root, field, dyn_access)) =
                    resolve_storage_target(module, fun, *pointer)
                {
                    let is_live = live_all.contains(&root)
                        || live_fields.contains(&(root, None))
                        || dyn_access
                            && live_fields.iter().any(|(r, _)| *r == root)
                        || field.is_some_and(|m| live_fields.contains(&(root, Some(m))))
                        || field.is_none() && live_fields.iter().any(|(r, _)| *r == root);
                    if is_live {
                        enqueue_if_new(*value, live_exprs, work);
                        let mut indices = Vec::new();
                        collect_pointer_access_indices(fun, *pointer, &mut indices);
                        for idx_h in indices {
                            enqueue_if_new(idx_h, live_exprs, work);
                        }
                        for &c in &seq_conds {
                            enqueue_if_new(c, live_exprs, work);
                        }
                    }
                }
            }
            Statement::Return { .. } => {
                for &c in &seq_conds {
                    enqueue_if_new(c, live_exprs, work);
                }
                push_unique_conds(&mut exit.return_conds, &seq_conds);
            }
            Statement::Break | Statement::Continue => {
                push_unique_conds(&mut exit.loop_exit_conds, &seq_conds);
            }
            Statement::If {
                condition,
                accept,
                reject,
            } => {
                let mut branch_conds = seq_conds.clone();
                push_unique_conds(&mut branch_conds, &[*condition]);
                let e1 = collect_live_stmt_deps(
                    module, fun, accept, &branch_conds, live_fields, live_all, live_exprs, work,
                );
                let e2 = collect_live_stmt_deps(
                    module, fun, reject, &branch_conds, live_fields, live_all, live_exprs, work,
                );
                let mut combined = e1;
                combined.merge(e2);
                if !combined.loop_exit_conds.is_empty() || !combined.return_conds.is_empty() {
                    push_unique_conds(&mut seq_conds, &[*condition]);
                    push_unique_conds(&mut seq_conds, &combined.loop_exit_conds);
                    push_unique_conds(&mut seq_conds, &combined.return_conds);
                }
                exit.merge(combined);
            }
            Statement::Switch { selector, cases } => {
                let mut branch_conds = seq_conds.clone();
                push_unique_conds(&mut branch_conds, &[*selector]);
                let mut combined = LiveExit::default();
                for c in cases {
                    combined.merge(collect_live_stmt_deps(
                        module, fun, &c.body, &branch_conds, live_fields, live_all, live_exprs, work,
                    ));
                }
                if !combined.loop_exit_conds.is_empty() || !combined.return_conds.is_empty() {
                    push_unique_conds(&mut seq_conds, &[*selector]);
                    push_unique_conds(&mut seq_conds, &combined.loop_exit_conds);
                    push_unique_conds(&mut seq_conds, &combined.return_conds);
                }
                exit.merge(combined);
            }
            Statement::Loop {
                body,
                continuing,
                break_if,
            } => {
                let mut loop_conds = seq_conds.clone();
                if let Some(cond) = break_if {
                    push_unique_conds(&mut loop_conds, &[*cond]);
                }
                let mut loop_exit = LiveExit::default();
                for _ in 0..8 {
                    let prev_len = loop_conds.len();
                    let eb = collect_live_stmt_deps(
                        module, fun, body, &loop_conds, live_fields, live_all, live_exprs, work,
                    );
                    let mut cont_conds = loop_conds.clone();
                    push_unique_conds(&mut cont_conds, &eb.loop_exit_conds);
                    let ec = collect_live_stmt_deps(
                        module, fun, continuing, &cont_conds, live_fields, live_all, live_exprs, work,
                    );
                    let changed = push_unique_conds(&mut loop_conds, &eb.loop_exit_conds)
                        | push_unique_conds(&mut loop_conds, &ec.loop_exit_conds);
                    loop_exit.merge(eb);
                    loop_exit.merge(ec);
                    if !changed && loop_conds.len() == prev_len {
                        break;
                    }
                }
                // Consume loop_exit_conds into outer sequential context; only return_conds propagate up.
                push_unique_conds(&mut seq_conds, &loop_exit.loop_exit_conds);
                push_unique_conds(&mut seq_conds, &loop_exit.return_conds);
                push_unique_conds(&mut exit.return_conds, &loop_exit.return_conds);
            }
            Statement::Block(inner) => {
                let sub = collect_live_stmt_deps(
                    module, fun, inner, &seq_conds, live_fields, live_all, live_exprs, work,
                );
                if !sub.loop_exit_conds.is_empty() || !sub.return_conds.is_empty() {
                    push_unique_conds(&mut seq_conds, &sub.loop_exit_conds);
                    push_unique_conds(&mut seq_conds, &sub.return_conds);
                }
                exit.merge(sub);
            }
            Statement::Call {
                arguments,
                result: Some(res),
                ..
            } => {
                if live_exprs.contains(res) {
                    for &arg in arguments {
                        enqueue_if_new(arg, live_exprs, work);
                    }
                    for &c in &seq_conds {
                        enqueue_if_new(c, live_exprs, work);
                    }
                }
            }
            _ => {}
        }
    }
    exit
}

// Forward taint propagation from BuiltIn::VertexIndex to reject any
// Interpolation::Flat vertex output that depends on vertex_index.
fn check_no_flat_vertex_index(module: &Module, vs_fn: &Function) -> Result<(), String> {
    let mut tainted_exprs = BTreeSet::new();
    for (h, expr) in vs_fn.expressions.iter() {
        if let Expression::FunctionArgument(arg_idx) = *expr {
            if let Some(arg) = vs_fn.arguments.get(arg_idx as usize) {
                if matches!(arg.binding, Some(Binding::BuiltIn(BuiltIn::VertexIndex))) {
                    tainted_exprs.insert(h);
                }
            }
        }
    }
    if tainted_exprs.is_empty() {
        return Ok(());
    }

    let mut tainted_storage: BTreeSet<(StorageRoot, Option<u32>)> = BTreeSet::new();
    let mut tainted_return = false;
    let mut tainted_ret_fields: BTreeSet<u32> = BTreeSet::new();
    let mut tainted_ptr_args: BTreeSet<usize> = BTreeSet::new();

    loop {
        let prev = (
            tainted_exprs.len(),
            tainted_storage.len(),
            tainted_return,
            tainted_ret_fields.len(),
        );
        propagate_expr_taint(module, vs_fn, &tainted_storage, &mut tainted_exprs);
        let _ = propagate_stmt_taint(
            module,
            vs_fn,
            &vs_fn.body,
            false,
            0,
            &mut tainted_exprs,
            &mut tainted_storage,
            &mut tainted_return,
            &mut tainted_ret_fields,
            &mut tainted_ptr_args,
        );
        let cur = (
            tainted_exprs.len(),
            tainted_storage.len(),
            tainted_return,
            tainted_ret_fields.len(),
        );
        if cur == prev {
            break;
        }
    }

    if let Some(res) = &vs_fn.result {
        if matches!(
            res.binding,
            Some(Binding::Location {
                interpolation: Some(Interpolation::Flat),
                ..
            })
        ) && tainted_return
        {
            return Err("@interpolate(flat) vertex output depends on vertex_index".to_string());
        }
        if let TypeInner::Struct { ref members, .. } = module.types[res.ty].inner {
            for (idx, m) in members.iter().enumerate() {
                let is_flat = matches!(
                    m.binding,
                    Some(Binding::Location {
                        interpolation: Some(Interpolation::Flat),
                        ..
                    })
                );
                if is_flat && (tainted_return || tainted_ret_fields.contains(&(idx as u32))) {
                    let name = m.name.as_deref().unwrap_or("unnamed");
                    return Err(format!(
                        "@interpolate(flat) varying {name:?} depends on vertex_index"
                    ));
                }
            }
        }
    }
    Ok(())
}

fn summarize_call_taint(
    module: &Module,
    callee_h: Handle<Function>,
    arg_taints: &[bool],
    call_ctrl: bool,
    caller_storage: &BTreeSet<(StorageRoot, Option<u32>)>,
    depth: u8,
) -> (bool, BTreeSet<Handle<GlobalVariable>>, BTreeSet<usize>) {
    let mut written_privates = BTreeSet::new();
    let mut written_ptr_args = BTreeSet::new();
    if depth >= 8 {
        return (
            call_ctrl || arg_taints.iter().any(|&t| t),
            written_privates,
            written_ptr_args,
        );
    }
    let callee = &module.functions[callee_h];
    let mut c_exprs = BTreeSet::new();
    for (h, expr) in callee.expressions.iter() {
        if let Expression::FunctionArgument(idx) = *expr {
            if arg_taints.get(idx as usize).copied().unwrap_or(false) {
                c_exprs.insert(h);
            }
        }
    }
    let mut c_storage: BTreeSet<(StorageRoot, Option<u32>)> = caller_storage
        .iter()
        .copied()
        .filter(|(root, _)| matches!(root, StorageRoot::Private(_)))
        .collect();
    let mut c_ret = false;
    let mut c_ret_fields = BTreeSet::new();

    loop {
        let prev = (
            c_exprs.len(),
            c_storage.len(),
            c_ret,
            c_ret_fields.len(),
            written_ptr_args.len(),
        );
        propagate_expr_taint(module, callee, &c_storage, &mut c_exprs);
        let _ = propagate_stmt_taint(
            module,
            callee,
            &callee.body,
            call_ctrl,
            depth + 1,
            &mut c_exprs,
            &mut c_storage,
            &mut c_ret,
            &mut c_ret_fields,
            &mut written_ptr_args,
        );
        let cur = (
            c_exprs.len(),
            c_storage.len(),
            c_ret,
            c_ret_fields.len(),
            written_ptr_args.len(),
        );
        if cur == prev {
            break;
        }
    }

    for (root, _) in c_storage {
        if let StorageRoot::Private(gv) = root {
            written_privates.insert(gv);
        }
    }
    let ret_tainted = c_ret || !c_ret_fields.is_empty();
    (ret_tainted, written_privates, written_ptr_args)
}

fn propagate_expr_taint(
    module: &Module,
    fun: &Function,
    tainted_storage: &BTreeSet<(StorageRoot, Option<u32>)>,
    tainted_exprs: &mut BTreeSet<Handle<Expression>>,
) {
    for (h, expr) in fun.expressions.iter() {
        if tainted_exprs.contains(&h) {
            continue;
        }
        let is_tainted = match expr {
            Expression::Load { pointer } => {
                let mut ptr_tainted = tainted_exprs.contains(pointer);
                if let Some((root, field, dyn_access)) =
                    resolve_storage_target(module, fun, *pointer)
                {
                    ptr_tainted = ptr_tainted
                        || tainted_storage.contains(&(root, None))
                        || dyn_access && tainted_storage.iter().any(|(r, _)| *r == root)
                        || field.is_some_and(|m| tainted_storage.contains(&(root, Some(m))))
                        || field.is_none() && tainted_storage.iter().any(|(r, _)| *r == root);
                }
                ptr_tainted
            }
            other => {
                let mut deps = VecDeque::new();
                push_expr_deps(other, &mut deps);
                deps.iter().any(|d| tainted_exprs.contains(d))
            }
        };
        if is_tainted {
            tainted_exprs.insert(h);
        }
    }
}

#[allow(clippy::too_many_arguments)]
fn propagate_stmt_taint(
    module: &Module,
    fun: &Function,
    block: &Block,
    ctrl_tainted: bool,
    depth: u8,
    tainted_exprs: &mut BTreeSet<Handle<Expression>>,
    tainted_storage: &mut BTreeSet<(StorageRoot, Option<u32>)>,
    tainted_return: &mut bool,
    tainted_ret_fields: &mut BTreeSet<u32>,
    tainted_ptr_args: &mut BTreeSet<usize>,
) -> ExitFlow {
    let mut eff_ctrl = ctrl_tainted;
    let mut flow = ExitFlow::default();
    for stmt in block.iter() {
        match stmt {
            Statement::Call {
                function,
                arguments,
                result,
            } => {
                let arg_taints: Vec<bool> = arguments
                    .iter()
                    .map(|a| tainted_exprs.contains(a))
                    .collect();
                let (ret_tainted, privates, ptr_args) =
                    summarize_call_taint(module, *function, &arg_taints, eff_ctrl, tainted_storage, depth);
                if let Some(res) = result {
                    if ret_tainted {
                        tainted_exprs.insert(*res);
                    }
                }
                for gv in privates {
                    tainted_storage.insert((StorageRoot::Private(gv), None));
                }
                for idx in ptr_args {
                    if let Some(&arg_h) = arguments.get(idx) {
                        if let Some((root, field, dyn_access)) =
                            resolve_storage_target(module, fun, arg_h)
                        {
                            tainted_storage.insert((root, if dyn_access { None } else { field }));
                        } else if let Some(pidx) = resolve_ptr_arg(fun, arg_h) {
                            tainted_ptr_args.insert(pidx);
                        }
                    }
                }
            }
            Statement::Store { pointer, value } => {
                let val_tainted =
                    eff_ctrl || tainted_exprs.contains(value) || tainted_exprs.contains(pointer);
                if val_tainted {
                    if let Some((root, field, dyn_access)) =
                        resolve_storage_target(module, fun, *pointer)
                    {
                        tainted_storage.insert((root, if dyn_access { None } else { field }));
                    } else if let Some(pidx) = resolve_ptr_arg(fun, *pointer) {
                        tainted_ptr_args.insert(pidx);
                    }
                }
            }
            Statement::Return { value: Some(v) } => {
                if eff_ctrl {
                    flow.tainted_return = true;
                    *tainted_return = true;
                } else if let Expression::Load { pointer } = fun.expressions[*v] {
                    if let Some((root, None, _)) = resolve_storage_target(module, fun, pointer) {
                        if tainted_storage.contains(&(root, None)) {
                            *tainted_return = true;
                        }
                        for (tr, f) in tainted_storage.iter() {
                            if *tr == root {
                                if let Some(m) = f {
                                    tainted_ret_fields.insert(*m);
                                }
                            }
                        }
                    } else if tainted_exprs.contains(v) {
                        *tainted_return = true;
                    }
                } else if let Expression::Compose { ref components, .. } = fun.expressions[*v] {
                    for (idx, c) in components.iter().enumerate() {
                        if tainted_exprs.contains(c) {
                            tainted_ret_fields.insert(idx as u32);
                        }
                    }
                } else if tainted_exprs.contains(v) {
                    *tainted_return = true;
                }
            }
            Statement::Return { value: None } => {
                if eff_ctrl {
                    flow.tainted_return = true;
                }
            }
            Statement::Break | Statement::Continue => {
                if eff_ctrl {
                    flow.tainted_loop_exit = true;
                }
            }
            Statement::If {
                condition,
                accept,
                reject,
            } => {
                let branch_ctrl = eff_ctrl || tainted_exprs.contains(condition);
                let f1 = propagate_stmt_taint(
                    module,
                    fun,
                    accept,
                    branch_ctrl,
                    depth,
                    tainted_exprs,
                    tainted_storage,
                    tainted_return,
                    tainted_ret_fields,
                    tainted_ptr_args,
                );
                let f2 = propagate_stmt_taint(
                    module,
                    fun,
                    reject,
                    branch_ctrl,
                    depth,
                    tainted_exprs,
                    tainted_storage,
                    tainted_return,
                    tainted_ret_fields,
                    tainted_ptr_args,
                );
                flow.merge(f1);
                flow.merge(f2);
                if f1.any() || f2.any() {
                    eff_ctrl = true;
                }
            }
            Statement::Switch { selector, cases } => {
                let branch_ctrl = eff_ctrl || tainted_exprs.contains(selector);
                let mut combined = ExitFlow::default();
                for c in cases {
                    combined.merge(propagate_stmt_taint(
                        module,
                        fun,
                        &c.body,
                        branch_ctrl,
                        depth,
                        tainted_exprs,
                        tainted_storage,
                        tainted_return,
                        tainted_ret_fields,
                        tainted_ptr_args,
                    ));
                }
                flow.merge(combined);
                if combined.any() {
                    eff_ctrl = true;
                }
            }
            Statement::Loop {
                body,
                continuing,
                break_if,
            } => {
                let mut loop_ctrl =
                    eff_ctrl || break_if.is_some_and(|cond| tainted_exprs.contains(&cond));
                let mut loop_ret = false;
                let mut loop_exit = false;
                for _ in 0..8 {
                    let prev = (
                        loop_ctrl,
                        tainted_exprs.len(),
                        tainted_storage.len(),
                        *tainted_return,
                        tainted_ret_fields.len(),
                    );
                    propagate_expr_taint(module, fun, tainted_storage, tainted_exprs);
                    let mut cond_tainted =
                        break_if.is_some_and(|cond| tainted_exprs.contains(&cond));
                    let fb = propagate_stmt_taint(
                        module,
                        fun,
                        body,
                        loop_ctrl,
                        depth,
                        tainted_exprs,
                        tainted_storage,
                        tainted_return,
                        tainted_ret_fields,
                        tainted_ptr_args,
                    );
                    propagate_expr_taint(module, fun, tainted_storage, tainted_exprs);
                    cond_tainted |= break_if.is_some_and(|cond| tainted_exprs.contains(&cond));
                    let fc = propagate_stmt_taint(
                        module,
                        fun,
                        continuing,
                        loop_ctrl || fb.tainted_loop_exit || cond_tainted,
                        depth,
                        tainted_exprs,
                        tainted_storage,
                        tainted_return,
                        tainted_ret_fields,
                        tainted_ptr_args,
                    );
                    loop_ret |= fb.tainted_return || fc.tainted_return;
                    if fb.tainted_loop_exit || fc.tainted_loop_exit || cond_tainted {
                        loop_exit = true;
                        loop_ctrl = true;
                    }
                    let cur = (
                        loop_ctrl,
                        tainted_exprs.len(),
                        tainted_storage.len(),
                        *tainted_return,
                        tainted_ret_fields.len(),
                    );
                    if cur == prev {
                        break;
                    }
                }
                // Consume loop exit locally; only tainted return propagates past the loop.
                flow.tainted_return |= loop_ret;
                if loop_exit || loop_ret {
                    eff_ctrl = true;
                }
            }
            Statement::Block(inner) => {
                let sub = propagate_stmt_taint(
                    module,
                    fun,
                    inner,
                    eff_ctrl,
                    depth,
                    tainted_exprs,
                    tainted_storage,
                    tainted_return,
                    tainted_ret_fields,
                    tainted_ptr_args,
                );
                flow.merge(sub);
                if sub.any() {
                    eff_ctrl = true;
                }
            }
            _ => {}
        }
    }
    flow
}

// --- Reflection extraction ---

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

// A single texture sampled in both VS and FS within one pipeline is not supported (fail-closed).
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
    live_locs: &BTreeSet<u32>,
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
            used_in_fragment: live_locs.contains(&location),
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
        return Err("fragment entry must return a single @location(0) vec4<f32> (MRT not supported)".to_string());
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
        let _ = write!(out, ",\"usesFragCoord\":{}", p.uses_frag_coord);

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
            let _ = write!(out, ",\"usedInFragment\":{}}}", a.used_in_fragment);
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
        assert!(!p.uses_frag_coord);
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
        let progs = transpile_all(wgsl, &req_one("vs_t", "fs_t")).expect("uvec2 param textureLoad should succeed");
        let glsl = &progs[0].fragment_glsl;
        assert!(glsl.contains("textureSize("), "{glsl}");
        assert!(glsl.contains("min("), "{glsl}");
        assert!(glsl.contains("texelFetch("), "{glsl}");
    }

    #[test]
    fn uses_frag_coord_and_used_in_fragment_detection() {
        let wgsl = r#"
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) uv: vec2<f32>,
    @location(1) color: vec4<f32>,
};
@vertex fn vs_t(@location(0) uv: vec4<f32>, @location(1) color: vec4<f32>) -> Out {
    var o: Out;
    o.pos = uv;
    o.uv = uv.xy;
    o.color = color;
    return o;
}
@fragment fn fs_no_pos(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(in.uv, 0.0, 1.0);
}
@fragment fn fs_with_pos(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(in.pos.xy, 0.0, 1.0) + in.color;
}
"#;
        let reqs = vec![
            PipelineReq {
                key: "vs_t:fs_no_pos".to_string(),
                vs_entry: "vs_t".to_string(),
                fs_entry: "fs_no_pos".to_string(),
            },
            PipelineReq {
                key: "vs_t:fs_with_pos".to_string(),
                vs_entry: "vs_t".to_string(),
                fs_entry: "fs_with_pos".to_string(),
            },
        ];
        let progs = transpile_all(wgsl, &reqs).expect("transpile should succeed");
        let no_pos = progs.iter().find(|p| p.key == "vs_t:fs_no_pos").unwrap();
        assert!(!no_pos.uses_frag_coord);
        assert!(no_pos.vertex_attribs[0].used_in_fragment);
        assert!(!no_pos.vertex_attribs[1].used_in_fragment);

        let with_pos = progs.iter().find(|p| p.key == "vs_t:fs_with_pos").unwrap();
        assert!(with_pos.uses_frag_coord);
        assert!(with_pos.vertex_attribs[0].used_in_fragment);
        assert!(with_pos.vertex_attribs[1].used_in_fragment);
    }

    #[test]
    fn reject_flat_varying_depending_on_vertex_index() {
        let wgsl = r#"
fn helper_vi(x: u32) -> u32 {
    return x + 1u;
}
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) @interpolate(flat) idx: u32,
};
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
    var o: Out;
    o.pos = r;
    o.idx = helper_vi(vi);
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(f32(in.idx));
}
"#;
        let err = transpile_all(wgsl, &req_one("vs_t", "fs_t")).err().expect("should reject flat vertex_index");
        assert!(err.contains("vertex_index"), "err={err}");
    }

    #[test]
    fn reject_flat_varying_via_private_global() {
        let wgsl = r#"
var<private> g_vi: u32;
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) @interpolate(flat) idx: u32,
};
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
    g_vi = vi;
    var o: Out;
    o.pos = r;
    o.idx = g_vi;
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(f32(in.idx));
}
"#;
        let err = transpile_all(wgsl, &req_one("vs_t", "fs_t")).err().expect("should reject private global taint");
        assert!(err.contains("vertex_index"), "err={err}");
    }

    #[test]
    fn reject_flat_varying_via_dynamic_array_index() {
        let wgsl = r#"
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) @interpolate(flat) idx: u32,
};
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
    var arr = array<u32, 2>(10u, 20u);
    var o: Out;
    o.pos = r;
    o.idx = arr[vi & 1u];
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(f32(in.idx));
}
"#;
        let err = transpile_all(wgsl, &req_one("vs_t", "fs_t")).err().expect("should reject dynamic array index taint");
        assert!(err.contains("vertex_index"), "err={err}");
    }

    #[test]
    fn reject_flat_varying_via_tainted_loop_break() {
        let wgsl = r#"
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) @interpolate(flat) idx: u32,
};
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
    var o: Out;
    o.pos = r;
    o.idx = 0u;
    loop {
        if (vi == 0u) {
            break;
        }
        o.idx = 1u;
        break;
    }
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(f32(in.idx));
}
"#;
        let err = transpile_all(wgsl, &req_one("vs_t", "fs_t")).err().expect("should reject tainted loop break");
        assert!(err.contains("vertex_index"), "err={err}");
    }

    #[test]
    fn live_inputs_dynamic_array_and_early_return() {
        let wgsl = r#"
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) v: vec4<f32>,
};
@vertex fn vs_t(@location(0) r: vec4<f32>, @location(1) selector: vec4<f32>) -> Out {
    var arr = array<vec4<f32>, 2>(r, vec4<f32>(1.0));
    if (selector.x != 0.0) {
        return Out(arr[u32(selector.y) & 1u], r);
    }
    return Out(r, r);
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return in.v;
}
"#;
        let progs = transpile_all(wgsl, &req_one("vs_t", "fs_t")).expect("transpile should succeed");
        assert!(progs[0].vertex_attribs[0].used_in_fragment);
        assert!(progs[0].vertex_attribs[1].used_in_fragment);
    }

    #[test]
    fn sample_level_gradient_tracks_live_inputs() {
        let wgsl = r#"
@group(0) @binding(0) var tex: texture_2d<f32>;
@group(0) @binding(1) var samp: sampler;
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) uv: vec2<f32>,
    @location(1) grad: vec2<f32>,
};
@vertex fn vs_t(@location(0) r: vec4<f32>, @location(1) g: vec4<f32>) -> Out {
    return Out(r, r.xy, g.xy);
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return textureSampleGrad(tex, samp, in.uv, in.grad, in.grad);
}
"#;
        let progs = transpile_all(wgsl, &req_one("vs_t", "fs_t")).expect("SampleGrad should succeed");
        assert!(progs[0].vertex_attribs[0].used_in_fragment);
        assert!(progs[0].vertex_attribs[1].used_in_fragment);
    }

    #[test]
    fn live_inputs_through_helper_call() {
        let wgsl = r#"
fn to_pos(p: vec4<f32>) -> vec4<f32> {
    return p * 2.0;
}
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) unused_v: vec4<f32>,
};
@vertex fn vs_t(@location(0) r: vec4<f32>, @location(1) unused: vec4<f32>) -> Out {
    var o: Out;
    o.pos = to_pos(r);
    o.unused_v = unused;
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(1.0);
}
"#;
        let progs = transpile_all(wgsl, &req_one("vs_t", "fs_t")).expect("transpile should succeed");
        assert!(progs[0].vertex_attribs[0].used_in_fragment);
        assert!(!progs[0].vertex_attribs[1].used_in_fragment);
    }

    #[test]
    fn reject_mrt_struct_input_and_unsupported_image_load() {
        let mrt = r#"
struct Out { @builtin(position) pos: vec4<f32> };
struct FragOut { @location(0) c0: vec4<f32>, @location(1) c1: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { return Out(r); }
@fragment fn fs_t(in: Out) -> FragOut { return FragOut(vec4<f32>(0.0), vec4<f32>(1.0)); }
"#;
        assert!(transpile_all(mrt, &req_one("vs_t", "fs_t")).err().unwrap().contains("MRT"));

        let struct_vs = r#"
struct VIn { @location(0) r: vec4<f32> };
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(v: VIn) -> Out { return Out(v.r); }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return vec4<f32>(0.0); }
"#;
        assert!(transpile_all(struct_vs, &req_one("vs_t", "fs_t")).err().unwrap().contains("struct vertex input"));

        let tex_arr = r#"
@group(0) @binding(0) var tex: texture_2d_array<f32>;
struct Out { @builtin(position) pos: vec4<f32> };
@vertex fn vs_t(@location(0) r: vec4<f32>) -> Out { return Out(r); }
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> { return textureLoad(tex, vec2<i32>(0, 0), 0, 0); }
"#;
        assert!(transpile_all(tex_arr, &req_one("vs_t", "fs_t")).err().unwrap().contains("unsupported ImageLoad"));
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
        assert_eq!(encode_programs_json(&a), encode_programs_json(&b));
        assert_eq!(a[0].uniform_blocks.len(), 2);
        assert!(a[0].uniform_blocks[0].in_vertex || a[0].uniform_blocks[1].in_vertex);
        assert!(a[0].uniform_blocks[0].in_fragment || a[0].uniform_blocks[1].in_fragment);
        assert_eq!(a[0].uniform_blocks[0].binding_point, a[0].uniform_blocks[1].binding_point);
    }

    #[test]
    fn reject_flat_varying_via_nested_block_and_loop_iter() {
        let nested = r#"
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) @interpolate(flat) idx: u32,
};
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
    var o: Out;
    o.pos = r;
    o.idx = 0u;
    loop {
        if (r.x > 0.0) {
            if (vi == 0u) {
                break;
            }
        }
        o.idx = 1u;
        break;
    }
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(f32(in.idx));
}
"#;
        assert!(transpile_all(nested, &req_one("vs_t", "fs_t")).err().unwrap().contains("vertex_index"));

        let cross_iter = r#"
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) @interpolate(flat) idx: u32,
};
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
    var o: Out;
    o.pos = r;
    o.idx = 0u;
    for (var i = 0u; i < 2u; i += 1u) {
        if (i == 1u) {
            o.idx = 1u;
        }
        if (vi == 0u) {
            break;
        }
    }
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(f32(in.idx));
}
"#;
        assert!(transpile_all(cross_iter, &req_one("vs_t", "fs_t")).err().unwrap().contains("vertex_index"));
    }

    #[test]
    fn reject_flat_varying_via_interprocedural_private_and_ptr() {
        let priv_helper = r#"
var<private> g_vi: u32;
fn set_g(x: u32) {
    g_vi = x;
}
fn read_g() -> u32 {
    return g_vi;
}
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) @interpolate(flat) idx: u32,
};
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
    set_g(vi);
    var o: Out;
    o.pos = r;
    o.idx = read_g();
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(f32(in.idx));
}
"#;
        assert!(transpile_all(priv_helper, &req_one("vs_t", "fs_t")).err().unwrap().contains("vertex_index"));

        let ptr_helper = r#"
fn write_ptr(p: ptr<function, u32>, x: u32) {
    *p = x;
}
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) @interpolate(flat) idx: u32,
};
@vertex fn vs_t(@builtin(vertex_index) vi: u32, @location(0) r: vec4<f32>) -> Out {
    var local_v: u32 = 0u;
    write_ptr(&local_v, vi);
    var o: Out;
    o.pos = r;
    o.idx = local_v;
    return o;
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return vec4<f32>(f32(in.idx));
}
"#;
        assert!(transpile_all(ptr_helper, &req_one("vs_t", "fs_t")).err().unwrap().contains("vertex_index"));
    }

    #[test]
    fn live_inputs_nested_block_and_loop_cross_iter() {
        let wgsl = r#"
struct Out {
    @builtin(position) pos: vec4<f32>,
    @location(0) v: vec4<f32>,
};
@vertex fn vs_t(@location(0) r: vec4<f32>, @location(1) gate: vec4<f32>) -> Out {
    var out_v = vec4<f32>(0.0);
    for (var i = 0u; i < 2u; i += 1u) {
        if (i == 1u) {
            out_v = r;
        }
        if (gate.x > 0.0) {
            break;
        }
    }
    return Out(r, out_v);
}
@fragment fn fs_t(in: Out) -> @location(0) vec4<f32> {
    return in.v;
}
"#;
        let progs = transpile_all(wgsl, &req_one("vs_t", "fs_t")).expect("transpile should succeed");
        assert!(progs[0].vertex_attribs[0].used_in_fragment);
        assert!(progs[0].vertex_attribs[1].used_in_fragment);
    }

    #[test]
    fn json_escape_control_chars() {
        let mut s = String::new();
        push_json_str(&mut s, "a\"b\\c\n\r\t\x08\x0c\x01");
        assert_eq!(s, "\"a\\\"b\\\\c\\n\\r\\t\\b\\f\\u0001\"");
    }
}
