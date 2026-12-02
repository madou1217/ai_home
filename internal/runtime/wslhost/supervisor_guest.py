"""Private WSL2 execution controller. Invoked only by the Windows authority.

A natural exit receipt is authored only by its worker. Recovery may publish
a failed receipt only after a durable launch fence and kernel lifetime proof.
"""
import base64
import ctypes
import fcntl
import json
import os
import selectors
import signal
import stat
import sys
import tempfile
import time
import uuid

VERSION = 4
MOUNT_HEALTH_VERSION = 3  # Independent FUSE mount-health schema.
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
    events = p.poll(0)
    if any(mask & (select.POLLNVAL | select.POLLERR) for _, mask in events):
        raise RuntimeError("invalid pidfd poll result")
    return any(mask & (select.POLLIN | select.POLLHUP) for _, mask in events)


def parent_death_kill(expected_parent):
    # The launcher is forked behind a closed gate. PR_SET_PDEATHSIG closes
    # the worker-crash window after release; the parent check closes the
    # race where the worker dies before prctl takes effect.
    libc = ctypes.CDLL(None, use_errno=True)
    # Keep the death signal across exec even if the installed bwrap binary
    # carries set-id bits or file capabilities. Execution is already inside
    # the dedicated unprivileged user namespace.
    if libc.prctl(38, 1, 0, 0, 0) != 0:  # PR_SET_NO_NEW_PRIVS
        err = ctypes.get_errno()
        raise OSError(err, os.strerror(err))
    if libc.prctl(1, signal.SIGKILL, 0, 0, 0) != 0:  # PR_SET_PDEATHSIG
        err = ctypes.get_errno()
        raise OSError(err, os.strerror(err))
    if os.getppid() != expected_parent:
        raise RuntimeError("supervisor worker retired before launcher release")


