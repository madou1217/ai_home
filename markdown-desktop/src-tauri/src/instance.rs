use serde::{Deserialize, Serialize};
use std::{
    collections::VecDeque,
    ffi::OsString,
    fs::{self, File, OpenOptions, TryLockError},
    io::{self, BufRead, BufReader, Read, Write},
    net::{Ipv4Addr, SocketAddr, TcpListener, TcpStream},
    path::{Path, PathBuf},
    sync::mpsc::{self, Receiver},
    thread,
    time::{Duration, Instant},
};
use tauri::{AppHandle, Manager};

const MAX_FRAME: usize = 512 * 1024;
const IO_TIMEOUT: Duration = Duration::from_secs(2);

#[derive(Serialize, Deserialize)]
struct Endpoint {
    port: u16,
    secret: String,
}

#[derive(Serialize, Deserialize)]
struct LaunchRequest {
    secret: String,
    id: String,
    files: Vec<PathBuf>,
}

// Keep the lock until the entire event loop has exited, including shutdown prompts.
pub struct Primary {
    pub lease: File,
    pub incoming: Receiver<Vec<PathBuf>>,
}

pub fn file_arguments(args: impl Iterator<Item = OsString>, cwd: &Path) -> Vec<PathBuf> {
    let mut paths_only = false;
    let mut files = Vec::new();
    for arg in args {
        if !paths_only && arg == "--" {
            paths_only = true;
        } else if paths_only || !arg.to_string_lossy().starts_with('-') {
            let path = arg
                .to_str()
                .filter(|s| s.starts_with("file:"))
                .and_then(|s| tauri::Url::parse(s).ok()?.to_file_path().ok())
                .unwrap_or_else(|| cwd.join(arg));
            files.push(path);
        }
    }
    files
}

fn nonce() -> io::Result<String> {
    let mut bytes = [0u8; 32];
    getrandom::fill(&mut bytes).map_err(io::Error::other)?;
    Ok(bytes.iter().map(|n| format!("{n:02x}")).collect())
}

fn frame(stream: &mut TcpStream) -> io::Result<Vec<u8>> {
    let mut data = Vec::new();
    BufReader::new(stream.take(MAX_FRAME as u64 + 1)).read_until(b'\n', &mut data)?;
    if data.len() > MAX_FRAME || data.last() != Some(&b'\n') {
        return Err(io::Error::other("无效的本机启动请求"));
    }
    Ok(data)
}

fn listen(listener: TcpListener, secret: String) -> io::Result<Receiver<Vec<PathBuf>>> {
    let (tx, rx) = mpsc::channel();
    thread::Builder::new()
        .name("markdown-open".into())
        .spawn(move || {
            let mut accepted = VecDeque::new();
            for client in listener.incoming() {
                let Ok(mut client) = client else { continue };
                let _ = client.set_read_timeout(Some(IO_TIMEOUT));
                let _ = client.set_write_timeout(Some(IO_TIMEOUT));
                let Ok(bytes) = frame(&mut client) else {
                    continue;
                };
                let Ok(request) = serde_json::from_slice::<LaunchRequest>(&bytes) else {
                    continue;
                };
                if request.secret != secret || request.id.len() != 64 {
                    continue;
                }
                if !accepted.contains(&request.id) {
                    if tx.send(request.files).is_err() {
                        break;
                    }
                    if accepted.len() == 512 {
                        accepted.pop_front();
                    }
                    accepted.push_back(request.id.clone());
                }
                let _ = writeln!(client, "{}", request.id);
            }
        })?;
    Ok(rx)
}

fn hand_off(state: &Path, files: &[PathBuf], id: &str) -> io::Result<()> {
    let file = File::open(state)?;
    let ep: Endpoint = serde_json::from_reader(file.take(4096)).map_err(io::Error::other)?;
    let mut stream = TcpStream::connect_timeout(
        &SocketAddr::from((Ipv4Addr::LOCALHOST, ep.port)),
        IO_TIMEOUT,
    )?;
    stream.set_read_timeout(Some(IO_TIMEOUT))?;
    stream.set_write_timeout(Some(IO_TIMEOUT))?;
    let request = LaunchRequest {
        secret: ep.secret,
        id: id.to_owned(),
        files: files.to_owned(),
    };
    serde_json::to_writer(&mut stream, &request).map_err(io::Error::other)?;
    stream.write_all(b"\n")?;
    if frame(&mut stream)?.strip_suffix(b"\n") != Some(id.as_bytes()) {
        return Err(io::Error::other("运行中的编辑器未确认请求"));
    }
    Ok(())
}

pub fn acquire(files: &[PathBuf]) -> io::Result<Option<Primary>> {
    let dir = dirs::data_local_dir()
        .ok_or_else(|| io::Error::other("无法定位用户目录"))?
        .join("com.aihome.markdown")
        .join("instance");
    fs::create_dir_all(&dir)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(&dir, fs::Permissions::from_mode(0o700))?;
    }
    let lease = OpenOptions::new()
        .create(true)
        .truncate(false)
        .read(true)
        .write(true)
        .open(dir.join("owner.lock"))?;
    let state = dir.join("endpoint.json");
    let deadline = Instant::now() + Duration::from_secs(12);
    let id = nonce()?;
    loop {
        match lease.try_lock() {
            Ok(()) => {
                let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0))?;
                let ep = Endpoint {
                    port: listener.local_addr()?.port(),
                    secret: nonce()?,
                };
                let mut temp = tempfile::NamedTempFile::new_in(&dir)?;
                serde_json::to_writer(temp.as_file_mut(), &ep).map_err(io::Error::other)?;
                let incoming = listen(listener, ep.secret)?;
                temp.persist(&state).map_err(|e| e.error)?;
                return Ok(Some(Primary { lease, incoming }));
            }
            Err(TryLockError::WouldBlock) => {
                if hand_off(&state, files, &id).is_ok() {
                    return Ok(None);
                }
                if Instant::now() >= deadline {
                    return Err(io::Error::other("已有编辑器正在运行，未能交接启动请求"));
                }
                thread::sleep(Duration::from_millis(80));
            }
            Err(TryLockError::Error(error)) => return Err(error),
        }
    }
}

pub fn receive(app: AppHandle, requests: Receiver<Vec<PathBuf>>) {
    thread::spawn(move || {
        for paths in requests {
            if paths.is_empty() {
                if let Some(window) = app
                    .webview_windows()
                    .values()
                    .find(|w| w.is_focused().unwrap_or(false))
                    .cloned()
                    .or_else(|| app.webview_windows().into_values().next())
                {
                    let _ = window.unminimize();
                    let _ = window.show();
                    let _ = window.set_focus();
                }
            } else {
                for path in paths {
                    crate::windows::open_external(&app, path);
                }
            }
        }
    });
}
