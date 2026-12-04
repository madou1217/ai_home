fn main() {
    println!("cargo:rerun-if-changed=src/vision_ocr.m");
    println!("cargo:rerun-if-changed=src/native_selection.m");
    println!("cargo:rerun-if-changed=src/native_selection.cpp");
    if std::env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("macos") {
        println!("cargo:rerun-if-changed=../../../native/desktop/shortcut-probe.c");
        cc::Build::new().file("../../../native/desktop/shortcut-probe.c").compile("lingua_shortcut_probe");
        println!("cargo:rustc-link-lib=framework=Carbon");
        cc::Build::new().file("src/vision_ocr.m").flag("-fobjc-arc").flag("-mmacosx-version-min=13.0").compile("lingua_vision");
        cc::Build::new().file("src/native_selection.m").flag("-fobjc-arc").flag("-mmacosx-version-min=13.0").compile("lingua_selection");
        println!("cargo:rustc-link-lib=framework=AppKit");
        println!("cargo:rustc-link-lib=framework=ApplicationServices");
        println!("cargo:rustc-link-lib=framework=Foundation");
        println!("cargo:rustc-link-lib=framework=Vision");
        println!("cargo:rustc-link-lib=framework=CoreML");
    }
    if std::env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("windows") {
        cc::Build::new().cpp(true).file("src/native_selection.cpp").flag_if_supported("/utf-8").compile("lingua_selection");
        for name in ["ole32","oleaut32","uiautomationcore","uuid"] { println!("cargo:rustc-link-lib={name}"); }
    }
    println!("cargo:rerun-if-changed=../../dist/extension");
    println!("cargo:rerun-if-changed=../../dist/firefox");
    tauri_build::build();
}
