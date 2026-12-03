fn main() {
    #[cfg(target_os = "macos")]
    if std::env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("macos") {
        println!("cargo:rerun-if-changed=src/titlebar.m");
        cc::Build::new()
            .file("src/titlebar.m")
            .flag("-fobjc-arc")
            .compile("markdown_titlebar");
    }
    tauri_build::build();
}
