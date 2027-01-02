#!/usr/bin/env python3
"""Regression guard for aih tmux pane registry/start-command consistency.

Checks every live aih-tmux-* session whose start command uses
'aih-go __tmux-pane':
  - pane_start_command is the original command (no helper/wrapper) and decodes
    to a valid aih-go __tmux-pane invocation;
  - command aihome/socket/session/provider match the live tmux pane;
  - registry provider matches the command provider (catches stale provider
    mismatches such as codebuddy vs codebuddycn);
  - registry launch_token exists and matches AIH_LAUNCH_TOKEN in the command
    (catches legacy panes launched with -u AIH_LAUNCH_TOKEN);
  - non-direct panes have a valid empty .exit receipt;
  - the pane PID is running a matching __tmux-pane process.

Run --selftest for the old-bug fixtures (provider mismatch / missing token
must fail; fixed form must pass).
"""
import argparse
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
from pathlib import Path

TOKEN_RE = re.compile(r"^[0-9a-f]{32}$")
TOKEN_TOKEN_RE = re.compile(r"^AIH_LAUNCH_TOKEN=([0-9a-f]{32})$")


def decode_tmux_start_command(raw):
    """Invert tmux #{pane_start_command} display quoting.

    tmux wraps commands containing spaces/special chars in double quotes and
    backslash-escapes ", \, $ and backticks inside.
    """
    if raw is None:
        return ""
    s = raw.rstrip("\n")
    if len(s) >= 2 and s[0] == '"' and s[-1] == '"':
        inner = s[1:-1]
        out = []
        i = 0
        while i < len(inner):
            if inner[i] == "\\" and i + 1 < len(inner):
                out.append(inner[i + 1])
                i += 2
            else:
                out.append(inner[i])
                i += 1
        return "".join(out)
    if len(s) >= 2 and s[0] == "'" and s[-1] == "'":
        return s[1:-1]
    return s


def evaluate_pane(record):
    """Return (managed, issues) for one pane record.

    record keys: socket, session, decoded, optional registry (dict or None),
    optional process_cmd, optional receipt_exists, optional expected_aihome.
    """
    decoded = record.get("decoded", "")
    try:
        argv = shlex.split(decoded)
    except ValueError as exc:
        return True, ["cannot parse pane_start_command: %s" % exc]
    if "__tmux-pane" not in argv:
        return False, []
    issues = []
    idx = argv.index("__tmux-pane")
    if idx + 4 >= len(argv):
        return True, ["__tmux-pane arguments missing"]
    exe = argv[idx - 1] if idx > 0 else ""
    aihome, sock, session, provider = argv[idx + 1 : idx + 5]
    if os.path.basename(exe) != "aih-go":
        issues.append("unexpected executable before __tmux-pane: %s" % (exe or "<missing>"))
    for bad in ("respawn.sh", "codebuddy-pane-restart", "codebuddy-pane-respawn"):
        if bad in decoded:
            issues.append("pane_start_command contains wrapper marker: %s" % bad)
    if sock != record.get("socket"):
        issues.append("command socket %s != tmux socket %s" % (sock, record.get("socket")))
    if session != record.get("session"):
        issues.append("command session %s != tmux session %s" % (session, record.get("session")))
    expected_home = record.get("expected_aihome")
    if expected_home and aihome != expected_home:
        issues.append("command aihome %s != expected %s" % (aihome, expected_home))
    if not provider:
        issues.append("empty provider in command")
    # Token option handling before aih-go.
    env_tokens = argv[:idx]
    for ui in range(len(env_tokens) - 1):
        if env_tokens[ui] == "-u" and env_tokens[ui + 1] == "AIH_LAUNCH_TOKEN":
            issues.append("command unsets AIH_LAUNCH_TOKEN (-u AIH_LAUNCH_TOKEN)")
            break
    cmd_token = None
    for tok in env_tokens:
        m = TOKEN_TOKEN_RE.match(tok)
        if m:
            cmd_token = m.group(1)
    if not cmd_token:
        issues.append("command lacks AIH_LAUNCH_TOKEN=<32hex>")
    direct_exec = "AIH_TMUX_EXEC=1" in env_tokens

    reg = record.get("registry")
    if reg is None:
        issues.append("missing persistent-session registry")
    else:
        sock_file = os.path.join(aihome, "run", "persistent-sessions", sock + "--" + session + ".json")
        reg_provider = str(reg.get("provider") or "").strip()
        if not reg_provider:
            issues.append("registry missing provider")
        elif provider and reg_provider != provider:
            issues.append("registry provider %s != command provider %s" % (reg_provider, provider))
        if str(reg.get("socket") or sock).strip() not in ("", sock):
            issues.append("registry socket mismatch")
        if str(reg.get("session") or session).strip() not in ("", session):
            issues.append("registry session mismatch")
        reg_token = str(reg.get("launch_token") or "").strip()
        if not reg_token:
            issues.append("registry missing launch_token")
        elif not TOKEN_RE.match(reg_token):
            issues.append("registry launch_token invalid format")
        elif cmd_token and reg_token != cmd_token:
            issues.append("registry launch_token != command AIH_LAUNCH_TOKEN")
        if not str(reg.get("native_id") or "").strip():
            issues.append("registry missing native_id")
        receipt_path = sock_file + ".exit"
        if not direct_exec and "receipt_exists" in record and not record["receipt_exists"]:
            issues.append("missing .exit receipt for non-direct pane: %s" % receipt_path)
    if "process_cmd" in record:
        process_cmd = record.get("process_cmd") or ""
        expected_tail = " ".join(argv[idx + 1 :])
        if "__tmux-pane " + expected_tail not in process_cmd:
            issues.append("pane pid is not running matching __tmux-pane command")
    if record.get("extra_issues"):
        issues.extend(record["extra_issues"])
    return True, issues


