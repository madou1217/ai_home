use tauri::{
    menu::{Menu, MenuEvent, MenuItem, SubmenuBuilder},
    AppHandle, Emitter, Manager, Wry,
};

pub fn build(app: &AppHandle) -> tauri::Result<Menu<Wry>> {
    let menu = Menu::default(app)?;
    let commands = [
        ("new", "新建文档", "Cmd+N"),
        ("open", "打开文件…", "Cmd+O"),
        ("path", "从路径打开…", "Cmd+K"),
        ("new-window", "在新窗口打开", "Cmd+Shift+N"),
        ("save", "保存", "Cmd+S"),
        ("save-as", "另存为…", "Cmd+Shift+S"),
    ];
    let mut file = SubmenuBuilder::new(app, "文件");
    for (id, label, shortcut) in commands {
        if id == "save" {
            file = file.separator();
        }
        let item = MenuItem::with_id(app, format!("md-file-{id}"), label, true, Some(shortcut))?;
        file = file.item(&item);
    }
    let file = file
        .separator()
        .close_window_with_text("关闭窗口")
        .build()?;
    // Keep the system's Edit, View and Window menus and their responder-chain actions.
    let mut position = 1;
    for (index, item) in menu.items()?.into_iter().enumerate() {
        if let Some(submenu) = item.as_submenu() {
            if submenu.text()? == "File" {
                menu.remove(submenu)?;
                position = index;
                break;
            }
        }
    }
    menu.insert(&file, position)?;
    Ok(menu)
}

pub fn select(app: &AppHandle, event: MenuEvent) {
    if let Some(command) = event.id().as_ref().strip_prefix("md-file-") {
        if let Some(active) = app
            .webview_windows()
            .values()
            .find(|w| w.is_focused().unwrap_or(false))
        {
            let _ = active.emit("markdown-file-command", command);
        }
    }
}
