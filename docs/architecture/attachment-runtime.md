# Unified Clipboard & Attachment Runtime

## Execution boundaries

- `internal/runtime/attachmentruntime` owns image validation, private atomic materialization, session-local SHA256 deduplication, paste-gesture recognition, and live session cleanup.
- `clipboardio` is the native clipboard source. Images are read on an explicit gesture, not by the attachment runtime in the background.
- `providercli/attachment_input.go` resolves the executable attachment adapter from the actual launch context. A passthrough decision does not declare that a provider lacks native vision support.
- AGY is the verified native file-drop adapter. Its account projection and credential isolation are unchanged.
- Web Terminal and Web Chat share image validation and materialization while retaining their existing persistent paths and database ownership.

## Negotiated direct SSH image paste

Run on a client and remote host with an updated AIH CLI:

```sh
aih ssh --clip-frames user@host -- aih agy
```

Press Ctrl+V or Alt+V with an image in the client clipboard. This explicit mode requests a remote PTY and disables AIH automatic tmux wrapping for that invocation only. It currently registers AGY on Unix-like hosts; the macOS host is verified. The remote receiver sends a reserved readiness marker; the client strips it from terminal output and sends clipboard data only after that marker. An older or unsupported remote preserves ordinary input without receiving image bytes. No clipboard watch is allowed in this mode.

The existing OSC 5379 wire format carries the bytes with a SHA256 checksum. The receiver bounds incomplete transfers, preserves ordinary input ordering, validates the attachment against the shared 10 MiB and pixel constraints, creates a session-private file, and invokes the provider adapter without submitting a prompt. The session store cleans up on ordinary exit. Cache frames never inject input. Legacy SSH wire-format helpers retain their separate configurable transport limit and TIFF/BMP signatures.

## Evidence (2026-12-03, Mac mini)

- Shared filesystem and input probes: MIME validation, size rejection, byte-exact storage, session isolation, permissions, deduplication, explicit gestures, fragmented text, cleanup.
- Actual authenticated loopback SSH using the new AIH client and a receiver PTY fixture: exact image digest, attachment ordering, readiness negotiation, old-remote fallback, session cleanup.
- Actual Antigravity CLI 1.5.22 through the same loopback SSH transport: composer displayed `1 media attached (file, 122 B, image/png)`. Only a task-owned empty workspace was trusted; no model request was submitted.
- Targeted existing Go regressions: providercli, ptyhost, sshhost, Web Terminal, Chat Runtime.
- Relevant Go packages cross-compiled for linux/amd64 and windows/amd64.

## Remaining acceptance

Remote tmux wrapping, independent physical remote hosts, Windows/WSL/Linux native clipboard end-to-end, other providers' actual native attachment input contracts, post-migration model visual response, persistent attachment lifecycle policy and final installed binary rollout are not marked accepted by these results.
