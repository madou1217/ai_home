use crate::integrations::{bounded_bytes, read_json, LocalService};
use reqwest::{Method, StatusCode, Url};
use serde_json::{json, Value};
use std::{collections::HashSet, process::Command};
use tauri::WebviewWindow;

const REQUIREMENTS: &str = "/v1/management/webui/requirements";

fn uuid(value: &str) -> bool {
    value.len() == 36
        && value.bytes().enumerate().all(|(i, b)| match i {
            8 | 13 | 18 | 23 => b == b'-',
            _ => b.is_ascii_hexdigit(),
        })
}

fn check_id(id: &str) -> Result<(), String> {
    if id.strip_prefix("req_md_").is_some_and(uuid) {
        Ok(())
    } else {
        Err("待办关联需求标识无效".into())
    }
}

fn scope(service: &LocalService) -> String {
    format!(
        "desktop:{}",
        service.origin().origin().ascii_serialization()
    )
}

fn service(window: &WebviewWindow, expected: &str) -> Result<LocalService, String> {
    let service = LocalService::new(window)?;
    if scope(&service) != expected {
        return Err("请切回创建需求时使用的 AIH 服务".into());
    }
    Ok(service)
}

#[tauri::command]
pub fn task_requirement_scope(window: WebviewWindow) -> Result<String, String> {
    Ok(scope(&LocalService::new(&window)?))
}

// Only send source identity, display state and the Review receipt to the webview.
fn compact(value: &Value) -> Value {
    let fields = [
        "id",
        "title",
        "source",
        "status",
        "updatedAt",
        "commitSha",
        "executionRevision",
        "reviewedAt",
        "reviewedRevision",
        "reviewedCommitSha",
    ];
    Value::Object(
        fields
            .into_iter()
            .filter_map(|key| value.get(key).map(|v| (key.to_owned(), v.clone())))
            .collect(),
    )
}

async fn list(service: &LocalService, ids: &[String]) -> Result<Vec<Value>, String> {
    for id in ids {
        check_id(id)?;
    }
    let wanted: HashSet<&str> = ids.iter().map(String::as_str).collect();
    let snapshot = read_json(service.request(Method::GET, REQUIREMENTS)).await?;
    let rows = snapshot["snapshot"]["requirements"]
        .as_array()
        .ok_or("AIH 返回的需求列表无效")?;
    Ok(rows
        .iter()
        .filter(|row| row["id"].as_str().is_some_and(|id| wanted.contains(id)))
        .map(compact)
        .collect())
}

#[tauri::command]
pub async fn task_requirement_list(
    window: WebviewWindow,
    server: String,
    ids: Vec<String>,
) -> Result<Vec<Value>, String> {
    list(&service(&window, &server)?, &ids).await
}

#[tauri::command]
pub async fn task_requirement_create(
    window: WebviewWindow,
    server: String,
    task_id: String,
    title: String,
    description: String,
    source: String,
) -> Result<Value, String> {
    let service = service(&window, &server)?;
    let id = format!("req_md_{task_id}");
    check_id(&id)?;
    let url = Url::parse(&source).map_err(|_| "待办来源地址无效")?;
    if url.scheme() != "aih"
        || url.host_str() != Some("todo")
        || url.path() != format!("/{task_id}")
        || !url.username().is_empty()
        || url.password().is_some()
        || url.port().is_some()
        || url.fragment().is_some()
        || !url
            .query_pairs()
            .any(|(k, v)| k == "client" && v == "desktop")
    {
        return Err("待办来源地址无效".into());
    }
    let response = service
        .request(Method::POST, REQUIREMENTS)
        .json(
            &json!({"id": id, "source": source, "title": title, "description": description,
            "status": "idea", "mode": "plan", "priority": 1}),
        )
        .send()
        .await
        .map_err(|_| "未收到 AIH 响应，可以重试关联同一需求")?;
    let status = response.status();
    if status == StatusCode::CONFLICT {
        return list(&service, &[id])
            .await?
            .into_iter()
            .next()
            .ok_or_else(|| "AIH 需求关联冲突".into());
    }
    let bytes = bounded_bytes(response, 8 << 20).await?;
    let body: Value =
        serde_json::from_slice(&bytes).map_err(|_| format!("AIH 服务返回无效响应 ({status})"))?;
    if !status.is_success() {
        let detail = body["error"]["message"]
            .as_str()
            .or(body["message"].as_str())
            .unwrap_or("创建需求失败");
        return Err(format!("AIH Server ({status}) {detail}"));
    }
    Ok(compact(&body["requirement"]))
}

#[tauri::command]
pub async fn task_requirement_open(
    window: WebviewWindow,
    server: String,
    id: String,
) -> Result<(), String> {
    check_id(&id)?;
    let service = service(&window, &server)?;
    let mut url = service.origin().clone();
    url.set_path("/ui/projects/requirements");
    url.query_pairs_mut()
        .append_pair("requirement", &id)
        .append_pair("markdownHost", "local");
    #[cfg(target_os = "macos")]
    let mut command = Command::new("open");
    #[cfg(target_os = "linux")]
    let mut command = Command::new("xdg-open");
    #[cfg(windows)]
    let mut command = {
        let mut cmd = Command::new("rundll32.exe");
        cmd.arg("url.dll,FileProtocolHandler");
        cmd
    };
    let status = tauri::async_runtime::spawn_blocking(move || command.arg(url.as_str()).status())
        .await
        .map_err(|e| e.to_string())?
        .map_err(|e| e.to_string())?;
    if status.success() {
        Ok(())
    } else {
        Err("未能打开需求管理".into())
    }
}
