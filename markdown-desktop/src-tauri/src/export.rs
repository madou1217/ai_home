use base64::{engine::general_purpose::STANDARD, Engine};
use std::{io::Write, path::Path};
use tauri::{
    ipc::{InvokeBody, Request},
    WebviewWindow,
};
use tauri_plugin_dialog::DialogExt;

#[tauri::command]
pub fn print_markdown(window: WebviewWindow) -> Result<(), String> {
    window.print().map_err(|error| format!("打开系统打印窗口失败：{error}"))
}

// Keep binary publications out of JSON arrays and save only to the native picker selection.
#[tauri::command]
pub async fn export_document(window: WebviewWindow, request: Request<'_>) -> Result<bool, String> {
    let headers = request.headers();
    let header = |key: &str| headers.get(key).and_then(|v| v.to_str().ok()).unwrap_or("");
    let extension = header("x-md-format");
    if !matches!(extension, "html" | "epub" | "txt" | "md") {
        return Err("不支持的导出格式".into());
    }
    let name = STANDARD
        .decode(header("x-md-name"))
        .ok()
        .and_then(|v| String::from_utf8(v).ok())
        .unwrap_or_default();
    let filename = Path::new(&name)
        .file_name()
        .and_then(|v| v.to_str())
        .unwrap_or("文档");
    let InvokeBody::Raw(bytes) = request.body() else {
        return Err("导出内容无效".into());
    };
    let selection = window
        .dialog()
        .file()
        .set_parent(&window)
        .set_title("导出文档")
        .set_file_name(filename)
        .add_filter(extension, &[extension])
        .blocking_save_file();
    let Some(selection) = selection else {
        return Ok(false);
    };
    let mut path = selection.into_path().map_err(|e| e.to_string())?;
    if path.extension().is_none() {
        path.set_extension(extension);
    }
    if !path
        .extension()
        .and_then(|v| v.to_str())
        .is_some_and(|v| v.eq_ignore_ascii_case(extension))
    {
        return Err(format!("文件扩展名应为 .{extension}"));
    }
    let dir = path.parent().ok_or("导出位置无效")?;
    let mut tmp = tempfile::NamedTempFile::new_in(dir).map_err(|e| e.to_string())?;
    tmp.write_all(bytes).map_err(|e| e.to_string())?;
    tmp.as_file().sync_all().map_err(|e| e.to_string())?;
    tmp.persist(path).map_err(|e| e.error.to_string())?;
    Ok(true)
}
