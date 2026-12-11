#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

#[path = "../../../native/desktop/app_release.rs"]
mod app_release;

mod current_clipboard;
mod document_library;
mod documents;
mod export;
#[cfg(target_os = "macos")]
mod file_menu;
mod instance;
mod integrations;
mod task_requirements;
#[cfg(target_os = "macos")]
mod titlebar;
mod task_link;
mod windows;
#[cfg(windows)]
mod windows_shortcut;

use tauri::{Manager, RunEvent};

fn main() {
    let cwd = std::env::current_dir().expect("无法定位启动目录");
    let files = instance::file_arguments(std::env::args_os().skip(1), &cwd);
    let primary = match instance::acquire(&files) {
        Ok(Some(primary)) => primary,
        Ok(None) => return,
        Err(error) => {
            eprintln!("AIH Markdown: {error}");
            std::process::exit(1);
        }
    };
    let instance::Primary {
        lease: _lease,
        incoming,
    } = primary;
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
        .invoke_handler(tauri::generate_handler![app_release::desktop_release_info, app_release::check_desktop_release, app_release::open_desktop_release,
            #[cfg(target_os = "macos")]
            titlebar::set_titlebar_regions,
            document_library::reopen_library_file,
            export::export_document,
            export::print_markdown,
            documents::open_markdown,
            documents::save_markdown,
            documents::save_markdown_as,
            documents::markdown_image,
            documents::markdown_asset,
            windows::take_markdown,
            windows::new_markdown_window,
            windows::toggle_markdown_fullscreen,
            windows::markdown_dirty,
            current_clipboard::current_markdown_path,
            task_requirements::task_requirement_scope,
            task_requirements::task_requirement_create,
            task_requirements::task_requirement_list,
            task_requirements::task_requirement_open,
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
        .setup(move |app| {
            for file in files {
                file.open(app.handle());
            }
            instance::receive(app.handle().clone(), incoming);
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("无法启动 AIH Markdown");
    app.run(|app, event| match event {
        #[cfg(target_os = "macos")]
        RunEvent::Opened { urls } => {
            for target in urls.iter().filter_map(task_link::LaunchTarget::from_url) {
                target.open(app);
            }
        }
        RunEvent::ExitRequested {
            code: None, api, ..
        } => windows::confirm_quit(app, &api),
        // 所有文档窗口关掉后，点 Dock 图标要能重新打开；否则进程还在但永远没有窗口。
        #[cfg(target_os = "macos")]
        RunEvent::Reopen { has_visible_windows, .. } => {
            if has_visible_windows {
                return;
            }
            if let Some(window) = app.webview_windows().values().next() {
                let _ = window.unminimize();
                let _ = window.show();
                let _ = window.set_focus();
            } else {
                windows::open_another(app, None);
            }
        }
        _ => {}
    });
}
