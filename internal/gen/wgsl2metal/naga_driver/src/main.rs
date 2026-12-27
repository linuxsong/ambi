use std::collections::BTreeSet;
use std::env;
use std::fs;
use std::io::{self, Read};
use std::process;

use naga::{back::msl, front::wgsl, valid, ResourceBinding};

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
enum SlotKind {
    Buffer,
    Texture,
    Sampler,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
struct BindingMapping {
    group: u32,
    binding: u32,
    kind: SlotKind,
    index: u8,
}

fn main() {
    if let Err(err) = run() {
        eprintln!("wgsl2metal_naga_driver: {err}");
        process::exit(1);
    }
}

fn run() -> Result<(), String> {
    let raw_args: Vec<String> = env::args().skip(1).collect();
    let (mappings, expected_entries, input_path) = parse_args(&raw_args)?;
    let wgsl_src = read_input(&input_path)?;
    let metal = compile_wgsl_to_msl(&wgsl_src, &mappings, &expected_entries)?;
    print!("{metal}");
    Ok(())
}

fn parse_args(args: &[String]) -> Result<(Vec<BindingMapping>, BTreeSet<String>, String), String> {
    let mut mappings: Option<Vec<BindingMapping>> = None;
    let mut expected_entries: Option<BTreeSet<String>> = None;
    let mut positional: Vec<String> = Vec::new();

    let mut i = 0;
    while i < args.len() {
        match args[i].as_str() {
            "--bindings" => {
                if mappings.is_some() {
                    return Err("duplicate --bindings flag".to_string());
                }
                i += 1;
                if i >= args.len() {
                    return Err("--bindings requires a comma-separated g:b=kind:slot list".to_string());
                }
                mappings = Some(parse_bindings(&args[i])?);
            }
            "--entries" => {
                if expected_entries.is_some() {
                    return Err("duplicate --entries flag".to_string());
                }
                i += 1;
                if i >= args.len() {
                    return Err("--entries requires a comma-separated entry point list".to_string());
                }
                expected_entries = Some(parse_entries(&args[i])?);
            }
            other if other.starts_with('-') && other != "-" => {
                return Err(format!("unknown flag {other:?}"));
            }
            other => positional.push(other.to_string()),
        }
        i += 1;
    }

    if positional.len() != 1 {
        return Err(
            "usage: wgsl2metal_naga_driver --bindings g:b=kind:slot,... --entries e1,e2,... <wgsl-path|->"
                .to_string(),
        );
    }
    let mappings = mappings.ok_or_else(|| "--bindings must specify at least one mapping".to_string())?;
    let expected_entries = expected_entries
        .ok_or_else(|| "--entries must specify at least one entry point".to_string())?;
    Ok((mappings, expected_entries, positional[0].clone()))
}

fn read_input(path: &str) -> Result<String, String> {
    if path == "-" {
        let mut buf = String::new();
        io::stdin()
            .read_to_string(&mut buf)
            .map_err(|e| format!("read stdin: {e}"))?;
        return Ok(buf);
    }
    fs::read_to_string(path).map_err(|e| format!("read {path}: {e}"))
}

fn parse_bindings(raw: &str) -> Result<Vec<BindingMapping>, String> {
    let mut out = Vec::new();
    let mut seen_wgsl = BTreeSet::new();
    let mut seen_slot = BTreeSet::new();
    for item in raw.split(',') {
        let mapping = parse_single_binding(item.trim(), raw)?;
        if !seen_wgsl.insert((mapping.group, mapping.binding)) {
            return Err(format!(
                "duplicate WGSL binding {}:{} in --bindings",
                mapping.group, mapping.binding
            ));
        }
        if !seen_slot.insert((mapping.kind, mapping.index)) {
            return Err(format!(
                "duplicate Metal slot {:?}:{} in --bindings",
                mapping.kind, mapping.index
            ));
        }
        out.push(mapping);
    }
    out.sort_by_key(|m| (m.group, m.binding));
    Ok(out)
}

fn parse_single_binding(trimmed: &str, raw: &str) -> Result<BindingMapping, String> {
    if trimmed.is_empty() {
        return Err(format!("empty entry in --bindings {raw:?}"));
    }
    let (lhs, rhs) = trimmed
        .split_once('=')
        .ok_or_else(|| format!("invalid binding {trimmed:?}: expected g:b=kind:slot"))?;
    let (g_raw, b_raw) = lhs
        .split_once(':')
        .ok_or_else(|| format!("invalid WGSL binding {lhs:?}: expected group:binding"))?;
    let (kind_raw, slot_raw) = rhs
        .split_once(':')
        .ok_or_else(|| format!("invalid Metal target {rhs:?}: expected kind:slot"))?;

    let group: u32 = g_raw
        .parse()
        .map_err(|e| format!("invalid group in {trimmed:?}: {e}"))?;
    let binding: u32 = b_raw
        .parse()
        .map_err(|e| format!("invalid binding in {trimmed:?}: {e}"))?;
    let kind = match kind_raw {
        "buffer" => SlotKind::Buffer,
        "texture" => SlotKind::Texture,
        "sampler" => SlotKind::Sampler,
        other => {
            return Err(format!(
                "unsupported Metal binding kind {other:?} in {trimmed:?}"
            ));
        }
    };
    let index: u8 = slot_raw
        .parse()
        .map_err(|e| format!("invalid slot index in {trimmed:?}: {e}"))?;
    Ok(BindingMapping {
        group,
        binding,
        kind,
        index,
    })
}

fn parse_entries(raw: &str) -> Result<BTreeSet<String>, String> {
    let mut out = BTreeSet::new();
    for item in raw.split(',') {
        let name = item.trim();
        if name.is_empty() {
            return Err(format!("empty entry name in --entries {raw:?}"));
        }
        if !out.insert(name.to_string()) {
            return Err(format!("duplicate entry name {name:?} in --entries"));
        }
    }
    Ok(out)
}

fn compile_wgsl_to_msl(
    source: &str,
    mappings: &[BindingMapping],
    expected_entries: &BTreeSet<String>,
) -> Result<String, String> {
    let module = wgsl::parse_str(source).map_err(|e| e.emit_to_string(source))?;
    let info = valid::Validator::new(valid::ValidationFlags::all(), msl::supported_capabilities())
        .validate(&module)
        .map_err(|e| format!("validation failed: {e}"))?;

    let mut actual_entries = BTreeSet::new();
    for entry in &module.entry_points {
        if !actual_entries.insert(entry.name.clone()) {
            return Err(format!("duplicate WGSL entry point {:?}", entry.name));
        }
    }
    if &actual_entries != expected_entries {
        return Err(format!(
            "WGSL entry points mismatch: got {:?}, want {:?}",
            actual_entries, expected_entries
        ));
    }

    let mut resources = msl::EntryPointResources::default();
    for m in mappings {
        let target = match m.kind {
            SlotKind::Buffer => msl::BindTarget {
                buffer: Some(m.index),
                ..Default::default()
            },
            SlotKind::Texture => msl::BindTarget {
                texture: Some(m.index),
                ..Default::default()
            },
            SlotKind::Sampler => msl::BindTarget {
                sampler: Some(msl::BindSamplerTarget::Resource(m.index)),
                ..Default::default()
            },
        };
        resources.resources.insert(
            ResourceBinding {
                group: m.group,
                binding: m.binding,
            },
            target,
        );
    }

    let options = msl::Options {
        lang_version: (2, 3),
        fake_missing_bindings: false,
        per_entry_point_map: module
            .entry_points
            .iter()
            .map(|entry| (entry.name.clone(), resources.clone()))
            .collect(),
        ..Default::default()
    };
    let pipeline = msl::PipelineOptions {
        vertex_pulling_transform: false,
        ..Default::default()
    };
    let (metal, translation_info) = msl::write_string(&module, &info, &options, &pipeline)
        .map_err(|e| format!("emit MSL 2.3 failed: {e}"))?;

    if translation_info.entry_point_names.len() != module.entry_points.len() {
        return Err(format!(
            "entry_point_names length mismatch: got {}, want {}",
            translation_info.entry_point_names.len(),
            module.entry_points.len()
        ));
    }
    for (entry, name_res) in module
        .entry_points
        .iter()
        .zip(translation_info.entry_point_names)
    {
        let emitted = name_res.map_err(|e| format!("entry {:?} error: {e}", entry.name))?;
        if emitted != entry.name {
            return Err(format!(
                "unexpected entry point rename: {:?} -> {:?}",
                entry.name, emitted
            ));
        }
    }
    Ok(metal)
}

#[cfg(test)]
mod tests {
    use super::*;

