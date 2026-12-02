"""Linux-only crash-recovery tests for supervisor_guest.py.

Run in the WSL2 execution distribution with:
  python3 -I -S -m unittest discover -s internal/runtime/wslhost -p 'supervisor_guest_test.py'
"""
import os
import select
import signal
import subprocess
import sys
import tempfile
import textwrap
import unittest

import supervisor_guest as guest


LINUX_PIDFD = (sys.platform.startswith("linux") and hasattr(os, "pidfd_open")
               and hasattr(signal, "pidfd_send_signal"))


class CreationFenceTests(unittest.TestCase):
    def test_partial_creation_is_recovered_without_dispatch(self):
        for stage in ("reserved", "directory", "identity", "first-spool", "guard"):
            with self.subTest(stage=stage), tempfile.TemporaryDirectory() as tmp:
                base = os.path.realpath(tmp)
                job = os.path.join(base, "job-" + "c" * 32)
                fingerprint = "d" * 64
                request = {"fingerprint": fingerprint, "stdout_offset": 0,
                           "stderr_offset": 0, "limit": 128}
                marker = guest.creation_marker(base, job)
                guest.atomic_json(base, os.path.basename(marker), {
                    "version": 4, "fingerprint": fingerprint, "at": 1234})
                if stage != "reserved":
                    os.mkdir(job, 0o700)
                if stage in ("identity", "first-spool", "guard"):
                    guest.atomic_json(job, "identity.json", {"version": 4, "fingerprint": fingerprint})
                if stage in ("first-spool", "guard"):
                    with guest.open_private(os.path.join(job, "stdout.log"), os.O_WRONLY | os.O_CREAT | os.O_EXCL):
                        pass
                if stage == "guard":
                    with guest.open_private(os.path.join(job, "worker.lock"), os.O_WRONLY | os.O_CREAT | os.O_EXCL):
                        pass
                self.assertEqual(guest.start(base, job, request), {"state": "existing"})
                first = guest.snapshot(job, request)
                self.assertTrue(first["confirmed"])
                self.assertEqual(first["state"], "interrupted")
                self.assertEqual(first["started_at"], 1234)
                self.assertEqual(first["stdout_size"], 0)
                self.assertEqual(first["stderr_size"], 0)
                self.assertEqual(guest.cancel_job(base, job, request), {"state": "requested"})
                self.assertEqual(guest.start(base, job, request), {"state": "existing"})
                self.assertEqual(guest.snapshot(job, request), first)
                self.assertTrue(os.path.exists(marker))
                self.assertFalse(os.path.exists(os.path.join(job, "launch-intent.json")))

    def test_creation_fence_rejects_contradictory_launch_evidence(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = os.path.realpath(tmp)
            job = os.path.join(base, "job-" + "c" * 32)
            fingerprint = "d" * 64
            os.mkdir(job, 0o700)
            guest.atomic_json(base, os.path.basename(guest.creation_marker(base, job)), {
                "version": 4, "fingerprint": fingerprint, "at": 1234})
            guest.atomic_json(job, "launch-intent.json", {"version": 1, "fingerprint": fingerprint})
            with self.assertRaises(RuntimeError):
                guest.start(base, job, {"fingerprint": fingerprint})
            self.assertFalse(os.path.exists(os.path.join(job, "status.json")))


@unittest.skipUnless(LINUX_PIDFD, "requires Linux pidfd support")
class SupervisorRecoveryTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="aih-wsl-recovery-test-")
        self.base = self.temp.name
        os.chmod(self.base, 0o700)
        self.job = os.path.join(self.base, "job-" + "a" * 32)
        os.mkdir(self.job, 0o700)
        self.fingerprint = "b" * 64
        for name in ("worker.lock", "stdout.log", "stderr.log"):
            fd = os.open(os.path.join(self.job, name), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            os.close(fd)
        self.epoch = {"version": 1, "fingerprint": self.fingerprint,
                      "at": guest.now_ms(), **guest.kernel_epoch()}
        guest.atomic_json(self.job, "worker-epoch.json", self.epoch)
        self.started = guest.now_ms()
        guest.atomic_json(self.job, "status.json", {
            "version": guest.VERSION, "fingerprint": self.fingerprint,
            "state": "starting", "exit_code": -1, "started_at": self.started,
            "ended_at": 0, "confirmed": False, "truncated": False,
        })

    def tearDown(self):
        self.temp.cleanup()

    def status(self):
        return guest.read_json(os.path.join(self.job, "status.json"))

    def launch_record(self, process):
        ticks = guest.start_ticks(process.pid)
        guest.atomic_json(self.job, "launch-intent.json", {
            "version": 1, "fingerprint": self.fingerprint,
            "launcher_pid": process.pid, "launcher_ticks": ticks,
            "boot_id": self.epoch["boot_id"],
            "pid_namespace": self.epoch["pid_namespace"],
        })
        return ticks

    def test_worker_crash_before_launch_is_confirmed_no_launch(self):
        guest.recovery_status(self.job, self.fingerprint)
        status = self.status()
        self.assertTrue(status["confirmed"])
        self.assertEqual(status["state"], "interrupted")
        self.assertFalse(status["truncated"])
        proof = guest.read_json(os.path.join(self.job, "recovery-proof.json"))
        self.assertEqual(proof["proof"], "never-dispatched")

    def test_live_launcher_is_not_signaled_or_misreported(self):
        process = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"], close_fds=True)
        try:
            self.launch_record(process)
            guest.recovery_status(self.job, self.fingerprint)
            self.assertIsNone(process.poll(), "recovery must not signal a live numeric PID")
            self.assertFalse(self.status()["confirmed"])
        finally:
            process.kill()
            process.wait(timeout=5)

    def test_old_v4_retired_launcher_without_namespace_witness_remains_unresolved(self):
        process = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"], close_fds=True)
        self.launch_record(process)
        process.kill()
        process.wait(timeout=5)
        guest.recovery_status(self.job, self.fingerprint)
        self.assertFalse(self.status()["confirmed"])

    def test_gated_launch_without_witness_requires_retired_sandbox_lock(self):
        process = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"], close_fds=True)
        directory, guard = guest.prepare_command_gate(self.job)
        try:
            ticks = guest.start_ticks(process.pid)
            guest.atomic_json(self.job, "launch-intent.json", {
                "version": 1, "fingerprint": self.fingerprint,
                "launcher_pid": process.pid, "launcher_ticks": ticks,
                **guest.kernel_epoch(), **guest.gate_evidence(guard, directory),
            })
            process.kill()
            process.wait(timeout=5)
            guest.recovery_status(self.job, self.fingerprint)
            self.assertFalse(self.status()["confirmed"], "sandbox lifetime lock still held")
        finally:
            guard.close()
            if process.poll() is None:
                process.kill()
                process.wait(timeout=5)
        guest.recovery_status(self.job, self.fingerprint)
        self.assertTrue(self.status()["confirmed"])
        self.assertEqual(self.status()["state"], "failed")
        self.assertTrue(self.status()["truncated"])
        proof = guest.read_json(os.path.join(self.job, "recovery-proof.json"))
        self.assertEqual(proof["proof"], "sandbox-not-admitted")
        self.assertFalse(os.path.lexists(os.path.join(directory, "release.json")))

    def test_legacy_v3_without_namespace_witness_remains_unresolved(self):
        original = guest.VERSION
        try:
            guest.VERSION = 3
            guest.atomic_json(self.job, "status.json", {
                "version": 3, "fingerprint": self.fingerprint, "state": "running",
                "exit_code": -1, "started_at": self.started, "ended_at": 0,
                "confirmed": False, "truncated": False,
            })
            guest.atomic_json(self.job, "launch-intent.json", {
                "version": 1, "fingerprint": self.fingerprint,
            })
            guest.recovery_status(self.job, self.fingerprint)
            self.assertFalse(self.status()["confirmed"])
        finally:
            guest.VERSION = original

    def test_legacy_v3_witness_requires_launcher_and_init_retirement(self):
        original = guest.VERSION
        launcher = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"], close_fds=True)
        init = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"], close_fds=True)
        try:
            guest.VERSION = 3
            launcher_ticks = guest.start_ticks(launcher.pid)
            guest.atomic_json(self.job, "status.json", {
                "version": 3, "fingerprint": self.fingerprint, "state": "running",
                "exit_code": -1, "started_at": self.started, "ended_at": 0,
                "confirmed": False, "truncated": False,
            })
            guest.atomic_json(self.job, "launch-intent.json", {
                "version": 1, "fingerprint": self.fingerprint,
            })
            guest.atomic_json(self.job, "namespace-witness.json", {
                "version": 1, "fingerprint": self.fingerprint,
                "boot_id": self.epoch["boot_id"], "pid_namespace": self.epoch["pid_namespace"],
                "init_pid": init.pid, "init_ticks": guest.start_ticks(init.pid),
                "init_namespace": self.epoch["pid_namespace"] + 1,
                "launcher_pid": launcher.pid, "launcher_ticks": launcher_ticks,
            })
            launcher.kill()
            launcher.wait(timeout=5)
            guest.recovery_status(self.job, self.fingerprint)
            self.assertFalse(self.status()["confirmed"], "live v3 namespace init must block recovery")
            init.kill()
            init.wait(timeout=5)
            guest.recovery_status(self.job, self.fingerprint)
            self.assertTrue(self.status()["confirmed"])
            proof = guest.read_json(os.path.join(self.job, "recovery-proof.json"))
            self.assertEqual(proof["proof"], "namespace-retired")
        finally:
            guest.VERSION = original
            for process in (launcher, init):
                if process.poll() is None:
                    process.kill()
                    process.wait(timeout=5)

    def test_namespace_witness_requires_init_retirement_too(self):
        launcher = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"], close_fds=True)
        init = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"], close_fds=True)
        launcher_ticks = self.launch_record(launcher)
        guest.atomic_json(self.job, "namespace-witness.json", {
            "version": 1, "fingerprint": self.fingerprint,
            "boot_id": self.epoch["boot_id"], "pid_namespace": self.epoch["pid_namespace"],
            "init_pid": init.pid, "init_ticks": guest.start_ticks(init.pid),
            "init_namespace": self.epoch["pid_namespace"] + 1,
            "launcher_pid": launcher.pid, "launcher_ticks": launcher_ticks,
        })
        launcher.kill()
        launcher.wait(timeout=5)
        try:
            guest.recovery_status(self.job, self.fingerprint)
            self.assertFalse(self.status()["confirmed"])
        finally:
            init.kill()
            init.wait(timeout=5)
        guest.recovery_status(self.job, self.fingerprint)
        self.assertTrue(self.status()["confirmed"])


@unittest.skipUnless(LINUX_PIDFD, "requires Linux pidfd support")
class ParentDeathSignalTests(unittest.TestCase):
    def test_pdeathsig_survives_exec_and_kills_gated_launcher(self):
        module_dir = os.path.dirname(os.path.abspath(__file__))
        controller = textwrap.dedent(r"""
            import os, sys, time
            sys.path.insert(0, sys.argv[1])
            import supervisor_guest
            gate_r, gate_w = os.pipe2(os.O_CLOEXEC)
            ready_r, ready_w = os.pipe2(os.O_CLOEXEC)
            parent = os.getpid()
            child = os.fork()
            if child == 0:
                os.close(gate_w)
                os.close(ready_r)
                supervisor_guest.parent_death_kill(parent)
                token = os.read(gate_r, 1)
                os.close(gate_r)
                if token != b"1": os._exit(125)
                os.set_inheritable(ready_w, True)
                code = "import os,sys,time; os.write(int(sys.argv[1]),b'1'); time.sleep(30)"
                os.execve(sys.executable, [sys.executable, "-c", code, str(ready_w)], {"PATH": "/usr/bin:/bin"})
            os.close(gate_r)
            os.close(ready_w)
            os.write(gate_w, b"1")
            os.close(gate_w)
            if os.read(ready_r, 1) != b"1": raise RuntimeError("launcher exec was not observed")
            os.close(ready_r)
            print(child, flush=True)
            time.sleep(30)
        """)
        parent = subprocess.Popen([sys.executable, "-c", controller, module_dir],
                                  stdout=subprocess.PIPE, text=True, close_fds=True)
        pidfd = None
        try:
            line = parent.stdout.readline().strip()
            self.assertTrue(line.isdigit(), "controller did not publish launcher PID")
            child_pid = int(line)
            try:
                pidfd = os.pidfd_open(child_pid, 0)
            except ProcessLookupError:
                self.fail("launcher exited before the parent-death test began")
            os.kill(parent.pid, signal.SIGKILL)
            parent.wait(timeout=5)
            poller = select.poll()
            poller.register(pidfd, select.POLLIN)
            self.assertTrue(poller.poll(3000), "launcher survived its supervisor worker")
        finally:
            if parent.poll() is None:
                parent.kill()
                parent.wait(timeout=5)
            if pidfd is not None:
                poller = select.poll()
                poller.register(pidfd, select.POLLIN)
                if not poller.poll(0):
                    try:
                        signal.pidfd_send_signal(pidfd, signal.SIGKILL)
                        poller.poll(3000)
                    except OSError:
                        pass
                os.close(pidfd)
            parent.stdout.close()


if __name__ == "__main__":
    unittest.main()
