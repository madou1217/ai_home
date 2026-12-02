"""Shared proof-contract tests; actual bwrap/WSL fault injection is separate."""
import os
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import supervisor_guest as structured
import pty_supervisor_guest as terminal


class CommandGateTests(unittest.TestCase):
    def test_unreleased_guard_is_not_retired_while_inherited(self):
        for guest in (structured, terminal):
            with self.subTest(guest=guest.__name__), tempfile.TemporaryDirectory() as root:
                job = os.path.realpath(root)
                fingerprint = "a" * 64
                directory, guard = guest.prepare_command_gate(job)
                launch = guest.gate_evidence(guard, directory)
                holder = None
                try:
                    holder = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"],
                                              pass_fds=(guard.fileno(),))
                    guard.close()
                    self.assertFalse(guest.sandbox_not_admitted(job, fingerprint, launch))
                finally:
                    guard.close()
                    if holder is not None:
                        holder.kill()
                        holder.wait(timeout=5)
                self.assertTrue(guest.sandbox_not_admitted(job, fingerprint, launch))

    def test_release_requires_witness_even_after_guard_retirement(self):
        for guest in (structured, terminal):
            with self.subTest(guest=guest.__name__), tempfile.TemporaryDirectory() as root:
                job = os.path.realpath(root)
                fingerprint = "b" * 64
                directory, guard = guest.prepare_command_gate(job)
                launch = guest.gate_evidence(guard, directory)
                guard.close()
                # A release cannot be authored without launch and witness.
                with self.assertRaises(FileNotFoundError):
                    guest.release_command_gate(job, fingerprint, None)
                guest.atomic_json(directory, "release.json", {"version": 1, "fingerprint": fingerprint})
                self.assertFalse(guest.sandbox_not_admitted(job, fingerprint, launch))
                with self.assertRaises(RuntimeError):
                    guest.sandbox_not_admitted(job, "c" * 64, launch)
                self.assertFalse(guest.sandbox_not_admitted(job, fingerprint, {}))

    def test_unidentified_orphan_cannot_be_signaled(self):
        for guest in (structured, terminal):
            with self.subTest(guest=guest.__name__), tempfile.TemporaryDirectory() as root:
                job = os.path.realpath(root)
                directory, guard = guest.prepare_command_gate(job)
                launch = guest.gate_evidence(guard, directory)
                guard.close()
                launch.update(launcher_pid=4321)
                with patch.object(guest, "pin_owned_bwrap", return_value=None), \
                     patch.object(guest.os, "listdir", return_value=["123", "456"]), \
                     patch.object(guest.signal, "pidfd_send_signal", create=True) as signal_call:
                    guest.retire_owned_launcher(job, launch)
                    guest.retire_owned_init(job, "e" * 64, launch)
                    signal_call.assert_not_called()
                self.assertFalse(os.path.lexists(os.path.join(job, "namespace-witness.json")))

    def test_replaced_lifetime_lock_is_rejected(self):
        for guest in (structured, terminal):
            with self.subTest(guest=guest.__name__), tempfile.TemporaryDirectory() as root:
                job = os.path.realpath(root)
                directory, guard = guest.prepare_command_gate(job)
                launch = guest.gate_evidence(guard, directory)
                # Keep old inode allocated so a replacement cannot reuse it.
                try:
                    os.rename(os.path.join(job, "sandbox.lock"), os.path.join(job, "old.lock"))
                    with guest.open_private(os.path.join(job, "sandbox.lock"), os.O_WRONLY | os.O_CREAT | os.O_EXCL):
                        pass
                    with self.assertRaises(RuntimeError):
                        guest.sandbox_not_admitted(job, "d" * 64, launch)
                finally:
                    guard.close()


if __name__ == "__main__":
    unittest.main()
