#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod documents;
#[cfg(target_os = "macos")]
mod file_menu;
mod integrations;
#[cfg(target_os = "macos")]
mod titlebar;
mod windows;

use tauri::RunEvent;

fn main() {
    let local_pages = tauri::plugin::Builder::<tauri::Wry>::new("editor-navigation")
        .on_navigation(|_, url| {
            matches!(
                (url.scheme(), url.host_str()),
                ("tauri", Some("localhost")) | ("https" | "http", Some("tauri.localhost"))
            )
        })
        .build();
    let builder = tauri::Builder::default();
    #[cfg(target_os = "macos")]
    let builder = builder
        .plugin(
            tauri::plugin::Builder::<tauri::Wry>::new("markdown-titlebar")
                .js_init_script(include_str!("titlebar.js"))
                .build(),
        )
        .menu(file_menu::build)
        .on_menu_event(file_menu::select);
    let app = builder
        .plugin(local_pages)
        .plugin(tauri_plugin_dialog::init())
        .manage(documents::Documents::default())
        .manage(windows::EditorWindows::default())
        .on_window_event(windows::handle_window)
        .invoke_handler(tauri::generate_handler![
            #[cfg(target_os = "macos")]
            titlebar::set_titlebar_regions,
            documents::open_markdown,
            documents::save_markdown,
            documents::save_markdown_as,
            documents::markdown_image,
            windows::take_markdown,
            windows::new_markdown_window,
            windows::toggle_markdown_fullscreen,
            windows::markdown_dirty,
            integrations::clipboard_list,
            integrations::clipboard_text,
            integrations::clipboard_materialize,
            integrations::clipboard_image,
            integrations::translation_options,
            integrations::translate_selection,
            integrations::launcher_apps,
            integrations::launcher_open,
            integrations::open_companion
        ])
        .setup(|app| {
            let mut paths_only = false;
            for arg in std::env::args_os().skip(1) {
                // Finder can supply process-serial-number arguments.
                if !paths_only && arg == "--" {
                    paths_only = true;
                    continue;
                }
                if !paths_only && arg.to_string_lossy().starts_with('-') {
                    continue;
                }
                let selected = arg
                    .to_str()
                    .filter(|s| s.starts_with("file:"))
                    .and_then(|s| tauri::Url::parse(s).ok())
                    .and_then(|url| url.to_file_path().ok())
                    .unwrap_or_else(|| arg.into());
                windows::open_external(app.handle(), selected);
            }
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("无法启动 AIH Markdown");
    app.run(|app, event| match event {
        #[cfg(target_os = "macos")]
        RunEvent::Opened { urls } => {
            for path in urls.into_iter().filter_map(|url| url.to_file_path().ok()) {
                windows::open_external(app, path);
            }
        }
        RunEvent::ExitRequested {
            code: None, api, ..
        } => windows::confirm_quit(app, &api),
        _ => {}
    });
}
