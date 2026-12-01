"""Private WSL PTY supervisor. Runs only under the Windows authority's ConPTY bridge."""
import fcntl
import json
import os
import signal
import stat
import sys
import time

VERSION = 1
MAX_REQUEST = 1024 * 1024
OUTPUT_QUEUE_LIMIT = 1024 * 1024
INPUT_QUEUE_LIMIT = 256 * 1024
ENV = {"PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "LANG": "C", "LC_ALL": "C"}
TERMINAL = {"exited", "interrupted", "timed_out", "failed"}


def now_ms():
    return time.time_ns() // 1_000_000


def private_dir(directory):
    st = os.lstat(directory)
    if (not stat.S_ISDIR(st.st_mode) or st.st_uid != os.getuid()
            or st.st_mode & 0o077 or os.path.realpath(directory) != directory):
        raise RuntimeError("invalid private PTY directory")


def open_private(name, flags, mode=0o600):
    fd = os.open(name, flags | os.O_NOFOLLOW | os.O_CLOEXEC, mode)
    st = os.fstat(fd)
    if (not stat.S_ISREG(st.st_mode) or st.st_uid != os.getuid()
            or st.st_nlink != 1 or st.st_mode & 0o077):
        os.close(fd)
        raise RuntimeError("invalid private PTY file")
    return os.fdopen(fd, "rb" if flags & os.O_ACCMODE == os.O_RDONLY else "wb", buffering=0)


def read_json(name):
    with open_private(name, os.O_RDONLY) as f:
        raw = f.read(MAX_REQUEST + 1)
    if len(raw) > MAX_REQUEST:
        raise RuntimeError("oversized private PTY record")
    return json.loads(raw)


def sync_dir(directory):
    fd = os.open(directory, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def atomic_json(directory, name, value):
    tmp = os.path.join(directory, "." + name + "." + str(os.getpid()))
    with open_private(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL) as f:
        f.write(json.dumps(value, separators=(",", ":")).encode())
        os.fsync(f.fileno())
    os.replace(tmp, os.path.join(directory, name))
    sync_dir(directory)


def valid_id(value):
    if not isinstance(value, str) or len(value) != 36:
        return False
    return (value[8] == "-" and value[13] == "-" and value[18] == "-"
            and value[23] == "-" and all(c in "0123456789abcdef-" for c in value)
            and value.count("-") == 4)


def valid_fingerprint(value):
    return (isinstance(value, str) and len(value) == 64
            and all(c in "0123456789abcdef" for c in value))


def valid_request(r, fingerprint):
    if not isinstance(r, dict) or r.get("fingerprint") != fingerprint:
        return False
    root, cwd = r.get("root"), r.get("cwd")
    executable, workspace = r.get("executable"), r.get("workspace_id")
    args = r.get("args")
    if (not isinstance(root, str) or not os.path.isabs(root) or os.path.normpath(root) != root
            or not isinstance(workspace, str) or not workspace or len(workspace) > 256
            or any(c in workspace for c in "\x00\r\n")
            or not isinstance(cwd, str) or not os.path.isabs(cwd) or os.path.normpath(cwd) != cwd
            or os.path.commonpath(("/workspace", cwd)) != "/workspace"
            or not isinstance(executable, str)
            or not executable.startswith(("/usr/bin/", "/usr/sbin/"))
            or os.path.normpath(executable) != executable
            or not isinstance(args, list) or len(args) > 256
            or not all(isinstance(a, str) and "\x00" not in a for a in args)
            or sum(len(a.encode("utf-8")) for a in args) + len(executable.encode("utf-8")) > 65536
            or type(r.get("rows")) is not int or not 1 <= r["rows"] <= 200
            or type(r.get("cols")) is not int or not 2 <= r["cols"] <= 500
            or type(r.get("timeout_seconds")) is not int
            or not 1 <= r["timeout_seconds"] <= 7200):
        return False
    return True


def authority_mount(root, workspace):
    if (not os.path.isabs(root) or os.path.normpath(root) != root
            or os.path.realpath(root) != root or not os.path.ismount(root) or not workspace):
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
        receipt = read_json(root + ".health")
        return (receipt.get("version") == 3 and receipt.get("workspace_id") == workspace
                and receipt.get("state") == "running"
                and type(receipt.get("updated_at")) is int
                and 0 <= now_ms() - receipt["updated_at"] <= 5000)
    except (OSError, ValueError, KeyError, TypeError):
        return False


def pid_identity(pid):
    with open("/proc/%d/stat" % pid, "rb") as f:
        fields = f.read().rsplit(b") ", 1)[1].split()
    with open("/proc/%d/status" % pid, "rb") as f:
        lines = f.read().splitlines()
    nspid = next(line.split()[1:] for line in lines if line.startswith(b"NSpid:"))
    return int(fields[1]), int(fields[19]), int(nspid[-1]), os.stat("/proc/%d/ns/pid" % pid).st_ino


def init_pidfd(pid, launcher):
    before = pid_identity(pid)
    if (before[0] != launcher or before[2] != 1
            or before[3] == os.stat("/proc/self/ns/pid").st_ino):
        raise RuntimeError("sandbox init identity not proven")
    fd = os.pidfd_open(pid, 0)
    try:
        if pid_identity(pid) != before:
            raise RuntimeError("sandbox init changed")
    except BaseException:
        os.close(fd)
        raise
    return fd


def pidfd_exited(fd):
    import select
    p = select.poll()
    p.register(fd, select.POLLIN)
    return bool(p.poll(0))


def status_record(fingerprint, state="prepared"):
    return {"version": VERSION, "fingerprint": fingerprint, "state": state,
            "pid": 0, "exit_code": -1, "started_at": 0, "ended_at": 0,
            "confirmed": False, "no_launch": False, "output_complete": True}


def job_path(base, ident):
    if not valid_id(ident):
        raise RuntimeError("invalid PTY identity")
    return os.path.join(base, "pty-" + ident)


def prepare(request):
    base, ident, fingerprint = request.get("base"), request.get("id"), request.get("fingerprint")
    payload = request.get("request")
    if not isinstance(base, str) or not os.path.isabs(base) or not valid_id(ident) or not valid_fingerprint(fingerprint):
        raise RuntimeError("invalid PTY preparation identity")
    if not valid_request(payload, fingerprint):
        raise RuntimeError("invalid PTY launch request")
    parent = os.path.dirname(base)
    if (os.path.dirname(payload["root"]) != parent
            or not os.path.basename(payload["root"]).startswith("mount-")):
        raise RuntimeError("PTY workspace is not the current session FUSE mount")
    private_dir(parent)
    if not os.path.lexists(base):
        os.mkdir(base, 0o700)
        sync_dir(parent)
    private_dir(base)
    lock_name = os.path.join(base, ".admission.lock")
    with open_private(lock_name, os.O_WRONLY | os.O_CREAT) as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        job = job_path(base, ident)
        if os.path.lexists(job):
            private_dir(job)
            identity = read_json(os.path.join(job, "identity.json"))
            existing = read_json(os.path.join(job, "request.json"))
            if identity != {"version": VERSION, "fingerprint": fingerprint} or existing != payload:
                raise RuntimeError("PTY identity or request changed")
            status = read_json(os.path.join(job, "status.json"))
            if status.get("fingerprint") != fingerprint or status.get("version") != VERSION:
                raise RuntimeError("PTY status identity changed")
            return {"state": status.get("state", "unresolved")}
        os.mkdir(job, 0o700)
        atomic_json(job, "identity.json", {"version": VERSION, "fingerprint": fingerprint})
        atomic_json(job, "request.json", payload)
        atomic_json(job, "status.json", status_record(fingerprint))
        sync_dir(job)
        sync_dir(base)
        return {"state": "prepared"}


def publish_no_launch(job, fingerprint, state):
    status = status_record(fingerprint, state)
    status.update(ended_at=now_ms(), confirmed=True, no_launch=True)
    atomic_json(job, "status.json", status)


def worker(job, request):
    fingerprint = request["fingerprint"]
    try:
        import pty
        import selectors
        import struct
        import subprocess
        import termios
        import tty
    except ImportError:
        publish_no_launch(job, fingerprint, "failed")
        return
    if not authority_mount(request["root"], request["workspace_id"]):
        publish_no_launch(job, fingerprint, "failed")
        return
    if not mount_health(request["root"], request["workspace_id"]):
        publish_no_launch(job, fingerprint, "failed")
        return
    if os.path.exists(os.path.join(job, "cancel.json")):
        publish_no_launch(job, fingerprint, "interrupted")
        return
    if not os.isatty(0) or not os.isatty(1):
        publish_no_launch(job, fingerprint, "failed")
        return

    stdin_fd, stdout_fd = sys.stdin.fileno(), sys.stdout.fileno()
    old_term = termios.tcgetattr(stdin_fd)
    old_in_flags = fcntl.fcntl(stdin_fd, fcntl.F_GETFL)
    old_out_flags = fcntl.fcntl(stdout_fd, fcntl.F_GETFL)
    master = slave = rfd = wfd = -1
    nsfd = None
    launcher = None
    sel = selectors.DefaultSelector()
    control = bytearray()
    output_queue = bytearray()
    input_queue = bytearray()
    child_seen = False
    exit_seen = None
    namespace_signal = False
    output_complete = True
    master_eof = False
    control_eof = False
    stop_reason = None
    stop_deadline = None
    signal_seen = []
    started = now_ms()
    status = status_record(fingerprint, "starting")
    status.update(started_at=started)
    atomic_json(job, "status.json", status)

    def on_signal(signum, _frame):
        signal_seen.append(signum)

    def set_interest(fd, events, data):
        try:
            sel.get_key(fd)
            if events:
                sel.modify(fd, events, data)
            else:
                sel.unregister(fd)
        except KeyError:
            if events:
                sel.register(fd, events, data)

    def child_tty():
        fcntl.ioctl(0, termios.TIOCSCTTY, 0)
        os.tcsetpgrp(0, os.getpgrp())

    try:
        signal.signal(signal.SIGINT, on_signal)
        signal.signal(signal.SIGHUP, on_signal)
        signal.signal(signal.SIGTERM, on_signal)
        tty.setraw(stdin_fd)
        fcntl.fcntl(stdin_fd, fcntl.F_SETFL, old_in_flags | os.O_NONBLOCK)
        fcntl.fcntl(stdout_fd, fcntl.F_SETFL, old_out_flags | os.O_NONBLOCK)
        master, slave = pty.openpty()
        initial = fcntl.ioctl(stdin_fd, termios.TIOCGWINSZ, b"\x00" * 8)
        rows, cols, _, _ = struct.unpack("HHHH", initial)
        rows = rows if 1 <= rows <= 200 else request["rows"]
        cols = cols if 2 <= cols <= 500 else request["cols"]
        fcntl.ioctl(master, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))
        rfd, wfd = os.pipe()
        args = ["/usr/bin/bwrap", "--unshare-all", "--unshare-user", "--unshare-pid",
                "--unshare-net", "--die-with-parent", "--clearenv", "--cap-drop", "ALL",
                "--disable-userns", "--ro-bind", "/usr", "/usr", "--proc", "/proc",
                "--dev", "/dev", "--tmpfs", "/tmp", "--dir", "/tmp/home",
                "--tmpfs", "/etc", "--dir", "/workspace", "--bind", request["root"], "/workspace",
                "--symlink", "usr/bin", "/bin", "--symlink", "usr/sbin", "/sbin",
                "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
                "--chdir", request["cwd"], "--setenv", "HOME", "/tmp/home",
                "--setenv", "TMPDIR", "/tmp", "--setenv", "PATH", ENV["PATH"],
                "--setenv", "LANG", "C.UTF-8", "--setenv", "TERM", "xterm-256color",
                "--json-status-fd", str(wfd), "--", request["executable"]] + request["args"]
        launcher = subprocess.Popen(args, stdin=slave, stdout=slave, stderr=slave,
                                    close_fds=True, pass_fds=(wfd,), start_new_session=True,
                                    env=ENV, cwd="/", preexec_fn=child_tty)
        os.close(slave)
        slave = -1
        os.close(wfd)
        wfd = -1
        for fd in (master, rfd, stdin_fd):
            os.set_blocking(fd, False)
        sel.register(master, selectors.EVENT_READ, "master")
        sel.register(rfd, selectors.EVENT_READ, "control")
        sel.register(stdin_fd, selectors.EVENT_READ, "stdin")
        deadline = time.monotonic() + request["timeout_seconds"]
        next_health = time.monotonic() + 1
        next_resize = time.monotonic() + 0.1
        last_size = (rows, cols)

        while True:
            if signal_seen:
                seen, signal_seen = signal_seen[:], []
                for signum in seen:
                    if signum == signal.SIGINT:
                        input_queue.extend(b"\x03")
                    else:
                        stop_reason = stop_reason or "interrupted"
            if launcher.poll() is not None:
                try:
                    sel.unregister(stdin_fd)
                except KeyError:
                    pass
                input_queue.clear()
            if input_queue and not master_eof:
                set_interest(master, selectors.EVENT_READ | selectors.EVENT_WRITE, "master")
            elif not master_eof:
                set_interest(master, selectors.EVENT_READ, "master")
            if output_queue:
                set_interest(stdout_fd, selectors.EVENT_WRITE, "stdout")
            else:
                try:
                    sel.unregister(stdout_fd)
                except KeyError:
                    pass

            for key, mask in sel.select(0.1):
                fd, kind = key.fd, key.data
                if kind == "master":
                    if mask & selectors.EVENT_READ:
                        try:
                            data = os.read(master, 65536)
                        except OSError as e:
                            if e.errno in (5, 9):
                                data = b""
                            else:
                                raise
                        if not data:
                            master_eof = True
                            try:
                                sel.unregister(master)
                            except KeyError:
                                pass
                        elif output_complete:
                            if len(output_queue) + len(data) > OUTPUT_QUEUE_LIMIT:
                                output_complete = False
                                output_queue.clear()
                                stop_reason = stop_reason or "failed"
                            else:
                                output_queue.extend(data)
                    if mask & selectors.EVENT_WRITE and input_queue:
                        try:
                            count = os.write(master, input_queue)
                            del input_queue[:count]
                        except BlockingIOError:
                            pass
                        except OSError:
                            input_queue.clear()
                            stop_reason = stop_reason or "interrupted"
                elif kind == "stdin":
                    try:
                        data = os.read(stdin_fd, 65536)
                    except BlockingIOError:
                        data = None
                    if data == b"":
                        stop_reason = stop_reason or "interrupted"
                        try:
                            sel.unregister(stdin_fd)
                        except KeyError:
                            pass
                    elif data:
                        if len(input_queue) + len(data) > INPUT_QUEUE_LIMIT:
                            input_queue.clear()
                            stop_reason = stop_reason or "failed"
                        else:
                            input_queue.extend(data)
                elif kind == "stdout":
                    try:
                        count = os.write(stdout_fd, output_queue)
                        del output_queue[:count]
                    except BlockingIOError:
                        pass
                    except OSError:
                        output_complete = False
                        output_queue.clear()
                        stop_reason = stop_reason or "interrupted"
                        try:
                            sel.unregister(stdout_fd)
                        except KeyError:
                            pass
                elif kind == "control":
                    data = os.read(rfd, 65536)
                    if not data:
                        control_eof = True
                        sel.unregister(rfd)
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
                            status["pid"] = event["child-pid"]
                            try:
                                nsfd = init_pidfd(event["child-pid"], launcher.pid)
                            except (OSError, RuntimeError, StopIteration, IndexError):
                                nsfd = None
                            status["state"] = "running"
                            atomic_json(job, "status.json", status)
                        if "exit-code" in event:
                            if not child_seen or exit_seen is not None or type(event["exit-code"]) is not int:
                                raise RuntimeError("invalid bwrap exit receipt")
                            exit_seen = event["exit-code"]

            if time.monotonic() >= next_resize and not master_eof:
                next_resize = time.monotonic() + 0.1
                try:
                    current = fcntl.ioctl(stdin_fd, termios.TIOCGWINSZ, b"\x00" * 8)
                    current_rows, current_cols, _, _ = struct.unpack("HHHH", current)
                    if (1 <= current_rows <= 200 and 2 <= current_cols <= 500
                            and (current_rows, current_cols) != last_size):
                        fcntl.ioctl(master, termios.TIOCSWINSZ,
                                    struct.pack("HHHH", current_rows, current_cols, 0, 0))
                        last_size = (current_rows, current_cols)
                except OSError:
                    pass

            if stop_reason is None:
                if os.path.exists(os.path.join(job, "cancel.json")):
                    stop_reason = "interrupted"
                elif time.monotonic() >= deadline:
                    stop_reason = "timed_out"
                elif time.monotonic() >= next_health:
                    next_health = time.monotonic() + 1
                    if not mount_health(request["root"], request["workspace_id"]):
                        stop_reason = "failed"
            if stop_reason and stop_deadline is None:
                stop_deadline = time.monotonic() + 10

            if stop_reason and not namespace_signal and nsfd is not None and not pidfd_exited(nsfd):
                signal.pidfd_send_signal(nsfd, signal.SIGKILL)
                namespace_signal = True
            if stop_deadline is not None and time.monotonic() > stop_deadline:
                raise RuntimeError("WSL PTY namespace termination not confirmed")

            if (launcher.poll() is not None and master_eof and control_eof
                    and not output_queue):
                break

        rc = launcher.wait()
        if control.strip():
            raise RuntimeError("incomplete bwrap control record")
        if nsfd is not None and not pidfd_exited(nsfd):
            raise RuntimeError("WSL PTY namespace init still active")
        natural = (child_seen and exit_seen is not None and 0 <= exit_seen <= 255
                   and rc == exit_seen and (nsfd is None or pidfd_exited(nsfd)))
        cancelled = (stop_reason is not None and namespace_signal and nsfd is not None
                     and pidfd_exited(nsfd))
        if not natural and not cancelled:
            raise RuntimeError("WSL PTY termination receipt not confirmed")
        final_state = stop_reason if cancelled else "exited"
        status.update(state=final_state, exit_code=-1 if cancelled else exit_seen,
                      ended_at=max(started, now_ms()), confirmed=True,
                      output_complete=output_complete)
        atomic_json(job, "status.json", status)
    finally:
        if nsfd is not None:
            try:
                if not pidfd_exited(nsfd):
                    signal.pidfd_send_signal(nsfd, signal.SIGKILL)
            except OSError:
                pass
            os.close(nsfd)
        sel.close()
        for fd in (rfd, wfd, master, slave):
            if fd >= 0:
                try:
                    os.close(fd)
                except OSError:
                    pass
        try:
            termios.tcsetattr(stdin_fd, termios.TCSADRAIN, old_term)
            fcntl.fcntl(stdin_fd, fcntl.F_SETFL, old_in_flags)
            fcntl.fcntl(stdout_fd, fcntl.F_SETFL, old_out_flags)
        except OSError:
            pass


def run_pty(base, ident, fingerprint):
    if not os.path.isabs(base) or not valid_id(ident) or not valid_fingerprint(fingerprint):
        raise RuntimeError("invalid PTY run identity")
    private_dir(os.path.dirname(base))
    private_dir(base)
    job = job_path(base, ident)
    private_dir(job)
    with open_private(os.path.join(base, ".admission.lock"), os.O_WRONLY | os.O_CREAT) as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        identity = read_json(os.path.join(job, "identity.json"))
        if identity != {"version": VERSION, "fingerprint": fingerprint}:
            raise RuntimeError("PTY run identity changed")
        status = read_json(os.path.join(job, "status.json"))
        if status.get("fingerprint") != fingerprint or status.get("version") != VERSION:
            raise RuntimeError("PTY status identity changed")
        if status.get("state") in TERMINAL:
            return
        if status.get("state") != "prepared":
            raise RuntimeError("PTY worker already dispatched or unresolved")
        request = read_json(os.path.join(job, "request.json"))
        if not valid_request(request, fingerprint):
            raise RuntimeError("PTY request identity changed")
        if (os.path.dirname(request["root"]) != os.path.dirname(base)
                or not os.path.basename(request["root"]).startswith("mount-")):
            raise RuntimeError("PTY workspace mount identity changed")
        status.update(state="starting", started_at=now_ms(), ended_at=0,
                      confirmed=False, no_launch=False, output_complete=True)
        atomic_json(job, "status.json", status)
    worker(job, request)


def snapshot(request):
    base, ident, fingerprint = request.get("base"), request.get("id"), request.get("fingerprint")
    if not isinstance(base, str) or not os.path.isabs(base) or not valid_id(ident) or not valid_fingerprint(fingerprint):
        raise RuntimeError("invalid PTY snapshot identity")
    private_dir(os.path.dirname(base))
    private_dir(base)
    job = job_path(base, ident)
    private_dir(job)
    if read_json(os.path.join(job, "identity.json")) != {"version": VERSION, "fingerprint": fingerprint}:
        raise RuntimeError("PTY snapshot identity changed")
    status = read_json(os.path.join(job, "status.json"))
    if status.get("version") != VERSION or status.get("fingerprint") != fingerprint:
        raise RuntimeError("PTY snapshot receipt changed")
    return status


def cancel(request):
    base, ident, fingerprint = request.get("base"), request.get("id"), request.get("fingerprint")
    if not isinstance(base, str) or not os.path.isabs(base) or not valid_id(ident) or not valid_fingerprint(fingerprint):
        raise RuntimeError("invalid PTY cancellation identity")
    private_dir(os.path.dirname(base))
    private_dir(base)
    job = job_path(base, ident)
    private_dir(job)
    with open_private(os.path.join(base, ".admission.lock"), os.O_WRONLY | os.O_CREAT) as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        if read_json(os.path.join(job, "identity.json")) != {"version": VERSION, "fingerprint": fingerprint}:
            raise RuntimeError("PTY cancellation identity changed")
        status = read_json(os.path.join(job, "status.json"))
        if status.get("version") != VERSION or status.get("fingerprint") != fingerprint:
            raise RuntimeError("PTY cancellation receipt changed")
        if status.get("state") == "prepared":
            status.update(state="interrupted", exit_code=-1, ended_at=now_ms(),
                          confirmed=True, no_launch=True, output_complete=True)
            atomic_json(job, "status.json", status)
            return {"state": "interrupted"}
        if status.get("state") in TERMINAL:
            return {"state": status["state"]}
        atomic_json(job, "cancel.json", {"fingerprint": fingerprint})
        return {"state": "requested"}


def cancel_by_id(request):
    base, ident = request.get("base"), request.get("id")
    if not isinstance(base, str) or not os.path.isabs(base) or not valid_id(ident):
        raise RuntimeError("invalid PTY cancellation lookup")
    private_dir(os.path.dirname(base))
    if not os.path.lexists(base):
        return {"state": "absent", "fingerprint": ""}
    private_dir(base)
    job = job_path(base, ident)
    if not os.path.lexists(job):
        return {"state": "absent", "fingerprint": ""}
    private_dir(job)
    identity = read_json(os.path.join(job, "identity.json"))
    fingerprint = identity.get("fingerprint")
    if identity.get("version") != VERSION or not valid_fingerprint(fingerprint):
        raise RuntimeError("PTY cancellation identity unavailable")
    result = cancel({"base": base, "id": ident, "fingerprint": fingerprint})
    return {"state": result["state"], "fingerprint": fingerprint}


def main():
    os.umask(0o077)
    if len(sys.argv) == 5 and sys.argv[1] == "run-pty":
        run_pty(sys.argv[2], sys.argv[3], sys.argv[4])
        return
    raw = sys.stdin.buffer.read(MAX_REQUEST + 1)
    if len(raw) > MAX_REQUEST:
        raise RuntimeError("oversized PTY management request")
    request = json.loads(raw)
    action = request.get("action")
    if action == "prepare":
        result = prepare(request)
    elif action == "snapshot":
        result = snapshot(request)
    elif action == "cancel":
        result = cancel(request)
    elif action == "cancel-by-id":
        result = cancel_by_id(request)
    else:
        raise RuntimeError("invalid PTY management operation")
    print(json.dumps(result, separators=(",", ":")), flush=True)


if __name__ == "__main__":
    main()
