use std::collections::BTreeSet;
use std::env;
use std::fmt::Write as _;
use std::fs;
use std::io::{self, Read};
use std::process;

use naga::back::spv;
use naga::compact::{compact, KeepUnused};
use naga::proc::{BoundsCheckPolicies, BoundsCheckPolicy};
use naga::valid::{Capabilities, ModuleInfo, ValidationFlags, Validator};
use naga::{FastHashSet, Module, ResourceBinding, ShaderStage};

struct EntryReq {
    stage: ShaderStage,
    stage_name: &'static str,
    entry: String,
    canonical_key: String,
}

struct ModuleOut {
    stage_name: &'static str,
    entry: String,
    canonical_key: String,
    words: Vec<u32>,
}

fn main() {
    if let Err(err) = run() {
        eprintln!("wgsl2spv_naga_driver: {err}");
        process::exit(1);
    }
}

fn run() -> Result<(), String> {
    let raw_args: Vec<String> = env::args().skip(1).collect();
    let mut binding_pairs: Vec<(u32, u32)> = Vec::new();
    let mut positional: Vec<String> = Vec::new();

    let mut i = 0;
    while i < raw_args.len() {
        if raw_args[i] == "--bindings" {
            i += 1;
            if i >= raw_args.len() {
                return Err("--bindings requires a comma-separated group:binding list".to_string());
            }
            binding_pairs = parse_bindings(&raw_args[i])?;
        } else {
            positional.push(raw_args[i].clone());
        }
        i += 1;
    }

    if positional.len() < 2 {
        return Err(
            "usage: wgsl2spv_naga_driver [--bindings g:b,...] <wgsl-path|-> <stage:entry>..."
                .to_string(),
        );
    }
    if binding_pairs.is_empty() {
        return Err("--bindings must specify at least one group:binding mapping".to_string());
    }

    let wgsl = if positional[0] == "-" {
        let mut buf = String::new();
        io::stdin()
            .read_to_string(&mut buf)
            .map_err(|e| format!("read stdin: {e}"))?;
        buf
    } else {
        fs::read_to_string(&positional[0]).map_err(|e| format!("read {}: {e}", positional[0]))?
    };

    let mut reqs = Vec::with_capacity(positional.len() - 1);
    let mut seen_keys = BTreeSet::new();
    for arg in &positional[1..] {
        let req = parse_entry_req(arg)?;
        if !seen_keys.insert(req.canonical_key.clone()) {
            return Err(format!("duplicate entry request {:?}", req.canonical_key));
        }
        reqs.push(req);
    }
    reqs.sort_by(|a, b| a.canonical_key.cmp(&b.canonical_key));

    let base = naga::front::wgsl::parse_str(&wgsl).map_err(|e| format!("parse WGSL: {e}"))?;
    validate_module(&base)?;

    let binding_map = build_binding_map(&binding_pairs);
    let mut modules = Vec::with_capacity(reqs.len());
    for req in &reqs {
        modules.push(compile_entry(&base, req, &binding_map)?);
    }
    modules.sort_by(|a, b| a.canonical_key.cmp(&b.canonical_key));

    print!("{}", encode_modules_json(&modules));
    Ok(())
}

fn parse_bindings(raw: &str) -> Result<Vec<(u32, u32)>, String> {
    let mut out = Vec::new();
    let mut seen = BTreeSet::new();
    for item in raw.split(',') {
        let trimmed = item.trim();
        if trimmed.is_empty() {
            return Err(format!("empty entry in --bindings {raw:?}"));
        }
        let (g_raw, b_raw) = trimmed
            .split_once(':')
            .ok_or_else(|| format!("invalid binding {trimmed:?}: expected group:binding"))?;
        let group: u32 = g_raw
            .parse()
            .map_err(|e| format!("invalid group in binding {trimmed:?}: {e}"))?;
        let binding: u32 = b_raw
            .parse()
            .map_err(|e| format!("invalid binding index in {trimmed:?}: {e}"))?;
        if !seen.insert((group, binding)) {
            return Err(format!("duplicate binding {group}:{binding} in --bindings"));
        }
        out.push((group, binding));
    }
    out.sort_unstable();
    Ok(out)
}