    const MIN_WGSL: &str = r#"
struct Viewport { size: vec2<f32>, pad: vec2<f32> };
@group(0) @binding(0) var<uniform> viewport: Viewport;

@vertex
fn vs_main(@builtin(vertex_index) vi: u32) -> @builtin(position) vec4<f32> {
    let p = vec2<f32>(f32(vi), 0.0) / viewport.size;
    return vec4<f32>(p, 0.0, 1.0);
}

@fragment
fn fs_main() -> @location(0) vec4<f32> {
    return vec4<f32>(1.0);
}
"#;

    #[test]
    fn parses_bindings_and_rejects_invalid_specs() {
        let parsed = parse_bindings("1:1=sampler:0,0:0=buffer:0,0:1=texture:0").unwrap();
        assert_eq!(parsed.len(), 3);
        assert_eq!((parsed[0].group, parsed[0].binding, parsed[0].kind, parsed[0].index), (0, 0, SlotKind::Buffer, 0));
        assert!(parse_bindings("").is_err());
        assert!(parse_bindings("0:0=unknown:0").is_err());
        assert!(parse_bindings("0:0=buffer:0,0:0=buffer:2").is_err());
        assert!(parse_bindings("0:0=buffer:0,0:1=buffer:0").is_err());
        assert!(parse_bindings("bad").is_err());
    }

