"""Private WSL PTY supervisor. Runs only under the Windows authority's ConPTY bridge."""
import fcntl
import json
import os
import signal
import stat
import sys
import tempfile
import time
import uuid

VERSION = 1
MAX_REQUEST = 1024 * 1024
OUTPUT_QUEUE_LIMIT = 1024 * 1024
INPUT_QUEUE_LIMIT = 256 * 1024
ENV = {"PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "LANG": "C", "LC_ALL": "C"}
TERMINAL = {"exited", "interrupted", "timed_out", "failed"}

# Executed as a short-lived Python shim, then replaced by bwrap. The durable
# launch record is written while this process is blocked on its private gate.
# If its PTY supervisor dies, PDEATHSIG kills bwrap; --die-with-parent then
# retires PID 1 and every remaining process in the sandbox namespace.
LAUNCHER_SHIM = r'''import ctypes, fcntl, os, signal, sys, termios
parent = int(sys.argv[1])
gate = int(sys.argv[2])
argv = sys.argv[3:]
libc = ctypes.CDLL(None, use_errno=True)
if libc.prctl(38, 1, 0, 0, 0) != 0: os._exit(125)
if libc.prctl(1, signal.SIGKILL, 0, 0, 0) != 0: os._exit(125)
if os.getppid() != parent: os._exit(125)
token = os.read(gate, 1)
os.close(gate)
if token != b"1": os._exit(125)
fcntl.ioctl(0, termios.TIOCSCTTY, 0)
os.tcsetpgrp(0, os.getpgrp())
os.execve(argv[0], argv, {"PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "LANG": "C", "LC_ALL": "C"})
'''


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


def cancellation_requested(job, fingerprint):
    path = os.path.join(job, "cancel.json")
    if not os.path.lexists(path):
        return False
    record = read_json(path)
    if record != {"fingerprint": fingerprint}:
        raise RuntimeError("PTY cancellation identity changed")
    return True


def sync_dir(directory):
    fd = os.open(directory, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def atomic_json(directory, name, value):
    # A crashed writer may leave a temporary file. Never let PID reuse or a
    # stale temp name prevent a later recovery writer from publishing.
    fd, tmp = tempfile.mkstemp(prefix="." + name + ".", dir=directory)
    try:
        with os.fdopen(fd, "wb", buffering=0) as f:
            raw = json.dumps(value, separators=(",", ":")).encode()
            if f.write(raw) != len(raw):
                raise RuntimeError("short private PTY record write")
            os.fsync(f.fileno())
        os.replace(tmp, os.path.join(directory, name))
        sync_dir(directory)
    finally:
        try:
            os.unlink(tmp)
        except FileNotFoundError:
            pass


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
    return fd, before


def pidfd_exited(fd):
    import select
    p = select.poll()
    p.register(fd, select.POLLIN)
    events = p.poll(0)
    if any(mask & (select.POLLNVAL | select.POLLERR) for _, mask in events):
        raise RuntimeError("invalid PTY pidfd poll result")
    return any(mask & (select.POLLIN | select.POLLHUP) for _, mask in events)


def start_ticks(pid):
    with open("/proc/%d/stat" % pid, "rb") as f:
        return int(f.read().rsplit(b") ", 1)[1].split()[19])


def kernel_epoch():
    with open("/proc/sys/kernel/random/boot_id", "rt", encoding="ascii") as f:
        boot = str(uuid.UUID(f.read().strip()))
    if os.readlink("/proc/self") != str(os.getpid()):
        raise RuntimeError("inconsistent procfs PID view")
    return {"boot_id": boot, "pid_namespace": os.stat("/proc/self/ns/pid").st_ino,
            "observer_init_ticks": start_ticks(1)}


def process_gone(pid, ticks):
    # A persisted PID is evidence, never authority to signal. Re-open it as a
    # pidfd and compare start time so PID reuse cannot satisfy the proof.
    if type(pid) is not int or pid <= 1 or type(ticks) is not int or ticks <= 0:
        raise RuntimeError("invalid persisted PTY process identity")
    try:
        fd = os.pidfd_open(pid, 0)
    except ProcessLookupError:
        return True
    try:
        if pidfd_exited(fd):
            return True
        try:
            current = start_ticks(pid)
        except FileNotFoundError:
            return pidfd_exited(fd)
        return pidfd_exited(fd) or current != ticks
    finally:
        os.close(fd)


def recovery_record(job, name, fingerprint):
    record = read_json(os.path.join(job, name))
    if record.get("version") != 1 or record.get("fingerprint") != fingerprint:
        raise RuntimeError("invalid PTY recovery record identity")
    return record


# The command is not executable until its namespace witness is durable.
# Never use bwrap --block-fd as a positive-token gate: EOF can unblock it.
COMMAND_GATE = r'''import json, os, sys, time
fingerprint = sys.argv[1]
deadline = time.monotonic() + 60
while True:
    try:
        with open("/run/aih-command-gate/release.json", "rb") as f:
            record = json.loads(f.read(4096))
    except FileNotFoundError:
        if time.monotonic() >= deadline: os._exit(125)
        time.sleep(0.025)
        continue
    if record != {"version": 1, "fingerprint": fingerprint}: os._exit(125)
    os.execv(sys.argv[2], sys.argv[2:])
'''


def prepare_command_gate(job):
    directory = os.path.join(job, "command-gate")
    os.mkdir(directory, 0o700)
    private_dir(directory)
    guard = open_private(os.path.join(job, "sandbox.lock"), os.O_WRONLY | os.O_CREAT | os.O_EXCL)
    try:
        fcntl.flock(guard.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
        os.fsync(guard.fileno())
        sync_dir(directory)
        sync_dir(job)
        return directory, guard
    except BaseException:
        guard.close()
        raise


def gate_evidence(guard, directory):
    st = os.fstat(guard.fileno())
    ds = os.stat(directory, follow_symlinks=False)
    return {"command_gate_version": 1, "sandbox_lock_dev": st.st_dev,
            "sandbox_lock_ino": st.st_ino, "gate_dir_dev": ds.st_dev,
            "gate_dir_ino": ds.st_ino}


def bwrap_launch_evidence(guard, directory):
    result = gate_evidence(guard, directory)
    binary = os.stat("/usr/bin/bwrap")
    result.update(sandbox_lock_fd=guard.fileno(), bwrap_dev=binary.st_dev,
                  bwrap_ino=binary.st_ino)
    return result


def inspect_owned_bwrap(pid, job, launch, namespace_init):
    # This is positive identification only. An unreadable proc entry or a
    # scan without a match is NEVER a process-family termination receipt.
    if launch.get("command_gate_version") != 1 or any(
            type(launch.get(key)) is not int or launch[key] <= 0 for key in
            ("sandbox_lock_fd", "bwrap_dev", "bwrap_ino")):
        return None
    try:
        identity = pid_identity(pid)
        if namespace_init:
            if identity[2] != 1 or identity[3] == launch["pid_namespace"]:
                return None
        elif (pid != launch["launcher_pid"] or identity[1] != launch["launcher_ticks"] or
              identity[3] != launch["pid_namespace"] or identity[2] != pid):
            return None
        exe = os.stat("/proc/%d/exe" % pid)
        if (exe.st_dev, exe.st_ino) != (launch["bwrap_dev"], launch["bwrap_ino"]):
            return None
        with open("/proc/%d/cmdline" % pid, "rb") as f:
            raw = f.read(262145)
        if len(raw) > 262144 or not raw.endswith(b"\0"):
            return None
        argv = raw[:-1].split(b"\0")
        if not argv or argv[0] != b"/usr/bin/bwrap" or b"--" not in argv:
            return None
        options = argv[1:argv.index(b"--")]
        expected = os.fsencode(os.path.join(job, "command-gate"))
        if options.count(b"--sync-fd") != 1:
            return None
        idx = options.index(b"--sync-fd")
        if options[idx+1:idx+2] != [str(launch["sandbox_lock_fd"]).encode()]:
            return None
        if not any(options[i:i+3] == [b"--ro-bind", expected, b"/run/aih-command-gate"]
                   for i in range(len(options))):
            return None
        if b"--unshare-pid" not in options or b"--die-with-parent" not in options:
            return None
        if namespace_init:
            fd_path = "/proc/%d/fd/%d" % (pid, launch["sandbox_lock_fd"])
            st = os.stat(fd_path)
            if (st.st_dev, st.st_ino) != (launch["sandbox_lock_dev"], launch["sandbox_lock_ino"]):
                return None
        return identity
    except (OSError, ValueError, IndexError, StopIteration):
        return None


def pin_owned_bwrap(pid, job, launch, namespace_init):
    before = inspect_owned_bwrap(pid, job, launch, namespace_init)
    if before is None:
        return None
    try:
        fd = os.pidfd_open(pid, 0)
    except ProcessLookupError:
        return None
    try:
        if pidfd_exited(fd) or inspect_owned_bwrap(pid, job, launch, namespace_init) != before:
            os.close(fd)
            return None
        return fd, before
    except BaseException:
        os.close(fd)
        raise


def retire_owned_launcher(job, launch):
    pinned = pin_owned_bwrap(launch["launcher_pid"], job, launch, False)
    if pinned is not None:
        fd, _ = pinned
        try:
            signal.pidfd_send_signal(fd, signal.SIGKILL)
        except ProcessLookupError:
            pass
        finally:
            os.close(fd)


def retire_owned_init(job, fingerprint, launch, witness=None):
    if launch.get("command_gate_version") != 1:
        return
    directory = validate_gate_directory(job, launch)
    if witness is None and os.path.lexists(os.path.join(directory, "release.json")):
        return  # Contradictory/missing release evidence must not be guessed.
    # Without a witness, find a unique PID 1 holding the recorded inherited
    # lock, running the exact original bwrap binary with this job's gate argv.
    candidates = []
    try:
        pids = [witness["init_pid"]] if witness is not None else [
            int(name) for name in os.listdir("/proc") if name.isdigit() and int(name) > 1]
        for pid in pids:
            pinned = pin_owned_bwrap(pid, job, launch, True)
            if pinned is None:
                continue
            fd, identity = pinned
            if witness is not None and (identity[1] != witness["init_ticks"] or identity[3] != witness["init_namespace"]):
                os.close(fd)
                continue
            candidates.append((pid, fd, identity))
            if len(candidates) > 1:
                return
        if len(candidates) != 1:
            return
        pid, fd, identity = candidates[0]
        if witness is None:
            atomic_json(job, "namespace-witness.json", {"version": 1, "fingerprint": fingerprint,
                **{key: launch[key] for key in ("boot_id", "pid_namespace", "observer_init_ticks", "launcher_pid", "launcher_ticks")},
                "init_pid": pid, "init_ticks": identity[1], "init_namespace": identity[3]})
        # Signal only the pinned and revalidated kernel identity, never a
        # numeric PID. A subsequent recovery must still observe retirement.
        try:
            signal.pidfd_send_signal(fd, signal.SIGKILL)
        except ProcessLookupError:
            pass
    finally:
        for _, fd, _ in candidates:
            os.close(fd)


def validate_gate_directory(job, launch):
    directory = os.path.join(job, "command-gate")
    private_dir(directory)
    ds = os.stat(directory, follow_symlinks=False)
    if (type(launch.get("gate_dir_dev")) is not int or
            type(launch.get("gate_dir_ino")) is not int or
            ds.st_dev != launch["gate_dir_dev"] or ds.st_ino != launch["gate_dir_ino"]):
        raise RuntimeError("sandbox command gate identity changed")
    return directory


def release_command_gate(job, fingerprint, init_fd):
    # Caller holds the admission lock and an exact, live namespace init pidfd.
    launch = recovery_record(job, "launch-intent.json", fingerprint)
    witness = recovery_record(job, "namespace-witness.json", fingerprint)
    if launch.get("command_gate_version") != 1 or any(
            witness.get(key) != launch.get(key) for key in
            ("boot_id", "pid_namespace", "observer_init_ticks", "launcher_pid", "launcher_ticks")):
        raise RuntimeError("sandbox command gate requires matching namespace witness")
    for key in ("init_pid", "init_ticks", "init_namespace"):
        if type(witness.get(key)) is not int or witness[key] <= 0:
            raise RuntimeError("invalid command gate namespace witness")
    if witness["init_pid"] <= 1 or witness["init_namespace"] == launch.get("pid_namespace"):
        raise RuntimeError("invalid command gate namespace identity")
    directory = validate_gate_directory(job, launch)
    if init_fd is None or pidfd_exited(init_fd) or sandbox_lock_retired(job, launch):
        raise RuntimeError("sandbox lifetime not owned at command release")
    if os.path.lexists(os.path.join(directory, "release.json")):
        raise RuntimeError("sandbox command gate was already released")
    atomic_json(directory, "release.json", {"version": 1, "fingerprint": fingerprint})


def sandbox_lock_retired(job, launch):
    validate_gate_directory(job, launch)
    with open_private(os.path.join(job, "sandbox.lock"), os.O_WRONLY) as guard:
        st = os.fstat(guard.fileno())
        if (type(launch.get("sandbox_lock_dev")) is not int or
                type(launch.get("sandbox_lock_ino")) is not int or
                st.st_dev != launch["sandbox_lock_dev"] or st.st_ino != launch["sandbox_lock_ino"]):
            raise RuntimeError("sandbox lifetime lock identity changed")
        try:
            fcntl.flock(guard.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return False
        return True


def sandbox_not_admitted(job, fingerprint, launch):
    # Old jobs may have executed the command without a witness.
    if type(launch.get("command_gate_version")) is not int or launch["command_gate_version"] != 1:
        return False
    directory = validate_gate_directory(job, launch)
    release = os.path.join(directory, "release.json")
    if os.path.lexists(release):
        if read_json(release) != {"version": 1, "fingerprint": fingerprint}:
            raise RuntimeError("invalid sandbox command release")
        return False
    # The caller holds admission, the worker is retired, and bwrap retained
    # the same open file description throughout namespace setup. With no
    # release and no surviving lock holder, no user command was admitted.
    return sandbox_lock_retired(job, launch) and not os.path.lexists(release)


def recovery_status(job, fingerprint):
    """Recover only after the worker's kernel lifetime lock is released."""
    try:
        epoch = recovery_record(job, "worker-epoch.json", fingerprint)
    except FileNotFoundError:
        return  # Legacy jobs and jobs not yet dispatched remain fail-closed.
    try:
        guard = open_private(os.path.join(job, "worker.lock"), os.O_WRONLY)
    except FileNotFoundError as exc:
        raise RuntimeError("PTY worker epoch has no lifetime lock") from exc
    with guard:
        lock_stat = os.fstat(guard.fileno())
        current = kernel_epoch()
        if (type(epoch.get("worker_lock_dev")) is not int or
                type(epoch.get("worker_lock_ino")) is not int or
                lock_stat.st_ino != epoch["worker_lock_ino"] or
                (current["boot_id"] == epoch.get("boot_id") and
                 lock_stat.st_dev != epoch["worker_lock_dev"])):
            raise RuntimeError("PTY worker lifetime lock identity changed")
        try:
            fcntl.flock(guard.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return  # The original PTY supervisor still owns the lifetime.
        status = read_json(os.path.join(job, "status.json"))
        if status.get("version") != VERSION or status.get("fingerprint") != fingerprint:
            raise RuntimeError("invalid PTY status identity during recovery")
        if status.get("confirmed") is True:
            return
        old_boot, old_namespace = epoch.get("boot_id"), epoch.get("pid_namespace")
        if (type(epoch.get("at")) is not int or epoch["at"] <= 0 or
                not isinstance(old_boot, str) or str(uuid.UUID(old_boot)) != old_boot or
                type(old_namespace) is not int or old_namespace <= 0 or
                type(epoch.get("observer_init_ticks")) is not int or epoch["observer_init_ticks"] < 0):
            raise RuntimeError("invalid PTY worker epoch")
        worker_pid, worker_ticks = epoch.get("worker_pid"), epoch.get("worker_ticks")
        if (type(worker_pid) is not int or worker_pid <= 1 or
                type(worker_ticks) is not int or worker_ticks <= 0):
            raise RuntimeError("invalid PTY worker process identity")
        state = status.get("state")
        if state not in ("prepared", "starting", "running"):
            raise RuntimeError("invalid nonterminal PTY state during recovery")
        launched = os.path.lexists(os.path.join(job, "launch-intent.json"))
        witness_exists = os.path.lexists(os.path.join(job, "namespace-witness.json"))
        if ((state == "prepared" and launched) or (state == "running" and not launched) or
                (not launched and (witness_exists or os.path.lexists(os.path.join(job, "command-gate", "release.json"))))):
            raise RuntimeError("PTY status contradicts durable launch evidence")
        proof = None
        if current["boot_id"] != old_boot:
            proof = "kernel-restarted"
        elif (current["pid_namespace"] != old_namespace or
              current["observer_init_ticks"] != epoch["observer_init_ticks"]):
            # A different live PID namespace in the same kernel cannot see or
            # prove retirement of the original worker's process identities.
            return
        elif not process_gone(worker_pid, worker_ticks):
            return
        elif not launched:
            # The bwrap shim cannot exec until launch-intent is durable.
            proof = "never-dispatched"
        else:
            launch = recovery_record(job, "launch-intent.json", fingerprint)
            launcher_pid, launcher_ticks = launch.get("launcher_pid"), launch.get("launcher_ticks")
            if (type(launcher_pid) is not int or launcher_pid <= 1 or
                    type(launcher_ticks) is not int or launcher_ticks <= 0 or
                    launch.get("boot_id") != old_boot or
                    launch.get("pid_namespace") != old_namespace or
                    launch.get("observer_init_ticks") != epoch["observer_init_ticks"]):
                raise RuntimeError("invalid durable PTY launcher identity")
            if not process_gone(launcher_pid, launcher_ticks):
                retire_owned_launcher(job, launch)
                return
            if process_gone(launcher_pid, launcher_ticks):
                try:
                    witness = recovery_record(job, "namespace-witness.json", fingerprint)
                except FileNotFoundError:
                    if not sandbox_not_admitted(job, fingerprint, launch):
                        retire_owned_init(job, fingerprint, launch)
                        return
                    proof = "sandbox-not-admitted"
                    witness = None
                if witness is not None:
                    if (witness.get("boot_id") != old_boot or
                            witness.get("pid_namespace") != old_namespace or
                            witness.get("observer_init_ticks") != epoch["observer_init_ticks"] or
                            type(witness.get("init_namespace")) is not int or
                            witness["init_namespace"] <= 0 or
                            witness["init_namespace"] == old_namespace or
                            witness.get("launcher_pid") != launcher_pid or
                            witness.get("launcher_ticks") != launcher_ticks):
                        raise RuntimeError("invalid PTY namespace witness")
                    if not process_gone(witness.get("init_pid"), witness.get("init_ticks")):
                        retire_owned_init(job, fingerprint, launch, witness)
                        return
                    if launch.get("command_gate_version") == 1 and not sandbox_lock_retired(job, launch):
                        return
                    # PID namespace init exit follows kernel namespace teardown.
                    proof = "launcher-retired"
        if proof is None:
            return
        launched = launched or proof == "launcher-retired"
        started = status.get("started_at") or epoch["at"]
        if type(started) is not int or started <= 0:
            raise RuntimeError("invalid recovered PTY start time")
        recovered = status_record(fingerprint, "failed" if launched else "interrupted")
        recovered.update(pid=status.get("pid", 0), exit_code=-1,
                         started_at=started, ended_at=max(started, now_ms()),
                         confirmed=True, no_launch=not launched,
                         output_complete=not launched, recovery_proof=proof)
        if not launched:
            recovered["pid"] = 0
        atomic_json(job, "recovery-proof.json", {
            "version": 1, "fingerprint": fingerprint, "proof": proof})
        atomic_json(job, "status.json", recovered)


def status_record(fingerprint, state="prepared"):
    return {"version": VERSION, "fingerprint": fingerprint, "state": state,
            "pid": 0, "exit_code": -1, "started_at": 0, "ended_at": 0,
            "confirmed": False, "no_launch": False, "output_complete": True,
            "recovery_proof": ""}


def job_path(base, ident):
    if not valid_id(ident):
        raise RuntimeError("invalid PTY identity")
    return os.path.join(base, "pty-" + ident)


def ensure_base(base):
    private_dir(os.path.dirname(base))
    try:
        os.mkdir(base, 0o700)
    except FileExistsError:
        pass
    private_dir(base)
    sync_dir(os.path.dirname(base))


def absent_marker(base, ident):
    if not valid_id(ident):
        raise RuntimeError("invalid PTY cancellation identity")
    return os.path.join(base, ".pty-" + ident + ".absent.json")


def absent_fenced(base, ident):
    marker = absent_marker(base, ident)
    if not os.path.lexists(marker):
        return False
    record = read_json(marker)
    if record != {"version": VERSION, "id": ident}:
        raise RuntimeError("invalid PTY absence fence")
    if os.path.lexists(job_path(base, ident)) or os.path.lexists(creation_marker(base, ident)):
        raise RuntimeError("PTY absence fence contradicts creation evidence")
    sync_dir(base)
    return True


def creation_marker(base, ident):
    if not valid_id(ident):
        raise RuntimeError("invalid PTY creation identity")
    return os.path.join(base, ".pty-" + ident + ".creating.json")


def recover_creation(base, ident, fingerprint):
    """Recover a partial prepare transaction under the admission lock."""
    marker = creation_marker(base, ident)
    if not os.path.lexists(marker):
        return None
    proof = recovery_record(base, os.path.basename(marker), fingerprint)
    if type(proof.get("at")) is not int or proof["at"] <= 0:
        raise RuntimeError("invalid PTY creation reservation")
    job = job_path(base, ident)
    if os.path.lexists(job):
        private_dir(job)
    elif os.path.lexists(os.path.join(base, os.path.basename(marker))):
        os.mkdir(job, 0o700)
        private_dir(job)
    for name in ("worker.lock", "worker-epoch.json", "launch-intent.json", "namespace-witness.json", "sandbox.lock", "command-gate"):
        if os.path.lexists(os.path.join(job, name)):
            raise RuntimeError("PTY creation reservation contradicts worker evidence")

    prepared_path = os.path.join(job, "prepared.json")
    if os.path.lexists(prepared_path):
        prepared = recovery_record(job, "prepared.json", fingerprint)
        identity = read_json(os.path.join(job, "identity.json"))
        request = read_json(os.path.join(job, "request.json"))
        status = read_json(os.path.join(job, "status.json"))
        if (type(prepared.get("at")) is not int or prepared["at"] != proof["at"] or
                identity != {"version": VERSION, "fingerprint": fingerprint} or
                not valid_request(request, fingerprint) or
                status.get("version") != VERSION or status.get("fingerprint") != fingerprint or
                status.get("state") != "prepared" or status.get("confirmed") is not False or
                status.get("no_launch") is not False or status.get("recovery_proof", "") != "" or
                status.get("pid") != 0 or
                status.get("started_at") != 0 or status.get("ended_at") != 0 or
                status.get("exit_code") != -1 or status.get("output_complete") is not True):
            raise RuntimeError("PTY prepared receipt contradicts creation reservation")
        os.unlink(marker)
        sync_dir(base)
        return "prepared"

    identity_path = os.path.join(job, "identity.json")
    if os.path.lexists(identity_path):
        if read_json(identity_path) != {"version": VERSION, "fingerprint": fingerprint}:
            raise RuntimeError("partial PTY identity contradicts creation reservation")
    else:
        atomic_json(job, "identity.json", {"version": VERSION, "fingerprint": fingerprint})
    request_path = os.path.join(job, "request.json")
    if os.path.lexists(request_path) and not valid_request(read_json(request_path), fingerprint):
        raise RuntimeError("partial PTY request is invalid")
    status_path = os.path.join(job, "status.json")
    if os.path.lexists(status_path):
        status = read_json(status_path)
        if status.get("version") != VERSION or status.get("fingerprint") != fingerprint:
            raise RuntimeError("partial PTY status identity changed")
        if status.get("confirmed") is True:
            if (status.get("state") == "interrupted" and status.get("no_launch") is True and
                    type(status.get("pid")) is int and status["pid"] == 0 and
                    type(status.get("exit_code")) is int and status["exit_code"] == -1 and
                    type(status.get("started_at")) is int and status["started_at"] == 0 and
                    type(status.get("ended_at")) is int and status["ended_at"] > 0 and
                    status.get("output_complete") is True):
                return "interrupted"
            raise RuntimeError("partial PTY creation has a contradictory terminal status")
        if (status.get("state") != "prepared" or status.get("confirmed") is not False or
                status.get("no_launch") is not False or type(status.get("pid")) is not int or status["pid"] != 0 or
                type(status.get("started_at")) is not int or status["started_at"] != 0 or
                type(status.get("ended_at")) is not int or status["ended_at"] != 0 or
                type(status.get("exit_code")) is not int or status["exit_code"] != -1 or
                status.get("output_complete") is not True):
            raise RuntimeError("partial PTY creation has already advanced to dispatch")
    interrupted = status_record(fingerprint, "interrupted")
    interrupted.update(ended_at=max(proof["at"], now_ms()),
                       confirmed=True, no_launch=True, output_complete=True)
    atomic_json(job, "status.json", interrupted)
    sync_dir(job)
    sync_dir(base)
    # Keep the reservation as a permanent replay fence for an incomplete create.
    return "interrupted"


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
    ensure_base(base)
    lock_name = os.path.join(base, ".admission.lock")
    with open_private(lock_name, os.O_WRONLY | os.O_CREAT) as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        if absent_fenced(base, ident):
            return {"state": "rejected"}
        job = job_path(base, ident)
        marker = creation_marker(base, ident)
        if os.path.lexists(marker):
            recovered_state = recover_creation(base, ident, fingerprint)
            if recovered_state != "prepared":
                return {"state": recovered_state or "unresolved"}
        if os.path.lexists(job):
            private_dir(job)
            identity = read_json(os.path.join(job, "identity.json"))
            existing = read_json(os.path.join(job, "request.json"))
            if identity != {"version": VERSION, "fingerprint": fingerprint} or existing != payload:
                raise RuntimeError("PTY identity or request changed")
            status = read_json(os.path.join(job, "status.json"))
            if status.get("fingerprint") != fingerprint or status.get("version") != VERSION:
                raise RuntimeError("PTY status identity changed")
            recovery_status(job, fingerprint)
            status = read_json(os.path.join(job, "status.json"))
            return {"state": status.get("state", "unresolved")}
        created_at = now_ms()
        atomic_json(base, os.path.basename(marker), {
            "version": VERSION, "fingerprint": fingerprint, "at": created_at})
        os.mkdir(job, 0o700)
        atomic_json(job, "identity.json", {"version": VERSION, "fingerprint": fingerprint})
        atomic_json(job, "request.json", payload)
        atomic_json(job, "status.json", status_record(fingerprint))
        sync_dir(job)
        sync_dir(base)
        # This receipt is written only after the complete prepared spool is
        # durable. A surviving creation marker can then distinguish complete
        # preparation from an interrupted partial directory build.
        atomic_json(job, "prepared.json", {
            "version": VERSION, "fingerprint": fingerprint, "at": created_at})
        os.unlink(marker)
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
    if cancellation_requested(job, fingerprint):
        publish_no_launch(job, fingerprint, "interrupted")
        return
    if not os.isatty(0) or not os.isatty(1):
        publish_no_launch(job, fingerprint, "failed")
        return

    stdin_fd, stdout_fd = sys.stdin.fileno(), sys.stdout.fileno()
    old_term = termios.tcgetattr(stdin_fd)
    old_in_flags = fcntl.fcntl(stdin_fd, fcntl.F_GETFL)
    old_out_flags = fcntl.fcntl(stdout_fd, fcntl.F_GETFL)
    master = slave = rfd = wfd = gate_r = gate_w = -1
    nsfd = launcher_pidfd = None
    namespace_inode = None
    sandbox_guard = None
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
    status = read_json(os.path.join(job, "status.json"))
    if status.get("state") != "starting" or status.get("fingerprint") != fingerprint:
        raise RuntimeError("PTY worker admission state changed")
    started = status.get("started_at")
    if type(started) is not int or started <= 0:
        raise RuntimeError("PTY worker start time is invalid")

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
        command_gate, sandbox_guard = prepare_command_gate(job)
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
                "--sync-fd", str(sandbox_guard.fileno()),
                "--dir", "/run", "--ro-bind", command_gate, "/run/aih-command-gate",
                "--json-status-fd", str(wfd), "--", "/usr/bin/python3", "-I", "-S", "-c",
                COMMAND_GATE, fingerprint, request["executable"]] + request["args"]
        gate_r, gate_w = os.pipe2(os.O_CLOEXEC)
        parent_pid = os.getpid()
        shim_args = [sys.executable, "-I", "-S", "-c", LAUNCHER_SHIM,
                     str(parent_pid), str(gate_r)] + args
        launcher = subprocess.Popen(shim_args, stdin=slave, stdout=slave, stderr=slave,
                                    close_fds=True, pass_fds=(wfd, gate_r, sandbox_guard.fileno()), start_new_session=True,
                                    env=ENV, cwd="/")
        os.close(gate_r)
        gate_r = -1
        os.close(slave)
        slave = -1
        # Popen has exec'd the shim, which remains blocked until the exact
        # process identity is durable. It is the same PID after execve(bwrap).
        identity = pid_identity(launcher.pid)
        current_namespace = os.stat("/proc/self/ns/pid").st_ino
        if (identity[0] != parent_pid or identity[2] != launcher.pid or
                identity[3] != current_namespace):
            raise RuntimeError("gated bwrap launcher identity not proven")
        launcher_ticks = identity[1]
        launcher_pidfd = os.pidfd_open(launcher.pid, 0)
        if pidfd_exited(launcher_pidfd) or pid_identity(launcher.pid) != identity:
            raise RuntimeError("gated bwrap launcher changed before release")
        epoch = kernel_epoch()
        worker_epoch = recovery_record(job, "worker-epoch.json", fingerprint)
        if (epoch["boot_id"] != worker_epoch.get("boot_id") or
                epoch["pid_namespace"] != worker_epoch.get("pid_namespace") or
                epoch["observer_init_ticks"] != worker_epoch.get("observer_init_ticks") or
                worker_epoch.get("worker_pid") != parent_pid or
                worker_epoch.get("worker_ticks") != start_ticks(parent_pid)):
            raise RuntimeError("PTY worker identity or kernel epoch changed before launch")
        cancelled_before_launch = False
        # Serialize the final launch gate with cancel(). If cancellation wins
        # this lock, the shim sees EOF and bwrap is never exec'd. If launch
        # wins, the durable intent precedes the gate token.
        with open_private(os.path.join(os.path.dirname(job), ".admission.lock"),
                          os.O_WRONLY | os.O_CREAT) as admission:
            fcntl.flock(admission.fileno(), fcntl.LOCK_EX)
            if cancellation_requested(job, fingerprint):
                os.close(gate_w)
                gate_w = -1
                cancelled_before_launch = True
            else:
                atomic_json(job, "launch-intent.json", {
                    "version": 1, "fingerprint": fingerprint,
                    "launcher_pid": launcher.pid, "launcher_ticks": launcher_ticks, **epoch,
                    **bwrap_launch_evidence(sandbox_guard, command_gate)})
                if os.write(gate_w, b"1") != 1:
                    raise RuntimeError("could not release bwrap launch gate")
                os.close(gate_w)
                gate_w = -1
        sandbox_guard.close()
        sandbox_guard = None
        if cancelled_before_launch:
            os.close(wfd)
            wfd = -1
            launcher.wait(timeout=5)
            publish_no_launch(job, fingerprint, "interrupted")
            return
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
                                nsfd, init_identity = init_pidfd(event["child-pid"], launcher.pid)
                            except (ProcessLookupError, FileNotFoundError):
                                # A very short command may retire PID 1 before
                                # the pidfd can be opened. Identity mismatches,
                                # permission failures, and unsupported pidfds
                                # are not treated as successful observation.
                                nsfd = None
                            else:
                                namespace_inode = init_identity[3]
                                atomic_json(job, "namespace-witness.json", {
                                    "version": 1, "fingerprint": fingerprint, **epoch,
                                    "init_pid": event["child-pid"], "init_ticks": init_identity[1],
                                    "init_namespace": namespace_inode,
                                    "launcher_pid": launcher.pid, "launcher_ticks": launcher_ticks})
                                with open_private(os.path.join(os.path.dirname(job), ".admission.lock"), os.O_WRONLY | os.O_CREAT) as admission:
                                    fcntl.flock(admission.fileno(), fcntl.LOCK_EX)
                                    if not cancellation_requested(job, fingerprint) and stop_reason is None:
                                        release_command_gate(job, fingerprint, nsfd)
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
                if cancellation_requested(job, fingerprint):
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
        admitted = os.path.lexists(os.path.join(command_gate, "release.json"))
        final_state = stop_reason if cancelled else ("exited" if admitted else "failed")
        status.update(state=final_state, exit_code=exit_seen if final_state == "exited" else -1,
                      ended_at=max(started, now_ms()), confirmed=True,
                      output_complete=output_complete)
        atomic_json(job, "status.json", status)
    finally:
        if sandbox_guard is not None:
            sandbox_guard.close()
        if nsfd is not None:
            try:
                if not pidfd_exited(nsfd):
                    signal.pidfd_send_signal(nsfd, signal.SIGKILL)
            except OSError:
                pass
            os.close(nsfd)
        if launcher_pidfd is not None:
            os.close(launcher_pidfd)
        sel.close()
        for fd in (rfd, wfd, master, slave, gate_r, gate_w):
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
    guard = None
    try:
        with open_private(os.path.join(base, ".admission.lock"), os.O_WRONLY | os.O_CREAT) as admission:
            fcntl.flock(admission.fileno(), fcntl.LOCK_EX)
            if absent_fenced(base, ident):
                return
            marker = creation_marker(base, ident)
            if os.path.lexists(marker):
                recovered_state = recover_creation(base, ident, fingerprint)
                if recovered_state != "prepared":
                    return
            private_dir(job)
            identity = read_json(os.path.join(job, "identity.json"))
            if identity != {"version": VERSION, "fingerprint": fingerprint}:
                raise RuntimeError("PTY run identity changed")
            recovery_status(job, fingerprint)
            status = read_json(os.path.join(job, "status.json"))
            if status.get("version") != VERSION or status.get("fingerprint") != fingerprint:
                raise RuntimeError("PTY status identity changed")
            if status.get("state") in TERMINAL:
                return
            if status.get("state") != "prepared":
                raise RuntimeError("PTY worker already dispatched or unresolved")
            request = read_json(os.path.join(job, "request.json"))
            if not valid_request(request, fingerprint):
                raise RuntimeError("PTY request identity changed")
            if (os.path.dirname(request["root"]) != os.path.dirname(base) or
                    not os.path.basename(request["root"]).startswith("mount-")):
                raise RuntimeError("PTY workspace mount identity changed")
            guard = open_private(os.path.join(job, "worker.lock"), os.O_WRONLY | os.O_CREAT)
            try:
                fcntl.flock(guard.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                raise RuntimeError("PTY worker lifetime is already owned")
            lock_stat = os.fstat(guard.fileno())
            epoch = {"version": 1, "fingerprint": fingerprint,
                     "at": now_ms(), "worker_pid": os.getpid(),
                     "worker_ticks": start_ticks(os.getpid()),
                     "worker_lock_dev": lock_stat.st_dev,
                     "worker_lock_ino": lock_stat.st_ino, **kernel_epoch()}
            atomic_json(job, "worker-epoch.json", epoch)
            status.update(state="starting", pid=0, exit_code=-1,
                          started_at=epoch["at"], ended_at=0, confirmed=False,
                          no_launch=False, output_complete=True, recovery_proof="")
            atomic_json(job, "status.json", status)
        worker(job, request)
    finally:
        if guard is not None:
            guard.close()


def snapshot(request):
    base, ident, fingerprint = request.get("base"), request.get("id"), request.get("fingerprint")
    if not isinstance(base, str) or not os.path.isabs(base) or not valid_id(ident) or not valid_fingerprint(fingerprint):
        raise RuntimeError("invalid PTY snapshot identity")
    private_dir(os.path.dirname(base))
    private_dir(base)
    job = job_path(base, ident)
    with open_private(os.path.join(base, ".admission.lock"), os.O_WRONLY | os.O_CREAT) as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        marker = creation_marker(base, ident)
        if os.path.lexists(marker):
            recover_creation(base, ident, fingerprint)
        if not os.path.lexists(job):
            raise FileNotFoundError("PTY state not found")
        private_dir(job)
        if read_json(os.path.join(job, "identity.json")) != {"version": VERSION, "fingerprint": fingerprint}:
            raise RuntimeError("PTY snapshot identity changed")
        recovery_status(job, fingerprint)
        status = read_json(os.path.join(job, "status.json"))
        if status.get("version") != VERSION or status.get("fingerprint") != fingerprint:
            raise RuntimeError("PTY snapshot receipt changed")
        if status.get("confirmed") is True:
            sync_dir(job)
            sync_dir(base)
        return status


def cancel_locked(base, ident, fingerprint):
    job = job_path(base, ident)
    marker = creation_marker(base, ident)
    if os.path.lexists(marker):
        recover_creation(base, ident, fingerprint)
    if not os.path.lexists(job):
        raise FileNotFoundError("PTY state not found")
    private_dir(job)
    if read_json(os.path.join(job, "identity.json")) != {"version": VERSION, "fingerprint": fingerprint}:
        raise RuntimeError("PTY cancellation identity changed")
    status = read_json(os.path.join(job, "status.json"))
    if status.get("version") != VERSION or status.get("fingerprint") != fingerprint:
        raise RuntimeError("PTY cancellation receipt changed")
    if status.get("state") == "prepared":
        status.update(state="interrupted", exit_code=-1, ended_at=now_ms(),
                      confirmed=True, no_launch=True, output_complete=True,
                      recovery_proof="")
        atomic_json(job, "status.json", status)
        return {"state": "interrupted"}
    if status.get("state") in TERMINAL:
        return {"state": status["state"]}
    atomic_json(job, "cancel.json", {"fingerprint": fingerprint})
    recovery_status(job, fingerprint)
    status = read_json(os.path.join(job, "status.json"))
    return {"state": status["state"] if status.get("confirmed") else "requested"}


def cancel(request):
    base, ident, fingerprint = request.get("base"), request.get("id"), request.get("fingerprint")
    if not isinstance(base, str) or not os.path.isabs(base) or not valid_id(ident) or not valid_fingerprint(fingerprint):
        raise RuntimeError("invalid PTY cancellation identity")
    private_dir(os.path.dirname(base))
    private_dir(base)
    with open_private(os.path.join(base, ".admission.lock"), os.O_WRONLY | os.O_CREAT) as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        return cancel_locked(base, ident, fingerprint)


def cancel_by_id(request):
    base, ident = request.get("base"), request.get("id")
    if not isinstance(base, str) or not os.path.isabs(base) or not valid_id(ident):
        raise RuntimeError("invalid PTY cancellation lookup")
    ensure_base(base)
    with open_private(os.path.join(base, ".admission.lock"), os.O_WRONLY | os.O_CREAT) as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        job = job_path(base, ident)
        marker = creation_marker(base, ident)
        if absent_fenced(base, ident):
            return {"state": "absent", "fingerprint": ""}
        if not os.path.lexists(job) and not os.path.lexists(marker):
            # The cancellation response may outlive a delayed prepare call.
            # Fence the UUID durably before reporting absence to the host.
            atomic_json(base, os.path.basename(absent_marker(base, ident)),
                        {"version": VERSION, "id": ident})
            return {"state": "absent", "fingerprint": ""}
        if os.path.lexists(job):
            private_dir(job)
        identity_path = os.path.join(job, "identity.json")
        if os.path.lexists(identity_path):
            identity = read_json(identity_path)
            fingerprint = identity.get("fingerprint")
            if identity.get("version") != VERSION or not valid_fingerprint(fingerprint):
                raise RuntimeError("PTY cancellation identity unavailable")
        elif os.path.lexists(marker):
            reservation = read_json(marker)
            fingerprint = reservation.get("fingerprint")
            if (reservation.get("version") != VERSION or not valid_fingerprint(fingerprint) or
                    type(reservation.get("at")) is not int or reservation["at"] <= 0):
                raise RuntimeError("PTY creation reservation identity unavailable")
        else:
            raise RuntimeError("PTY cancellation identity unavailable")
        result = cancel_locked(base, ident, fingerprint)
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
