use std::collections::{BTreeMap, BTreeSet, VecDeque};
use std::env;
use std::fmt::Write as _;
use std::fs;
use std::io::{self, Read};
use std::process;

use naga::back::glsl;
use naga::compact::{compact, KeepUnused};
use naga::proc::{BoundsCheckPolicies, BoundsCheckPolicy, Layouter};
use naga::valid::{Capabilities, ValidationFlags, Validator};
use naga::{
    Arena, BinaryOperator, Binding, Block, BuiltIn, Expression, Function, GlobalVariable, Handle,
    ImageClass, ImageDimension, ImageQuery, Interpolation, Literal, MathFunction, Module, Range,
    SampleLevel, Scalar, ScalarKind, ShaderStage, Span, Statement, Type, TypeInner, VectorSize,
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
    fields: Vec<UniformFieldOut>,
}

struct SamplerOut {
    group: u32,
    binding: u32,
    sampler_group: i64,
    sampler_binding: i64,
    uniform_name: String,
    needs_sampler: bool,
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
    let fragment_outputs = collect_fragment_outputs(&fs)?;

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

fn clamp_module_image_loads(module: &mut Module) -> Result<(), String> {
    let mut needs_clamp = false;
    for (_, fun) in module.functions.iter() {
        if has_unclamped_2d_load(module, fun) {
            needs_clamp = true;
            break;
        }
    }
    if !needs_clamp {
        for ep in &module.entry_points {
            if has_unclamped_2d_load(module, &ep.function) {
                needs_clamp = true;
                break;
            }
        }
    }
    if !needs_clamp {
        return Ok(());
    }

    let vec2_i32_ty = module.types.insert(
        Type {
            name: None,
            inner: TypeInner::Vector {
                size: VectorSize::Bi,
                scalar: Scalar::I32,
            },
        },
        Span::UNDEFINED,
    );

    let mut img_is_2d_sampled = BTreeSet::new();
    for (h, gv) in module.global_variables.iter() {
        if let TypeInner::Image {
            dim: ImageDimension::D2,
            arrayed: false,
            class: ImageClass::Sampled { multi: false, .. },
        } = module.types[gv.ty].inner
        {
            img_is_2d_sampled.insert(h);
        }
    }

    let handles: Vec<Handle<Function>> = module.functions.iter().map(|(h, _)| h).collect();
    for fh in handles {
        let mut fun = module.functions[fh].clone();
        clamp_function_image_loads(&mut fun, vec2_i32_ty, &img_is_2d_sampled);
        module.functions[fh] = fun;
    }
    for ep in &mut module.entry_points {
        clamp_function_image_loads(&mut ep.function, vec2_i32_ty, &img_is_2d_sampled);
    }
    Ok(())
}

fn has_unclamped_2d_load(module: &Module, fun: &Function) -> bool {
    for (_, expr) in fun.expressions.iter() {
        if let Expression::ImageLoad {
            image,
            array_index: None,
            sample: None,
            level: Some(_),
            ..
        } = *expr
        {
            if is_2d_sampled_image_expr(module, fun, image) {
                return true;
            }
        }
    }
    false
}

fn is_2d_sampled_image_expr(module: &Module, fun: &Function, image: Handle<Expression>) -> bool {
    match fun.expressions[image] {
        Expression::GlobalVariable(gv) => matches!(
            module.types[module.global_variables[gv].ty].inner,
            TypeInner::Image {
                dim: ImageDimension::D2,
                arrayed: false,
                class: ImageClass::Sampled { multi: false, .. },
            }
        ),
        Expression::FunctionArgument(idx) => {
            if let Some(arg) = fun.arguments.get(idx as usize) {
                matches!(
                    module.types[arg.ty].inner,
                    TypeInner::Image {
                        dim: ImageDimension::D2,
                        arrayed: false,
                        class: ImageClass::Sampled { multi: false, .. },
                    }
                )
            } else {
                false
            }
        }
        _ => false,
    }
}

fn clamp_function_image_loads(
    fun: &mut Function,
    vec2_i32_ty: Handle<Type>,
    img_globals: &BTreeSet<Handle<GlobalVariable>>,
) {
    if !fun.expressions.iter().any(|(_, expr)| {
        matches!(
            *expr,
            Expression::ImageLoad {
                array_index: None,
                sample: None,
                level: Some(_),
                ..
            }
        )
    }) {
        return;
    }

    let old_exprs = std::mem::take(&mut fun.expressions);
    let mut new_exprs: Arena<Expression> = Arena::new();
    let zero_s = new_exprs.append(Expression::Literal(Literal::I32(0)), Span::UNDEFINED);
    let one_s = new_exprs.append(Expression::Literal(Literal::I32(1)), Span::UNDEFINED);

    let mut map: BTreeMap<Handle<Expression>, Handle<Expression>> = BTreeMap::new();
    let mut emit_first: BTreeMap<Handle<Expression>, Handle<Expression>> = BTreeMap::new();

    for (old_h, old_expr) in old_exprs.iter() {
        let span = old_exprs.get_span(old_h);
        let mapped_expr = remap_expr(old_expr, &map);
        let clamp_target = match mapped_expr {
            Expression::ImageLoad {
                image,
                coordinate,
                array_index: None,
                sample: None,
                level: Some(lvl),
            } => {
                let is_2d = match new_exprs[image] {
                    Expression::GlobalVariable(gv) => img_globals.contains(&gv),
                    _ => false,
                };
                if is_2d {
                    Some((image, coordinate, lvl))
                } else {
                    None
                }
            }
            _ => None,
        };

        if let Some((image, coordinate, lvl)) = clamp_target {
            let zero_v = new_exprs.append(
                Expression::Compose {
                    ty: vec2_i32_ty,
                    components: vec![zero_s, zero_s],
                },
                span,
            );
            let one_v = new_exprs.append(
                Expression::Compose {
                    ty: vec2_i32_ty,
                    components: vec![one_s, one_s],
                },
                span,
            );
            let size_u = new_exprs.append(
                Expression::ImageQuery {
                    image,
                    query: ImageQuery::Size { level: Some(lvl) },
                },
                span,
            );
            let size_i = new_exprs.append(
                Expression::As {
                    expr: size_u,
                    kind: ScalarKind::Sint,
                    convert: Some(4),
                },
                span,
            );
            let max_v = new_exprs.append(
                Expression::Binary {
                    op: BinaryOperator::Subtract,
                    left: size_i,
                    right: one_v,
                },
                span,
            );
            let clamped = new_exprs.append(
                Expression::Math {
                    fun: MathFunction::Clamp,
                    arg: coordinate,
                    arg1: Some(zero_v),
                    arg2: Some(max_v),
                    arg3: None,
                },
                span,
            );
            let new_load = new_exprs.append(
                Expression::ImageLoad {
                    image,
                    coordinate: clamped,
                    array_index: None,
                    sample: None,
                    level: Some(lvl),
                },
                span,
            );
            emit_first.insert(old_h, zero_v);
            map.insert(old_h, new_load);
        } else {
            let new_h = new_exprs.append(mapped_expr, span);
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
    remap_block(&mut fun.body, &map, &emit_first);
}

fn remap_expr(expr: &Expression, map: &BTreeMap<Handle<Expression>, Handle<Expression>>) -> Expression {
    let m = |h: Handle<Expression>| map[&h];
    match expr.clone() {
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
        other => other,
    }
}

fn remap_block(
    block: &mut Block,
    map: &BTreeMap<Handle<Expression>, Handle<Expression>>,
    emit_first: &BTreeMap<Handle<Expression>, Handle<Expression>>,
) {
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
                remap_block(&mut inner, map, emit_first);
                Statement::Block(inner)
            }
            Statement::If {
                condition,
                mut accept,
                mut reject,
            } => {
                remap_block(&mut accept, map, emit_first);
                remap_block(&mut reject, map, emit_first);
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
                    remap_block(&mut case.body, map, emit_first);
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
                remap_block(&mut body, map, emit_first);
                remap_block(&mut continuing, map, emit_first);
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
            other => other,
        };
        out.push(mapped, span);
    }
    *block = out;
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
            if let naga::SampleLevel::Exact(e) | naga::SampleLevel::Bias(e) = level {
                work.push_back(*e);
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
        _ => {}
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
                        // Track whole-struct consumption separately below.
                        whole_arg_used.insert((h, arg_idx));
                    } else {
                        record_fs_binding(&arg.binding, &mut uses_frag_coord, &mut live_locs);
                    }
                }
            }
            _ => {}
        }
    }

    // Check if any live expression consumes a whole struct argument directly
    // (not just via AccessIndex). If so, conservatively mark all its members live.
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

