#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use futures_util::StreamExt;
use reqwest::{Client, Url};
use serde_json::Value;
use std::{collections::HashMap, path::PathBuf, sync::{Mutex, atomic::{AtomicBool, Ordering}, mpsc}, time::{Duration, Instant}};
use tauri::{ipc::Channel, Manager, PhysicalPosition, PhysicalSize, State, WebviewWindow};
use tokio_util::sync::CancellationToken;
mod instance;
mod inference;

#[path = "../../../../native/desktop/app_release.rs"]
mod app_release;
mod browser_setup;
mod native_selection;
mod quick;
mod workbench_keys;
mod ocr;
mod image_inbox;
mod window_corners;
mod window_icons;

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
    url.set_path(match resource {
        "models" => "/v1/models",
        "stream" => "/v1/chat/completions",
        "translation-capabilities" => "/v1/translation/capabilities",
        "translation-stream" => "/v1/translation/stream",
        "translation-cache" => "/v1/translation/cache",
        "translation-cache-clear" => "/v1/translation/cache/clear",
        _ => return Err("仅支持普通推理 API".into()),
    });
    Ok(url)
}

fn authenticated(builder: reqwest::RequestBuilder, key: &str) -> Result<reqwest::RequestBuilder, String> {
    if key.is_empty() || key.len() > 8192 || key.chars().any(|c| c.is_control() || c.is_whitespace()) { return Err("请输入有效的 API Key".into()); }
    Ok(builder.bearer_auth(key))
}

async fn error_message(response: reqwest::Response) -> String {
    let status = response.status();
    match status.as_u16(){
        401=>"API Key 无效或未授权，请重新配置".into(),
        403=>"当前 API Key 没有此模型或接口的调用权限".into(),
        404=>"API 接口或模型不存在，请检查 Base URL 和模型".into(),
        429=>"API 请求受限，请稍后重试".into(),
        _=>format!("推理 API 请求失败 (HTTP {status})"),
    }
}

#[tauri::command]
async fn request_json(state: State<'_, Runtime>, endpoint: String, key: String, resource: String, payload: Value) -> Result<Value, String> {
    if !["models","translation-capabilities","translation-cache","translation-cache-clear"].contains(&resource.as_str()) || !payload.is_null() { return Err("仅允许读取普通 API 模型目录".into()); }
    let url = self::endpoint(&endpoint, &resource)?;
    let builder=if resource=="translation-cache-clear"{state.http.post(url).json(&serde_json::json!({}))}else{state.http.get(url)};
    let response = authenticated(builder, &key)?.timeout(Duration::from_secs(20)).send().await.map_err(|e| e.to_string())?;
    if resource=="translation-capabilities" && [404,405].contains(&response.status().as_u16()){return Ok(Value::Null);}
    if !response.status().is_success() { return Err(error_message(response).await); }
    response.json().await.map_err(|_|"无效模型目录响应".into())
}

