use std::time::Duration;

fn validate(bytes: &[u8]) -> Result<(), String> {
    if bytes.is_empty() || bytes.len() > 20 * 1024 * 1024 {
        Err("图片大小必须在 20 MB 内".into())
    } else { Ok(()) }
}

#[cfg(target_os = "macos")]
pub fn vision(bytes: &[u8], language: &str) -> Result<String, String> {
    validate(bytes)?;
    use std::ffi::{c_char, CStr, CString};
    extern "C" {
        fn lingua_vision_ocr(bytes: *const u8, length: usize, language: *const c_char, error_out: *mut *mut c_char) -> *mut c_char;
        fn lingua_vision_free(value: *mut c_char);
    }
    let lang = CString::new(language).map_err(|_| "识别语言无效")?;
    let mut error = std::ptr::null_mut();
    // Vision owns all Objective-C objects inside an autoreleasepool.
    unsafe {
        let result = lingua_vision_ocr(bytes.as_ptr(), bytes.len(), lang.as_ptr(), &mut error);
        if result.is_null() {
            if error.is_null() { return Err("系统 OCR 失败".into()); }
            let message = CStr::from_ptr(error).to_string_lossy().into_owned();
            lingua_vision_free(error);
            return Err(message);
        }
        let text = CStr::from_ptr(result).to_string_lossy().trim().to_string();
        lingua_vision_free(result);
        Ok(text)
    }
}

#[cfg(not(target_os = "macos"))]
async fn tesseract(bytes: Vec<u8>, language: String) -> Result<String, String> {
    use std::io::Write;
    let mut command = tokio::process::Command::new("tesseract");
    command.arg("--list-langs").kill_on_drop(true);
    let available = tokio::time::timeout(Duration::from_secs(10), command.output()).await
        .map_err(|_| "OCR 初始化超时".to_string())?
        .map_err(|_| "本机缺少 Tesseract OCR 或其运行环境".to_string())?;
    let output = String::from_utf8_lossy(&available.stdout);
    let languages: Vec<&str> = output.lines().map(str::trim).collect();
    let desired = match language.as_str() {
        "简体中文" => "chi_sim", "日本語" => "jpn", "한국어" => "kor", "English" => "eng", _ => ""
    };
    let selected = if desired.is_empty() {
        ["eng","chi_sim","chi_tra","jpn","kor"].into_iter().filter(|l| languages.contains(l)).collect::<Vec<_>>().join("+")
    } else if languages.contains(&desired) { desired.to_string() } else { return Err(format!("缺少 OCR 语言包：{desired}")); };
    if selected.is_empty() { return Err("未安装受支持的 OCR 语言包".into()); }
    let mut file = tempfile::NamedTempFile::new().map_err(|e| e.to_string())?;
    file.write_all(&bytes).map_err(|e| e.to_string())?;
    let mut command = tokio::process::Command::new("tesseract");
    command.arg(file.path()).arg("stdout").arg("-l").arg(selected).kill_on_drop(true);
    let output = tokio::time::timeout(Duration::from_secs(60), command.output()).await
        .map_err(|_| "OCR 识别超时".to_string())?.map_err(|e| e.to_string())?;
    if !output.status.success() { return Err(format!("OCR 识别失败：{}", String::from_utf8_lossy(&output.stderr).chars().take(300).collect::<String>())); }
    Ok(String::from_utf8_lossy(&output.stdout).trim().to_string())
}

pub async fn recognize(bytes: Vec<u8>, language: String) -> Result<String, String> {
    validate(&bytes)?;
    #[cfg(target_os = "macos")]
    {
        use std::io::Write;
        let mut image = tempfile::NamedTempFile::new().map_err(|e| e.to_string())?;
        image.write_all(&bytes).map_err(|e| e.to_string())?;
        let exe = std::env::current_exe().map_err(|e| e.to_string())?;
        let mut command = tokio::process::Command::new(exe);
        command.arg("--ocr-worker").arg(image.path()).arg(language).kill_on_drop(true);
        let output = tokio::time::timeout(Duration::from_secs(60), command.output())
            .await.map_err(|_| "系统 OCR 识别超时".to_string())?.map_err(|e| e.to_string())?;
        if !output.status.success() {
            return Err(String::from_utf8_lossy(&output.stderr).trim().chars().take(300).collect());
        }
        Ok(String::from_utf8_lossy(&output.stdout).trim().to_string())
    }
    #[cfg(not(target_os = "macos"))]
    { tesseract(bytes, language).await }
}
