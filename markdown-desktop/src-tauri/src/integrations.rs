// The editor has typed access to the same local AIH services as Lumen. The
// management key stays in the host. No command accepts a URL or shell command.
use base64::{engine::general_purpose::STANDARD, Engine};
use reqwest::{Client, Method, RequestBuilder, Response, Url};
use rusqlite::{Connection, OpenFlags};
use serde::Deserialize;
use serde_json::{json, Value};
use std::{env, path::PathBuf, process::Command, time::Duration};
use tauri::{ipc::Channel, Manager, WebviewWindow};

const CLIPS: &str = "/v1/management/webui/clipboard/items";
const TRANSLATION: &str = "/v1/management/webui/translation";
const MAX_BLOB: usize = 32 * 1024 * 1024;

pub(crate) struct LocalService {
    http: Client,
    origin: Url,
    key: String,
}

impl LocalService {
    pub(crate) fn new(window: &WebviewWindow) -> Result<Self, String> {
        let mut config = Value::Null;
        let home = window
            .app_handle()
            .path()
            .home_dir()
            .map_err(|e| e.to_string())?;
        let db = env::var_os("AIH_HOME_DIR")
            .map(PathBuf::from)
            .unwrap_or_else(|| home.join(".ai_home"))
            .join("aih.db");
        if let Ok(conn) = Connection::open_with_flags(db, OpenFlags::SQLITE_OPEN_READ_ONLY) {
            if let Ok(raw) = conn.query_row(
                "SELECT value FROM app_kv WHERE key='config:server'",
                [],
                |row| row.get::<_, String>(0),
            ) {
                config = serde_json::from_str(&raw).unwrap_or(Value::Null);
            }
        }
        let port = env::var("AIH_SERVER_PORT")
            .ok()
            .and_then(|s| s.parse::<u16>().ok())
            .or_else(|| config["port"].as_u64().and_then(|n| u16::try_from(n).ok()))
            .or_else(|| config["port"].as_str()?.parse::<u16>().ok())
            .unwrap_or(9527);
        let address =
            env::var("AIH_SERVER_ORIGIN").unwrap_or_else(|_| format!("http://127.0.0.1:{port}"));
        let origin = Url::parse(&address).map_err(|_| "AIH 本机服务地址无效")?;
        if !matches!(origin.scheme(), "http" | "https")
            || !matches!(origin.host_str(), Some("localhost" | "127.0.0.1" | "[::1]"))
            || origin.path() != "/"
            || origin.query().is_some()
            || origin.fragment().is_some()
            || !origin.username().is_empty()
            || origin.password().is_some()
        {
            return Err("请选择本机 AIH Server 的回环地址".into());
        }
        let key = env::var("AIH_SERVER_MANAGEMENT_KEY")
            .ok()
            .filter(|s| !s.trim().is_empty())
            .or_else(|| config["managementKey"].as_str().map(str::to_owned))
            .unwrap_or_default();
        if key.trim().is_empty() {
            return Err("未找到本机 AIH Server 管理密钥，请先配置 AIH Server".into());
        }
        let http = Client::builder()
            .no_proxy()
            .redirect(reqwest::redirect::Policy::none())
            .connect_timeout(Duration::from_secs(4))
            .timeout(Duration::from_secs(120))
            .build()
            .map_err(|e| e.to_string())?;
        Ok(Self { http, origin, key })
    }

    pub(crate) fn origin(&self) -> &Url {
        &self.origin
    }

    pub(crate) fn request(&self, method: Method, path: &str) -> RequestBuilder {
        let mut url = self.origin.clone();
        url.set_path(path);
        self.http.request(method, url).bearer_auth(&self.key)
    }
}

async fn send(request: RequestBuilder) -> Result<Response, String> {
    let response = request
        .send()
        .await
        .map_err(|_| "无法连接本机 AIH Server，请检查服务是否运行")?;
    if response.status() == reqwest::StatusCode::ACCEPTED {
        return Err("剪贴板正在从源设备取回内容，请稍后重试".into());
    }
    if !response.status().is_success() {
        let status = response.status();
        let details: Value =
            serde_json::from_slice(&bounded_bytes(response, 64 * 1024).await.unwrap_or_default())
                .unwrap_or_default();
        let detail = details["message"]
            .as_str()
            .or(details["detail"].as_str())
            .or(details["error"]["message"].as_str())
            .or(details["error"].as_str())
            .unwrap_or("请求失败");
        return Err(format!("AIH Server ({status}) {detail}"));
    }
    Ok(response)
}

pub(crate) async fn bounded_bytes(mut response: Response, max: usize) -> Result<Vec<u8>, String> {
    let mut bytes = Vec::new();
    while let Some(chunk) = response.chunk().await.map_err(|_| "AIH 响应中断")? {
        if chunk.len() > max - bytes.len() {
            return Err("AIH 服务返回内容过大".into());
        }
        bytes.extend_from_slice(&chunk);
    }
    Ok(bytes)
}