async fn run_stream(http: &Client, url: Url, key: &str, payload: Value, mut emit: impl FnMut(Value) -> Result<(), String>, token: CancellationToken, timeout_secs: u64) -> Result<(), String> {
    let routed=url.path()=="/v1/translation/stream";
    let body=if routed {inference::server_body(&payload)?} else {inference::body(&payload)?};
    let builder = authenticated(http.post(url).header("Accept", "text/event-stream").json(&body), key)?;
    let response = tokio::select! {
        _ = token.cancelled() => return Ok(()),
        result = tokio::time::timeout(Duration::from_secs(25),builder.timeout(Duration::from_secs(timeout_secs)).send()) => result.map_err(|_|"等待服务响应超时".to_string())?.map_err(|e| e.to_string())?
    };
    if !response.status().is_success() { return Err(error_message(response).await); }
    if !response.headers().get(reqwest::header::CONTENT_TYPE).and_then(|v|v.to_str().ok()).is_some_and(|v|v.split(';').next().unwrap_or("").trim().eq_ignore_ascii_case("text/event-stream")) {
        return Err("当前模型未返回 SSE 流式响应，请切换支持流式输出的模型".into());
    }
    if !routed {emit(serde_json::json!({"type":"start","from":payload["source"],"to":payload["target"]}))?;}
    let mut stream = response.bytes_stream();
    let mut buffer: Vec<u8> = Vec::new();
    let mut result=inference::Stream::default();
    while !result.finished {
        let next = tokio::select! { _ = token.cancelled() => return Ok(()), chunk = tokio::time::timeout(Duration::from_secs(30),stream.next()) => chunk.map_err(|_|"流式响应长时间没有数据".to_string())? };
        let Some(chunk) = next else { break; };
        buffer.extend_from_slice(&chunk.map_err(|e| e.to_string())?);
        while !result.finished {
            let lf = buffer.windows(2).position(|w|w==b"\n\n").map(|i|(i,2));
            let crlf = buffer.windows(4).position(|w|w==b"\r\n\r\n").map(|i|(i,4));
            let Some((index,separator)) = lf.into_iter().chain(crlf).min_by_key(|p|p.0) else {break;};
            if routed{result.server_block(&buffer[..index],&mut emit)?;}else{result.block(&buffer[..index], &mut emit)?;}
            buffer.drain(..index + separator);
        }
        if buffer.len() > 2_000_000 { return Err("响应事件过大".into()); }
    }
    if !result.finished&&!buffer.is_empty() { if routed{result.server_block(&buffer,&mut emit)?;}else{result.block(&buffer, &mut emit)?;} }
    if token.is_cancelled(){return Ok(());}
    if !result.finished||result.output.trim().is_empty(){return Err("翻译响应提前结束或未返回译文".into());}
    if !routed{emit(serde_json::json!({"type":"done","text":result.output}))?;}
    Ok(())
}

#[tauri::command]
async fn stream_translation(state: State<'_, Runtime>, id: String, endpoint: String, key: String, payload: Value, channel: Channel<Value>) -> Result<(), String> {
    if id.len() > 80 || payload.to_string().len() > 1_000_000 { return Err("请求过大".into()); }
    let url = self::endpoint(&endpoint, if payload["serverRouting"]==true{"translation-stream"}else{"stream"})?;
    let token = CancellationToken::new();
    {
        let mut map = state.streams.lock().map_err(|_| "请求锁异常")?;
        if map.len() >= 16 { return Err("并发请求过多".into()); }
        if let Some(previous) = map.insert(id.clone(), token.clone()) { previous.cancel(); }
    }
    let result = run_stream(&state.http, url, &key, payload, |event|channel.send(event).map_err(|e|e.to_string()), token, 300).await;
    if let Ok(mut map) = state.streams.lock() { map.remove(&id); }
    result
}

#[tauri::command]
fn cancel_stream(state: State<'_, Runtime>, id: String) -> Result<(), String> {
    if let Some(token) = state.streams.lock().map_err(|_| "请求锁异常")?.get(&id) { token.cancel(); }
    Ok(())
}