def run_tmux(tmux, socket, args):
    return subprocess.run([tmux, "-L", socket, *args], capture_output=True, text=True)


def live_records(tmux, aihome, sockets):
    uid = os.getuid()
    candidates = []
    for base in (str(Path("/tmp")), str(Path("/private/tmp"))):
        d = Path(base) / ("tmux-%d" % uid)
        if d.is_dir() and str(d) not in candidates:
            candidates.append(str(d))
    socket_names = []
    for d in candidates:
        for entry in sorted(os.listdir(d)):
            if entry.startswith("aih-tmux-") and (not sockets or entry in sockets):
                socket_names.append(entry)
    records = []
    for sock in sorted(set(socket_names)):
        res = run_tmux(tmux, sock, ["list-sessions", "-F", "#{session_name}"])
        if res.returncode != 0:
            continue
        for session in [s.strip() for s in res.stdout.splitlines() if s.strip()]:
            info = run_tmux(
                tmux,
                sock,
                ["list-panes", "-t", "=" + session + ":", "-F", "#{pane_id}\t#{pane_pid}\t#{pane_start_command}"],
            )
            if info.returncode != 0:
                continue
            for line in info.stdout.splitlines():
                parts = line.split("\t", 2)
                if len(parts) != 3:
                    continue
                pane_id, pane_pid, raw = parts
                decoded = decode_tmux_start_command(raw)
                if "__tmux-pane" not in decoded:
                    records.append({"socket": sock, "session": session, "pane_id": pane_id, "pane_pid": pane_pid, "decoded": decoded, "skipped": True})
                    continue
                try:
                    argv = shlex.split(decoded)
                    idx = argv.index("__tmux-pane")
                    pane_aihome = argv[idx + 1] if idx + 1 < len(argv) else aihome
                except ValueError:
                    pane_aihome = aihome
                reg = None
                sockname = sock
                try:
                    if idx + 2 < len(argv):
                        sockname = argv[idx + 2]
                except Exception:
                    pass
                reg_path = Path(pane_aihome) / "run" / "persistent-sessions" / (sock + "--" + session + ".json")
                if reg_path.exists():
                    try:
                        reg = json.loads(reg_path.read_text(encoding="utf-8"))
                    except Exception as exc:
                        reg = None
                        extra = ["invalid registry JSON: %s" % exc]
                    else:
                        extra = []
                else:
                    extra = []
                receipt_path = Path(str(reg_path) + ".exit")
                proc = subprocess.run(["/bin/ps", "-ww", "-o", "command=", "-p", pane_pid], capture_output=True, text=True)
                records.append(
                    {
                        "socket": sock,
                        "session": session,
                        "pane_id": pane_id,
                        "pane_pid": pane_pid,
                        "decoded": decoded,
                        "registry": reg,
                        "process_cmd": proc.stdout.strip(),
                        "receipt_exists": receipt_path.exists(),
                        "expected_aihome": aihome,
                        "extra_issues": extra,
                    }
                )
    return records


