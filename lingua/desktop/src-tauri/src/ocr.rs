mod consensus;
mod providers;
#[cfg(windows)]
pub mod windows;
#[cfg(target_os = "macos")]
mod vision;
#[cfg(target_os = "macos")]
pub use vision::vision;
use providers::PROVIDERS;
use serde_json::{json, Value};
use std::io::Write;

pub async fn report(bytes: Vec<u8>, language: String, mode: &str) -> Result<Value, String> {
    if bytes.is_empty() || bytes.len() > 20 * 1024 * 1024 {
        return Err("请选择 20 MB 内的图片".into());
    }
    if !matches!(mode, "auto" | "verify") && !PROVIDERS.iter().any(|p| p.id() == mode) {
        return Err(format!("本平台没有 OCR 引擎 {mode}"));
    }
    let mut image = tempfile::NamedTempFile::new().map_err(|e| e.to_string())?;
    image.write_all(&bytes).map_err(|e| e.to_string())?;
    drop(bytes);
    let mut candidates = Vec::new();
    let mut failures = Vec::new();
    for provider in PROVIDERS {
        if mode != "verify" && mode != "auto" && mode != provider.id() { continue; }
        match provider.read(image.path(), &language).await {
            Ok(text) => {
                candidates.push(json!({"provider":provider.id(),"text":text}));
                if mode != "verify" { break; }
            }
            Err(error) => failures.push(format!("{} · {error}", provider.id())),
        }
    }
    if candidates.is_empty() { return Err(failures.join("；")); }
    // Exact consensus selects the initial transcription. On a tie retain the
    // platform preference, while keeping every alternative available to review.
    let mut first = &candidates[0];
    let votes = |c: &Value| candidates.iter().filter(|v| v["text"] == c["text"]).count();
    for candidate in &candidates[1..] {
        if votes(candidate) > votes(first) { first = candidate; }
    }
    let agreement = if candidates.len() < 2 { "single" }
        else if candidates.iter().all(|c| c["text"] == first["text"]) { "agree" }
        else { "review" };
    let original = first["text"].as_str().unwrap_or_default();
    let others: Vec<_> = candidates.iter().filter(|c| c["provider"] != first["provider"])
        .filter_map(|c| c["text"].as_str()).collect();
    let merged = if votes(first) == 1 { consensus::reconcile(original, &others) } else { None };
    let provider = if merged.is_some() { "多引擎合并" } else { first["provider"].as_str().unwrap_or_default() };
    Ok(json!({"text":merged.as_deref().unwrap_or(original),"provider":provider,"agreement":agreement,
              "candidates":candidates,"unavailable":failures}))
}

pub async fn recognize(bytes: Vec<u8>, language: String) -> Result<String, String> {
    let result = report(bytes, language, "auto").await?;
    Ok(result["text"].as_str().unwrap_or_default().to_owned())
}
