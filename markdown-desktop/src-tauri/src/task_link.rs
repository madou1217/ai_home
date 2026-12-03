use serde::{Deserialize, Serialize};
use std::path::{Path, PathBuf};
use tauri::{AppHandle, Url};

#[derive(Clone, Deserialize, Serialize)]
pub struct TaskLink {
    pub task: String,
    pub workspace: String,
}

#[derive(Clone, Deserialize, Serialize)]
#[serde(untagged)]
pub enum LaunchTarget {
    File(PathBuf),
    Task(TaskLink),
}

fn uuid(value: &str) -> bool {
    value.len() == 36
        && value.bytes().enumerate().all(|(i, c)| {
            if matches!(i, 8 | 13 | 18 | 23) {
                c == b'-'
            } else {
                c.is_ascii_hexdigit()
            }
        })
}

impl TaskLink {
    pub fn valid_view(&self) -> bool {
        (self.task.is_empty() || uuid(&self.task))
            && (self.workspace == "personal" || uuid(&self.workspace))
    }
}

impl LaunchTarget {
    pub fn from_url(url: &Url) -> Option<Self> {
        if url.scheme() == "file" {
            return url.to_file_path().ok().map(Self::File);
        }
        if url.scheme() != "aih-markdown"
            || url.host_str() != Some("todo")
            || url.port().is_some()
            || !url.username().is_empty()
            || url.password().is_some()
            || url.fragment().is_some()
        {
            return None;
        }
        let task = url.path().strip_prefix('/')?;
        let workspace = url.query_pairs().find(|(key, _)| key == "workspace")?.1;
        if !uuid(task) || !(workspace == "personal" || uuid(&workspace)) {
            return None;
        }
        Some(Self::Task(TaskLink {
            task: task.into(),
            workspace: workspace.into_owned(),
        }))
    }

    pub fn argument(value: std::ffi::OsString, cwd: &Path) -> Option<Self> {
        if let Some(raw) = value.to_str() {
            if raw.starts_with("file:") || raw.starts_with("aih-markdown:") {
                return Url::parse(raw).ok().and_then(|url| Self::from_url(&url));
            }
        }
        Some(Self::File(cwd.join(value)))
    }

    pub fn open(self, app: &AppHandle) {
        use crate::windows::{open_external, Incoming};
        open_external(
            app,
            match self {
                Self::File(path) => Incoming::File(path),
                Self::Task(link) => Incoming::Task(link),
            },
        );
    }
}
