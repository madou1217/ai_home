use std::{ffi::OsString, path::Path, process::Output, time::Duration};
use tokio::process::Command;

#[derive(Copy, Clone)]
pub(super) enum Provider {
    #[cfg(target_os = "macos")]
    Vision,
    #[cfg(windows)]
    Windows,
    Tesseract,
    Rapid,
}

pub(super) const PROVIDERS: &[Provider] = &[
    #[cfg(target_os = "macos")]
    Provider::Vision,
    #[cfg(windows)]
    Provider::Windows,
    Provider::Tesseract,
    Provider::Rapid,
];

async fn run(mut command: Command, timeout: u64) -> Result<Output, String> {
    command.kill_on_drop(true);
    #[cfg(windows)]
    command.creation_flags(0x08000000);
    let result = tokio::time::timeout(Duration::from_secs(timeout), command.output())
        .await.map_err(|_| "识别超时".to_owned())?.map_err(|e| e.to_string())?;
    if !result.status.success() {
        let stderr = String::from_utf8_lossy(&result.stderr);
        return Err(stderr.lines().last().unwrap_or("识别进程失败").chars().take(250).collect());
    }
    Ok(result)
}

fn tesseract_executable() -> OsString {
    #[cfg(target_os = "macos")]
    for candidate in ["/opt/homebrew/bin/tesseract", "/usr/local/bin/tesseract"] {
        if Path::new(candidate).is_file() { return candidate.into(); }
    }
    "tesseract".into()
}

fn rapid_python() -> OsString {
    if let Some(path) = std::env::var_os("LINGUA_RAPIDOCR_PYTHON") {
        return path;
    }
    let interpreter = if cfg!(windows) { "Scripts/python.exe" } else { "bin/python" };
    if let Some(dir) = dirs::data_local_dir() {
        let path = dir.join("com.aihome.lingua/ocr").join(interpreter);
        if path.is_file() { return path.into_os_string(); }
    }
    if cfg!(windows) { "python".into() } else { "python3".into() }
}

async fn tesseract(image: &Path, language: &str) -> Result<Output, String> {
    let exe = tesseract_executable();
    let desired = match language {
        "简体中文" => &["chi_sim", "eng"][..], "繁體中文" => &["chi_tra","eng"],
        "日本語" => &["jpn","eng"], "한국어" => &["kor","eng"], "English" => &["eng"],
        _ => &["eng","chi_sim","chi_tra","jpn","kor"],
    };
    // An app-local language pack also works when the OS package manager only
    // installed English. An explicit TESSDATA_PREFIX always takes precedence.
    let managed = dirs::data_local_dir().map(|p| p.join("com.aihome.lingua/ocr/tessdata"))
        .filter(|p| std::env::var_os("TESSDATA_PREFIX").is_none()
            && p.join(format!("{}.traineddata", desired[0])).is_file());
    let command = || {
        let mut cmd = Command::new(&exe);
        if let Some(dir) = &managed { cmd.env("TESSDATA_PREFIX", dir); }
        cmd
    };
    let mut list = command();
    list.arg("--list-langs");
    let available = run(list, 10).await.map_err(|e| format!("检查 Tesseract 和语言包：{e}"))?;
    let langs = String::from_utf8_lossy(&available.stdout);
    let installed = |name: &str| langs.lines().any(|l| l.trim() == name);
    if language != "自动检测" && !installed(desired[0]) {
        return Err(format!("缺少 OCR 语言包 {}", desired[0]));
    }
    let selected: Vec<_> = desired.iter().copied().filter(|l| installed(l)).collect();
    if selected.is_empty() { return Err("未安装识别语言包".into()); }
    let mut cmd = command();
    cmd.arg(image).arg("stdout").arg("-l").arg(selected.join("+"));
    run(cmd, 60).await
}

impl Provider {
    pub(super) fn id(self) -> &'static str {
        match self {
            #[cfg(target_os = "macos")]
            Self::Vision => "Apple Vision",
            #[cfg(windows)]
            Self::Windows => "Windows OCR",
            Self::Tesseract => "Tesseract", Self::Rapid => "RapidOCR",
        }
    }

    pub(super) async fn read(self, image: &Path, language: &str) -> Result<String, String> {
        let output = match self {
            #[cfg(target_os = "macos")]
            Self::Vision => {
                let mut cmd = Command::new(std::env::current_exe().map_err(|e|e.to_string())?);
                cmd.arg("--ocr-worker").arg(image).arg(language);
                run(cmd, 60).await?
            }
            #[cfg(windows)]
            Self::Windows => {
                let mut cmd = Command::new(std::env::current_exe().map_err(|e| e.to_string())?);
                cmd.arg("--windows-ocr-worker").arg(image).arg(language);
                run(cmd, 60).await?
            }
            Self::Tesseract => tesseract(image, language).await?,
            Self::Rapid => {
                if !matches!(language, "自动检测" | "English" | "简体中文") {
                    return Err("当前 RapidOCR 模型支持中英文".into());
                }
                let mut cmd = Command::new(rapid_python());
                cmd.env("PYTHONIOENCODING", "utf-8").arg("-c").arg(include_str!("rapid.py")).arg(image);
                run(cmd, 90).await?
            }
        };
        let text = String::from_utf8_lossy(&output.stdout).trim().to_owned();
        if text.is_empty() { Err("未识别到文字".into()) } else { Ok(text) }
    }
}
