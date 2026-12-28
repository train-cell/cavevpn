//! Turns commands.json into a lookup table at build time, so the app can never
//! allow a command the contract does not have, or miss one it does.
use std::{env, fmt::Write as _, fs, path::PathBuf};

fn main() {
    let manifest = PathBuf::from(env::var("CARGO_MANIFEST_DIR").unwrap());
    let source = manifest.join("../../packages/contracts/v1/commands.json");
    println!("cargo:rerun-if-changed={}", source.display());
    println!("cargo:rerun-if-changed=build.rs");

    let contract: serde_json::Value =
        serde_json::from_slice(&fs::read(&source).expect("commands.json is readable"))
            .expect("commands.json is valid JSON");

    let mut out = String::from("pub static COMMANDS: &[(&str, Kind)] = &[\n");
    let mut commands: Vec<(&str, &str)> = contract["commands"]
        .as_array()
        .expect("commands is a list")
        .iter()
        .map(|c| {
            let kind = match c["kind"].as_str().expect("kind is text") {
                "read" => "Kind::Read",
                "mutate" => "Kind::Mutate",
                "operation" => "Kind::Operation",
                other => panic!("unknown command kind {other}"),
            };
            (c["command"].as_str().expect("command is text"), kind)
        })
        .collect();
    commands.sort_unstable();
    for (name, kind) in commands {
        writeln!(out, "    ({name:?}, {kind}),").unwrap();
    }
    out.push_str("];\n\npub static EVENTS: &[(&str, bool)] = &[\n");
    let mut events: Vec<(&str, bool)> = contract["events"]
        .as_array()
        .expect("events is a list")
        .iter()
        .map(|e| {
            let terminal = e["terminal"].as_bool().expect("terminal is a boolean");
            (e["event"].as_str().expect("event is text"), terminal)
        })
        .collect();
    events.sort_unstable();
    for (name, terminal) in events {
        writeln!(out, "    ({name:?}, {terminal}),").unwrap();
    }
    out.push_str("];\n");

    let target = PathBuf::from(env::var("OUT_DIR").unwrap()).join("table.rs");
    fs::write(target, out).expect("the build directory is writable");
}
