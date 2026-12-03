// GitHub release channels for the independently packaged desktop editors.
use semver::Version;
use serde_json::{json, Value};
use std::{env::consts, process::Command, time::Duration};
use tauri::AppHandle;

const REPOSITORY: &str = "madou1217/ai_home";

fn product(app: &AppHandle) -> Result<(&'static str, &'static str), String> {
    match app.config().identifier.as_str() {
        "com.aihome.markdown" => Ok(("markdown", "AIH-Markdown")),
        "com.aihome.lingua" => Ok(("lingua", "Lingua")),
        _ => Err("未知应用".into()),
    }
}

#[tauri::command]
pub fn desktop_release_info(app: AppHandle) -> Value {
    json!({"version": app.package_info().version.to_string(), "os": consts::OS, "arch": consts::ARCH})
}

fn asset_suffix() -> Result<String, String> {
    let arch = match consts::ARCH {
        "aarch64" => "arm64",
        "x86_64" => "x64",
        _ => return Err("此架构暂未提供安装包".into()),
    };
    match consts::OS {
        "macos" => Ok(format!("macOS-{arch}.zip")),
        "windows" => Ok(format!("windows-{arch}.exe")),
        "linux" => Ok(format!("linux-{arch}.deb")),
        _ => Err("此系统暂未提供安装包".into()),
    }
}

#[tauri::command]
pub async fn check_desktop_release(app: AppHandle) -> Result<Value, String> {
    let (channel, name) = product(&app)?;
    let prefix = format!("{channel}-v");
    let suffix = asset_suffix()?;
    let client = reqwest::Client::builder()
        .user_agent(format!("{name}/{}", app.package_info().version))
        .timeout(Duration::from_secs(15))
        .build()
        .map_err(|_| "无法建立更新连接")?;
    let mut latest: Option<Version> = None;
    let mut page = 1;
    loop {
        let response = client
            .get(format!(
                "https://api.github.com/repos/{REPOSITORY}/releases"
            ))
            .query(&[("per_page", 100), ("page", page)])
            .send()
            .await
            .map_err(|_| "无法连接 GitHub，请检查网络后重试")?;
        match response.status().as_u16() {
            200 => (),
            403 | 429 => return Err("GitHub 暂时限制了检查频率，请稍后重试".into()),
            _ => return Err(format!("GitHub 暂不可用（{}）", response.status().as_u16())),
        }
        let releases: Vec<Value> = response
            .json()
            .await
            .map_err(|_| "无法读取 GitHub 发行信息")?;
        for release in &releases {
            if release["draft"] != false || release["prerelease"] != false {
                continue;
            }
            let Some(raw) = release["tag_name"]
                .as_str()
                .and_then(|t| t.strip_prefix(&prefix))
            else {
                continue;
            };
            let Ok(version) = Version::parse(raw) else {
                continue;
            };
            if !version.pre.is_empty() || !version.build.is_empty() {
                continue;
            }
            let asset = format!("{name}-{version}-{suffix}");
            let exists = release["assets"].as_array().is_some_and(|assets| {
                assets.iter().any(|a| {
                    a["name"] == asset
                        && a["state"] == "uploaded"
                        && a["size"].as_u64().unwrap_or(0) > 0
                })
            });
            if exists && latest.as_ref().is_none_or(|v| &version > v) {
                latest = Some(version);
            }
        }
        if releases.len() < 100 {
            break;
        }
        page += 1;
    }
    Ok(json!({"latest": latest.as_ref().map(ToString::to_string),
        "available": latest.is_some_and(|v| v > app.package_info().version)}))
}

#[tauri::command]
pub async fn open_desktop_release(app: AppHandle, version: String) -> Result<(), String> {
    let (channel, _) = product(&app)?;
    let version = Version::parse(&version).map_err(|_| "无效版本号")?;
    if !version.pre.is_empty() || !version.build.is_empty() {
        return Err("无效发行版本".into());
    }
    let url = format!("https://github.com/{REPOSITORY}/releases/tag/{channel}-v{version}");
    #[cfg(target_os = "windows")]
    let mut open = {
        let mut command = Command::new("rundll32.exe");
        command.arg("url.dll,FileProtocolHandler");
        command
    };
    #[cfg(target_os = "macos")]
    let mut open = Command::new("open");
    #[cfg(target_os = "linux")]
    let mut open = Command::new("xdg-open");
    let status = tauri::async_runtime::spawn_blocking(move || open.arg(url).status())
        .await
        .map_err(|_| "无法打开系统浏览器")?
        .map_err(|_| "无法启动系统浏览器")?;
    if status.success() {
        Ok(())
    } else {
        Err("系统浏览器打开失败".into())
    }
}
