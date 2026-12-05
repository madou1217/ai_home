// A short-lived, per-user inbox bridges cold starts and the single-instance
// handoff. The reader acknowledges the specific image after the UI loads it.
use std::{fs, io::{self, Read, Write}, path::PathBuf, time::{Duration, SystemTime, UNIX_EPOCH}};
use tauri::WebviewWindow;

const MAX_BYTES: u64 = 20 * 1024 * 1024;
fn directory() -> io::Result<PathBuf> {
    let path = dirs::data_local_dir().ok_or_else(|| io::Error::other("缺少本地数据目录"))?
        .join("com.aihome.lingua").join("incoming-images");
    fs::create_dir_all(&path)?;
    #[cfg(unix)]
    { use std::os::unix::fs::PermissionsExt; fs::set_permissions(&path, fs::Permissions::from_mode(0o700))?; }
    Ok(path)
}
fn valid(name: &str) -> bool {
    name.strip_suffix(".png").is_some_and(|s| s.len() == 33 && s.bytes().enumerate().all(|(i,c)|
        if i == 16 { c == b'-' } else { c.is_ascii_hexdigit() }))
}
fn entries() -> io::Result<Vec<String>> {
    let mut names = Vec::new();
    for entry in fs::read_dir(directory()?)? {
        let entry = entry?;
        let name = entry.file_name().to_string_lossy().into_owned();
        if !valid(&name) || !entry.file_type()?.is_file() { continue; }
        if entry.metadata()?.modified()?.elapsed().unwrap_or_default() > Duration::from_secs(86400) {
            let _ = fs::remove_file(entry.path());
        } else { names.push(name); }
    }
    names.sort();
    Ok(names)
}
pub fn enqueue(input: impl Read) -> io::Result<()> {
    enqueue_at(input, directory()?)
}

fn enqueue_at(mut input: impl Read, dir: PathBuf) -> io::Result<()> {
    fs::create_dir_all(&dir)?;
    let mut bytes = Vec::new();
    (&mut input).take(MAX_BYTES+1).read_to_end(&mut bytes)?;
    if bytes.len() as u64 > MAX_BYTES || !bytes.starts_with(b"\x89PNG\r\n\x1a\n") {
        return Err(io::Error::other("请选择 20 MB 内的 PNG 图片"));
    }
    let gate = fs::OpenOptions::new().read(true).write(true).create(true).truncate(false).open(dir.join("inbox.lock"))?;
    gate.lock()?;
    if entries()?.len() >= 12 { return Err(io::Error::other("请先在 Lingua 中查看已收到的图片")); }
    let mut image = tempfile::NamedTempFile::new_in(&dir)?;
    image.write_all(&bytes)?;
    let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_micros();
    let mut random = [0u8; 8];
    getrandom::fill(&mut random).map_err(|e|io::Error::other(e.to_string()))?;
    let name = format!("{stamp:016x}-{:016x}.png",u64::from_le_bytes(random));
    image.persist_noclobber(dir.join(name)).map_err(|e| e.error)?;
    Ok(())
}
fn allowed(window: &WebviewWindow) -> Result<(), String> {
    if window.label() == "main" { Ok(()) } else { Err("请在图片翻译工作台打开".into()) }
}
#[tauri::command]
pub fn queued_images(window: WebviewWindow) -> Result<Vec<String>, String> {
    allowed(&window)?;
    entries().map_err(|e|e.to_string())
}
fn file(window: &WebviewWindow, id: &str) -> Result<PathBuf, String> {
    allowed(window)?;
    if !valid(id) { return Err("图片编号无效".into()); }
    let path = directory().map_err(|e|e.to_string())?.join(id);
    let meta = fs::symlink_metadata(&path).map_err(|e|e.to_string())?;
    if !meta.is_file() || meta.len() > MAX_BYTES { return Err("图片无效".into()); }
    Ok(path)
}
#[tauri::command]
pub fn read_queued_image(window: WebviewWindow, id: String) -> Result<tauri::ipc::Response,String> {
    let bytes = fs::read(file(&window,&id)?).map_err(|e| e.to_string())?;
    Ok(tauri::ipc::Response::new(bytes))
}
#[tauri::command]
pub fn acknowledge_image(window: WebviewWindow, id: String) -> Result<(),String> {
    fs::remove_file(file(&window,&id)?).map_err(|e|e.to_string())
}


#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Cursor;

    fn png() -> Vec<u8> {
        b"\x89PNG\r\n\x1a\nfixture-image".to_vec()
    }

    #[test]
    fn accepts_only_generated_image_identifiers() {
        assert!(valid("0123456789abcdef-0123456789abcdef.png"));
        assert!(!valid("../0123456789abcdef-0123456789abcdef.png"));
        assert!(!valid("0123456789abcdef-0123456789abcdeg.png"));
        assert!(!valid("0123456789abcdef-0123456789abcdef.jpg"));
    }

    #[test]
    fn enqueue_persists_png_with_private_unique_name() {
        let dir = tempfile::tempdir().unwrap();
        enqueue_at(Cursor::new(png()), dir.path().to_owned()).unwrap();
        let files: Vec<_> = fs::read_dir(dir.path()).unwrap().map(Result::unwrap)
            .filter(|entry| valid(&entry.file_name().to_string_lossy())).collect();
        assert_eq!(files.len(), 1);
        let name = files[0].file_name().to_string_lossy().into_owned();
        assert!(valid(&name));
        assert_eq!(fs::read(files[0].path()).unwrap(), png());
    }

    #[test]
    fn enqueue_rejects_non_png_and_oversized_input() {
        let dir = tempfile::tempdir().unwrap();
        assert!(enqueue_at(Cursor::new(b"not a png"), dir.path().to_owned()).is_err());
        let oversized = vec![0u8; MAX_BYTES as usize + 1];
        assert!(enqueue_at(Cursor::new(oversized), dir.path().to_owned()).is_err());
        assert!(fs::read_dir(dir.path()).unwrap().next().is_none());
    }
}