def selftest():
    good_decoded = (
        "exec 'env' '-u' 'AIH_SESSION_INTENT' '-u' 'AIH_TMUX_ATTACHMENT_ENDPOINT' "
        "'-u' 'AIH_TMUX_EXEC' '-u' 'AIH_CODEX_HISTORY_SCOPE' "
        "'AIH_LAUNCH_TOKEN=0123456789abcdef0123456789abcdef' "
        "'/Users/model/projects/feature/ai_home/bin/native/darwin-arm64/aih-go' "
        "'__tmux-pane' '/Users/model/.ai_home' 'aih-tmux-codebuddy' 'p-test' "
        "'codebuddycn' '11' '--' '--resume' 'sid-test'"
    )
    good_reg = {
        "provider": "codebuddycn",
        "socket": "aih-tmux-codebuddy",
        "session": "p-test",
        "native_id": "sid-test",
        "launch_token": "0123456789abcdef0123456789abcdef",
    }
    good_record = {
        "socket": "aih-tmux-codebuddy",
        "session": "p-test",
        "decoded": good_decoded,
        "registry": dict(good_reg),
        "process_cmd": "/Users/model/projects/feature/ai_home/bin/native/darwin-arm64/aih-go __tmux-pane /Users/model/.ai_home aih-tmux-codebuddy p-test codebuddycn 11 -- --resume sid-test",
        "receipt_exists": True,
        "expected_aihome": "/Users/model/.ai_home",
    }
    failures = []

    def expect(name, record, want_issue_substr=None):
        managed, issues = evaluate_pane(record)
        if not managed:
            failures.append(name + ": unexpectedly unmanaged")
            return
        if want_issue_substr is None:
            if issues:
                failures.append(name + ": expected clean, got " + repr(issues))
        else:
            if not any(want_issue_substr in i for i in issues):
                failures.append(name + ": missing issue %r in %r" % (want_issue_substr, issues))

    expect("fixed fixture passes", good_record)
    # Old Bug 1: registry provider stale codebuddy vs codebuddycn command.
    bad_provider = dict(good_record)
    bad_provider["registry"] = dict(good_reg, provider="codebuddy")
    expect("provider mismatch detected", bad_provider, "registry provider codebuddy != command provider codebuddycn")
    # Old Bug 2: legacy Codex pane had no launch token, command unset it.
    bad_token_decoded = good_decoded.replace(
        "'AIH_LAUNCH_TOKEN=0123456789abcdef0123456789abcdef' ", "-u AIH_LAUNCH_TOKEN "
    )
    bad_token = dict(good_record)
    bad_token["decoded"] = bad_token_decoded
    bad_token["registry"] = dict(good_reg, launch_token="")
    expect(
        "missing token detected",
        bad_token,
        "command unsets AIH_LAUNCH_TOKEN",
    )
    expect(
        "missing registry token detected",
        bad_token,
        "registry missing launch_token",
    )
    # Wrapper in start command must be rejected.
    wrapper = dict(good_record)
    wrapper["decoded"] = (
        "exec /bin/sh /tmp/codebuddy-pane-respawn.sh p-test 1 /tmp/x /tmp/y aih-tmux-codebuddy "
        "__tmux-pane /Users/model/.ai_home aih-tmux-codebuddy p-test codebuddycn"
    )
    expect("wrapper rejected", wrapper, "wrapper marker")
    # Decoder round-trip for tmux display escaping.
    sample = "echo \"a b\" 'c d' \\$HOME; echo a\\\\b"
    escaped = '"echo \\\"a b\\\" \'c d\' \\\\$HOME; echo a\\\\\\\\b"'
    dec = decode_tmux_start_command(escaped)
    if dec != sample:
        failures.append("decoder roundtrip mismatch: %r != %r" % (dec, sample))
    if not failures:
        print("selftest OK (4 guard fixtures)")
        return 0
    for f in failures:
        print("selftest FAIL:", f)
    return 1


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--selftest", action="store_true")
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--socket", action="append", default=[])
    parser.add_argument("--aihome", default=os.environ.get("AIH_HOME_DIR", "/Users/model/.ai_home"))
    parser.add_argument("--tmux", default=os.environ.get("TMUX_BIN") or shutil.which("tmux") or "/opt/homebrew/bin/tmux")
    args = parser.parse_args()
    if args.selftest:
        return selftest()
    records = live_records(args.tmux, args.aihome, set(args.socket) if args.socket else None)
    ok_count = 0
    fail_count = 0
    skip_count = 0
    results = []
    for r in records:
        if r.get("skipped"):
            skip_count += 1
            results.append({"socket": r["socket"], "session": r["session"], "status": "SKIP", "issues": []})
            continue
        managed, issues = evaluate_pane(r)
        if not managed:
            skip_count += 1
            results.append({"socket": r["socket"], "session": r["session"], "status": "SKIP", "issues": []})
        elif issues:
            fail_count += 1
            results.append({"socket": r["socket"], "session": r["session"], "status": "FAIL", "issues": issues})
        else:
            ok_count += 1
            results.append({"socket": r["socket"], "session": r["session"], "status": "OK", "issues": []})
    if args.json:
        print(json.dumps({"ok": ok_count, "fail": fail_count, "skip": skip_count, "results": results}, ensure_ascii=False, indent=2))
    else:
        for item in results:
            print("%-4s %s/%s" % (item["status"], item["socket"], item["session"]))
            for issue in item["issues"]:
                print("     - " + issue)
        print("SUMMARY ok=%d fail=%d skip=%d" % (ok_count, fail_count, skip_count))
    return 1 if fail_count else 0


if __name__ == "__main__":
    sys.exit(main())
