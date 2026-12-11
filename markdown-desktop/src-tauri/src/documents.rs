use base64::{engine::general_purpose::STANDARD, Engine};
use serde::{Deserialize, Serialize};
use std::{
    collections::HashMap,
    fs::{self, File},
    io::{Read, Write},
    path::{Component, Path, PathBuf},
    sync::{
        atomic::{AtomicU64, Ordering},
        Mutex,
    },
};
use tauri::{State, WebviewWindow};
use tauri_plugin_dialog::{DialogExt, MessageDialogButtons};

pub const EXTENSIONS: &[&str] = &["md", "markdown", "mdown", "mkd"];
const MAX_TEXT: usize = 32 * 1024 * 1024;
const MAX_IMAGE: usize = 12 * 1024 * 1024;
static SERIAL: AtomicU64 = AtomicU64::new(1);

pub fn next_id() -> String {
    SERIAL.fetch_add(1, Ordering::Relaxed).to_string()
}

#[derive(Serialize)]
pub struct Document {
    id: String,
    name: String,
    pub(crate) path: String,
    #[serde(rename = "linkedPath", skip_serializing_if = "Option::is_none")]
    linked_path: Option<String>,
    #[serde(rename = "libraryKey", skip_serializing_if = "Option::is_none")]
    library_key: Option<String>,
    #[serde(rename = "createdAt", skip_serializing_if = "Option::is_none")]
    created_at: Option<u64>,
    #[serde(rename = "modifiedAt", skip_serializing_if = "Option::is_none")]
    modified_at: Option<u64>,
    content: String,
    dirty: bool,
}

fn millis(time: std::io::Result<std::time::SystemTime>) -> Option<u64> {
    time.ok()
        .and_then(|value| value.duration_since(std::time::UNIX_EPOCH).ok())
        .map(|value| value.as_millis() as u64)
}

fn file_times(path: &Path) -> (Option<u64>, Option<u64>) {
    match fs::metadata(path) {
        Ok(metadata) => (millis(metadata.created()), millis(metadata.modified())),
        Err(_) => (None, None),
    }
}

impl Document {
    pub fn show_title(&self, window: &WebviewWindow) {
        let _ = window.set_title(&format!("{} — AIH Markdown", self.name));
    }
}

#[derive(Deserialize)]
pub struct Draft {
    #[serde(default, rename = "libraryKey")]
    library_key: Option<String>,
    id: Option<String>,
    name: String,
    content: String,
    #[serde(default)]
    dirty: bool,
}

struct Grant {
    id: String,
    path: PathBuf,
    original: Vec<u8>,
}

#[derive(Default)]
pub struct Documents(Mutex<HashMap<String, Grant>>);

fn io(error: std::io::Error) -> String {
    error.to_string()
}

fn check_size(content: &str) -> Result<(), String> {
    if content.len() > MAX_TEXT {
        return Err("Markdown 文档超过 32 MiB".into());
    }
    Ok(())
}

pub fn is_markdown(path: &Path) -> bool {
    path.extension()
        .and_then(|e| e.to_str())
        .is_some_and(|ext| {
            EXTENSIONS
                .iter()
                .any(|allowed| ext.eq_ignore_ascii_case(allowed))
        })
}

fn suggested_name(name: &str) -> String {
    let leaf = name.split(['/', '\\']).next_back().unwrap_or("").trim();
    if leaf.is_empty() || leaf.starts_with('.') || leaf.chars().any(char::is_control) {
        return "未命名.md".into();
    }
    if is_markdown(Path::new(leaf)) {
        leaf.into()
    } else {
        format!("{leaf}.md")
    }
}

fn read_regular(path: &Path, limit: usize) -> Result<Vec<u8>, String> {
    let metadata = fs::metadata(path).map_err(io)?;
    if !metadata.is_file() || metadata.len() > limit as u64 {
        return Err(format!("需要 {} MiB 以内的普通文件", limit / 1024 / 1024));
    }
    let file = File::open(path).map_err(io)?;
    let mut bytes = Vec::with_capacity(metadata.len() as usize);
    file.take((limit + 1) as u64)
        .read_to_end(&mut bytes)
        .map_err(io)?;
    if bytes.len() > limit {
        return Err("文件大小超出限制".into());
    }
    Ok(bytes)
}

