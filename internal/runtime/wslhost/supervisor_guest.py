"""Private WSL2 execution controller. Invoked only by the Windows authority.

A natural exit receipt is authored only by its worker. Recovery may publish
a failed receipt only after a durable launch fence and kernel lifetime proof.
"""
import base64
import fcntl
import json
import os
import selectors
import signal
import stat
import subprocess
import sys
import tempfile
import time
import uuid

VERSION = 3
LIMIT = 8 * 1024 * 1024
ENV = {"PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "LANG": "C", "LC_ALL": "C"}
TERMINAL = {"exited", "interrupted", "timed_out", "failed"}


def sync_dir(directory):
    fd = os.open(directory, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def private_dir(directory):
    st = os.lstat(directory)
    if not stat.S_ISDIR(st.st_mode) or st.st_uid != os.getuid() or st.st_mode & 0o077:
        raise RuntimeError("invalid supervisor directory")
    if os.path.realpath(directory) != directory:
        raise RuntimeError("noncanonical supervisor directory")


def open_private(name, flags, mode=0o600):
    fd = os.open(name, flags | os.O_NOFOLLOW | os.O_CLOEXEC, mode)
    st = os.fstat(fd)
    if (not stat.S_ISREG(st.st_mode) or st.st_uid != os.getuid()
            or st.st_nlink != 1 or st.st_mode & 0o077):
        os.close(fd)
        raise RuntimeError("invalid supervisor file")
    return os.fdopen(fd, "rb" if flags & os.O_ACCMODE == os.O_RDONLY else "wb", buffering=0)


def read_json(name):
    with open_private(name, os.O_RDONLY) as f:
        return json.loads(f.read(65537))


def atomic_json(directory, name, value):
    # A crashed writer may leave a temporary file; PID reuse must not
    # permanently prevent the next recovery writer from publishing.
    fd, tmp = tempfile.mkstemp(prefix="." + name + ".", dir=directory)
    try:
        with os.fdopen(fd, "wb", buffering=0) as f:
            raw = json.dumps(value, separators=(",", ":")).encode()
            if f.write(raw) != len(raw):
                raise RuntimeError("short supervisor record write")
            os.fsync(f.fileno())
        os.replace(tmp, os.path.join(directory, name))
        sync_dir(directory)
    finally:
        try:
            os.unlink(tmp)
        except FileNotFoundError:
            pass


def now_ms():
    return time.time_ns() // 1_000_000


def proc_identity(pid):
    with open("/proc/%d/stat" % pid, "rb") as f:
        fields = f.read().rsplit(b") ", 1)[1].split()
    # state, ppid, ..., starttime (field 22).
    with open("/proc/%d/status" % pid, "rb") as f:
        lines = f.read().splitlines()
    nspid = next(line.split()[1:] for line in lines if line.startswith(b"NSpid:"))
    return int(fields[1]), int(fields[19]), int(nspid[-1]), os.stat("/proc/%d/ns/pid" % pid).st_ino


def init_pidfd(pid, launcher):
    # Do not signal a process merely because its number appeared in a file.
    # Bind the live child to the trusted bwrap launcher and a distinct PID
    # namespace whose init is PID 1. Verify before and after opening pidfd.
    before = proc_identity(pid)
    if before[0] != launcher or before[2] != 1 or before[3] == os.stat("/proc/self/ns/pid").st_ino:
        raise RuntimeError("sandbox init identity not proven")
    fd = os.pidfd_open(pid, 0)
    try:
        if proc_identity(pid) != before:
            raise RuntimeError("sandbox init changed")
    except BaseException:
        os.close(fd)
        raise
    return fd, before


def pidfd_exited(fd):
    import select
    p = select.poll()
    p.register(fd, select.POLLIN)
    return bool(p.poll(0))



def kernel_epoch():
    with open("/proc/sys/kernel/random/boot_id", "rt", encoding="ascii") as f:
        boot = str(uuid.UUID(f.read().strip()))
    # Require the current /proc view to actually describe this PID namespace.
    if os.readlink("/proc/self") != str(os.getpid()):
        raise RuntimeError("inconsistent procfs PID view")
    return {"boot_id": boot, "pid_namespace": os.stat("/proc/self/ns/pid").st_ino}


def recovery_record(job, name, fingerprint):
    record = read_json(os.path.join(job, name))
    if record.get("version") != 1 or record.get("fingerprint") != fingerprint:
        raise RuntimeError("invalid recovery record identity")
    return record


def start_ticks(pid):
    with open("/proc/%d/stat" % pid, "rb") as f:
        return int(f.read().rsplit(b") ", 1)[1].split()[19])


def process_gone(pid, ticks):
    # Do not signal a recovered numeric PID. An inaccessible procfs entry
    # is not evidence of exit; require a kernel-confirmed absence or exit.
    if type(pid) is not int or pid <= 1 or type(ticks) is not int or ticks <= 0:
        raise RuntimeError("invalid persisted process identity")
    try:
        fd = os.pidfd_open(pid, 0)
    except ProcessLookupError:
        return True
    try:
        if pidfd_exited(fd):
            return True
        try:
            current_ticks = start_ticks(pid)
        except FileNotFoundError:
            return pidfd_exited(fd)
        return pidfd_exited(fd) or current_ticks != ticks
    finally:
        os.close(fd)


def recovery_status(job, fingerprint):
    """Called under admission lock; only a retired worker may be recovered."""
    try:
        epoch = recovery_record(job, "worker-epoch.json", fingerprint)
        guard = open_private(os.path.join(job, "worker.lock"), os.O_WRONLY)
    except FileNotFoundError:
        return  # Old protocol jobs have no recovery proof.
    with guard:
        try:
            fcntl.flock(guard.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return  # Parent/worker still owns the lifetime guard.
        try:
            status = read_json(os.path.join(job, "status.json"))
        except FileNotFoundError:
            status = None
        if status is not None:
            if status.get("fingerprint") != fingerprint or status.get("version") != VERSION:
                raise RuntimeError("invalid worker status identity")
            if status.get("confirmed") is True:
                return
        current = kernel_epoch()
        old_boot = epoch.get("boot_id")
        old_namespace = epoch.get("pid_namespace")
        if not isinstance(old_boot, str) or str(uuid.UUID(old_boot)) != old_boot or type(old_namespace) is not int or old_namespace <= 0:
            raise RuntimeError("invalid worker epoch")
        launched = os.path.lexists(os.path.join(job, "launch-intent.json"))
        if launched:
            recovery_record(job, "launch-intent.json", fingerprint)
        proof = None
        if current["boot_id"] != old_boot:
            proof = "kernel-restarted"
        elif not launched:
            # The guard was acquired before the fork and the worker writes
            # and syncs its launch intent before Popen. No launch is possible.
            proof = "never-dispatched"
        elif current["pid_namespace"] == old_namespace:
            try:
                witness = recovery_record(job, "namespace-witness.json", fingerprint)
            except FileNotFoundError:
                return  # Crash between dispatch and verified child receipt.
            if (witness.get("boot_id") != old_boot or witness.get("pid_namespace") != old_namespace or
                    type(witness.get("init_namespace")) is not int or witness["init_namespace"] <= 0 or
                    witness["init_namespace"] == old_namespace):
                raise RuntimeError("invalid namespace witness")
            # Linux destroys a PID namespace's process family when its init
            # terminates. Also require the original bwrap launcher to be gone.
            if process_gone(witness.get("init_pid"), witness.get("init_ticks")) and process_gone(witness.get("launcher_pid"), witness.get("launcher_ticks")):
                proof = "namespace-retired"
        if proof is None:
            return
        # The worker may have died before draining output. Preserve available
        # bytes, fsync them and mark truncation instead of fabricating success.
        for name in ("stdout.log", "stderr.log"):
            with open_private(os.path.join(job, name), os.O_RDONLY) as f:
                size = os.fstat(f.fileno()).st_size
                if size > LIMIT or (not launched and size != 0):
                    raise RuntimeError("invalid recovered spool size")
                os.fsync(f.fileno())
        started = (status or {}).get("started_at") or epoch.get("at")
        if type(started) is not int or started <= 0:
            raise RuntimeError("invalid recovered start time")
        atomic_json(job, "recovery-proof.json", {"version": 1, "fingerprint": fingerprint, "proof": proof})
        atomic_json(job, "status.json", {"version": VERSION, "fingerprint": fingerprint,
                    "state": "failed" if launched else "interrupted", "exit_code": -1,
                    "started_at": started, "ended_at": max(started, now_ms()),
                    "confirmed": True, "truncated": launched})


def authority_mount(root, workspace):
    if not os.path.isabs(root) or not os.path.ismount(root) or not workspace:
        return False
    try:
        with open("/proc/self/mountinfo", "rt", encoding="ascii") as mounts:
            for line in mounts:
                fields = line.rstrip("\n").split()
                separator = fields.index("-")
                mountpoint = fields[4].replace("\\040", " ").replace("\\011", "\t").replace("\\012", "\n").replace("\\134", "\\")
                options = set(fields[5].split(","))
                filesystem = fields[separator + 1]
                source = fields[separator + 2]
                if mountpoint != root:
                    continue
                return (filesystem.startswith("fuse.") and source == "aih:" + workspace
                        and "rw" in options and "noexec" not in options
                        and "nodev" in options and "nosuid" in options)
    except (OSError, ValueError, IndexError):
        return False
    return False

def mount_health(root, workspace):
    try:
        receipt=read_json(root+".health")
        return (receipt.get("version")==VERSION and receipt.get("workspace_id")==workspace and
                receipt.get("state")=="running" and type(receipt.get("updated_at")) is int and
                0 <= now_ms()-receipt["updated_at"] <= 5000)
    except (OSError,ValueError,KeyError,TypeError):
        return False


def worker(job, request):
    fingerprint = request["fingerprint"]
    started = now_ms()
    status = {"version": VERSION, "fingerprint": fingerprint, "state": "starting",
              "exit_code": -1, "started_at": started, "ended_at": 0,
              "confirmed": False, "truncated": False}
    atomic_json(job, "status.json", status)
    if os.path.exists(os.path.join(job, "cancel.json")):
        status.update(state="interrupted", ended_at=max(started, now_ms()), confirmed=True)
        atomic_json(job, "status.json", status)
        return
    # No sandbox has been dispatched at this point; the worker can prove
    # a rejected mount preflight without inferring anything from a disk PID.
    if not authority_mount(request["root"], request["workspace_id"]) or not mount_health(request["root"], request["workspace_id"]):
        status.update(state="failed", ended_at=max(started, now_ms()), confirmed=True)
        atomic_json(job, "status.json", status)
        return
    rfd, wfd = os.pipe()
    launcher = None
    nsfd = None
    sel = selectors.DefaultSelector()
    output = []
    try:
        # All stdio is drained by the supervisor. The output cap must not
        # become RLIMIT_FSIZE on the user's actual workspace files.
        for name in ("stdout.log", "stderr.log"):
            output.append(open_private(os.path.join(job, name), os.O_WRONLY | os.O_APPEND))
        # Do not carry the Windows/WSL user's shell environment into bwrap.
        args = ["/usr/bin/bwrap", "--unshare-all", "--unshare-user", "--unshare-pid",
                "--unshare-net", "--die-with-parent", "--clearenv", "--cap-drop", "ALL",
                "--disable-userns", "--ro-bind", "/usr", "/usr", "--proc", "/proc",
                "--dev", "/dev", "--tmpfs", "/tmp", "--dir", "/tmp/home",
                "--tmpfs", "/etc", "--dir", "/workspace", "--bind", request["root"], "/workspace",
                "--symlink", "usr/bin", "/bin", "--symlink", "usr/sbin", "/sbin",
                "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
                "--chdir", request["cwd"], "--setenv", "HOME", "/tmp/home",
                "--setenv", "TMPDIR", "/tmp", "--setenv", "PATH", ENV["PATH"],
                "--setenv", "LANG", "C.UTF-8", "--json-status-fd", str(wfd),
                "--", request["executable"]] + request["args"]
        atomic_json(job, "launch-intent.json", {"version": 1, "fingerprint": fingerprint})
        launcher = subprocess.Popen(args, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                    stderr=subprocess.PIPE, close_fds=True, pass_fds=(wfd,),
                                    start_new_session=True, env=ENV, cwd="/")
        os.close(wfd)
        wfd = -1
        for stream, index in ((launcher.stdout, 0), (launcher.stderr, 1)):
            os.set_blocking(stream.fileno(), False)
            sel.register(stream, selectors.EVENT_READ, index)
        os.set_blocking(rfd, False)
        sel.register(rfd, selectors.EVENT_READ, 2)
        sizes = [0, 0]
        control = bytearray()
        child_seen = False
        exit_seen = None
        deadline = time.monotonic() + request["timeout_seconds"]
        stop_reason = None
        stop_deadline = None
        namespace_signal = False
        next_health_check = time.monotonic() + 1
        while sel.get_map() or launcher.poll() is None:
            for key, _ in sel.select(0.1):
                fd = key.fd
                data = os.read(fd, 65536)
                if not data:
                    sel.unregister(key.fileobj)
                    continue
                if key.data < 2:
                    index = key.data
                    keep = data[:max(0, LIMIT - sizes[index])]
                    if keep:
                        n = output[index].write(keep)
                        if n != len(keep):
                            raise RuntimeError("short output spool write")
                        sizes[index] += n
                    status["truncated"] |= len(keep) != len(data)
                    continue
                control.extend(data)
                if len(control) > 65536:
                    raise RuntimeError("oversized bwrap control message")
                while b"\n" in control:
                    line, _, tail = control.partition(b"\n")
                    control = bytearray(tail)
                    if not line.strip():
                        continue
                    event = json.loads(line)
                    if "child-pid" in event:
                        if child_seen or type(event["child-pid"]) is not int or event["child-pid"] <= 1:
                            raise RuntimeError("invalid bwrap child receipt")
                        child_seen = True
                        try:
                            nsfd, identity = init_pidfd(event["child-pid"], launcher.pid)
                        except (OSError, RuntimeError, StopIteration, IndexError):
                            # A very short command may already have exited.
                            # Natural termination still requires bwrap's own
                            # exit receipt, wait, and complete stream drain.
                            nsfd = None
                        if nsfd is not None:
                            # Keep the live pidfd if witness persistence fails,
                            # so finally can still terminate this namespace.
                            launcher_ticks = start_ticks(launcher.pid)
                            epoch = kernel_epoch()
                            atomic_json(job, "namespace-witness.json", {"version": 1,
                                "fingerprint": fingerprint, **epoch,
                                "init_pid": event["child-pid"], "init_ticks": identity[1],
                                "init_namespace": identity[3], "launcher_pid": launcher.pid,
                                "launcher_ticks": launcher_ticks})
                        status["state"] = "running"
                        atomic_json(job, "status.json", status)
                    if "exit-code" in event:
                        if not child_seen or exit_seen is not None or type(event["exit-code"]) is not int:
                            raise RuntimeError("invalid bwrap exit receipt")
                        exit_seen = event["exit-code"]
            if stop_reason is None:
                if os.path.exists(os.path.join(job, "cancel.json")):
                    stop_reason = "interrupted"
                elif time.monotonic() >= deadline:
                    stop_reason = "timed_out"
                elif time.monotonic() >= next_health_check:
                    next_health_check = time.monotonic() + 1
                    if not mount_health(request["root"],request["workspace_id"]):
                        stop_reason = "failed"
                if stop_reason:
                    stop_deadline = time.monotonic() + 10
            if stop_reason and not namespace_signal and nsfd is not None and not pidfd_exited(nsfd):
                signal.pidfd_send_signal(nsfd, signal.SIGKILL)
                namespace_signal = True
            if stop_deadline is not None and time.monotonic() > stop_deadline:
                raise RuntimeError("namespace termination not confirmed")
        rc = launcher.wait()
        if control.strip():
            raise RuntimeError("incomplete bwrap control record")
        if nsfd is not None and not pidfd_exited(nsfd):
            raise RuntimeError("sandbox namespace init still active")
        if not child_seen or exit_seen is None or not 0 <= exit_seen <= 255 or rc != exit_seen:
            # No trusted natural terminal receipt. Cancellation can only
            # finish with the exact init pidfd signaled and reaped plus the
            # original launcher reaped and all its output/control pipes closed.
            if not (stop_reason and namespace_signal and nsfd is not None and pidfd_exited(nsfd)):
                raise RuntimeError("sandbox exit receipt not confirmed")
        for f in output:
            os.fsync(f.fileno())
        final_reason = stop_reason if namespace_signal else None
        status.update(state=final_reason or "exited",
                      exit_code=-1 if final_reason else exit_seen,
                      ended_at=max(started, now_ms()), confirmed=True)
        atomic_json(job, "status.json", status)
    finally:
        # No disk PID signalling, no terminal receipt on exception.
        # If the exact namespace init is still live, stop it by pidfd.
        if nsfd is not None:
            try:
                if not pidfd_exited(nsfd):
                    signal.pidfd_send_signal(nsfd, signal.SIGKILL)
            except OSError:
                pass
            os.close(nsfd)
        sel.close()
        if wfd >= 0:
            os.close(wfd)
        os.close(rfd)
        for f in output:
            f.close()


def create_job(base, job, fingerprint):
    os.mkdir(job, 0o700)
    atomic_json(job, "identity.json", {"version": VERSION, "fingerprint": fingerprint})
    for name in ("stdout.log", "stderr.log"):
        with open_private(os.path.join(job, name), os.O_WRONLY | os.O_CREAT | os.O_EXCL) as f:
            os.fsync(f.fileno())
    sync_dir(job)
    sync_dir(base)


def check_identity(job, fingerprint):
    private_dir(job)
    if read_json(os.path.join(job, "identity.json")) != {"version": VERSION, "fingerprint": fingerprint}:
        raise RuntimeError("job identity mismatch")


def cancellation_tombstone(base, job):
    return os.path.join(base, "." + os.path.basename(job) + ".no-launch.json")


def complete_no_launch(base, job, fingerprint, marker):
    # The marker was persisted under the admission lock before any job
    # directory existed. No worker can start while this marker exists.
    proof = read_json(marker)
    if (proof.get("version") != VERSION or proof.get("fingerprint") != fingerprint or
            type(proof.get("at")) is not int or proof["at"] <= 0):
        raise RuntimeError("invalid cancellation tombstone")
    if not os.path.lexists(job):
        os.mkdir(job, 0o700)
    private_dir(job)
    identity = os.path.join(job, "identity.json")
    if not os.path.lexists(identity):
        atomic_json(job, "identity.json", {"version": VERSION, "fingerprint": fingerprint})
    check_identity(job, fingerprint)
    for name in ("stdout.log", "stderr.log"):
        filename = os.path.join(job, name)
        if not os.path.lexists(filename):
            with open_private(filename, os.O_WRONLY | os.O_CREAT | os.O_EXCL) as f:
                os.fsync(f.fileno())
        with open_private(filename, os.O_RDONLY) as f:
            if os.fstat(f.fileno()).st_size != 0:
                raise RuntimeError("no-launch output contradiction")
    status = {"version": VERSION, "fingerprint": fingerprint, "state": "interrupted",
              "exit_code": -1, "started_at": proof["at"], "ended_at": proof["at"],
              "confirmed": True, "truncated": False}
    status_path = os.path.join(job, "status.json")
    if os.path.lexists(status_path):
        if read_json(status_path) != status:
            raise RuntimeError("no-launch status contradiction")
    else:
        atomic_json(job, "status.json", status)
    sync_dir(job)
    sync_dir(base)


def cancel_job(base, job, request):
    fingerprint = request["fingerprint"]
    # Serialize cancellation-before-dispatch with the only admission path.
    # Persist the fence before creating the spool, so interrupted creation
    # can be resumed without guessing whether a worker ever existed.
    with open_private(os.path.join(base, ".admission.lock"), os.O_WRONLY | os.O_CREAT) as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        marker = cancellation_tombstone(base, job)
        if not os.path.lexists(marker) and not os.path.lexists(job):
            atomic_json(base, os.path.basename(marker), {"version": VERSION, "fingerprint": fingerprint, "at": now_ms()})
        if os.path.lexists(marker):
            complete_no_launch(base, job, fingerprint, marker)
        else:
            check_identity(job, fingerprint)
            atomic_json(job, "cancel.json", {"fingerprint": fingerprint})
            recovery_status(job, fingerprint)
        return {"state": "requested"}


def start(base, job, request):
    fingerprint = request["fingerprint"]
    lock_name = os.path.join(base, ".admission.lock")
    with open_private(lock_name, os.O_WRONLY | os.O_CREAT) as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        marker = cancellation_tombstone(base, job)
        if os.path.lexists(marker):
            complete_no_launch(base, job, fingerprint, marker)
            return {"state": "existing"}
        if os.path.lexists(job):
            check_identity(job, fingerprint)
            return {"state": "existing"}
        create_job(base, job, fingerprint)
        # The parent owns this lock before fork. The child inherits the same
        # open file description; closing the parent's copy is not an unlock.
        with open_private(os.path.join(job, "worker.lock"), os.O_WRONLY | os.O_CREAT | os.O_EXCL) as guard:
            fcntl.flock(guard.fileno(), fcntl.LOCK_EX)
            os.fsync(guard.fileno())
            atomic_json(job, "worker-epoch.json", {"version": 1, "fingerprint": fingerprint,
                        "at": now_ms(), **kernel_epoch()})
            pid = os.fork()
            if pid == 0:
                try:
                    lock.close()
                    os.setsid()
                    null = os.open("/dev/null", os.O_RDWR)
                    for fd in (0, 1, 2):
                        os.dup2(null, fd)
                    if null > 2:
                        os.close(null)
                    worker(job, request)
                except BaseException:
                    os._exit(1)
                os._exit(0)
            return {"state": "started"}


def snapshot(job, request):
    try:
        status = read_json(os.path.join(job, "status.json"))
    except FileNotFoundError:
        status = {"version": VERSION, "fingerprint": request["fingerprint"], "state": "starting",
                  "exit_code": -1, "started_at": 0, "ended_at": 0, "confirmed": False, "truncated": False}
    if status["confirmed"]:
        sync_dir(job)
    for stream in ("stdout", "stderr"):
        with open_private(os.path.join(job, stream + ".log"), os.O_RDONLY) as f:
            size = os.fstat(f.fileno()).st_size
            offset = request[stream + "_offset"]
            if not 0 <= offset <= size <= LIMIT:
                raise RuntimeError("invalid spool cursor")
            f.seek(offset)
            count = min(request["limit"], size - offset)
            chunk = f.read(count)
            if len(chunk) != count:
                raise RuntimeError("spool changed")
        status[stream] = base64.b64encode(chunk).decode("ascii")
        status[stream + "_size"] = size
        status[stream + "_next"] = offset + len(chunk)
    return status


def main():
    os.umask(0o077)
    raw = sys.stdin.buffer.read(1024 * 1024 + 1)
    if len(raw) > 1024 * 1024:
        raise RuntimeError("oversized management request")
    request = json.loads(raw)
    base, ident, fingerprint = request["base"], request["id"], request["fingerprint"]
    if (len(ident) != 36 or not ident.startswith("job-") or
            any(c not in "0123456789abcdef" for c in ident[4:]) or
            len(fingerprint) != 64 or any(c not in "0123456789abcdef" for c in fingerprint)):
        raise RuntimeError("invalid execution identity")
    private_dir(base)
    job = os.path.join(base, ident)
    action = request["action"]
    if action == "start":
        if (not isinstance(request.get("root"),str) or not request["root"].startswith("/") or
                not isinstance(request.get("cwd"),str) or not request["cwd"].startswith("/workspace") or
                not isinstance(request.get("workspace_id"),str) or not request["workspace_id"] or
                not isinstance(request.get("executable"),str) or not request["executable"].startswith(("/usr/bin/","/usr/sbin/")) or
                not isinstance(request.get("args"),list) or len(request["args"])>256 or
                type(request.get("timeout_seconds")) is not int or not 1<=request["timeout_seconds"]<=86400):
            raise RuntimeError("invalid guest launch specification")
        result = start(base, job, request)
    elif action == "cancel":
        result = cancel_job(base, job, request)
    elif action == "snapshot":
        with open_private(os.path.join(base, ".admission.lock"), os.O_WRONLY | os.O_CREAT) as lock:
            fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
            check_identity(job, fingerprint)
            recovery_status(job, fingerprint)
        result = snapshot(job, request)
    else:
        raise RuntimeError("invalid operation")
    print(json.dumps(result, separators=(",", ":")), flush=True)


if __name__ == "__main__":
    main()