    #[test]
    fn parses_entries_and_rejects_duplicates() {
        let entries = parse_entries("vs_main,fs_main").unwrap();
        assert_eq!(entries.len(), 2);
        assert!(parse_entries("").is_err());
        assert!(parse_entries("vs_main,vs_main").is_err());
    }

    #[test]
    fn compiles_msl23_without_rename_and_is_deterministic() {
        let bindings = parse_bindings("0:0=buffer:0").unwrap();
        let entries = parse_entries("vs_main,fs_main").unwrap();
        let first = compile_wgsl_to_msl(MIN_WGSL, &bindings, &entries).unwrap();
        let second = compile_wgsl_to_msl(MIN_WGSL, &bindings, &entries).unwrap();
        assert_eq!(first, second);
        assert!(first.starts_with("// language: metal2.3\n"));
        assert!(first.contains("vs_main("));
        assert!(first.contains("fs_main("));
        assert!(first.contains("[[buffer(0)]]"));
    }

    #[test]
    fn fails_closed_on_missing_binding_or_entry_mismatch() {
        let entries = parse_entries("vs_main,fs_main").unwrap();
        let other_binding = parse_bindings("0:1=texture:0").unwrap();
        assert!(compile_wgsl_to_msl(MIN_WGSL, &other_binding, &entries).is_err());

        let bindings = parse_bindings("0:0=buffer:0").unwrap();
        let wrong_entries = parse_entries("vs_main,fs_missing").unwrap();
        assert!(compile_wgsl_to_msl(MIN_WGSL, &bindings, &wrong_entries).is_err());
    }

    #[test]
    fn rejects_duplicate_cli_flags() {
        let args = |items: &[&str]| items.iter().map(|s| s.to_string()).collect::<Vec<_>>();
        assert!(parse_args(&args(&[
            "--bindings", "0:0=buffer:0",
            "--bindings", "0:1=texture:0",
            "--entries", "vs_main",
            "-",
        ]))
        .unwrap_err()
        .contains("duplicate --bindings"));
        assert!(parse_args(&args(&[
            "--bindings", "0:0=buffer:0",
            "--entries", "vs_main",
            "--entries", "fs_main",
            "-",
        ]))
        .unwrap_err()
        .contains("duplicate --entries"));
    }
}
