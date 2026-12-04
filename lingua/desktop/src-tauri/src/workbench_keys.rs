use std::collections::HashMap;
use tauri::{AppHandle, Manager, WebviewWindow};
use tauri_plugin_global_shortcut::{GlobalShortcut, GlobalShortcutExt, Shortcut, ShortcutState};
use tokio::sync::Mutex;

#[derive(Default)]
pub struct Registry(Mutex<HashMap<String, Shortcut>>);

fn perform(app: &AppHandle, action: &str) {
    if matches!(action, "clipboard" | "selection") {
        let app = app.clone();
        let clipboard = action == "clipboard";
        tauri::async_runtime::spawn(async move { let _ = crate::quick::capture(app, clipboard).await; });
        return;
    }
    let Some(window) = app.get_webview_window("main") else { return };
    if action == "toggle" && window.is_visible().unwrap_or(false) && window.is_focused().unwrap_or(false) {
        let _ = window.hide();
        return;
    }
    crate::focus_window(&window);
    match action {
        "image" => { let _ = window.eval("go('ocr')"); }
        "workbench" => { let _ = window.eval("go('translate')"); }
        _ => {}
    }
}

pub async fn bind(app: &AppHandle, action: &str, value: &str) -> Result<(), String> {
    if !matches!(action, "workbench" | "image" | "toggle" | "clipboard" | "selection") {
        return Err("未知的快捷键操作".into());
    }
    let registry = app.state::<Registry>();
    let mut bindings = registry.0.lock().await;
    let old = bindings.get(action).copied();
    let next = if value.is_empty() { None } else {
        if value.len() > 80 || !value.contains('+') { return Err("请使用修饰键和一个按键".into()); }
        Some(value.parse::<Shortcut>().map_err(|_| "组合键格式无效".to_string())?)
    };
    if next == old { return Ok(()); }
    if app.try_state::<GlobalShortcut<tauri::Wry>>().is_none() { return Err("当前桌面会话没有全局快捷键服务".into()); }
    let manager = app.global_shortcut();
    if let Some(key) = next {
        if bindings.values().any(|k| k == &key) { return Err("此组合键已用于 Lingua 的其他操作".into()); }
        #[cfg(target_os = "macos")]
        {
            extern "C" { fn aih_shortcut_probe(value: *const std::ffi::c_char) -> i32; }
            let chord = std::ffi::CString::new(value).map_err(|_| "无效组合键")?;
            // Carbon operations run on the same application thread as Tauri's registration.
            let (sender, receiver) = tokio::sync::oneshot::channel();
            app.run_on_main_thread(move || { let _ = sender.send(unsafe { aih_shortcut_probe(chord.as_ptr()) }); })
                .map_err(|e|e.to_string())?;
            match receiver.await.map_err(|e|e.to_string())? {
                0 => (),
                1 => return Err("系统或其他应用已占用此快捷键".into()),
                _ => return Err("当前系统无法验证此快捷键".into()),
            }
        }
        let id = action.to_owned();
        manager.on_shortcut(key, move |app, _, event| {
            if event.state() == ShortcutState::Pressed { perform(app, &id); }
        }).map_err(|e| format!("系统或其他应用已占用此快捷键，或当前桌面不支持此组合：{e}"))?;
    }
    if let Some(key) = old {
        if let Err(e) = manager.unregister(key) {
            if let Some(new) = next { let _ = manager.unregister(new); }
            return Err(format!("原快捷键注销失败：{e}"));
        }
    }
    if let Some(key) = next { bindings.insert(action.to_owned(), key); }
    else { bindings.remove(action); }
    Ok(())
}

#[tauri::command]
pub async fn configure_workbench_key(window: WebviewWindow, app: AppHandle, action: String, value: String) -> Result<(), String> {
    if window.label() != "main" || action == "selection" { return Err("请在对应的工作台设置中更改快捷键".into()); }
    bind(&app, &action, &value).await
}
