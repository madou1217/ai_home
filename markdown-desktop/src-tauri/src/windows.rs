use crate::documents::{next_id, Document, Documents, Draft};
use std::{
    collections::{HashMap, HashSet},
    path::PathBuf,
    sync::Mutex,
};
use tauri::{
    AppHandle, Emitter, Manager, State, WebviewWindow, WebviewWindowBuilder, Window, WindowEvent,
};
use tauri_plugin_dialog::{DialogExt, MessageDialogButtons};

#[derive(serde::Serialize)]
#[serde(untagged)]
pub enum Opened {
    Document(Document),
    Task(crate::task_link::TaskLink),
}

pub enum Incoming {
    Task(crate::task_link::TaskLink),
    File(PathBuf),
    Draft(Document),
}

#[derive(Default)]
struct WindowState {
    main_claimed: bool,
    pending: HashMap<String, Incoming>,
    dirty: HashSet<String>,
    closing: HashSet<String>,
    quitting: bool,
}

#[derive(Default)]
pub struct EditorWindows(Mutex<WindowState>);

fn create_window(app: &AppHandle, label: String, incoming: Option<Incoming>) -> Result<(), String> {
    let mut config = app
        .config()
        .app
        .windows
        .iter()
        .find(|window| window.label == "main")
        .cloned()
        .ok_or("缺少主窗口配置")?;
    config.label = label.clone();
    if let Some(item) = incoming {
        app.state::<EditorWindows>()
            .0
            .lock()
            .unwrap()
            .pending
            .insert(label.clone(), item);
    }
    match WebviewWindowBuilder::from_config(app, &config).and_then(|builder| builder.build()) {
        Ok(_) => Ok(()),
        Err(e) => {
            app.state::<EditorWindows>()
                .0
                .lock()
                .unwrap()
                .pending
                .remove(&label);
            app.state::<Documents>().release(&label);
            Err(e.to_string())
        }
    }
}

pub fn open_external(app: &AppHandle, incoming: Incoming) {
    let state = app.state::<EditorWindows>();
    let mut windows = state.0.lock().unwrap();
    if !windows.main_claimed {
        windows.main_claimed = true;
        windows.pending.insert("main".into(), incoming);
        drop(windows);
        if let Some(main) = app.get_webview_window("main") {
            let _ = main.emit("markdown-open", ());
        }
    } else {
        drop(windows);
        open_another(app, Some(incoming));
    }
}

// WebView2 window construction must run outside the system open-file callback.
pub fn open_another(app: &AppHandle, incoming: Option<Incoming>) {
    let handle = app.clone();
    tauri::async_runtime::spawn_blocking(move || {
        if let Err(error) = create_window(&handle, format!("document-{}", next_id()), incoming) {
            handle
                .dialog()
                .message(error)
                .title("无法打开文档窗口")
                .show(|_| {});
        }
    });
}

#[tauri::command]
pub async fn take_markdown(
    window: WebviewWindow,
    windows: State<'_, EditorWindows>,
    docs: State<'_, Documents>,
) -> Result<Option<Opened>, String> {
    let (pending, label) = {
        let mut state = windows.0.lock().unwrap();
        let label = window.label();
        if label == "main" {
            state.main_claimed = true;
        }
        (state.pending.remove(label), label.to_owned())
    };
    let document = match pending {
        Some(Incoming::Task(link)) => return Ok(Some(Opened::Task(link))),
        Some(Incoming::File(file)) => docs.open(&label, &file)?,
        Some(Incoming::Draft(draft)) => draft,
        None => return Ok(None),
    };
    crate::document_library::remember(&window, &document.path)?;
    document.show_title(&window);
    Ok(Some(Opened::Document(document)))
}

#[tauri::command]
pub async fn new_markdown_window(
    window: WebviewWindow,
    docs: State<'_, Documents>,
    draft: Option<Draft>,
    task: Option<crate::task_link::TaskLink>,
) -> Result<(), String> {
    let label = format!("document-{}", next_id());
    if let Some(link) = task {
        if !link.valid_view() {
            return Err("无效的待办视图".into());
        }
        return create_window(window.app_handle(), label, Some(Incoming::Task(link)));
    }
    let incoming = draft
        .map(|data| docs.duplicate(window.label(), &label, data))
        .transpose()?
        .map(Incoming::Draft);
    create_window(window.app_handle(), label, incoming)
}

#[tauri::command]
pub fn toggle_markdown_fullscreen(window: WebviewWindow) -> Result<bool, String> {
    let next = !window.is_fullscreen().map_err(|e| e.to_string())?;
    window.set_fullscreen(next).map_err(|e| e.to_string())?;
    Ok(next)
}

#[tauri::command]
pub fn markdown_dirty(
    window: WebviewWindow,
    windows: State<'_, EditorWindows>,
    dirty: bool,
    title: Option<String>,
) {
    if let Some(title) = title {
        let title: String = title
            .chars()
            .filter(|c| !c.is_control())
            .take(300)
            .collect();
        let _ = window.set_title(&title);
    }
    let mut state = windows.0.lock().unwrap();
    if dirty {
        state.dirty.insert(window.label().into());
    } else {
        state.dirty.remove(window.label());
    }
}

pub fn handle_window(window: &Window, event: &WindowEvent) {
    let windows = window.state::<EditorWindows>();
    let label = window.label();
    let mut state = windows.0.lock().unwrap();
    match event {
        WindowEvent::CloseRequested { api, .. } if state.dirty.contains(label) => {
            api.prevent_close();
            if !state.closing.insert(label.into()) {
                return;
            }
            drop(state);
            let target = window.clone();
            window
                .dialog()
                .message("这个文档有尚未保存到文件的修改。")
                .title("关闭文档？")
                .parent(window)
                .buttons(MessageDialogButtons::OkCancelCustom(
                    "放弃修改并关闭".into(),
                    "继续编辑".into(),
                ))
                .show(move |discard| {
                    target
                        .state::<EditorWindows>()
                        .0
                        .lock()
                        .unwrap()
                        .closing
                        .remove(target.label());
                    if discard {
                        let _ = target.destroy();
                    }
                });
        }
        WindowEvent::Destroyed => {
            state.pending.remove(label);
            state.dirty.remove(label);
            state.closing.remove(label);
            drop(state);
            window.state::<Documents>().release(label);
        }
        _ => {}
    }
}

pub fn confirm_quit(app: &AppHandle, api: &tauri::ExitRequestApi) {
    let windows = app.state::<EditorWindows>();
    let mut state = windows.0.lock().unwrap();
    if state.dirty.is_empty() {
        return;
    }
    api.prevent_exit();
    if state.quitting {
        return;
    }
    state.quitting = true;
    let count = state.dirty.len();
    drop(state);
    let handle = app.clone();
    app.dialog()
        .message(format!("有 {count} 个文档的修改尚未保存到文件。"))
        .title("退出 AIH Markdown？")
        .buttons(MessageDialogButtons::OkCancelCustom(
            "放弃修改并退出".into(),
            "继续编辑".into(),
        ))
        .show(move |discard| {
            handle.state::<EditorWindows>().0.lock().unwrap().quitting = false;
            if discard {
                handle.exit(0);
            }
        });
}