fn markdown_path(path: &Path) -> Result<PathBuf, String> {
    if !is_markdown(path) {
        return Err("请选择 Markdown 文件（.md、.markdown、.mdown、.mkd）".into());
    }
    Ok(path.to_owned())
}

impl Grant {
    fn document(&self, content: String) -> Document {
        let (created_at, modified_at) = file_times(&self.path);
        Document {
            id: self.id.clone(),
            name: self
                .path
                .file_name()
                .unwrap_or_default()
                .to_string_lossy()
                .into_owned(),
            path: self.path.to_string_lossy().into_owned(),
            linked_path: None,
            library_key: None,
            created_at,
            modified_at,
            content,
            dirty: false,
        }
    }

    fn save(&mut self, content: String, create: bool) -> Result<Document, String> {
        check_size(&content)?;
        let mut output = Vec::new();
        let source = self
            .original
            .strip_prefix(b"\xef\xbb\xbf")
            .unwrap_or(&self.original);
        if self.original.starts_with(b"\xef\xbb\xbf") {
            output.extend_from_slice(b"\xef\xbb\xbf");
        }
        let crlf = source.windows(2).filter(|s| *s == b"\r\n").count();
        if crlf > 0 && crlf == source.iter().filter(|b| **b == b'\n').count() {
            output.extend_from_slice(
                content
                    .replace("\r\n", "\n")
                    .replace('\n', "\r\n")
                    .as_bytes(),
            );
        } else {
            output.extend_from_slice(content.as_bytes());
        }
        if output.len() > MAX_TEXT {
            return Err("Markdown 文档超过 32 MiB".into());
        }
        if !create && output == self.original {
            if read_regular(&self.path, MAX_TEXT)? != self.original {
                return Err("磁盘上的文件已经改变，请重新打开或另存为".into());
            }
            return Ok(self.document(content));
        }
        let parent = self.path.parent().ok_or("文件缺少目录")?;
        let mut temp = tempfile::NamedTempFile::new_in(parent).map_err(io)?;
        temp.write_all(&output).map_err(io)?;
        if create {
            temp.as_file().sync_all().map_err(io)?;
            temp.persist_noclobber(&self.path)
                .map_err(|e| io(e.error))?;
        } else {
            let metadata = fs::symlink_metadata(&self.path).map_err(io)?;
            if !metadata.is_file() || metadata.permissions().readonly() {
                return Err("文件只读或已被替换，请另存为".into());
            }
            if read_regular(&self.path, MAX_TEXT)? != self.original {
                return Err("磁盘上的文件已经改变，请重新打开或另存为".into());
            }
            temp.as_file()
                .set_permissions(metadata.permissions())
                .map_err(io)?;
            temp.as_file().sync_all().map_err(io)?;
            temp.persist(&self.path).map_err(|e| io(e.error))?;
        }
        self.original = output;
        Ok(self.document(content))
    }
}

impl Documents {
    pub fn open(&self, label: &str, selected: &Path) -> Result<Document, String> {
        let path = markdown_path(
            &crate::document_library::source_path(selected)?
                .canonicalize()
                .map_err(io)?,
        )?;
        let bytes = read_regular(&path, MAX_TEXT)?;
        let content = std::str::from_utf8(bytes.strip_prefix(b"\xef\xbb\xbf").unwrap_or(&bytes))
            .map_err(|_| "请选择 UTF-8 编码的 Markdown 文件")?
            .to_owned();
        let grant = Grant {
            id: next_id(),
            path,
            original: bytes,
        };
        let document = grant.document(content);
        self.0.lock().unwrap().insert(label.into(), grant);
        Ok(document)
    }

