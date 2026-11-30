#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use futures_util::StreamExt;
use reqwest::{Client, Url};
use serde_json::Value;
use std::{collections::HashMap, sync::Mutex, time::Duration};
use tauri::{ipc::Channel, Manager, PhysicalSize, State, WebviewWindow};
use tokio_util::sync::CancellationToken;
mod ocr;
mod window_corners;

struct Runtime {
    http: Client,
    streams: Mutex<HashMap<String, CancellationToken>>,
}

fn endpoint(value: &str, resource: &str) -> Result<Url, String> {
    let mut url = Url::parse(value).map_err(|_| "服务地址无效".to_string())?;
    let loopback = matches!(url.host_str(), Some("localhost" | "127.0.0.1" | "[::1]" | "::1"));
    if !(url.scheme() == "https" || url.scheme() == "http" && loopback)
        || !url.username().is_empty() || url.password().is_some()
        || url.query().is_some() || url.fragment().is_some() || url.path() != "/"
    {
        return Err("服务必须使用 HTTPS，或本机 HTTP；地址不得包含凭据与路径".into());
    }
    if !matches!(resource, "settings" | "models" | "languages" | "providers" | "detect" | "stream") {
        return Err("不支持的 API 资源".into());
    }
    url.set_path(&format!("/v0/webui/translation/{resource}"));
    Ok(url)
}

fn authenticated(builder: reqwest::RequestBuilder, key: &str) -> Result<reqwest::RequestBuilder, String> {
    if key.len() > 8192 || key.chars().any(|c| c.is_control()) { return Err("密钥格式无效".into()); }
    Ok(if key.is_empty() { builder } else { builder.bearer_auth(key) })
}

async fn error_message(response: reqwest::Response) -> String {
    let status = response.status();
    if status.as_u16() == 401 || status.as_u16() == 403 { return "连接未授权，请填写管理密钥".into(); }
    let data = response.json::<Value>().await.unwrap_or(Value::Null);
    data.get("detail").or_else(|| data.get("message")).and_then(Value::as_str)
        .map(str::to_string).unwrap_or_else(|| format!("HTTP {status}"))
}

#[tauri::command]
async fn request_json(state: State<'_, Runtime>, endpoint: String, key: String, resource: String, payload: Value) -> Result<Value, String> {
    if resource == "stream" { return Err("请使用流式接口".into()); }
    let url = self::endpoint(&endpoint, &resource)?;
    let builder = if payload.is_null() { state.http.get(url) } else {
        if payload.to_string().len() > 1_000_000 { return Err("请求内容过大".into()); }
        state.http.post(url).json(&payload)
    };
    let response = authenticated(builder, &key)?.timeout(Duration::from_secs(30)).send().await.map_err(|e| e.to_string())?;
    if !response.status().is_success() { return Err(error_message(response).await); }
    response.json().await.map_err(|e| e.to_string())
}

fn emit_block(block: &[u8], channel: &Channel<Value>) -> Result<(), String> {
    let block = std::str::from_utf8(block).map_err(|_| "无效的 UTF-8 流事件")?;
    let data = block.lines().filter_map(|line| line.strip_prefix("data:")).map(str::trim_start).collect::<Vec<_>>().join("\n");
    if data.is_empty() || data == "[DONE]" { return Ok(()); }
    let event: Value = serde_json::from_str(&data).map_err(|e| e.to_string())?;
    channel.send(event).map_err(|e| e.to_string())
}

async fn run_stream(http: &Client, url: Url, key: &str, payload: Value, channel: Channel<Value>, token: CancellationToken) -> Result<(), String> {
    let builder = authenticated(http.post(url).header("Accept", "text/event-stream").json(&payload), key)?;
    let response = tokio::select! {
        _ = token.cancelled() => return Ok(()),
        result = builder.timeout(Duration::from_secs(300)).send() => result.map_err(|e| e.to_string())?
    };
    if !response.status().is_success() { return Err(error_message(response).await); }
    let mut stream = response.bytes_stream();
    let mut buffer: Vec<u8> = Vec::new();
    loop {
        let next = tokio::select! { _ = token.cancelled() => return Ok(()), chunk = stream.next() => chunk };
        let Some(chunk) = next else { break; };
        buffer.extend_from_slice(&chunk.map_err(|e| e.to_string())?);
        while let Some((index, separator)) = buffer.windows(2).position(|w| w == b"\n\n").map(|i| (i, 2))
            .or_else(|| buffer.windows(4).position(|w| w == b"\r\n\r\n").map(|i| (i, 4))) {
            emit_block(&buffer[..index], &channel)?;
            buffer.drain(..index + separator);
        }
        if buffer.len() > 2_000_000 { return Err("响应事件过大".into()); }
    }
    if !buffer.is_empty() { emit_block(&buffer, &channel)?; }
    Ok(())
}

