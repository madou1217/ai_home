// A per-user, version-aware GUI lease. The OS releases locks on process death.
// Never unlink lock files: doing so would allow two independent locked inodes.
use semver::Version;
use serde_json::{json, Value};
use std::{
    fs::{self, File, OpenOptions, TryLockError},
    io::{self, BufRead, BufReader, Read, Write},
    net::{Ipv4Addr, SocketAddr, TcpListener, TcpStream},
    path::{Path, PathBuf},
    thread,
    time::{Duration, Instant},
};

const WAIT: Duration = Duration::from_secs(20);
const PAUSE: Duration = Duration::from_millis(80);
const IO_TIMEOUT: Duration = Duration::from_millis(800);
const MAX_MESSAGE: u64 = 4096;

pub enum Launch {
    Primary(Owner),
    Existing,
}
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Action {
    Activate,
    Upgrade,
}
pub struct Owner {
    // Retained on the stack for the full application lifetime, including shutdown.
    _lease: File,
    listener: Option<TcpListener>,
    token: String,
    version: Version,
    pub directory: PathBuf,
}

fn lock_file(path: &Path) -> io::Result<File> {
    OpenOptions::new().read(true).write(true).create(true).truncate(false).open(path)
}
fn try_lock(file: &File) -> io::Result<bool> {
    match file.try_lock() {
        Ok(()) => Ok(true),
        Err(TryLockError::WouldBlock) => Ok(false),
        Err(TryLockError::Error(e)) => Err(e),
    }
}
fn private_dir() -> io::Result<PathBuf> {
    let root = dirs::data_local_dir().ok_or_else(|| io::Error::other("Missing local application data directory"))?;
    let path = root.join("com.aihome.lingua").join("instance-v1");
    fs::create_dir_all(&path)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(&path, fs::Permissions::from_mode(0o700))?;
    }
    Ok(path)
}
pub fn write_state(dir: &Path, name: &str, value: &Value) -> io::Result<()> {
    let mut file = tempfile::NamedTempFile::new_in(dir)?;
    serde_json::to_writer(file.as_file_mut(), value)?;
    file.as_file_mut().sync_all()?;
    file.persist(dir.join(name)).map_err(|e| e.error)?;
    Ok(())
}
fn read_state_limited(dir: &Path, name: &str, limit: u64) -> io::Result<Value> {
    let file = File::open(dir.join(name))?;
    if file.metadata()?.len() > limit {
        return Err(io::Error::other("Oversized instance state"));
    }
    serde_json::from_reader(file).map_err(io::Error::other)
}
pub fn window_state(dir: &Path) -> Option<Value> {
    read_state_limited(dir, "window.json", 1_000_000).ok()
}
pub fn clear_window_state(dir: &Path) {
    let _ = fs::remove_file(dir.join("window.json"));
}
fn token() -> io::Result<String> {
    let mut bytes = [0u8; 32];
    getrandom::fill(&mut bytes).map_err(|e| io::Error::other(e.to_string()))?;
    Ok(bytes.iter().map(|b| format!("{b:02x}")).collect())
}
fn read_message(stream: &mut TcpStream) -> io::Result<Value> {
    let mut line = Vec::new();
    BufReader::new(stream.take(MAX_MESSAGE+1)).read_until(b'\n', &mut line)?;
    if line.len() as u64 > MAX_MESSAGE || !line.ends_with(b"\n") {
        return Err(io::Error::other("Invalid instance message"));
    }
    serde_json::from_slice(&line).map_err(io::Error::other)
}
fn send_message(stream: &mut TcpStream, value: &Value) -> io::Result<()> {
    serde_json::to_writer(&mut *stream, value)?;
    stream.write_all(b"\n")?;
    stream.flush()
}
fn request(dir: &Path, version: &Version, deadline: Instant) -> io::Result<String> {
    let state = read_state_limited(dir, "owner.json", MAX_MESSAGE)?;
    let port = state["port"].as_u64().filter(|p| *p > 0 && *p <= 65535).ok_or_else(|| io::Error::other("Invalid port"))?;
    let secret = state["token"].as_str().filter(|s| s.len() == 64).ok_or_else(|| io::Error::other("Invalid instance identity"))?;
    let mut socket = TcpStream::connect_timeout(&SocketAddr::from((Ipv4Addr::LOCALHOST, port as u16)), IO_TIMEOUT)?;
    socket.set_read_timeout(Some(IO_TIMEOUT))?;
    socket.set_write_timeout(Some(IO_TIMEOUT))?;
    let remaining = deadline.saturating_duration_since(Instant::now()).as_millis().saturating_sub(1500);
    if remaining < 100 {return Err(io::Error::other("Launch deadline expired"));}
    send_message(&mut socket, &json!({"token":secret,"version":version.to_string(),"ttl_ms":remaining.min(12_000) as u64}))?;
    let response = read_message(&mut socket)?;
    // An old endpoint must not be mistaken for a new owner after a restart.
    if response["token"].as_str() != Some(secret) {
        return Err(io::Error::other("Instance identity mismatch"));
    }
    response["status"].as_str().map(str::to_owned).ok_or_else(|| io::Error::other("Invalid instance response"))
}
pub fn acquire() -> io::Result<Launch> {
    acquire_at(private_dir()?, Version::parse(env!("CARGO_PKG_VERSION")).map_err(io::Error::other)?, WAIT)
}
fn acquire_at(directory: PathBuf, version: Version, wait: Duration) -> io::Result<Launch> {
    fs::create_dir_all(&directory)?;
    let deadline = Instant::now() + wait;
    // Serialize launch negotiations, including the brief upgrade handoff. No
    // lower-version contender can slip into the gap while the upgrader waits.
    let gate = lock_file(&directory.join("launch.lock"))?;
    while !try_lock(&gate)? {
        if Instant::now() >= deadline { return Err(io::Error::other("Lingua launch negotiation timed out")); }
        thread::sleep(PAUSE);
    }
    let lease = lock_file(&directory.join("owner.lock"))?;
    let mut accepted = false;
    loop {
        if try_lock(&lease)? {
            let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0))?;
            let token = token()?;
            write_state(&directory, "owner.json", &json!({"port":listener.local_addr()?.port(),"token":token,"version":version.to_string()}))?;
            return Ok(Launch::Primary(Owner{_lease:lease,listener:Some(listener),token,version,directory}));
        }
        if !accepted {
            match request(&directory, &version, deadline).as_deref() {
                Ok("activate") => return Ok(Launch::Existing),
                Ok("upgrade") => accepted = true,
                _ => {}
            }
        }
        if Instant::now() >= deadline {
            // Fail closed. A hung old instance is never killed and no duplicate GUI opens.
            return Err(io::Error::other("Lingua is already running; the instance did not finish the handoff"));
        }
        thread::sleep(PAUSE);
    }
}
impl Owner {
    pub fn serve(&mut self, handle: impl Fn(Action, Instant) -> bool + Send + 'static) -> io::Result<()> {
        let listener = self.listener.take().ok_or_else(|| io::Error::other("Instance listener already started"))?;
        let token = self.token.clone();
        let version = self.version.clone();
        thread::Builder::new().name("lingua-instance".into()).spawn(move || {
            for stream in listener.incoming() {
                let Ok(mut stream) = stream else { continue; };
                let _ = stream.set_read_timeout(Some(IO_TIMEOUT));
                let _ = stream.set_write_timeout(Some(IO_TIMEOUT));
                let Ok(message) = read_message(&mut stream) else { continue; };
                if message["token"].as_str() != Some(token.as_str()) { continue; }
                let Some(candidate) = message["version"].as_str().and_then(|s| Version::parse(s).ok()) else { continue; };
                let action = if candidate.cmp_precedence(&version).is_gt() { Action::Upgrade } else { Action::Activate };
                // Older protocol peers did not send a TTL. Accept them with
                // the original bounded default, preserving version compatibility.
                let ttl = message["ttl_ms"].as_u64().unwrap_or(12_000).min(12_000);
                if ttl == 0 {continue;}
                let status = if !handle(action, Instant::now()+Duration::from_millis(ttl)) { "retry" } else if action == Action::Upgrade { "upgrade" } else { "activate" };
                let _ = send_message(&mut stream, &json!({"token":token,"status":status}));
            }
        })?;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::{Arc, atomic::{AtomicUsize,Ordering}, mpsc};
    fn v(s:&str)->Version{Version::parse(s).unwrap()}
    fn primary(dir:&Path, version:&str)->Owner {
        match acquire_at(dir.to_owned(),v(version),Duration::from_secs(3)).unwrap() {
            Launch::Primary(o)=>o,_=>panic!("expected primary")
        }
    }
    #[test]
    fn equal_and_older_activate_including_build_metadata() {
        let dir=tempfile::tempdir().unwrap();let mut owner=primary(dir.path(),"0.4.0");
        let count=Arc::new(AtomicUsize::new(0));let c=count.clone();
        owner.serve(move |a,_|{assert_eq!(a,Action::Activate);c.fetch_add(1,Ordering::SeqCst);true}).unwrap();
        let joins:Vec<_>=(0..8).map(|i|{let p=dir.path().to_owned();thread::spawn(move||{
            let s=["0.3.9","0.4.0","0.4.0+build.2","0.4.0-rc.1"][i%4];
            assert!(matches!(acquire_at(p,v(s),Duration::from_secs(5)).unwrap(),Launch::Existing));
        })}).collect();
        for j in joins{j.join().unwrap()}
        assert_eq!(count.load(Ordering::SeqCst),8);
    }
    #[test]
    fn newer_waits_for_release_then_becomes_primary() {
        let dir=tempfile::tempdir().unwrap();let mut old=primary(dir.path(),"0.4.0");
        let (tx,rx)=mpsc::channel();old.serve(move|a,_|{assert_eq!(a,Action::Upgrade);tx.send(()).is_ok()}).unwrap();
        let p=dir.path().to_owned();let next=thread::spawn(move||primary(&p,"0.4.1"));
        rx.recv_timeout(Duration::from_secs(2)).unwrap();
        thread::sleep(Duration::from_millis(150));assert!(!next.is_finished());
        drop(old);let mut new=next.join().unwrap();new.serve(|a,_|a==Action::Activate).unwrap();
        assert!(matches!(acquire_at(dir.path().to_owned(),v("0.4.0"),Duration::from_secs(3)).unwrap(),Launch::Existing));
    }
    #[test]
    fn unresponsive_owner_fails_closed_and_stale_state_recovers() {
        let dir=tempfile::tempdir().unwrap();let mut old=primary(dir.path(),"0.4.0");
        old.serve(|_,_|true).unwrap();
        assert!(acquire_at(dir.path().to_owned(),v("0.5.0"),Duration::from_millis(1800)).is_err());
        drop(old);let _new=primary(dir.path(),"0.5.0");
    }
}