def kernel_epoch():
    with open("/proc/sys/kernel/random/boot_id", "rt", encoding="ascii") as f:
        boot = str(uuid.UUID(f.read().strip()))
    # Require the current /proc view to actually describe this PID namespace.
    if os.readlink("/proc/self") != str(os.getpid()):
        raise RuntimeError("inconsistent procfs PID view")
    return {"boot_id": boot, "pid_namespace": os.stat("/proc/self/ns/pid").st_ino,
            "observer_init_ticks": start_ticks(1)}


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
        identity = proc_identity(pid)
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
    """Called under admission lock; only a retired worker may be recovered."""
    try:
        epoch = recovery_record(job, "worker-epoch.json", fingerprint)
    except FileNotFoundError:
        return  # Old protocol jobs have no recovery proof.
    with open_private(os.path.join(job, "worker.lock"), os.O_WRONLY) as guard:
        current = kernel_epoch()
        if epoch.get("lifetime_version") == 1:
            st = os.fstat(guard.fileno())
            if (type(epoch.get("worker_lock_dev")) is not int or
                    type(epoch.get("worker_lock_ino")) is not int or
                    st.st_ino != epoch["worker_lock_ino"] or
                    (current["boot_id"] == epoch.get("boot_id") and st.st_dev != epoch["worker_lock_dev"])):
                raise RuntimeError("worker lifetime lock identity changed")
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
        old_boot = epoch.get("boot_id")
        old_namespace = epoch.get("pid_namespace")
        if not isinstance(old_boot, str) or str(uuid.UUID(old_boot)) != old_boot or type(old_namespace) is not int or old_namespace <= 0:
            raise RuntimeError("invalid worker epoch")
        launched = os.path.lexists(os.path.join(job, "launch-intent.json"))
        if not launched and ((status or {}).get("state") == "running" or
                os.path.lexists(os.path.join(job, "namespace-witness.json")) or
                os.path.lexists(os.path.join(job, "command-gate", "release.json"))):
            raise RuntimeError("execution evidence without launch intent")
        observer_matches = current["pid_namespace"] == old_namespace
        if epoch.get("lifetime_version") == 1:
            if type(epoch.get("observer_init_ticks")) is not int or epoch["observer_init_ticks"] < 0:
                raise RuntimeError("invalid observer namespace epoch")
            observer_matches = observer_matches and current["observer_init_ticks"] == epoch["observer_init_ticks"]
        proof = None
        if VERSION == 3:
            # Read/cancel compatibility for already-running v3 jobs only.
            # The old launch record has no gated-launcher identity, so keep
            # its stricter namespace-witness requirement unchanged.
            if launched:
                recovery_record(job, "launch-intent.json", fingerprint)
            if current["boot_id"] != old_boot:
                proof = "kernel-restarted"
            elif not launched:
                proof = "never-dispatched"
            elif observer_matches:
                try:
                    witness = recovery_record(job, "namespace-witness.json", fingerprint)
                except FileNotFoundError:
                    return
                if (witness.get("boot_id") != old_boot or witness.get("pid_namespace") != old_namespace or
                        type(witness.get("init_namespace")) is not int or witness["init_namespace"] <= 0 or
                        witness["init_namespace"] == old_namespace):
                    raise RuntimeError("invalid legacy namespace witness")
                if process_gone(witness.get("init_pid"), witness.get("init_ticks")) and process_gone(witness.get("launcher_pid"), witness.get("launcher_ticks")):
                    proof = "namespace-retired"
        else:
            launch = recovery_record(job, "launch-intent.json", fingerprint) if launched else None
            if current["boot_id"] != old_boot:
                proof = "kernel-restarted"
            elif not launched:
                # The launcher is held behind a pipe gate until its PID/start-time
                # identity is durably recorded. Worker death closes the gate, so
                # no bwrap process can have been dispatched without this record.
                proof = "never-dispatched"
            elif observer_matches:
                launcher_pid = launch.get("launcher_pid")
                launcher_ticks = launch.get("launcher_ticks")
                if (type(launcher_pid) is not int or launcher_pid <= 1 or
                        type(launcher_ticks) is not int or launcher_ticks <= 0 or
                        launch.get("boot_id") != old_boot or launch.get("pid_namespace") != old_namespace or
                        (epoch.get("lifetime_version") == 1 and launch.get("observer_init_ticks") != epoch["observer_init_ticks"])):
                    raise RuntimeError("invalid durable launcher identity")
                # The worker installed PR_SET_PDEATHSIG before releasing the
                # launcher gate. If the worker is gone, Linux kills bwrap; its
                # --die-with-parent contract retires the sandbox namespace too.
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
                        if (witness.get("boot_id") != old_boot or witness.get("pid_namespace") != old_namespace or
                                type(witness.get("init_namespace")) is not int or witness["init_namespace"] <= 0 or
                                witness["init_namespace"] == old_namespace or
                                witness.get("launcher_pid") != launcher_pid or
                                witness.get("launcher_ticks") != launcher_ticks or
                                (epoch.get("lifetime_version") == 1 and witness.get("observer_init_ticks") != epoch["observer_init_ticks"])):
                            raise RuntimeError("invalid namespace witness")
                        if not process_gone(witness.get("init_pid"), witness.get("init_ticks")):
                            retire_owned_init(job, fingerprint, launch, witness)
                            return
                        if launch.get("command_gate_version") == 1 and not sandbox_lock_retired(job, launch):
                            return
                        proof = "launcher-retired"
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
        return (receipt.get("version")==MOUNT_HEALTH_VERSION and receipt.get("workspace_id")==workspace and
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
    rfd, wfd = os.pipe2(os.O_CLOEXEC)
    stdout_r, stdout_w = os.pipe2(os.O_CLOEXEC)
    stderr_r, stderr_w = os.pipe2(os.O_CLOEXEC)
    gate_r, gate_w = os.pipe2(os.O_CLOEXEC)
    launcher_pid = None
    launcher_ticks = None
    launcher_pidfd = None
    launcher_status = None
    nsfd = None
    sandbox_guard = None
    sel = selectors.DefaultSelector()
    output = []
    stdout_stream = None
    stderr_stream = None
    try:
        # All stdio is drained by the supervisor. The output cap must not
        # become RLIMIT_FSIZE on the user's actual workspace files.
        for name in ("stdout.log", "stderr.log"):
            output.append(open_private(os.path.join(job, name), os.O_WRONLY | os.O_APPEND))
        # Do not carry the Windows/WSL user's shell environment into bwrap.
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
                "--setenv", "LANG", "C.UTF-8", "--json-status-fd", str(wfd),
                "--sync-fd", str(sandbox_guard.fileno()),
                "--dir", "/run", "--ro-bind", command_gate, "/run/aih-command-gate",
                "--", "/usr/bin/python3", "-I", "-S", "-c", COMMAND_GATE,
                fingerprint, request["executable"]] + request["args"]

        # Fork the launcher while it is blocked on gate_r. The parent can
        # persist an exact PID/start-time identity before the first execve.
        # If this worker dies before release, EOF closes the gate and bwrap
        # is never executed. After release, PDEATHSIG kills bwrap if the
        # worker disappears unexpectedly.
        parent_pid = os.getpid()
        launcher_pid = os.fork()
        if launcher_pid == 0:
            try:
                for fd in (gate_w, stdout_r, stderr_r, rfd):
                    os.close(fd)
                for f in output:
                    os.close(f.fileno())
                sel.close()
                os.setsid()
                parent_death_kill(parent_pid)
                token = os.read(gate_r, 1)
                os.close(gate_r)
                if token != b"1":
                    os._exit(125)
                os.dup2(stdout_w, 1)
                os.dup2(stderr_w, 2)
                os.close(stdout_w)
                os.close(stderr_w)
                os.set_inheritable(wfd, True)
                os.set_inheritable(sandbox_guard.fileno(), True)
                os.execve(args[0], args, ENV)
            except BaseException as exc:
                try:
                    os.write(2, ("aih WSL launcher exec failed: %s\n" % exc).encode("utf-8", "replace"))
                except BaseException:
                    pass
                os._exit(127)

        os.close(gate_r)
        gate_r = -1
        os.close(stdout_w)
        stdout_w = -1
        os.close(stderr_w)
        stderr_w = -1
        identity = proc_identity(launcher_pid)
        if identity[0] != parent_pid or identity[2] != launcher_pid or identity[3] != os.stat("/proc/self/ns/pid").st_ino:
            raise RuntimeError("forked bwrap launcher identity not proven")
        launcher_ticks = identity[1]
        launcher_pidfd = os.pidfd_open(launcher_pid, 0)
        if proc_identity(launcher_pid) != identity:
            raise RuntimeError("forked bwrap launcher changed before release")
        epoch = kernel_epoch()
        atomic_json(job, "launch-intent.json", {"version": 1, "fingerprint": fingerprint,
                    "launcher_pid": launcher_pid, "launcher_ticks": launcher_ticks, **epoch,
                    **bwrap_launch_evidence(sandbox_guard, command_gate)})
        if os.write(gate_w, b"1") != 1:
            raise RuntimeError("could not release bwrap launch gate")
        os.close(gate_w)
        gate_w = -1
        sandbox_guard.close()
        sandbox_guard = None
        os.close(wfd)
        wfd = -1

        stdout_stream = os.fdopen(stdout_r, "rb", buffering=0)
        stdout_r = -1
        stderr_stream = os.fdopen(stderr_r, "rb", buffering=0)
        stderr_r = -1
        for stream, index in ((stdout_stream, 0), (stderr_stream, 1)):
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
        while sel.get_map() or launcher_status is None:
            for key, _ in sel.select(0.1):
                fd = key.fd
                data = os.read(fd, 65536)
                if not data:
                    sel.unregister(key.fileobj)
                    if key.data == 0:
                        key.fileobj.close()
                    elif key.data == 1:
                        key.fileobj.close()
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
                            nsfd, identity = init_pidfd(event["child-pid"], launcher_pid)
                        except (ProcessLookupError, FileNotFoundError):
                            # Without a pinned namespace no command release.
                            nsfd = None
                        if nsfd is not None:
                            # Keep the live pidfd if witness persistence fails,
                            # so finally can still terminate this namespace.
                            atomic_json(job, "namespace-witness.json", {"version": 1,
                                "fingerprint": fingerprint, **epoch,
                                "init_pid": event["child-pid"], "init_ticks": identity[1],
                                "init_namespace": identity[3], "launcher_pid": launcher_pid,
                                "launcher_ticks": launcher_ticks})
                            with open_private(os.path.join(os.path.dirname(job), ".admission.lock"), os.O_WRONLY | os.O_CREAT) as admission:
                                fcntl.flock(admission.fileno(), fcntl.LOCK_EX)
                                if not os.path.lexists(os.path.join(job, "cancel.json")) and stop_reason is None:
                                    release_command_gate(job, fingerprint, nsfd)
                        status["state"] = "running"
                        atomic_json(job, "status.json", status)
                    if "exit-code" in event:
                        if not child_seen or exit_seen is not None or type(event["exit-code"]) is not int:
                            raise RuntimeError("invalid bwrap exit receipt")
                        exit_seen = event["exit-code"]
            if launcher_status is None and pidfd_exited(launcher_pidfd):
                waited, raw_status = os.waitpid(launcher_pid, 0)
                if waited != launcher_pid:
                    raise RuntimeError("bwrap launcher wait identity changed")
                if os.WIFEXITED(raw_status):
                    launcher_status = os.WEXITSTATUS(raw_status)
                elif os.WIFSIGNALED(raw_status):
                    launcher_status = -os.WTERMSIG(raw_status)
                else:
                    raise RuntimeError("invalid bwrap launcher wait status")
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
        rc = launcher_status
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
        if not os.path.lexists(os.path.join(command_gate, "release.json")):
            final_reason = final_reason or "failed"
        status.update(state=final_reason or "exited",
                      exit_code=-1 if final_reason else exit_seen,
                      ended_at=max(started, now_ms()), confirmed=True)
        atomic_json(job, "status.json", status)
    finally:
        if sandbox_guard is not None:
            sandbox_guard.close()
        # The parent holds a pidfd for the exact launcher it created. On an
        # exceptional exit, terminate that pinned process, never a PID read
        # back from disk. On worker death the kernel PDEATHSIG does this.
        if nsfd is not None:
            try:
                if not pidfd_exited(nsfd):
                    signal.pidfd_send_signal(nsfd, signal.SIGKILL)
            except OSError:
                pass
            os.close(nsfd)
        if launcher_pidfd is not None:
            try:
                if not pidfd_exited(launcher_pidfd):
                    signal.pidfd_send_signal(launcher_pidfd, signal.SIGKILL)
                    deadline = time.monotonic() + 2
                    while not pidfd_exited(launcher_pidfd) and time.monotonic() < deadline:
                        time.sleep(0.025)
            except OSError:
                pass
            os.close(launcher_pidfd)
        if launcher_pid is not None:
            try:
                os.waitpid(launcher_pid, os.WNOHANG)
            except (ChildProcessError, OSError):
                pass
        sel.close()
        for fd in (gate_r, gate_w, stdout_r, stdout_w, stderr_r, stderr_w, wfd, rfd):
            if fd >= 0:
                try:
                    os.close(fd)
                except OSError:
                    pass
        for stream in (stdout_stream, stderr_stream):
            if stream is not None:
                try:
                    stream.close()
                except OSError:
                    pass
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


