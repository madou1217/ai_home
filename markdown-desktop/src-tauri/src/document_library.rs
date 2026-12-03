use crate::documents::{Document, Documents};
use rusqlite::Connection;
use std::{
    fs,
    path::{Path, PathBuf},
};
use tauri::{Manager, State, WebviewWindow};

fn registry(window: &WebviewWindow) -> Result<Connection, String> {
    let dir = window
        .app_handle()
        .path()
        .app_data_dir()
        .map_err(|e| e.to_string())?;
    fs::create_dir_all(&dir).map_err(|e| e.to_string())?;
    let db = Connection::open(dir.join("markdown-library.sqlite3")).map_err(|e| e.to_string())?;
    db.busy_timeout(std::time::Duration::from_secs(3))
        .map_err(|e| e.to_string())?;
    db.execute_batch("CREATE TABLE IF NOT EXISTS grants(path TEXT PRIMARY KEY); CREATE TABLE IF NOT EXISTS aliases(path TEXT PRIMARY KEY, target TEXT NOT NULL)")
        .map_err(|e| e.to_string())?;
    Ok(db)
}

pub fn remember(window: &WebviewWindow, path: &str) -> Result<(), String> {
    if !path.is_empty() {
        registry(window)?
            .execute("INSERT OR IGNORE INTO grants(path) VALUES (?1)", [path])
            .map_err(|e| e.to_string())?;
    }
    Ok(())
}

#[tauri::command]
pub async fn reopen_library_file(
    window: WebviewWindow,
    docs: State<'_, Documents>,
    path: String,
) -> Result<Document, String> {
    use rusqlite::OptionalExtension;
    let expected: Option<String> = registry(&window)?.query_row(
        "SELECT target FROM aliases WHERE path=?1 UNION ALL SELECT path FROM grants WHERE path=?1 LIMIT 1",
        [&path], |row| row.get(0)
    ).optional().map_err(|e| e.to_string())?;
    let expected = expected.ok_or("请使用「打开文件」重新授权这个路径")?;
    let canonical = source_path(Path::new(&path))?
        .canonicalize()
        .map_err(|e| e.to_string())?;
    if canonical != Path::new(&expected) {
        return Err("文件链接目标已改变，请重新打开以确认".into());
    }
    docs.open(window.label(), &canonical)
}

pub fn remember_alias(window: &WebviewWindow, alias: &Path, original: &Path) -> Result<(), String> {
    registry(window)?
        .execute(
            "INSERT OR REPLACE INTO aliases(path,target) VALUES (?1,?2)",
            [
                alias.to_string_lossy().as_ref(),
                original.to_string_lossy().as_ref(),
            ],
        )
        .map_err(|e| e.to_string())?;
    Ok(())
}

pub fn source_path(path: &Path) -> Result<PathBuf, String> {
    #[cfg(windows)]
    if path
        .extension()
        .is_some_and(|e| e.eq_ignore_ascii_case("lnk"))
    {
        return crate::windows_shortcut::target(path);
    }
    Ok(path.to_path_buf())
}

pub fn link_file(
    _window: &WebviewWindow,
    original: &Path,
    target: &Path,
) -> Result<Option<PathBuf>, String> {
    #[cfg(windows)]
    if target
        .extension()
        .is_some_and(|ext| ext.eq_ignore_ascii_case("lnk"))
    {
        crate::windows_shortcut::save(original, target)?;
        return Ok(Some(target.to_owned()));
    }
    // A symbolic link keeps pointing at the original path when editors replace
    // its inode atomically. A hard link would silently diverge on the next save.
    #[cfg(unix)]
    let linked = std::os::unix::fs::symlink(original, target);
    #[cfg(windows)]
    let linked = std::os::windows::fs::symlink_file(original, target);
    match linked {
        Ok(()) => Ok(Some(target.to_owned())),
        #[cfg(windows)]
        Err(error) if matches!(error.raw_os_error(), Some(1314 | 5 | 1 | 50)) => {
            use tauri_plugin_dialog::{DialogExt, MessageDialogButtons};
            let mut name = target.as_os_str().to_owned();
            name.push(".lnk");
            let shortcut = PathBuf::from(name);
            let approved = _window
                .dialog()
                .message(format!(
                "此位置不允许创建符号链接。创建 Windows 快捷方式？\n\n快捷方式：{}\n目标文件：{}",
                shortcut.display(), original.display()
            ))
                .parent(_window)
                .title("共享文件链接")
                .buttons(MessageDialogButtons::OkCancelCustom(
                    "创建快捷方式".into(),
                    "取消".into(),
                ))
                .blocking_show();
            if !approved {
                return Ok(None);
            }
            crate::windows_shortcut::save(original, &shortcut)?;
            Ok(Some(shortcut))
        }
        Err(error) if error.kind() == std::io::ErrorKind::AlreadyExists => {
            Err("链接位置已有文件，请选用新文件名".into())
        }
        Err(error) => Err(format!("无法创建文件链接：{error}")),
    }
}