pub(crate) async fn read_json(request: RequestBuilder) -> Result<Value, String> {
    let bytes = bounded_bytes(send(request).await?, MAX_BLOB).await?;
    serde_json::from_slice(&bytes).map_err(|_| "AIH 服务未返回有效 JSON".into())
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ListQuery {
    limit: u16,
    kind: Option<String>,
    q: Option<String>,
    after: Option<Cursor>,
    before: Option<i64>,
}
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Cursor {
    pinned: bool,
    last_seen_at_ms: i64,
    id: String,
}

#[tauri::command]
pub async fn clipboard_list(window: WebviewWindow, query: ListQuery) -> Result<Value, String> {
    let service = LocalService::new(&window)?;
    let mut request = service
        .request(Method::GET, CLIPS)
        .query(&[("limit", query.limit.clamp(1, 200))]);
    if let Some(kind) = query.kind {
        request = request.query(&[("kind", kind)]);
    }
    if let Some(q) = query.q {
        request = request.query(&[("q", q)]);
    }
    if let Some(before) = query.before {
        request = request.query(&[("before", before)]);
    }
    if let Some(c) = query.after {
        request = request.query(&[
            ("afterPinned", c.pinned.to_string()),
            ("afterSeen", c.last_seen_at_ms.to_string()),
            ("afterId", c.id),
        ]);
    }
    let result = read_json(request).await?;
    result
        .get("items")
        .filter(|v| v.is_array())
        .cloned()
        .ok_or_else(|| "剪贴板响应缺少条目列表".into())
}

fn valid_clip_id(id: &str) -> Result<(), String> {
    if id.is_empty()
        || id.len() > 100
        || !id
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
    {
        return Err("无效的剪贴板条目".into());
    }
    Ok(())
}

fn clip_content(window: &WebviewWindow, id: &str) -> Result<RequestBuilder, String> {
    valid_clip_id(id)?;
    Ok(LocalService::new(window)?.request(Method::GET, &format!("{CLIPS}/{id}/content")))
}

#[tauri::command]
pub async fn clipboard_materialize(window: WebviewWindow, id: String) -> Result<Value, String> {
    valid_clip_id(&id)?;
    read_json(
        LocalService::new(&window)?.request(Method::POST, &format!("{CLIPS}/{id}/materialize")),
    )
    .await
}

#[tauri::command]
pub async fn clipboard_text(window: WebviewWindow, id: String) -> Result<String, String> {
    String::from_utf8(bounded_bytes(send(clip_content(&window, &id)?).await?, MAX_BLOB).await?)
        .map_err(|_| "剪贴板条目不是 UTF-8 文本".into())
}

#[tauri::command]
pub async fn clipboard_image(window: WebviewWindow, id: String) -> Result<String, String> {
    let response = send(clip_content(&window, &id)?).await?;
    let mime = response
        .headers()
        .get("content-type")
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .split(';')
        .next()
        .unwrap_or("")
        .to_owned();
    if !matches!(
        mime.as_str(),
        "image/png" | "image/jpeg" | "image/webp" | "image/gif"
    ) {
        return Err("剪贴板条目没有可用的图片".into());
    }
    Ok(format!(
        "data:{mime};base64,{}",
        STANDARD.encode(bounded_bytes(response, MAX_BLOB).await?)
    ))
}

#[tauri::command]
pub async fn translation_options(window: WebviewWindow) -> Result<Value, String> {
    let service = LocalService::new(&window)?;
    let settings =
        read_json(service.request(Method::GET, &format!("{TRANSLATION}/settings"))).await?;
    let languages =
        read_json(service.request(Method::GET, &format!("{TRANSLATION}/languages"))).await?;
    let choices = languages["languages"]
        .as_array()
        .ok_or("翻译服务未返回语种")?
        .iter()
        .map(|lang| json!({"value":lang["code"],"label":lang["label"]}))
        .collect::<Vec<_>>();
    // Keep the saved translation route usable if model discovery is unavailable.
    let catalog = read_json(service.request(Method::GET, &format!("{TRANSLATION}/models")))
        .await
        .unwrap_or(Value::Null);
    let models: Vec<_> = catalog["models"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(|m| Some(json!({"id":m["id"].as_str()?, "provider":m["provider"].as_str()?})))
        .collect();
    Ok(json!({"target":settings["settings"]["target"],"languages":choices,"models":models}))
}

#[derive(Deserialize)]
pub struct TranslationModel {
    id: String,
    provider: String,
}

#[tauri::command]
pub async fn translate_selection(
    window: WebviewWindow,
    text: String,
    target: String,
    progress: Channel<String>,
    model: Option<TranslationModel>,
) -> Result<String, String> {
    let service = LocalService::new(&window)?;
    let mut body = json!({"text":text, "source":"auto", "target":target, "targetPolicy":"explicit", "operation":"selection"});
    if let Some(model) = model {
        body["routes"] = json!([{"provider":"aih-gateway", "modelProvider":model.provider,
            "model":model.id, "enabled":true, "operations":["selection"]}]);
    }
    let request = service
        .request(Method::POST, &format!("{TRANSLATION}/stream"))
        .header("Accept", "text/event-stream")
        .json(&body);
    let mut response = send(request).await?;
    let mut buffer = Vec::new();
    let mut start = 0;
    while let Some(chunk) = response.chunk().await.map_err(|_| "翻译流中断")? {
        buffer.extend_from_slice(&chunk);
        while let Some(end) = buffer[start..]
            .iter()
            .position(|b| *b == b'\n')
            .map(|n| n + start)
        {
            let line = std::str::from_utf8(&buffer[start..end])
                .map_err(|_| "无效的翻译响应")?
                .trim_end();
            start = end + 1;
            let Some(data) = line.strip_prefix("data:") else {
                continue;
            };
            let event: Value = serde_json::from_str(data.trim()).map_err(|_| "无效的翻译事件")?;
            match event["type"].as_str() {
                Some("delta") => {
                    if let Some(delta) = event["content"].as_str() {
                        progress
                            .send(delta.to_string())
                            .map_err(|_| "编辑窗口已关闭")?;
                    }
                }
                Some("done") => {
                    return event["text"]
                        .as_str()
                        .filter(|s| !s.is_empty())
                        .map(str::to_owned)
                        .ok_or_else(|| "翻译结果为空".into())
                }
                Some("error") => {
                    return Err(event["message"]
                        .as_str()
                        .or(event["code"].as_str())
                        .unwrap_or("翻译失败")
                        .into())
                }
                _ => {}
            }
        }
        buffer.drain(..start);
        start = 0;
        if buffer.len() > 4_000_000 {
            return Err("翻译事件过大".into());
        }
    }
    Err("翻译服务未返回最终结果".into())
}

#[tauri::command]
pub async fn launcher_apps(window: WebviewWindow, q: String) -> Result<Value, String> {
    let response = read_json(
        LocalService::new(&window)?
            .request(Method::GET, "/v1/management/launcher/apps")
            .query(&[("q", q.as_str()), ("limit", "40")]),
    )
    .await?;
    let items = response["apps"].as_array().ok_or("启动器未返回应用目录")?;
    Ok(Value::Array(
        items
            .iter()
            .filter_map(|app| {
                Some(json!({"id": app["id"].as_str()?, "name": app["name"].as_str()?}))
            })
            .collect(),
    ))
}

#[tauri::command]
pub async fn launcher_open(window: WebviewWindow, id: String) -> Result<(), String> {
    send(
        LocalService::new(&window)?
            .request(Method::POST, "/v1/management/launcher/open")
            .json(&json!({"id": id})),
    )
    .await?;
    Ok(())
}

#[tauri::command]
pub async fn open_companion(window: WebviewWindow, target: String) -> Result<(), String> {
    match target.as_str() {
        "launcher" => {
            send(LocalService::new(&window)?.request(Method::POST, "/v1/management/launcher/show"))
                .await?;
            Ok(())
        }
        "clipboard" => {
            let binary = if cfg!(windows) { "aih.exe" } else { "aih" };
            let home = window
                .app_handle()
                .path()
                .home_dir()
                .map_err(|e| e.to_string())?;
            let mut choices = vec![
                home.join(".local").join("bin").join(binary),
                home.join(".ai_home").join("bin").join(binary),
            ];
            if let Some(dir) = env::var_os("LOCALAPPDATA") {
                choices.push(PathBuf::from(dir).join("aih").join(binary));
            }
            #[cfg(unix)]
            choices.extend([
                PathBuf::from("/opt/homebrew/bin/aih"),
                PathBuf::from("/usr/local/bin/aih"),
                PathBuf::from("/usr/bin/aih"),
            ]);
            if let Some(path) = env::var_os("PATH") {
                choices.extend(
                    env::split_paths(&path)
                        .filter(|d| d.is_absolute())
                        .map(|d| d.join(binary)),
                );
            }
            let cli = choices
                .iter()
                .find(|p| p.is_file())
                .ok_or("未找到已安装的 aih CLI")?
                .clone();
            let status = tauri::async_runtime::spawn_blocking(move || {
                Command::new(cli)
                    .args(["clip", "orbit", "--workspace"])
                    .status()
            })
            .await
            .map_err(|_| "启动剪贴板管理失败")?
            .map_err(|_| "启动 aih 失败")?;
            if status.success() {
                Ok(())
            } else {
                Err("剪贴板管理未能打开".into())
            }
        }
        _ => Err("未知的联动工具".into()),
    }
}
