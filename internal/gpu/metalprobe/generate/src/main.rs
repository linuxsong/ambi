// Offline only. The probe checks this source against the shader bytes that
// Ambi actually supplies to CreateShaderModule, including the trailing LF.
use naga::{back::msl, front::wgsl, valid, ResourceBinding};
use std::fs;

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let go = fs::read_to_string("../../pipeline.go")?;
    let (_, literal) = go.split_once("const shaderSource = `").ok_or("missing shaderSource")?;
    let (source, _) = literal.split_once('`').ok_or("unterminated shaderSource")?;
    let module = wgsl::parse_str(source).map_err(|e| e.emit_to_string(source))?;
    let info = valid::Validator::new(valid::ValidationFlags::all(), msl::supported_capabilities())
        .validate(&module)?;
    let mut bindings = msl::EntryPointResources::default();
    // Buffer slot 1 is reserved for instance attributes.
    for (group, binding, buffer, texture, sampler) in [
        (0, 0, Some(0), None, None),
        (0, 1, None, Some(0), None),
        (1, 0, None, Some(1), None),
        (1, 1, None, None, Some(msl::BindSamplerTarget::Resource(0))),
    ] {
        bindings.resources.insert(ResourceBinding { group, binding }, msl::BindTarget {
            buffer, texture, sampler, ..Default::default()
        });
    }
    let options = msl::Options {
        lang_version: (2, 3),
        fake_missing_bindings: false,
        per_entry_point_map: module.entry_points.iter()
            .map(|entry| (entry.name.clone(), bindings.clone())).collect(),
        ..Default::default()
    };
    let pipeline = msl::PipelineOptions {
        vertex_pulling_transform: false,
        ..Default::default()
    };
    let (metal, mapping) = msl::write_string(&module, &info, &options, &pipeline)?;
    for (entry, name) in module.entry_points.iter().zip(mapping.entry_point_names) {
        assert_eq!(entry.name, name?, "unexpected entry point rename");
    }
    fs::write("../ambi.metal", metal)?;
    print!("{source}");
    Ok(())
}
