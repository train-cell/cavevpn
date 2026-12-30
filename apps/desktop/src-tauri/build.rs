//! Lists the commands of the window, so each needs an explicit permission.
use std::{env, fs, path::Path};

fn main() {
    println!("cargo:rerun-if-changed=build.rs");
    stand_in_page();
    let commands = &[
        "agent_call",
        "import_exit_file",
        "inspect_exit_text",
        "save_diagnostics",
        "open_help",
        "set_tray_text",
    ];
    tauri_build::try_build(
        tauri_build::Attributes::new()
            .app_manifest(tauri_build::AppManifest::new().commands(commands)),
    )
    .expect("tauri.conf.json, the permissions and the icons are valid");
}

/// Tests and debug builds must work before anybody built the web view. A
/// release build without it fails instead of shipping an empty window.
fn stand_in_page() {
    let page = Path::new("../dist/index.html");
    if env::var("PROFILE").as_deref() == Ok("debug") && !page.exists() {
        fs::create_dir_all("../dist").expect("the web view folder can be created");
        fs::write(
            page,
            "<!doctype html><title>Cave VPN</title><p>Run <code>pnpm -r build</code> first.</p>",
        )
        .expect("the stand-in page can be written");
    }
}