fn parse_entry_req(raw: &str) -> Result<EntryReq, String> {
    let (stage_raw, entry) = raw
        .split_once(':')
        .ok_or_else(|| format!("invalid entry arg {raw:?}: expected stage:entry"))?;
    if entry.is_empty() {
        return Err(format!("invalid entry arg {raw:?}: empty entry name"));
    }
    let (stage, stage_name) = match stage_raw {
        "vertex" => (ShaderStage::Vertex, "vertex"),
        "fragment" => (ShaderStage::Fragment, "fragment"),
        other => {
            return Err(format!(
                "unsupported shader stage {other:?} in {raw:?}: expected vertex or fragment"
            ));
        }
    };
    Ok(EntryReq {
        stage,
        stage_name,
        entry: entry.to_string(),
        canonical_key: format!("{stage_name}:{entry}"),
    })
}

fn validate_module(module: &Module) -> Result<ModuleInfo, String> {
    Validator::new(ValidationFlags::all(), Capabilities::empty())
        .validate(module)
        .map_err(|e| format!("validation failed: {e}"))
}

fn build_binding_map(pairs: &[(u32, u32)]) -> spv::BindingMap {
    let mut map = spv::BindingMap::new();
    for &(group, binding) in pairs {
        map.insert(
            ResourceBinding { group, binding },
            spv::BindingInfo {
                descriptor_set: group,
                binding,
                binding_array_size: None,
            },
        );
    }
    map
}

fn compile_entry(
    base: &Module,
    req: &EntryReq,
    binding_map: &spv::BindingMap,
) -> Result<ModuleOut, String> {
    let mut stage_mod = base.clone();
    stage_mod
        .entry_points
        .retain(|ep| ep.stage == req.stage && ep.name == req.entry);
    if stage_mod.entry_points.len() != 1 {
        return Err(format!(
            "entry point {} not found (matched {})",
            req.canonical_key,
            stage_mod.entry_points.len()
        ));
    }

    compact(&mut stage_mod, KeepUnused::No);
    // Re-validate after compact() so ModuleInfo matches the compacted arena indices.
    let stage_info = validate_module(&stage_mod)?;

    let mut caps = FastHashSet::default();
    caps.insert(spirv::Capability::Shader);
    caps.insert(spirv::Capability::ImageQuery);

    // Explicitly construct every field (never Options::default()):
    // - clear ADJUST_COORDINATE_SPACE so negative-height viewport does not double-flip Y
    // - clear LABEL_VARYINGS and DEBUG for deterministic debug/release output
    // - enforce WGSL-aligned safe bounds check policies
    let options = spv::Options {
        lang_version: (1, 5),
        flags: spv::WriterFlags::CLAMP_FRAG_DEPTH,
        fake_missing_bindings: false,
        binding_map: binding_map.clone(),
        capabilities: Some(caps),
        bounds_check_policies: BoundsCheckPolicies {
            index: BoundsCheckPolicy::Restrict,
            buffer: BoundsCheckPolicy::Restrict,
            image_load: BoundsCheckPolicy::ReadZeroSkipWrite,
            binding_array: BoundsCheckPolicy::Restrict,
        },
        zero_initialize_workgroup_memory: spv::ZeroInitializeWorkgroupMemoryMode::Polyfill,
        force_loop_bounding: true,
        ray_query_initialization_tracking: false,
        use_storage_input_output_16: false,
        debug_info: None,
        task_dispatch_limits: None,
        mesh_shader_primitive_indices_clamp: false,
    };

    let pipeline_options = spv::PipelineOptions {
        shader_stage: req.stage,
        entry_point: req.entry.clone(),
    };

    let words = spv::write_vec(&stage_mod, &stage_info, &options, Some(&pipeline_options))
        .map_err(|e| format!("emit SPIR-V for {}: {e}", req.canonical_key))?;

    Ok(ModuleOut {
        stage_name: req.stage_name,
        entry: req.entry.clone(),
        canonical_key: req.canonical_key.clone(),
        words,
    })
}

fn encode_modules_json(modules: &[ModuleOut]) -> String {
    let mut out = String::from("[");
    for (idx, m) in modules.iter().enumerate() {
        if idx > 0 {
            out.push(',');
        }
        out.push_str("{\"stage\":");
        push_json_string(&mut out, m.stage_name);
        out.push_str(",\"entry\":");
        push_json_string(&mut out, &m.entry);
        out.push_str(",\"words\":[");
        for (wi, w) in m.words.iter().enumerate() {
            if wi > 0 {
                out.push(',');
            }
            let _ = write!(&mut out, "{w}");
        }
        out.push_str("]}");
    }
    out.push(']');
    out
}

fn push_json_string(out: &mut String, s: &str) {
    out.push('"');
    for ch in s.chars() {
        match ch {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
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
