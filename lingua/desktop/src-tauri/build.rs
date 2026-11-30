fn main() {
    println!("cargo:rerun-if-changed=src/vision_ocr.m");
    if std::env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("macos") {
        cc::Build::new().file("src/vision_ocr.m").flag("-fobjc-arc").flag("-mmacosx-version-min=13.0").compile("lingua_vision");
        println!("cargo:rustc-link-lib=framework=Foundation");
        println!("cargo:rustc-link-lib=framework=Vision");
        println!("cargo:rustc-link-lib=framework=CoreML");
    }
    println!("cargo:rerun-if-changed=../../dist/extension");
    println!("cargo:rerun-if-changed=../../dist/firefox");
    tauri_build::build();
}
