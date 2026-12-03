use crate::documents::EXTENSIONS;
use std::path::PathBuf;

fn document_path(raw: &str) -> Option<String> {
    let raw = raw.trim();
    if raw.len() > 32768 || raw.contains(['\0', '\r', '\n']) {
        return None;
    }
    let text = raw
        .strip_prefix('"')
        .and_then(|s| s.strip_suffix('"'))
        .or_else(|| raw.strip_prefix('\'').and_then(|s| s.strip_suffix('\'')))
        .unwrap_or(raw);
    let path = if text
        .get(..5)
        .is_some_and(|s| s.eq_ignore_ascii_case("file:"))
    {
        let url = tauri::Url::parse(text).ok()?;
        if url.query().is_some() || url.fragment().is_some() {
            return None;
        }
        url.to_file_path().ok()?
    } else {
        #[cfg(unix)]
        let text = text.replace("\\ ", " ");
        PathBuf::from(text)
    };
    let extension = path.extension()?.to_str()?;
    (path.is_absolute()
        && EXTENSIONS
            .iter()
            .any(|ext| extension.eq_ignore_ascii_case(ext)))
    .then(|| path.to_string_lossy().into_owned())
}

#[cfg(target_os = "macos")]
extern "C" {
    fn markdown_read_pasteboard(interactive: bool) -> *mut std::ffi::c_char;
    fn markdown_free_pasteboard(text: *mut std::ffi::c_char);
}

#[cfg(target_os = "macos")]
#[tauri::command]
pub async fn current_markdown_path(interactive: bool) -> Option<String> {
    // The native method returns a private, owned copy or null. Only a matching
    // document path crosses IPC, including when the pasteboard contains text.
    unsafe {
        let text = markdown_read_pasteboard(interactive);
        if text.is_null() {
            return None;
        }
        let path = std::ffi::CStr::from_ptr(text)
            .to_str()
            .ok()
            .and_then(document_path);
        markdown_free_pasteboard(text);
        path
    }
}

#[cfg(target_os = "windows")]
#[tauri::command]
pub async fn current_markdown_path(interactive: bool) -> Option<String> {
    use clipboard_win::{formats, Clipboard, Getter};
    let _ = interactive;
    let _clipboard = Clipboard::new_attempts(3).ok()?;
    let mut files: Vec<String> = Vec::new();
    if formats::FileList.read_clipboard(&mut files).is_ok() && !files.is_empty() {
        return (files.len() == 1)
            .then(|| document_path(&files[0]))
            .flatten();
    }
    let mut text = String::new();
    formats::Unicode.read_clipboard(&mut text).ok()?;
    document_path(&text)
}

#[cfg(target_os = "linux")]
#[tauri::command]
pub async fn current_markdown_path(app: tauri::AppHandle, interactive: bool) -> Option<String> {
    let _ = interactive;
    let (tx, rx) = tokio::sync::oneshot::channel();
    app.run_on_main_thread(move || {
        let clipboard = gtk::Clipboard::get(&gtk::gdk::SELECTION_CLIPBOARD);
        clipboard.request_contents(
            &gtk::gdk::Atom::intern("text/uri-list"),
            move |clipboard, data| {
                let files = data.uris();
                if files.is_empty() {
                    clipboard.request_text(move |_, text| {
                        let _ = tx.send(text.and_then(document_path));
                    });
                } else {
                    let _ = tx.send(
                        (files.len() == 1)
                            .then(|| document_path(&files[0]))
                            .flatten(),
                    );
                }
            },
        );
    })
    .ok()?;
    rx.await.ok().flatten()
}
