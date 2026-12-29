use std::{env, fs, path::Path};

fn main() {
    println!("cargo:rerun-if-changed=build.rs");
    // Debug builds and tests must work before anybody built the demo. A
    // release build without it fails instead of opening an empty window.
    let page = Path::new("../build/demo/index.html");
    if env::var("PROFILE").as_deref() == Ok("debug") && !page.exists() {
        fs::create_dir_all("../build/demo").expect("the folder of the demo can be created");
        fs::write(page, "<!doctype html><title>Cave VPN Demo</title>")
            .expect("the stand-in page can be written");
    }
    tauri_build::build();
}