def creation_marker(base, job):
    return os.path.join(base, "." + os.path.basename(job) + ".creating.json")


def recover_creation(base, job, fingerprint):
    # v4 reserves the creation before mkdir. The reservation is removed and
    # synced only after the worker epoch and guard exist, before fork.
    # A surviving reservation therefore proves no worker was dispatched.
    if VERSION != 4:
        return False
    marker = creation_marker(base, job)
    if not os.path.lexists(marker):
        return False
    if os.path.lexists(cancellation_tombstone(base, job)):
        raise RuntimeError("conflicting creation and cancellation fences")
    if os.path.lexists(job):
        private_dir(job)
        for name in ("launch-intent.json", "namespace-witness.json", "sandbox.lock", "command-gate"):
            if os.path.lexists(os.path.join(job, name)):
                raise RuntimeError("creation fence contradicts launch evidence")
        guard_path = os.path.join(job, "worker.lock")
        if os.path.lexists(guard_path):
            with open_private(guard_path, os.O_WRONLY) as guard:
                fcntl.flock(guard.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
                complete_no_launch(base, job, fingerprint, marker)
        else:
            complete_no_launch(base, job, fingerprint, marker)
    else:
        complete_no_launch(base, job, fingerprint, marker)
    # Keep the reservation as a permanent replay fence. A recovered creation
    # must never become a second execution, even if Start is retried.
    return True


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
        if recover_creation(base, job, fingerprint):
            return {"state": "requested"}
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
        if recover_creation(base, job, fingerprint):
            return {"state": "existing"}
        marker = cancellation_tombstone(base, job)
        if os.path.lexists(marker):
            complete_no_launch(base, job, fingerprint, marker)
            return {"state": "existing"}
        if os.path.lexists(job):
            check_identity(job, fingerprint)
            return {"state": "existing"}
        if VERSION != 4:
            raise RuntimeError("legacy WSL protocol cannot start new jobs")
        creating = creation_marker(base, job)
        atomic_json(base, os.path.basename(creating), {"version": VERSION, "fingerprint": fingerprint, "at": now_ms()})
        create_job(base, job, fingerprint)
        # The parent owns this lock before fork. The child inherits the same
        # open file description; closing the parent's copy is not an unlock.
        with open_private(os.path.join(job, "worker.lock"), os.O_WRONLY | os.O_CREAT | os.O_EXCL) as guard:
            fcntl.flock(guard.fileno(), fcntl.LOCK_EX)
            os.fsync(guard.fileno())
            st = os.fstat(guard.fileno())
            atomic_json(job, "worker-epoch.json", {"version": 1, "fingerprint": fingerprint,
                        "at": now_ms(), "lifetime_version": 1, "worker_lock_dev": st.st_dev,
                        "worker_lock_ino": st.st_ino, **kernel_epoch()})
            # The epoch is now durable. A crash after removing the creation
            # reservation is covered by the worker guard and launch gate.
            os.unlink(creating)
            sync_dir(base)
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
    global VERSION
    os.umask(0o077)
    raw = sys.stdin.buffer.read(1024 * 1024 + 1)
    if len(raw) > 1024 * 1024:
        raise RuntimeError("oversized management request")
    request = json.loads(raw)
    protocol_version = request.get("protocol_version", VERSION)
    if type(protocol_version) is not int or protocol_version not in (3, 4):
        raise RuntimeError("unsupported supervisor protocol version")
    VERSION = protocol_version
    base, ident, fingerprint = request["base"], request["id"], request["fingerprint"]
    action = request["action"]
    if action == "start" and VERSION != 4:
        raise RuntimeError("legacy WSL protocol cannot start new jobs")
    if (len(ident) != 36 or not ident.startswith("job-") or
            any(c not in "0123456789abcdef" for c in ident[4:]) or
            len(fingerprint) != 64 or any(c not in "0123456789abcdef" for c in fingerprint)):
        raise RuntimeError("invalid execution identity")
    private_dir(base)
    job = os.path.join(base, ident)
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
            if not recover_creation(base, job, fingerprint):
                marker = cancellation_tombstone(base, job)
                if os.path.lexists(marker):
                    complete_no_launch(base, job, fingerprint, marker)
                else:
                    check_identity(job, fingerprint)
                    recovery_status(job, fingerprint)
        result = snapshot(job, request)
    else:
        raise RuntimeError("invalid operation")
    print(json.dumps(result, separators=(",", ":")), flush=True)


if __name__ == "__main__":
    main()