// Track which vertex inputs (arg_idx, Option<member_idx>) affect outputs that
// are either @builtin(position) or consumed by the fragment shader.
fn analyze_vertex_live_inputs(
    module: &Module,
    vs_fn: &Function,
    fs_live_locs: &BTreeSet<u32>,
) -> Result<BTreeSet<u32>, String> {
    let mut live_fields: BTreeSet<(Handle<naga::LocalVariable>, Option<u32>)> = BTreeSet::new();
    let mut live_exprs = BTreeSet::new();
    let mut work_exprs = VecDeque::new();

    // Seed from return statement values matching @builtin(position) or fs_live_locs.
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
                if let Expression::LocalVariable(lv) = vs_fn.expressions[pointer] {
                    for &m in &ret_members_live {
                        live_fields.insert((lv, Some(m)));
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

    // Backward fixed-point across stores, control-flow conditions, and expressions.
    let mut live_locals_all = BTreeSet::new();
    loop {
        let prev_exprs = live_exprs.len();
        let prev_fields = live_fields.len();
        let prev_locals = live_locals_all.len();

        while let Some(h) = work_exprs.pop_front() {
            if !live_exprs.insert(h) {
                continue;
            }
            match vs_fn.expressions[h] {
                Expression::Load { pointer } => {
                    if let Some((lv, field)) = resolve_local_target(vs_fn, pointer) {
                        if let Some(m) = field {
                            live_fields.insert((lv, Some(m)));
                        } else {
                            live_locals_all.insert(lv);
                            live_fields.insert((lv, None));
                        }
                    } else {
                        work_exprs.push_back(pointer);
                    }
                }
                _ => push_expr_deps(&vs_fn.expressions[h], &mut work_exprs),
            }
        }

        collect_live_store_deps(
            vs_fn,
            &vs_fn.body,
            &[],
            &live_fields,
            &live_locals_all,
            &live_exprs,
            &mut work_exprs,
        );

        if work_exprs.is_empty()
            && live_exprs.len() == prev_exprs
            && live_fields.len() == prev_fields
            && live_locals_all.len() == prev_locals
        {
            break;
        }
    }

    // Map live expressions back to @location input indices.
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

fn resolve_local_target(
    fun: &Function,
    ptr: Handle<Expression>,
) -> Option<(Handle<naga::LocalVariable>, Option<u32>)> {
    match fun.expressions[ptr] {
        Expression::LocalVariable(lv) => Some((lv, None)),
        Expression::AccessIndex { base, index } => match fun.expressions[base] {
            Expression::LocalVariable(lv) => Some((lv, Some(index))),
            _ => resolve_local_target(fun, base).map(|(lv, f)| (lv, f)),
        },
        Expression::Access { base, .. } => resolve_local_target(fun, base),
        _ => None,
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

fn collect_live_store_deps(
    fun: &Function,
    block: &Block,
    ctrl_conds: &[Handle<Expression>],
    live_fields: &BTreeSet<(Handle<naga::LocalVariable>, Option<u32>)>,
    live_locals_all: &BTreeSet<Handle<naga::LocalVariable>>,
    live_exprs: &BTreeSet<Handle<Expression>>,
    work: &mut VecDeque<Handle<Expression>>,
) {
    for stmt in block.iter() {
        match stmt {
            Statement::Store { pointer, value } => {
                if let Some((lv, field)) = resolve_local_target(fun, *pointer) {
                    let is_live = live_locals_all.contains(&lv)
                        || live_fields.contains(&(lv, None))
                        || field.is_some_and(|m| live_fields.contains(&(lv, Some(m))))
                        || field.is_none()
                            && live_fields.iter().any(|(flv, _)| *flv == lv);
                    if is_live {
                        enqueue_if_new(*value, live_exprs, work);
                        if matches!(fun.expressions[*pointer], Expression::Access { .. }) {
                            enqueue_if_new(*pointer, live_exprs, work);
                        }
                        for &c in ctrl_conds {
                            enqueue_if_new(c, live_exprs, work);
                        }
                    }
                }
            }
            Statement::If {
                condition,
                accept,
                reject,
            } => {
                let mut next = ctrl_conds.to_vec();
                next.push(*condition);
                collect_live_store_deps(fun, accept, &next, live_fields, live_locals_all, live_exprs, work);
                collect_live_store_deps(fun, reject, &next, live_fields, live_locals_all, live_exprs, work);
            }
            Statement::Switch { selector, cases } => {
                let mut next = ctrl_conds.to_vec();
                next.push(*selector);
                for c in cases {
                    collect_live_store_deps(fun, &c.body, &next, live_fields, live_locals_all, live_exprs, work);
                }
            }
            Statement::Loop {
                body,
                continuing,
                break_if,
            } => {
                let mut next = ctrl_conds.to_vec();
                if let Some(cond) = break_if {
                    next.push(*cond);
                }
                collect_live_store_deps(fun, body, &next, live_fields, live_locals_all, live_exprs, work);
                collect_live_store_deps(fun, continuing, &next, live_fields, live_locals_all, live_exprs, work);
            }
            Statement::Block(inner) => {
                collect_live_store_deps(fun, inner, ctrl_conds, live_fields, live_locals_all, live_exprs, work);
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
                    for &c in ctrl_conds {
                        enqueue_if_new(c, live_exprs, work);
                    }
                }
            }
            _ => {}
        }
    }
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

    let mut tainted_locals: BTreeSet<(Handle<naga::LocalVariable>, Option<u32>)> = BTreeSet::new();
    let mut tainted_return = false;
    let mut tainted_ret_fields: BTreeSet<u32> = BTreeSet::new();

    loop {
        let prev = (
            tainted_exprs.len(),
            tainted_locals.len(),
            tainted_return,
            tainted_ret_fields.len(),
        );
        propagate_expr_taint(vs_fn, &tainted_locals, &mut tainted_exprs);
        propagate_stmt_taint(
            vs_fn,
            &vs_fn.body,
            false,
            &mut tainted_exprs,
            &mut tainted_locals,
            &mut tainted_return,
            &mut tainted_ret_fields,
        );
        let cur = (
            tainted_exprs.len(),
            tainted_locals.len(),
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

fn propagate_expr_taint(
    fun: &Function,
    tainted_locals: &BTreeSet<(Handle<naga::LocalVariable>, Option<u32>)>,
    tainted_exprs: &mut BTreeSet<Handle<Expression>>,
) {
    for (h, expr) in fun.expressions.iter() {
        if tainted_exprs.contains(&h) {
            continue;
        }
        let is_tainted = match expr {
            Expression::Load { pointer } => {
                if let Some((lv, field)) = resolve_local_target(fun, *pointer) {
                    tainted_locals.contains(&(lv, None))
                        || field.is_some_and(|m| tainted_locals.contains(&(lv, Some(m))))
                        || field.is_none()
                            && tainted_locals.iter().any(|(tlv, _)| *tlv == lv)
                } else {
                    tainted_exprs.contains(pointer)
                }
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

fn propagate_stmt_taint(
    fun: &Function,
    block: &Block,
    ctrl_tainted: bool,
    tainted_exprs: &mut BTreeSet<Handle<Expression>>,
    tainted_locals: &mut BTreeSet<(Handle<naga::LocalVariable>, Option<u32>)>,
    tainted_return: &mut bool,
    tainted_ret_fields: &mut BTreeSet<u32>,
) {
    for stmt in block.iter() {
        match stmt {
            Statement::Call {
                arguments,
                result: Some(res),
                ..
            } => {
                if ctrl_tainted || arguments.iter().any(|a| tainted_exprs.contains(a)) {
                    tainted_exprs.insert(*res);
                }
            }
            Statement::Store { pointer, value } => {
                let val_tainted = ctrl_tainted || tainted_exprs.contains(value);
                if val_tainted {
                    if let Some((lv, field)) = resolve_local_target(fun, *pointer) {
                        tainted_locals.insert((lv, field));
                    }
                }
            }
            Statement::Return { value: Some(v) } => {
                if ctrl_tainted {
                    *tainted_return = true;
                } else if let Expression::Load { pointer } = fun.expressions[*v] {
                    if let Some((lv, None)) = resolve_local_target(fun, pointer) {
                        if tainted_locals.contains(&(lv, None)) {
                            *tainted_return = true;
                        }
                        for (tlv, f) in tainted_locals.iter() {
                            if *tlv == lv {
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
            Statement::If {
                condition,
                accept,
                reject,
            } => {
                let next = ctrl_tainted || tainted_exprs.contains(condition);
                propagate_stmt_taint(
                    fun,
                    accept,
                    next,
                    tainted_exprs,
                    tainted_locals,
                    tainted_return,
                    tainted_ret_fields,
                );
                propagate_stmt_taint(
                    fun,
                    reject,
                    next,
                    tainted_exprs,
                    tainted_locals,
                    tainted_return,
                    tainted_ret_fields,
                );
            }
            Statement::Switch { selector, cases } => {
                let next = ctrl_tainted || tainted_exprs.contains(selector);
                for c in cases {
                    propagate_stmt_taint(
                        fun,
                        &c.body,
                        next,
                        tainted_exprs,
                        tainted_locals,
                        tainted_return,
                        tainted_ret_fields,
                    );
                }
            }
            Statement::Loop {
                body,
                continuing,
                break_if,
            } => {
                let next =
                    ctrl_tainted || break_if.is_some_and(|cond| tainted_exprs.contains(&cond));
                propagate_stmt_taint(
                    fun,
                    body,
                    next,
                    tainted_exprs,
                    tainted_locals,
                    tainted_return,
                    tainted_ret_fields,
                );
                propagate_stmt_taint(
                    fun,
                    continuing,
                    next,
                    tainted_exprs,
                    tainted_locals,
                    tainted_return,
                    tainted_ret_fields,
                );
            }
            Statement::Block(inner) => {
                propagate_stmt_taint(
                    fun,
                    inner,
                    ctrl_tainted,
                    tainted_exprs,
                    tainted_locals,
                    tainted_return,
                    tainted_ret_fields,
                );
            }
            _ => {}
        }
    }
}

// --- Reflection extraction ---

fn collect_uniform_blocks(vs: &StageOutput, fs: &StageOutput) -> Result<Vec<UniformBlockOut>, String> {
    // Naga appends stage suffixes (e.g. VP_block_0Vertex / VP_block_0Fragment),
    // so both blocks may coexist in a linked WebGL2 program and share the same
    // uniform block binding point per (group, binding).
    let mut blocks: BTreeMap<(u32, u32, String), UniformBlockOut> = BTreeMap::new();
    let mut binding_points: BTreeMap<(u32, u32), usize> = BTreeMap::new();
    for stage in [vs, fs] {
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
            let next_bp = binding_points.len();
            let bp = *binding_points.entry((group, binding)).or_insert(next_bp);
            let key = (group, binding, block_name.clone());
            if let Some(existing) = blocks.get(&key) {
                if existing.min_byte_size != min_byte_size {
                    return Err(format!(
                        "uniform block {block_name} @group({group}) @binding({binding}) size mismatch across stages: {} vs {min_byte_size}",
                        existing.min_byte_size
                    ));
                }
            } else {
                blocks.insert(
                    key,
                    UniformBlockOut {
                        group,
                        binding,
                        block_name: block_name.clone(),
                        binding_point: bp,
                        min_byte_size,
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

fn collect_samplers(vs: &StageOutput, fs: &StageOutput) -> Result<Vec<SamplerOut>, String> {
    let mut out_map: BTreeMap<(u32, u32), SamplerOut> = BTreeMap::new();
    for stage in [vs, fs] {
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
                if prev.uniform_name != *uniform_name
                    || prev.sampler_group != sg
                    || prev.sampler_binding != sb
                {
                    return Err(format!(
                        "texture @group({}) @binding({}) conflicting reflection across stages",
                        trb.group, trb.binding
                    ));
                }
            } else {
                out_map.insert(
                    key,
                    SamplerOut {
                        group: trb.group,
                        binding: trb.binding,
                        sampler_group: sg,
                        sampler_binding: sb,
                        uniform_name: uniform_name.clone(),
                        needs_sampler,
                    },
                );
            }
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
    for arg in &vs_fn.arguments {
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

fn collect_fragment_outputs(fs: &StageOutput) -> Result<Vec<FragmentOutputOut>, String> {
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
                ",\"bindingPoint\":{},\"minByteSize\":{},\"fields\":[",
                b.binding_point, b.min_byte_size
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
            let _ = write!(out, ",\"needsSampler\":{}}}", s.needs_sampler);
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
        let reqs = vec![PipelineReq {
            key: "vs_t:fs_t".to_string(),
            vs_entry: "vs_t".to_string(),
            fs_entry: "fs_t".to_string(),
        }];
        let progs = transpile_all(wgsl, &reqs).expect("transpile should succeed");
        let p = &progs[0];
        assert!(!p.uses_frag_coord);
        assert!(p.fragment_glsl.contains("min(max("), "{}", p.fragment_glsl);
        assert!(p.fragment_glsl.contains("textureSize("), "{}", p.fragment_glsl);
        assert!(p.fragment_glsl.contains("texelFetch("), "{}", p.fragment_glsl);
        assert_eq!(p.samplers.len(), 1);
        assert!(!p.samplers[0].needs_sampler);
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
        let reqs = vec![PipelineReq {
            key: "vs_t:fs_t".to_string(),
            vs_entry: "vs_t".to_string(),
            fs_entry: "fs_t".to_string(),
        }];
        let err = transpile_all(wgsl, &reqs).err().expect("should reject flat vertex_index");
        assert!(err.contains("vertex_index"), "err={err}");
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
        let reqs = vec![PipelineReq {
            key: "vs_t:fs_t".to_string(),
            vs_entry: "vs_t".to_string(),
            fs_entry: "fs_t".to_string(),
        }];
        let progs = transpile_all(wgsl, &reqs).expect("transpile should succeed");
        assert!(progs[0].vertex_attribs[0].used_in_fragment);
        assert!(!progs[0].vertex_attribs[1].used_in_fragment);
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
        let reqs = vec![PipelineReq {
            key: "vs_t:fs_t".to_string(),
            vs_entry: "vs_t".to_string(),
            fs_entry: "fs_t".to_string(),
        }];
        let a = encode_programs_json(&transpile_all(wgsl, &reqs).unwrap());
        let b = encode_programs_json(&transpile_all(wgsl, &reqs).unwrap());
        assert_eq!(a, b);
    }

    #[test]
    fn json_escape_control_chars() {
        let mut s = String::new();
        push_json_str(&mut s, "a\"b\\c\n\r\t\x08\x0c\x01");
        assert_eq!(s, "\"a\\\"b\\\\c\\n\\r\\t\\b\\f\\u0001\"");
    }
}