// The upgrade handshake is authenticated by the instance lease listener. The
// WebView may acknowledge only an outstanding, unexpired upgrade request.
struct Upgrade {
    directory: PathBuf,
    pending: Mutex<Option<Instant>>,
    ready: AtomicBool,
    handoff: Mutex<Option<Value>>,
}
fn focus_window(window: &WebviewWindow) {
    if window.is_minimized().unwrap_or(false) { let _ = window.unminimize(); }
    let _ = window.show();
    let _ = window.set_focus();
}
fn upgrade_pending(state: &Upgrade) -> bool {
    state.pending.lock().map(|p| p.is_some_and(|t| t > Instant::now())).unwrap_or(false)
}
fn prepare_upgrade(window: &WebviewWindow) {
    // Constant script, no interpolated request data. The old UI flushes its
    // current draft before acknowledging; an unresponsive UI cannot be killed.
    let _ = window.eval("window.LinguaRuntime?.prepareUpgrade()");
}
#[tauri::command]
fn take_upgrade_draft(state: State<'_, Upgrade>) -> Option<Value> {
    state.handoff.lock().ok()?.take()?.get("draft").cloned()
}
#[tauri::command]
fn window_ready(window: WebviewWindow, state: State<'_, Upgrade>) {
    state.ready.store(true, Ordering::Release);
    instance::clear_window_state(&state.directory);
    if upgrade_pending(&state) { prepare_upgrade(&window); }
    else { focus_window(&window); }
}
#[tauri::command]
fn finish_upgrade(window: WebviewWindow, state: State<'_, Upgrade>, runtime: State<'_, Runtime>, draft: Value) -> Result<(), String> {
    if !upgrade_pending(&state) { return Err("更新交接已超时，请重新启动新版本".into()); }
    // Strict allowlist: do not put credentials, form inputs or connection state
    // into the transient handoff file.
    let mut clean = serde_json::Map::new();
    for name in ["source","output","page","note"] {
        if let Some(value) = draft.get(name).and_then(Value::as_str) {
            if value.len() > 300_000 { return Err("草稿过大，无法安全交接".into()); }
            clean.insert(name.to_owned(), Value::String(value.to_owned()));
        }
    }
    let pos = window.outer_position().ok();
    let size = window.inner_size().ok();
    let placement = serde_json::json!({
        "x":pos.map(|p|p.x),"y":pos.map(|p|p.y),
        "width":size.map(|p|p.width),"height":size.map(|p|p.height),
        "maximized":window.is_maximized().unwrap_or(false)
    });
    let value = serde_json::json!({"placement":placement,"draft":clean});
    instance::write_state(&state.directory, "window.json", &value).map_err(|e|format!("保存更新交接状态失败：{e}"))?;
    if !upgrade_pending(&state) {
        instance::clear_window_state(&state.directory);
        return Err("更新交接已超时，请重新启动新版本".into());
    }
    if let Ok(mut pending) = state.pending.lock() { *pending = None; }
    if let Ok(streams) = runtime.streams.lock() { for token in streams.values() { token.cancel(); } }
    // Do not release the owner lock here: it stays held until the old process
    // has actually exited, including native WebView teardown.
    window.app_handle().exit(0);
    Ok(())
}
fn restore_placement(window: &WebviewWindow, handoff: &Value) {
    let p = &handoff["placement"];
    let Some(x)=p["x"].as_i64().and_then(|n|i32::try_from(n).ok()) else {return;};
    let Some(y)=p["y"].as_i64().and_then(|n|i32::try_from(n).ok()) else {return;};
    let Some(w)=p["width"].as_u64().and_then(|n|u32::try_from(n).ok()) else {return;};
    let Some(h)=p["height"].as_u64().and_then(|n|u32::try_from(n).ok()) else {return;};
    let monitors=window.available_monitors().unwrap_or_default();
    let Some(m)=monitors.iter().find(|m| {
        let a=m.work_area(); let (px,py)=(i64::from(x),i64::from(y));
        px>=i64::from(a.position.x) && py>=i64::from(a.position.y) &&
        px<i64::from(a.position.x)+i64::from(a.size.width) &&
        py<i64::from(a.position.y)+i64::from(a.size.height)
    }) else {return;};
    let a=m.work_area();let scale=m.scale_factor();
    let width=w.min(a.size.width.saturating_sub((16.0*scale).ceil() as u32));
    let height=h.min(a.size.height.saturating_sub((48.0*scale).ceil() as u32));
    if width>= (760.0*scale) as u32 && height>= (500.0*scale) as u32 {
        let _=window.set_size(PhysicalSize::new(width,height));
        let right=i64::from(a.position.x)+i64::from(a.size.width)-i64::from(width)-(16.0*scale).ceil() as i64;
        let bottom=i64::from(a.position.y)+i64::from(a.size.height)-i64::from(height)-(48.0*scale).ceil() as i64;
        let _=window.set_position(PhysicalPosition::new(i64::from(x).min(right).max(i64::from(a.position.x)) as i32,i64::from(y).min(bottom).max(i64::from(a.position.y)) as i32));
    }
    if p["maximized"].as_bool()==Some(true) {let _=window.maximize();}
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
    window_icons::install(window);
    window_corners::install(window);
    Ok(())
}