#[tauri::command]
async fn stream_translation(state: State<'_, Runtime>, id: String, endpoint: String, key: String, payload: Value, channel: Channel<Value>) -> Result<(), String> {
    if id.len() > 80 || payload.to_string().len() > 1_000_000 { return Err("请求过大".into()); }
    let url = self::endpoint(&endpoint, "stream")?;
    let token = CancellationToken::new();
    {
        let mut map = state.streams.lock().map_err(|_| "请求锁异常")?;
        if map.len() >= 16 { return Err("并发请求过多".into()); }
        if let Some(previous) = map.insert(id.clone(), token.clone()) { previous.cancel(); }
    }
    let result = run_stream(&state.http, url, &key, payload, channel, token).await;
    if let Ok(mut map) = state.streams.lock() { map.remove(&id); }
    result
}

#[tauri::command]
fn cancel_stream(state: State<'_, Runtime>, id: String) -> Result<(), String> {
    if let Some(token) = state.streams.lock().map_err(|_| "请求锁异常")?.get(&id) { token.cancel(); }
    Ok(())
}

// Native window chrome, move, resize, maximize, minimize and close are owned by the OS.
fn configure_main_window(window: &WebviewWindow) -> tauri::Result<()> {
    // The native window title must match the product name on every platform.
    window.set_title("Lingua")?;
    if let Some(monitor) = window.current_monitor()?.or(window.primary_monitor()?) {
        let area = monitor.work_area();
        let inner = window.inner_size()?;
        let outer = window.outer_size()?;
        // Allow for title bar and frame; don't size the content to the full screen.
        let border_w = outer.width.saturating_sub(inner.width);
        let border_h = outer.height.saturating_sub(inner.height);
        let fallback_w = (16.0 * monitor.scale_factor()).ceil() as u32;
        let fallback_h = (48.0 * monitor.scale_factor()).ceil() as u32;
        let available_w = area.size.width.saturating_sub(border_w.max(fallback_w));
        let available_h = area.size.height.saturating_sub(border_h.max(fallback_h));
        if available_w > 0 && available_h > 0 {
            let width = inner.width.min(available_w);
            let height = inner.height.min(available_h);
            if width != inner.width || height != inner.height {
                window.set_size(PhysicalSize::new(width, height))?;
            }
        }
    }
    window.center()?;
    window_corners::install(window);
    window.show()?;
    Ok(())
}

#[tauri::command]
async fn clipboard_write(text: String) -> Result<(), String> {
    tauri::async_runtime::spawn_blocking(move || {
        let mut clipboard = arboard::Clipboard::new().map_err(|e| e.to_string())?;
        clipboard.set_text(text).map_err(|e| e.to_string())
    }).await.map_err(|e| e.to_string())?
}

#[tauri::command]
async fn ocr_image(bytes: Vec<u8>, language: String) -> Result<String, String> {
    ocr::recognize(bytes, language).await
}

fn main() {
    // The CLI and the GUI invoke the same native OCR implementation.
    let mut args = std::env::args_os().skip(1);
    if let Some(flag) = args.next() {
        if flag == "--ocr" || flag == "--ocr-worker" {
            let result = args.next().ok_or_else(|| "用法: lingua-desktop --ocr <image> [language]".to_string()).and_then(|path| {
                let path = std::path::PathBuf::from(path);
                let metadata = std::fs::metadata(&path).map_err(|e| e.to_string())?;
                if metadata.len() > 20 * 1024 * 1024 { return Err("图片大小必须在 20 MB 内".into()); }
                let bytes = std::fs::read(path).map_err(|e| e.to_string())?;
                let language = args.next().map(|s|s.to_string_lossy().into_owned()).unwrap_or_else(||"自动检测".into());
                #[cfg(target_os = "macos")]
                if flag == "--ocr-worker" { return ocr::vision(&bytes, &language); }
                tauri::async_runtime::block_on(ocr::recognize(bytes, language))
            });
            match result { Ok(text) => println!("{text}"), Err(error) => { eprintln!("{error}"); std::process::exit(1); } }
            return;
        }
    }
    let http = Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .connect_timeout(Duration::from_secs(10))
        .build().expect("HTTP client initialization");
    let runtime = Runtime { http, streams: Mutex::new(HashMap::new()) };
    tauri::Builder::default()
        .manage(runtime)
        .setup(|app| {
            if let Some(window) = app.get_webview_window("main") {
                // Never leave a hidden application if a monitor query is unavailable.
                if let Err(error) = configure_main_window(&window) {
                    eprintln!("Window setup: {error}");
                    window.show()?;
                }
            }
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![request_json, stream_translation, cancel_stream, clipboard_write, ocr_image])
        .run(tauri::generate_context!())
        .expect("Lingua desktop runtime");
}