    pub fn duplicate(&self, source: &str, target: &str, draft: Draft) -> Result<Document, String> {
        check_size(&draft.content)?;
        let mut grants = self.0.lock().unwrap();
        if let Some(id) = draft.id.filter(|id| !id.is_empty()) {
            let old = grants
                .get(source)
                .filter(|g| g.id == id)
                .ok_or("文件已关闭，请重新打开")?;
            let grant = Grant {
                id: next_id(),
                path: old.path.clone(),
                original: old.original.clone(),
            };
            let mut document = grant.document(draft.content);
            document.dirty = draft.dirty;
            document.library_key = draft.library_key;
            grants.insert(target.into(), grant);
            return Ok(document);
        }
        Ok(Document {
            id: String::new(),
            name: suggested_name(&draft.name),
            path: String::new(),
            linked_path: None,
            library_key: draft.library_key,
            created_at: None,
            modified_at: None,
            content: draft.content,
            dirty: draft.dirty,
        })
    }

    pub fn release(&self, label: &str) {
        self.0.lock().unwrap().remove(label);
    }
}

#[tauri::command]
pub async fn open_markdown(
    window: WebviewWindow,
    docs: State<'_, Documents>,
    path_hint: Option<String>,
) -> Result<Option<Document>, String> {
    let path = match path_hint.filter(|path| !path.is_empty()) {
        Some(hint) => {
            let path = PathBuf::from(hint);
            if !path.is_absolute() {
                return Err("请输入 Markdown 文件的绝对路径".into());
            }
            #[cfg(windows)]
            let shortcut = path
                .extension()
                .is_some_and(|e| e.eq_ignore_ascii_case("lnk"));
            #[cfg(not(windows))]
            let shortcut = false;
            if !shortcut {
                markdown_path(&path)?;
            }
            // A webview can propose a path. Only a native user gesture grants access.
            let approved = window
                .dialog()
                .message(format!(
                    "允许 AIH Markdown 打开并编辑这个文件？\n\n{}",
                    path.display()
                ))
                .title("按路径打开 Markdown")
                .parent(&window)
                .buttons(MessageDialogButtons::OkCancelCustom(
                    "打开文件".into(),
                    "取消".into(),
                ))
                .blocking_show();
            if !approved {
                return Ok(None);
            }
            path
        }
        None => {
            let picker = window
                .dialog()
                .file()
                .set_parent(&window)
                .set_title("打开 Markdown")
                .add_filter("Markdown", EXTENSIONS);
            #[cfg(windows)]
            let picker = picker.add_filter("Windows 快捷方式 (.lnk)", &["lnk"]);
            let selection = picker.blocking_pick_file();
            let Some(file) = selection else {
                return Ok(None);
            };
            file.into_path().map_err(|e| e.to_string())?
        }
    };
    let document = docs.open(window.label(), &path)?;
    crate::document_library::remember(&window, &document.path)?;
    document.show_title(&window);
    Ok(Some(document))
}

#[tauri::command]
pub async fn save_markdown(
    window: WebviewWindow,
    docs: State<'_, Documents>,
    id: String,
    content: String,
) -> Result<Document, String> {
    let mut grants = docs.0.lock().unwrap();
    let grant = grants
        .get_mut(window.label())
        .filter(|g| g.id == id)
        .ok_or("请重新打开此文件，或选择另存为")?;
    grant.save(content, false)
}

#[derive(Deserialize, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
pub enum SaveAsMode {
    Copy,
    Link,
}