#[tauri::command]
async fn clipboard_read() -> Result<String, String> {
    tauri::async_runtime::spawn_blocking(move || {
        let mut clipboard = arboard::Clipboard::new().map_err(|e| e.to_string())?;
        clipboard.get_text().map_err(|e| e.to_string())
    }).await.map_err(|e| e.to_string())?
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

#[tauri::command]
async fn ocr_report(bytes: Vec<u8>, language: String, mode: String) -> Result<Value, String> {
    ocr::report(bytes, language, &mode).await
}

fn main() {
    // The CLI and the GUI invoke the same native OCR implementation.
    let mut args = std::env::args_os().skip(1);
    if let Some(flag) = args.next() {
        #[cfg(windows)]
        if flag == "--windows-ocr-worker" {
            let Some(path) = args.next() else { std::process::exit(2); };
            let lang = args.next().unwrap_or_default();
            match ocr::windows::recognize(std::path::Path::new(&path), &lang.to_string_lossy()) {
                Ok(text) => println!("{text}"),
                Err(error) => { eprintln!("Windows OCR：{error}"); std::process::exit(1); }
            }
            return;
        }
        if flag == "--import-png" {
            let result = image_inbox::enqueue(std::io::stdin().lock()).and_then(|()| {
                use std::process::{Command, Stdio};
                Command::new(std::env::current_exe()?).stdin(Stdio::null())
                    .stdout(Stdio::null()).stderr(Stdio::null()).spawn().map(|_| ())
            });
            if let Err(error) = result { eprintln!("{error}"); std::process::exit(1); }
            println!("image-queued");
            return;
        }
        if flag == "--version" || flag == "--build-info" {
            println!("{}", include_str!("../../../dist/desktop/build-info.json"));
            return;
        }
        if flag == "--ocr" || flag == "--ocr-report" || flag == "--ocr-worker" {
            let result = args.next().ok_or_else(|| "用法: lingua-desktop --ocr <image> [language]".to_string()).and_then(|path| {
                let path = std::path::PathBuf::from(path);
                let metadata = std::fs::metadata(&path).map_err(|e| e.to_string())?;
                if metadata.len() > 20 * 1024 * 1024 { return Err("图片大小必须在 20 MB 内".into()); }
                let bytes = std::fs::read(path).map_err(|e| e.to_string())?;
                let language = args.next().map(|s|s.to_string_lossy().into_owned()).unwrap_or_else(||"自动检测".into());
                #[cfg(target_os = "macos")]
                if flag == "--ocr-worker" { return ocr::vision(&bytes, &language); }
                if flag == "--ocr-report" {
                    let mode = args.next().unwrap_or_else(|| "auto".into());
                    return tauri::async_runtime::block_on(ocr::report(bytes, language, &mode.to_string_lossy())).map(|v|v.to_string());
                }
                tauri::async_runtime::block_on(ocr::recognize(bytes, language))
            });
            match result { Ok(text) => println!("{text}"), Err(error) => { eprintln!("{error}"); std::process::exit(1); } }
            return;
        }
    }
    // OCR workers deliberately bypass the GUI instance lease.
    let mut owner = match instance::acquire() {
        Ok(instance::Launch::Primary(owner)) => owner,
        Ok(instance::Launch::Existing) => return,
        Err(error) => { eprintln!("Lingua startup: {error}"); std::process::exit(1); }
    };
    let handoff = instance::window_state(&owner.directory);
    let directory = owner.directory.clone();
    let (tx, rx) = mpsc::sync_channel(8);
    owner.serve(move |action,deadline| tx.try_send((action,deadline)).is_ok()).expect("Lingua instance listener");
    let http = Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .connect_timeout(Duration::from_secs(10))
        .build().expect("HTTP client initialization");
    let runtime = Runtime { http, streams: Mutex::new(HashMap::new()) };
    tauri::Builder::default()
        .manage(runtime)
        .manage(quick::Quick::default())
        .manage(workbench_keys::Registry::default())
        .manage(Upgrade{directory,pending:Mutex::new(None),ready:AtomicBool::new(false),handoff:Mutex::new(handoff)})
        .setup(move |app| {
            if let Some(window) = app.get_webview_window("main") {
                if let Err(error) = configure_main_window(&window) { eprintln!("Window setup: {error}"); }
                if let Ok(handoff) = app.state::<Upgrade>().handoff.lock() {
                    if let Some(value) = handoff.as_ref() { restore_placement(&window,value); }
                }
            }
            quick::install(app.handle());
            let handle=app.handle().clone();
            std::thread::spawn(move || {
                while let Ok((action,deadline))=rx.recv() {
                    let app=handle.clone();
                    let _=handle.run_on_main_thread(move || {
                        if Instant::now()>=deadline {return;}
                        let Some(window)=app.get_webview_window("main") else {return;};
                        let state=app.state::<Upgrade>();
                        match action {
                            instance::Action::Activate => { if state.ready.load(Ordering::Acquire) {focus_window(&window); let _ = window.eval("window.LinguaImages?.check()");} }
                            instance::Action::Upgrade => {
                                if let Ok(mut pending)=state.pending.lock() {*pending=Some(deadline);}
                                if state.ready.load(Ordering::Acquire) {prepare_upgrade(&window);}
                            }
                        }
                    });
                }
            });
            // A frontend startup failure must not leave an invisible app forever.
            let handle=app.handle().clone();
            std::thread::spawn(move || {
                std::thread::sleep(Duration::from_secs(6));
                let app=handle.clone();
                let _=handle.run_on_main_thread(move || {
                    if !app.state::<Upgrade>().ready.load(Ordering::Acquire) {
                        if let Some(window)=app.get_webview_window("main") {focus_window(&window);}
                    }
                });
            });
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![app_release::desktop_release_info, app_release::check_desktop_release, app_release::open_desktop_release,request_json, stream_translation, cancel_stream, clipboard_write, clipboard_read, browser_setup::browser_inventory, browser_setup::prepare_browser_extension, quick::quick_configure, workbench_keys::configure_workbench_key, quick::quick_capabilities, quick::quick_permission, quick::quick_start, quick::quick_preview, quick::quick_snapshot, quick::quick_present, quick::quick_hide, quick::quick_cancel, quick::quick_retry, quick::quick_choose, quick::quick_layout, quick::quick_pin, quick::quick_authorize, quick::quick_clipboard, quick::quick_drag, image_inbox::queued_images, image_inbox::read_queued_image, image_inbox::acknowledge_image, ocr_report, ocr_image, take_upgrade_draft, window_ready, finish_upgrade])
        .build(tauri::generate_context!())
        .expect("Lingua desktop runtime")
        .run(|_app, event| {
            #[cfg(target_os="macos")]
            if let tauri::RunEvent::Reopen{..}=event {
                if let Some(window)=_app.get_webview_window("main") {focus_window(&window);}
            }
            #[cfg(not(target_os="macos"))]
            let _=event;
        });
    drop(owner);
}

#[cfg(test)]
mod endpoint_tests {
    use super::*;

    #[test]
    fn endpoint_allows_https_and_loopback_http_only() {
        assert!(endpoint("https://api.example.com/", "models").is_ok());
        assert!(endpoint("http://127.0.0.1:9527/", "models").is_ok());
        assert!(endpoint("http://localhost:9527/", "models").is_ok());
        assert!(endpoint("http://192.168.1.10:9527/", "models").is_err());
        assert!(endpoint("ftp://localhost/", "models").is_err());
    }

    #[test]
    fn endpoint_rejects_embedded_credentials_paths_queries_and_fragments() {
        for value in [
            "https://user:pass@example.com/",
            "https://api.example.com/v1",
            "https://api.example.com/?token=secret",
            "https://api.example.com/#fragment",
        ] {
            assert!(endpoint(value, "models").is_err(), "accepted {value}");
        }
    }

    #[test]
    fn endpoint_resource_allowlist_is_strict() {
        assert!(endpoint("https://api.example.com/", "models").is_ok());
        assert!(endpoint("https://api.example.com/", "admin").is_err());
        assert!(endpoint("https://api.example.com/", "arbitrary").is_err());
    }

    #[test]
    fn api_key_validation_rejects_empty_whitespace_and_control_characters() {
        let client = Client::new();
        let builder = || client.get("https://api.example.com");
        assert!(authenticated(builder(), "valid-key").is_ok());
        assert!(authenticated(builder(), "").is_err());
        assert!(authenticated(builder(), "has space").is_err());
        assert!(authenticated(builder(), "has\nnewline").is_err());
    }
}