#[tauri::command]
pub async fn save_markdown_as(
    window: WebviewWindow,
    docs: State<'_, Documents>,
    name: String,
    content: String,
    mode: Option<SaveAsMode>,
    id: Option<String>,
) -> Result<Option<Document>, String> {
    check_size(&content)?;
    let mut dialog = window
        .dialog()
        .file()
        .set_parent(&window)
        .set_title(if mode == Some(SaveAsMode::Link) {
            "创建共享文件链接"
        } else {
            "另存 Markdown"
        })
        .add_filter("Markdown", EXTENSIONS)
        .set_file_name(suggested_name(&name));
    #[cfg(windows)]
    if mode == Some(SaveAsMode::Link) {
        dialog = dialog.add_filter("Windows 快捷方式 (.lnk)", &["lnk"]);
    }
    if let Some(dir) = docs
        .0
        .lock()
        .unwrap()
        .get(window.label())
        .and_then(|g| g.path.parent())
    {
        dialog = dialog.set_directory(dir);
    }
    let Some(file) = dialog.blocking_save_file() else {
        return Ok(None);
    };
    let mut path = file.into_path().map_err(|e| e.to_string())?;
    if path.extension().is_none() {
        path.set_extension("md");
    }
    let windows_shortcut = cfg!(windows)
        && mode == Some(SaveAsMode::Link)
        && path
            .extension()
            .is_some_and(|ext| ext.eq_ignore_ascii_case("lnk"));
    if !windows_shortcut {
        markdown_path(&path)?;
    }
    if mode == Some(SaveAsMode::Link) {
        let original_path = {
            let grants = docs.0.lock().unwrap();
            let grant = grants
                .get(window.label())
                .filter(|g| Some(&g.id) == id.as_ref())
                .ok_or("请先将当前文档保存到磁盘")?;
            if read_regular(&grant.path, MAX_TEXT)? != grant.original {
                return Err("磁盘上的文件已经改变，请重新打开或另存独立副本".into());
            }
            grant.path.clone()
        };
        let Some(created) = crate::document_library::link_file(&window, &original_path, &path)?
        else {
            return Ok(None);
        };
        let saved = {
            let mut grants = docs.0.lock().unwrap();
            grants
                .get_mut(window.label())
                .filter(|g| Some(&g.id) == id.as_ref())
                .ok_or_else(|| "当前文档已切换".to_owned())
                .and_then(|g| g.save(content, false))
        };
        let mut document = match saved {
            Ok(doc) => doc,
            Err(error) => {
                let linked = crate::document_library::source_path(&created)
                    .and_then(|p| p.canonicalize().map_err(io));
                if linked.as_ref() == Ok(&original_path) {
                    let _ = fs::remove_file(&created);
                }
                return Err(error);
            }
        };
        crate::document_library::remember_alias(&window, &created, &original_path)?;
        document.linked_path = Some(created.to_string_lossy().into_owned());
        return Ok(Some(document));
    }
    let create = !path.try_exists().map_err(io)?;
    let original = if create {
        Vec::new()
    } else {
        path = markdown_path(&path.canonicalize().map_err(io)?)?;
        read_regular(&path, MAX_TEXT)?
    };
    if create {
        if let (Some(parent), Some(name)) = (path.parent(), path.file_name()) {
            path = parent.canonicalize().map_err(io)?.join(name);
        }
    }
    let mut grants = docs.0.lock().unwrap();
    if let Some(current) = grants.get_mut(window.label()).filter(|g| g.path == path) {
        if id.as_deref() == Some(&current.id) && mode == Some(SaveAsMode::Copy) {
            return Err("独立副本请选择不同的文件路径".into());
        }
        return current.save(content, false).map(Some);
    }
    let mut grant = Grant {
        id: next_id(),
        path,
        original,
    };
    let document = grant.save(content, create)?;
    grants.insert(window.label().into(), grant);
    drop(grants);
    crate::document_library::remember(&window, &document.path)?;
    document.show_title(&window);
    Ok(Some(document))
}

#[derive(Serialize)]
pub struct MarkdownAsset {
    mime: String,
    base64: String,
}

// 相对路径统一在这里解析：先 canonicalize，再确认仍然位于当前文档目录内。
// 这样 CSS 里的 ../ 可以正常工作，同时无法通过符号链接或 .. 读到目录外。
fn document_asset_path(
    window: &WebviewWindow,
    docs: &Documents,
    id: &str,
    relative_path: &str,
) -> Result<(PathBuf, String), String> {
    let grants = docs.0.lock().unwrap();
    let parent = grants
        .get(window.label())
        .filter(|g| g.id == id)
        .and_then(|g| g.path.parent())
        .ok_or("请先打开资源所在的 Markdown 文档")?
        .to_owned();
    drop(grants);
    let relative = Path::new(relative_path);
    if relative.as_os_str().is_empty() {
        return Err("资源路径为空".into());
    }
    if relative
        .components()
        .any(|part| matches!(part, Component::Prefix(_) | Component::RootDir))
    {
        return Err("资源必须使用相对路径".into());
    }
    let target = parent.join(relative).canonicalize().map_err(io)?;
    let within = target
        .strip_prefix(&parent)
        .map_err(|_| "资源位于文档目录外")?;
    if within
        .components()
        .any(|part| part.as_os_str().to_string_lossy().starts_with('.'))
    {
        return Err("不能读取隐藏文件".into());
    }
    let ext = target
        .extension()
        .unwrap_or_default()
        .to_string_lossy()
        .to_ascii_lowercase();
    Ok((target, ext))
}

fn image_mime(ext: &str, bytes: &[u8]) -> Result<&'static str, String> {
    match ext {
        "png" if bytes.starts_with(b"\x89PNG\r\n\x1a\n") => Ok("image/png"),
        "jpg" | "jpeg" if bytes.starts_with(&[0xff, 0xd8, 0xff]) => Ok("image/jpeg"),
        "gif" if bytes.starts_with(b"GIF87a") || bytes.starts_with(b"GIF89a") => Ok("image/gif"),
        "webp" if bytes.starts_with(b"RIFF") && bytes.get(8..12) == Some(b"WEBP") => Ok("image/webp"),
        "avif" if bytes.get(4..12) == Some(b"ftypavif") => Ok("image/avif"),
        "bmp" if bytes.starts_with(b"BM") => Ok("image/bmp"),
        "ico" if bytes.starts_with(&[0x00, 0x00, 0x01, 0x00]) => Ok("image/x-icon"),
        "svg" if String::from_utf8_lossy(&bytes[..bytes.len().min(4096)]).contains("<svg") => {
            Ok("image/svg+xml")
        }
        _ => Err("仅支持 PNG、JPEG、GIF、WebP、AVIF、BMP、ICO、SVG 图片".into()),
    }
}

#[tauri::command]
pub async fn markdown_image(
    window: WebviewWindow,
    docs: State<'_, Documents>,
    id: String,
    relative_path: String,
) -> Result<String, String> {
    let (target, ext) = document_asset_path(&window, &docs, &id, &relative_path)?;
    let bytes = read_regular(&target, MAX_IMAGE)?;
    let mime = image_mime(&ext, &bytes)?;
    Ok(format!("data:{mime};base64,{}", STANDARD.encode(bytes)))
}

// HTML 预览里的 <img>、<link rel=stylesheet>、CSS url() 和 @font-face 都走这里。
// 脚本不在此列：预览不执行文档里的 JS。
#[tauri::command]
pub async fn markdown_asset(
    window: WebviewWindow,
    docs: State<'_, Documents>,
    id: String,
    relative_path: String,
) -> Result<MarkdownAsset, String> {
    let (target, ext) = document_asset_path(&window, &docs, &id, &relative_path)?;
    let limit = match ext.as_str() {
        "css" => 8 * 1024 * 1024,
        "woff" | "woff2" | "ttf" | "otf" => 16 * 1024 * 1024,
        _ => MAX_IMAGE,
    };
    let bytes = read_regular(&target, limit)?;
    let mime = match ext.as_str() {
        "css" => "text/css",
        "woff" => "font/woff",
        "woff2" => "font/woff2",
        "ttf" => "font/ttf",
        "otf" => "font/otf",
        _ => image_mime(&ext, &bytes)?,
    };
    Ok(MarkdownAsset {
        mime: mime.into(),
        base64: STANDARD.encode(bytes),
    })
}
