# Unified Clipboard & Attachment Runtime

[普通用户使用指南（图解）](../attachments/README.md)

## Execution boundaries

- `internal/runtime/attachmentruntime` owns image validation, private atomic materialization, session-local SHA256 deduplication, paste-gesture recognition, and live session cleanup.
- `clipboardio` is the native clipboard source. Images are read on an explicit gesture, not by the attachment runtime in the background.
- `providercli/attachment_input.go` resolves the executable attachment adapter from the actual launch context. A passthrough decision does not declare that a provider lacks native vision support.
- AGY, Codex, Claude, Gemini and OpenCode are verified interactive path-drop adapters. Codex, Claude, Gemini and OpenCode retain native local input. Its account projection and credential isolation are unchanged.
- Web Terminal and Web Chat share image validation and materialization while retaining their existing persistent paths and database ownership.

## Negotiated direct SSH image paste

Run on a client and remote host with an updated AIH CLI:

```sh
aih ssh --clip-frames user@host -- aih agy
```

Press Ctrl+V or Alt+V with an image in the client clipboard. This explicit mode requests a remote PTY and disables AIH automatic tmux wrapping for that invocation only. It currently registers AGY, Codex, Claude, Gemini and OpenCode on Unix-like hosts; the macOS host is verified. The remote receiver sends a reserved readiness marker; the client strips it from terminal output and sends clipboard data only after that marker. An older or unsupported remote preserves ordinary input without receiving image bytes. No clipboard watch is allowed in this mode.

The existing OSC 5379 wire format carries the bytes with a SHA256 checksum. The receiver bounds incomplete transfers, preserves ordinary input ordering, validates the attachment against the shared 10 MiB and pixel constraints, creates a session-private file, and invokes the provider adapter without submitting a prompt. The session store cleans up on ordinary exit. Cache frames never inject input. Legacy SSH wire-format helpers retain their separate configurable transport limit and TIFF/BMP signatures.

## Evidence (2026-12-03, Mac mini)

- Shared filesystem and input probes: MIME validation, size rejection, byte-exact storage, session isolation, permissions, deduplication, explicit gestures, fragmented text, cleanup.
- Actual authenticated loopback SSH using the new AIH client and a receiver PTY fixture: exact image digest, attachment ordering, readiness negotiation, old-remote fallback, session cleanup.
- Actual Antigravity CLI 1.5.22 through the same loopback SSH transport: composer displayed `1 media attached (file, 122 B, image/png)`. Only a task-owned empty workspace was trusted; no model request was submitted.
- Targeted existing Go regressions: providercli, ptyhost, sshhost, Web Terminal, Chat Runtime.
- Relevant Go packages cross-compiled for linux/amd64 and windows/amd64.

## Remaining acceptance

Independent physical remote hosts, Windows/WSL/Linux native clipboard end-to-end, other providers' actual native attachment input contracts, post-migration model visual response, persistent attachment lifecycle policy and final installed binary rollout are not marked accepted by these results.

## Follow-up acceptance (2026-12-03)

- Persistent Chat Runtime attachments remain referenced across branches; physical deletion occurs only after the last database session reference is released. Verified with isolated SQLite and real files, including video sidecars.
- macOS/Linux ephemeral stores use private leased session directories. A first-capture sweep only reclaims current-version owned directories older than 24 hours with an unlocked lease. Normal exit removes the directory immediately. Forced process termination, active lease preservation, symlink rejection and normal exit were verified on macOS. Windows retains normal-exit cleanup; Linux and Windows builds passed.
- macOS Quick Chat embeds the existing Web Chat composer. Its standalone AppKit fallback now accepts native clipboard images, an eight-file ordered reference batch, and the existing large-text reference contract. Private image references pass through the desktop JSONL protocol and the shared Chat Runtime upload service. Actual AppKit objects and a dedicated pasteboard were exercised, then the produced references were uploaded into a real isolated SQLite database and checked for byte equality and staging cleanup. Model dispatch was replaced by the local verification boundary; the installed desktop app was not replaced.
- tmux 3.8 direct input probing showed the OSC image frames reach a pane but the readiness marker is not forwarded. This initial failure was resolved by the pane-bound transport below; the final Mac tmux acceptance passed.
- The initial Codex probe during startup did not establish an attachment indicator; a later Ready-state probe and both negotiated modes passed (see Codex acceptance below). Claude Code stopped at its credential choice, Gemini did not reach a verified composer, and OpenCode initially presented a release-notes modal; later native input and both negotiated modes passed (see OpenCode acceptance below). No unverified provider adapter was registered.

## Persistent tmux SSH transport (2026-12-03)

`aih ssh --clip-tmux user@host -- aih agy` starts a managed AGY tmux session. Reconnect using `aih ssh --clip-tmux user@host -- aih ss --all <session>`. Wait for the client message `remote attachment transport ready` before pasting. The remote PATH must contain tmux; the explicit mode no longer silently starts a nonpersistent interactive provider if tmux cannot be found.

The SSH-side relay consumes attachment frames before the tmux terminal input. A per-user private Unix socket connects to the original provider's PTY writer. Each persistent session gets a distinct endpoint and a receiver-generation token. Each paste checks the attached tmux client PID, exact session and active pane against that receiver; it does not pass image frames to the tmux server's global paste buffer or redirect them to an unrelated pane. The receiver revalidates image bytes, SHA256, and the shared attachment policy before injecting its private file path. Detaching does not terminate the receiver or its attachments. Closing the provider releases the listener and session store; orphan socket paths after forced termination are never reused. A later managed receiver start collects eligible abandoned sockets as described below.

Mac real authenticated loopback SSH and tmux 3.8, with the actual AGY 1.5.23 TUI, verified initial paste (one media attachment), rejection after switching to a different test pane, no image protocol bytes in that pane, persistent provider survival on detach, and reattach via `aih ss` followed by a distinct second image (two media attachments). No model request was sent. Existing providercli, ptyhost and sshhost tests passed. Linux and Windows CLI cross-builds passed; the persistent receiver currently targets Darwin/Linux, and separate physical hosts and Windows/Linux/WSL clipboard end-to-end acceptance remain open.

## Development and documentation closure

```mermaid
flowchart LR
 A[明确用户操作] --> B[实现小范围改动]
 B --> C[真实环境验证]
 C --> D{验证通过?}
 D -- 否 --> B
 D -- 是 --> E[更新指南和图解]
 E --> F[复核变更与证据]
 F --> G[独立提交和推送]
```

Each feature owner updates the user guide, architecture and acceptance status in the same delivery. Prefer three-step instructions, one command per scenario, and concise symptom/action tables. Use actual redacted UI evidence or explicitly labeled diagrams; never pass a reconstructed terminal excerpt off as a screenshot. Record the platform, test boundary and remaining limitations. Do not treat compile success as native-device acceptance.

Current state: AGY direct and managed tmux loopback paste passed on macOS (including detach/reconnect); Web and AppKit upload plumbing accepted; CLI adapters beyond AGY, Codex, Claude, Gemini and OpenCode, independent hosts, Windows/Linux/WSL native verification, installed release and actual model vision remain open. Git history retains earlier evidence; this section and the user guide describe the latest state.


### Socket maintenance (2026-12-03)

Before binding a new managed pane endpoint, the receiver serializes maintenance with a private per-user file lock. Only owned 0600 Unix sockets with a valid endpoint name, age of at least 24 hours, definitive ECONNREFUSED, and unchanged inode qualify. The requested endpoint is excluded; live listeners, fresh sockets, symlinks, and unknown files are preserved. This is best-effort recovery, not permission to delete arbitrary /tmp data.

Mac real-process verification: aged inactive socket removed; aged listening socket, recent socket, regular file, and symlink retained; normal close unlinked its endpoint; SIGKILL-created orphan recovered after advancing its fixture timestamp. Linux package cross-build passed. No persistent chat attachments are scanned.

### Codex negotiated image input (2026-12-03)

The shared bracketed path adapter now serves AGY and Codex; both SSH command validation and managed tmux startup use the negotiated-provider capability check. Codex local clipboard behavior remains untouched. Wait for transport readiness and the Codex Ready state before pasting.

Real Codex 0.173.0: the initial startup-state path probe was inconclusive; once Ready, bracketed path paste displayed `[Image #1]`. The real AIH SSH direct mode and managed tmux mode both produced the native indicator. Wrong-pane rejection, detach, reconnect via `aih ss`, and second image (`[Image #1] [Image #2]`) passed. The AGY managed-tmux probe and existing providercli/ptyhost/sshhost regressions passed; Linux and Windows CLI cross-builds passed. Interactive paste did not submit a prompt. A separate exploratory launch using Codex's native `--image` option entered Working and may have submitted a model request; that option is deliberately not used by this bridge, and visual response was not verified.

User-facing instructions and a redacted actual terminal excerpt are in the [illustrated guide](../attachments/README.md).


### OpenCode negotiated image input (2026-12-03)

OpenCode 2.4.4 uses the same verified bracketed image-path adapter as AGY and Codex. The common native clipboard policy preserves local provider input; negotiated direct and managed tmux SSH explicitly enable the bridge.

Mac authenticated loopback SSH: direct mode showed `[Image 1]`; managed tmux showed the same first attachment, rejected a paste into a different pane, survived detach, and displayed `[Image 1] [Image 2]` after reconnect and a second paste. No prompt was submitted. Codex and AGY managed-tmux regressions, existing providercli/ptyhost/sshhost tests, and Linux/Windows CLI cross-builds passed. The source fixture was a generated PNG supplied through the isolated clipboard helper, not the user's clipboard. Claude Code 2.1.335 still displayed a custom API-key choice; the account's authentication settings were not changed.

[中文图解指南](../attachments/README.md)

### Claude Code negotiated image input (2026-12-03)

Claude Code 2.1.335: a user-designated existing account and model bypassed the earlier default gateway API-key selection blocker without changing credentials. The verified interactive bracketed path contract displayed `[Image #1]`; authenticated Mac loopback SSH direct and managed tmux passed. Wrong-pane rejection, detach, reattach via `aih ss`, and a second image (`[Image #1] [Image #2]`) passed. No model prompt was submitted. The CLI warned that the custom model name was not recognized and assumed a 1M token context; native attachment recognition does not establish upstream vision capability. Existing providercli/ptyhost/sshhost regressions and Linux/Windows CLI cross-builds passed. Local native clipboard remains untouched. The user guide uses generic account selection rather than publishing private account numbers.

### Gemini CLI default AIH Server and negotiated attachments (2026-12-03)

Bare `aih gemini` and unpinned relay use the configured AIH Server client endpoint/key. Explicit native account numbers retain Native Direct. This adds a downstream client strategy without re-enabling the deprecated Gemini upstream provider pool. Existing server model routing remains authoritative.

Gemini CLI 0.71.1 interactive startup did not accept the gateway auth enum and refused a non-administrator system-settings overlay. The implementation uses its supported Gemini API-key auth with the AIH Server base URL, sets both key variables to the same managed client key, and prepares private user settings only for this launch. It retains system and workspace policy checks, fails closed on conflicting auth, and links existing native history/tmp/project data. No original authentication settings are overwritten and no OAuth credentials are copied or linked. Normal process exit removes the private settings projection; crash recovery for newly leased configurations is implemented below; legacy unleased directories remain untouched. Native-device Windows/Linux behavior and compatibility with additional Gemini CLI versions remain unverified.

Actual Mac verification: authenticated Gemini 0.71.1 composer showed an image on bracketed path paste; direct SSH and managed tmux paste succeeded. Wrong-pane rejection, detach, reattach and two distinct image indicators passed. The configured AIH Server authenticated Gemini model catalog returned HTTP 200 with 50 models. No inference request was submitted; the catalog check and composer recognition do not establish end-to-end model vision or prove a particular upstream model supports images. Existing providercli, ptyhost, sshhost, Gemini launch regressions passed; Linux/Windows CLI cross-builds passed. PNG fixture supplied by the task-owned clipboard helper.

See [illustrated user guide](../attachments/README.md) for the five verified CLI input contracts.

### Shared leased temporary directories (2026-12-03)

`internal/runtime/leasedtemp` centralizes the existing attachment lease and adds a distinct Gemini Gateway namespace. The Unix collector requires owned private directories, owned regular leases, a 24-hour grace period, matching inode identities and an exclusive nonblocking flock. Attachment capture and Gemini launch sweep only their own scope. Existing attachment lease names are preserved. Older unleased Gemini directories are deliberately excluded.

Gemini inherits the lease FD through the actual Unix PTY and ordinary process boundaries: killing the AIH owner alone cannot unlock a lease still held by its direct child. Normal exit removes the private projection, not its linked history or project files. Windows retains normal-exit cleanup; no Windows crash sweep is claimed.

Actual Mac verification: Gemini 0.71.1 reached the composer; lsof observed both AIH and Node holding the same lease; independent flock acquisition failed; normal Ctrl+C exit removed the projection. A separate real-process SIGKILL probe demonstrated surviving-child lock retention, aged orphan recovery after child exit, preservation of symlink targets, other scopes and unknown directories. The 24-hour threshold was simulated by aging fixture timestamps. Gemini managed SSH/tmux paste, wrong-pane rejection, detach and two-image reconnect passed; existing providercli/pty/ptyhost/sshhost tests and Linux/Windows CLI cross-builds passed. Descendants that explicitly close or do not inherit the lease are outside this direct-child guarantee.

### Attachment cache integrity (2026-12-03)

Session deduplication verifies exact length and SHA-256 of the current materialized file, checks pathname/handle identity before and after reading, and rejects symbolic links. A mismatch creates a fresh attachment path rather than rewriting the old one. Unix uses non-following/nonblocking file open; other platforms retain ordinary handle opens and identity checks. This is a bounded verification of stored bytes, not a guarantee against subsequent external mutation.

Mac real filesystem probe: same-content reuse; same-size corruption with restored mtime rejected; truncated file rejected; symlink replacement rejected even with the correct bytes; old path not overwritten; symlink target preserved during cleanup. Existing attachment validation/materialization probe passed and Linux/Windows relevant package cross-builds passed.

### Persistent attachment cleanup queue (2026-12-03)

Both canonical Store deletion and the legacy WebUI session DELETE route now use `internal/runtime/attachmentgc`. The previous legacy route unlinked every attachment even if another branch still referenced it. Within the same SQLite immediate transaction, last-reference releases write durable tickets to `chat_runtime_attachment_cleanup` before deleting session metadata. A path index accelerates reference lookup. After commit, cleanup takes another immediate transaction and rechecks live references, including resolved aliases and conservative case-insensitive matches, before touching files. A new reference cancels the ticket. No directory age-based sweep is performed.

Tickets are local-host scoped (hostname plus filesystem identity); a captured parent and regular file identity, size and modification timestamp must still match. Unix checks device/inode and regular-file change time (Darwin also birth time); Windows uses volume/file index and creation time. Root-relative operations and flat, recognized frame artifacts replace recursive sidecar deletion. Unknown entries, symlinks and changed identities block cleanup. Missing files are idempotent success; a filesystem error stays pending for retry. Batch size is 32, with initial startup processing after 10 seconds and 5-minute retry cycles in the default runtime service. Custom Store users may opt in with EnableAttachmentCleanup. Closing Store cancels maintenance.

Read-only operational summary (no paths exposed):

```sql
SELECT state, last_error, COUNT(*) AS count
FROM chat_runtime_attachment_cleanup
GROUP BY state, last_error;
```

Mac real isolated database, HTTP listener and filesystem acceptance: legacy HTTP DELETE preserved shared images/frames; canonical last-reference deletion removed them; real SIGKILL after commit left a pending ticket; reopening the store recovered it. New references and symlink aliases protected files; replacement, modification, new and unknown sidecar entries blocked deletion; permission denial retained a retry ticket and a later retry succeeded; missing files completed idempotently; other-host and unregistered old files remained untouched. Automatic startup maintenance processed a committed ticket without direct invocation. Existing WebUI/ChatRuntime deletion regressions and Linux/Windows cross-builds passed.

Boundary: this is reliable cleanup of released registered attachments, not a general orphan-file collector. New ChatRuntime uploads now have the pre-registration journal described below. Older unregistered files, native-provider references outside ChatRuntime, blocked tickets and cross-host DB restore scenarios still require separate ownership-aware reconciliation. Filesystem identity checks are conservative observations, not protection against arbitrary concurrent same-user filesystem modification. No Windows/Linux native-device deletion run was performed. See [user diagram](../assets/attachment-cleanup-flow.svg).

### Durable upload reservation and recovery (2026-12-03)

ChatRuntime validates the entire batch, creates a new private `aih-upload-<128-bit nonce>` directory under its existing attachment root, locks a marker, then commits an upload reservation to `chat_runtime_attachment_uploads` before writing payloads. The reservation includes host, session, directory and marker identities, and planned filenames. Image/document/video writes and video preparation run outside the database write transaction. Attachment metadata and reservation deletion commit together. Normal abort closes the lease, marks the reservation due and attempts collection; ambiguous commit errors never authorize direct filesystem rollback.

The existing bounded maintenance loop also processes up to 32 due upload reservations per pass. Crash reservations are due after 24 hours; a nonblocking flock (Darwin/Linux) or LockFileEx (Windows) protects active uploads independently of age. Under the immediate database transaction, the collector rechecks registered path references and aliases, directory/marker identity and the lease. It accepts only the reserved names, recognized atomic-write temp names and known flat video-frame artifacts inside that exact private directory. Unknown entries, symlinks, changed identities and unexpected registered references block recovery; transient errors remain retryable. No general directory scan or recursive deletion is performed.

Read-only operational summary:
```sql
SELECT state, last_error, COUNT(*) AS count
FROM chat_runtime_attachment_uploads
GROUP BY state, last_error;
```

Actual Mac acceptance: a mixed PNG/text/MP4 batch committed; real FFmpeg produced metadata; an authenticated HTTP image preview returned byte-identical bytes. Deleting a session during the actual service's video-processing boundary caused registration failure and cleanup. A separate upload process paused at that boundary after writing real video/frame data and a deliberately partial atomic-write file; moving its journal due time forward demonstrated the active lock prevented recovery. Actual SIGKILL, followed by a due-time adjustment, recovered the interrupted batch. Unknown entries and a replaced directory were retained. Last-reference cleanup, existing attachment/HTTP regressions and the previous durable cleanup real-process probe passed. Linux/Windows cross-builds passed; no native Windows/Linux upload/lock test was performed.

Limitations: the 24-hour eligibility time was simulated by changing fixture journal due times. A crash before reservation commit can leave an empty directory/marker but no attachment payload. Successful batches retain their directory for stable paths; after last-reference file cleanup, proven empty batch directories are now removed as described below; preexisting untracked empty directories and crash-left markers may remain. This protocol does not automatically claim legacy orphan files or files outside the journal, and filesystem identity checks are not a defense against arbitrary concurrent same-user mutation. A machine or storage power-loss durability guarantee beyond the existing SQLite/filesystem semantics is not claimed.

[中文上传流程图](../assets/attachment-upload-flow.svg)

### Read-only attachment storage inspection (2026-12-03)

Authenticated GET `/v1/management/webui/chat/sessions/storage/attachments` (public WebUI alias follows the existing chat session route) exposes reference counts, distinct recorded paths, release and upload queue counts by pending/due/blocked/other-host/unknown state, and allowlisted failure-reason counts. No hostname, absolute storage path, raw database error, or credentials are included. Non-GET methods and query parameters are rejected. Responses are not cached.

The inspector opens a separate read-only database connection, takes one consistent SQL snapshot and releases it before filesystem observation. It is time-bounded (5-second context), with up to 10,000 source records per reference/ticket category, 4,096 directory entries, and at most 50 candidate preview rows. The only inventory root is the server-configured `AIHomeDir/chat/attachments`; known upload batches and video frame directories are traversed to bounded depth. No arbitrary path input, native-provider directory walk, mutations, or collector invocations. File totals are observed logical bytes, not allocated disk blocks or unique hard-link usage. Global database counts include references outside that root.

Registered files and video frames, tracked release/upload work, aged unreferenced candidates and unclassified entries are separate categories. Known aliases and case variants protect references; incomplete reference coverage suppresses candidates. Recent files and dotfiles remain unclassified. Unreadable entries, nonregular files, unknown directories and entry limits are reported as incomplete coverage. A database snapshot and subsequent filesystem observation are not atomic together; candidate rows are diagnostic only, never deletion authority or a complete legacy orphan inventory.

Actual isolated Mac HTTP acceptance: missing authentication 401, POST 405, arbitrary root query 400, no-store response, shared reference counts, byte totals including video sidecars and symlink alias target, queued release and active upload exclusions, aged candidate vs fresh unknown classification, ambiguous legacy references suppressing candidates, unchanged queue attempts and files, other-host count, 50-row preview limit, skipped unknown subtree and 4,096-entry cap. Existing attachment, canonical runtime and HTTP deletion regressions passed; Linux/Windows cross-builds passed. No production storage inspection or frontend page deployment performed.

[中文图解](../assets/attachment-inspection.svg)


### WebUI attachment storage panel (2026-12-03)

Settings → Basic Settings → Attachment Storage embeds the existing SettingSection, AppButton, InlineNote, SettingStatusTag and Reveal components. It reads the public alias `GET /v0/webui/chat/sessions/storage/attachments` through the existing authenticated WebUI transport. Scans are explicit, not a polling loop. Request targets are bound to the selected Server scope; changes abort the request and discard the report, and late responses are checked before delivery. Request failures clear stale results. The DTO validates counts, flags, scope and bounded relative-path candidates; no raw host paths, deletion operations or unsupported controls are introduced.

The panel displays logical bytes, observed file counts, global reference/path counts, separate release and upload queues, translated failure reasons, incomplete coverage and the expandable candidate preview. The design uses existing tokens; the mobile layout reflows queue metrics into two columns.

Actual Chrome acceptance used the real React panel bundled independently, the real authenticated Go public-alias handler, isolated SQLite and file data. No background scan on mount; actual byte totals, blocked reason, partial coverage and candidate list; 390px viewport without horizontal overflow; switch while a genuine HTTP response is delayed prevents stale data; real 401 displays an error without old totals. No uncaught browser exceptions. Local ESLint passed; full-repository TypeScript check remains blocked by unrelated reported errors (including UmiHistory typing); none of the three changed TS/TSX files appeared in the error output. The component bundle passed. Full application production build, remote-to-remote proxy round trip and deployment were not run. Screenshots are real browser captures of the isolated component harness, not screenshots of a production installation.

[Desktop capture](../assets/attachment-storage-desktop.png) · [Mobile capture](../assets/attachment-storage-mobile.png).

### Copy-mode isolation and released empty batches (2026-12-03)

The negotiated tmux relay checks the exact attached client, session, pane, pane_dead=0 and pane_in_mode=0 before announcing readiness and before each injection. A copy-mode pane is rejected even when it is the original provider pane. Normal input and provider-native local clipboard behavior are unchanged. A real Codex SSH/tmux probe pasted one image, entered copy-mode, observed attachment_pane_unavailable, cancelled copy-mode and confirmed the composer still had only the first image; wrong-pane rejection and second-image paste after reconnect also passed. This is a point-in-time check, not an atomic tmux mode transition guarantee.

The release collector now defers file deletion when the captured batch identity has an outstanding upload reservation (any host/state), recording upload_reservation_exists; only the upload collector decides reservation recovery. Inspection and WebUI translate this reason. After a release removes registered payloads, the collector may remove the captured parent only if it has the exact managed batch-name shape, captured payload/sidecar evidence, matching directory identity, no remaining registered path/alias in the directory, no upload reservation and no directory entries. The directory-only syscall is nonrecursive. A missing directory is idempotent success. Unknown entries and stale marker files are preserved; no global directory walk or ownership inference from filename/age alone.

Actual Mac upload and SQLite verification: mixed PNG/text/MP4 upload, FFmpeg metadata, byte-identical HTTP preview; shared reference kept the batch, last reference removed the empty directory; unrelated file, stale marker and managed-looking empty directory without payload evidence were retained. An explicit compatibility registration/release during a live upload reservation preserved both payload and directory, recorded deferred cleanup, and recovered after the reservation was released. Previous upload SIGKILL recovery and persistent release recovery probes passed, as did existing HTTP/attachment regressions, Linux/Windows CLI cross-builds and the changed WebUI component ESLint. No production file scan/deletion or native Windows/Linux runtime validation.

[中文目录回收流程图](../assets/attachment-empty-batch-flow.svg)

### Full application integration gate (2026-12-03)

Pinned source: `50ffb9827dcf14429797a45dc258f3d41204e9c8` (contains the five provider adapters and subsequent attachment lifecycle fixes through `8f4616df`). The main working copy had concurrent uncommitted changes, so the build used a detached temporary Git worktree at that exact committed revision, reusing installed dependency directories. No production binary, database, WebUI assets or running service was replaced.

- Repository-native production command `node scripts/build-go-server.js` succeeded, producing paired macOS arm64 CLI and Server, associated plugin/shim/launcher binaries, manpage and build stamp. Source archive and binary SHA-256 are recorded in task evidence.
- `cd web && npm run build` succeeded using the normal Umi/Webpack production pipeline; index.html and sw.js were present, with 219 files in the SW cache stamp. Build emitted a bundle-size warning; the production build does not establish a clean full-repository TypeScript typecheck.
- The actual built Go Server launched on a temporary loopback HTTP/gRPC port with a fresh canonicalized data/home root and synthetic keys. A first probe failed closed on a symlink-containing macOS temporary root (model_settings_watch_symlink_root); resolving the fixture path fixed the environment, without changing the product's security guard.
- The real public WebUI route denied unauthenticated inspection (401), accepted authenticated inspection (200), accepted a PNG/text upload (201), and reported two registered files. The PNG matched the fixture byte-for-byte. The Server served the production UI and entry assets. Chrome navigated to the full Settings page, observed no attachment scan before the explicit click, and displayed the two uploaded attachments from the actual Server. Canonical HTTP DELETE subsequently cleared both database references and the empty batch directory.
- A probe initially assumed the response exposed an absolute filePath; it does not. The fixture was corrected to inspect its own isolated attachment root, rather than changing the public response. The final full integration probe exited 0. No real upstream inference or production account usage.

[Full Settings page capture](../assets/attachment-storage-full-settings.png) shows actual application navigation and the attachment panel. It is a screenshot of the isolated production-build instance, not a production installation. The temporary worktree is retained pending the repository's explicit worktree-removal approval; there are no unique commits on it. Evidence under `.test-artifacts/attachment-runtime/integration-50ffb982/` includes source SHA, archive digest, native checksums and build logs. Release packaging, production installation/restart, actual model vision and non-Mac device acceptance remain distinct gates.

### macOS ARM64 distribution acceptance (2026-12-03)

The verified candidate is package version `1.0.17-rc.1`, pinned to `50ffb9827dcf14429797a45dc258f3d41204e9c8` (not the newer shared main). Built in the existing detached integration worktree with the repository's `scripts/package/build-release.js --targets host`, cached official Node 22.21.0 runtime, offline npm production dependencies and pinned source SHA. The packaging fingerprint required a fresh WebUI build in the Node 22 environment, which succeeded. The normal Go build, native Swift desktop build and package verification completed; no old desktop binaries were substituted.

| Artifact | Bytes | SHA-256 |
|---|---:|---|
| `aih-1.0.17-rc.1-darwin-arm64.tar.gz` | 143342913 | `e6c7cb356f01d641a05adb61e42b9c0b5591435d2b1c157e5ccb358c5e7d66f9` |
| `aih-1.0.17-rc.1-darwin-arm64.run` | 98228882 | `1a5a333d150dc02753dcc00a24bacf25f3c8126202ebe00b41a4fe5cfa95e008` |

Both package SHA-256 sidecars and the release manifest were independently checked against actual bytes. The official `scripts/package/smoke.js` passed for each artifact: CLI without system Node, packaged Server, and three entry assets from bundled WebUI.

Both the extracted archive launcher and the single-file launcher also ran the real product installer with explicit isolated HOME, AIH_HOME_DIR, bin directory and `--no-service`. Each began with a synthetic existing chat session. The installed receipt reported state installed and the pinned source SHA; the installed server digest matched the receipt and the pending transaction marker was gone. The installed command ran with system Node excluded. A temporary loopback Server launched from that installed command, served WebUI, preserved the preexisting session, enforced management authentication, uploaded a real PNG through HTTP, reported its registered file, preserved exact bytes, and cleaned the attachment and empty batch on canonical session deletion. Both probes exited 0. Isolated processes and data were cleaned by the probes.

Evidence and artifacts: `.test-artifacts/attachment-runtime/integration-50ffb982/release/`, sibling `package-build.log`, `archive-smoke.log`, `sfx-smoke.log`, `archive-install.log`, `sfx-install.log`. The packaging process removed its staging bundle. The previously created worktree remains pending explicit removal approval. A temporary Remote Desktop Commander disconnection recovered without restarting the build. Webpack still warns about bundle size. This is an actual candidate installation with service registration disabled, not an upgrade or restart of the production service. No release tag, GitHub release upload, native Windows/Linux package acceptance, remote physical host acceptance or actual model vision inference was performed. Newer shared-main changes are outside this candidate and must be included and revalidated before a current-main rollout.

### Actual gateway vision and refreshed distribution gate (2026-12-03)

A synthetic 640×180 PNG was generated with four independently randomized solid color blocks. The prompt requested four English color names in left-to-right order and contained no expected colors. The existing authorized local AIH Server was healthy, and its authenticated model catalog included `gemini-2.5-flash`. Exactly one ordinary OpenAI-compatible `POST /v1/chat/completions` request used that model, a text part and a base64 PNG `image_url` part. HTTP 200 returned the same model identifier and the exact expected answer `orange, blue, red, yellow`. Reported usage was 1,103 prompt tokens and 7 completion tokens. No retry, fallback model, private image or credentials were included in the recorded evidence. [Actual test fixture](../assets/attachment-vision-fixture.png). This verifies the existing Server's real model-vision route, not five independent CLI inference paths or the newly built binary.

The AGY SSH/tmux vision probe stopped before session creation because the host's OpenSSH reported `No user exists for uid 501`. Independent getpwuid and direct SSH probes reproduced the system-level user lookup failure. The local AGY probe did not reach the composer either. Neither submitted a model request. The same SSH failure prevented a fresh remote git fetch; no OS user, keychain or SSH configuration was modified.

The last locally synchronized origin/main commit `5d640eeb3afeb5ff85add3f2304cc83e7de953b6` includes newer requirements/network work. It was built in a separate detached worktree with Node 22.21.0, production dependency install and fresh WebUI production build. The previously built native desktop cache passed the official exact source fingerprint and file-manifest verification against this checkout before reuse. The complete distribution builder exited 0.

| Artifact | Bytes | SHA-256 |
|---|---:|---|
| `aih-1.0.17-rc.1-darwin-arm64.tar.gz` | 143392519 | `a783774596292d20a574125c734c0da77cd1aeac39759ac4f2e0e1ea0136a0ba` |
| `aih-1.0.17-rc.1-darwin-arm64.run` | 98261906 | `480f107628db2118181b5aa0ae5eda0f28fd8d56d54686327a7f095015c0da10` |

Both artifact digests and the manifest were checked independently. Both official smoke tests passed; both actual installer probes with `--no-service` preserved a synthetic preexisting session (seeded with the previous build), committed the correct source receipt and server hash, served packaged WebUI, uploaded an actual PNG, enforced management authentication, verified stored bytes and removed the released empty batch. Logs and artifacts are under `.test-artifacts/attachment-runtime/current-main-5d640eeb/`; sanitized vision result is under `.test-artifacts/attachment-runtime/vision-e2e/server-result.json`. Temporary worktrees remain subject to repository removal approval.

Production installation preflight using the actual distributioninstall.Busy guard returned busy: active tasks or sessions remain. Therefore no production service was stopped, no global binary was replaced, and no release was tagged or uploaded. The latest remote HEAD could not be independently refreshed. Actual non-Mac device, independent host and individual CLI vision acceptance remain open; the previously verified Mac paste and lifecycle results are unchanged.

### Live deployment verification and native Gemini vision boundary (2026-12-03)

The live macOS Server and CLI report VCS revision `5d640eeb3afeb5ff85add3f2304cc83e7de953b6`, with modified-build metadata. The running Server digest matches its current executable. The launcher is a symlink into the development checkout, not a distribution-managed installation; there is no distribution installation receipt. The idle guard now reports not busy. Replacing this setup with the release installer would change the deployment layout and potentially replace concurrent development changes, so no binary replacement or restart was performed.

The actual live Server returned 401 without management authentication and 200 with authentication on `/v0/webui/chat/sessions/storage/attachments`; reference coverage and the bounded inventory were complete, both release/upload queues had zero pending or blocked tickets, and `/ui/` returned HTTP 200. Only aggregate read-only evidence was recorded; no production attachment was uploaded or deleted for this check.

The refreshed candidate launched Gemini CLI via its AIH Server default gateway in a private local PTY, using `--model gemini-2.5-flash`. The real composer became ready, recognized a new synthetic PNG supplied via native bracketed path paste, and received one explicit submission. No matching standalone color answer was observed within the probe window, and inspection limited to the exact fixture workspace did not recover a verifiable native response. This is not an inference pass and does not establish whether the request reached the upstream model. No automatic retry was made. The previous successful direct Server vision request remains independently verified.

The remote command environment still cannot resolve uid 501 via getpwuid, and direct OpenSSH fails before connecting. No macOS user/SSH authentication configuration was altered. Git synchronization and actual CLI SSH vision remain blocked in that environment. The second Mac remains offline; no native Windows/Linux/WSL acceptance was performed. Evidence: `.test-artifacts/attachment-runtime/vision-e2e/gemini-local/result.json` and `live-inspection-summary.json`.

### Native Gemini headless vision acceptance (2026-12-03)

The previously verified candidate at `5d640eeb3afeb5ff85add3f2304cc83e7de953b6` launched the real Gemini CLI through AIH's default Server gateway, using `--model gemini-2.5-flash --approval-mode plan --output-format json --prompt`. The existing isolated, trusted fixture workspace was empty before the probe; a new random four-color PNG was created there, referenced by Gemini's native `@file` syntax, and removed after the invocation. No private image or expected answer was supplied in the prompt. The invocation exited 0 with a structured response and statistics, and the answer exactly matched `yellow, green, orange, red`. [Actual fixture](../assets/attachment-gemini-vision-fixture.png).

There was one CLI invocation (not a guarantee of one upstream request). Reported CLI statistics for the requested model: input/prompt 111,697, candidates 721, total 113,134, cached 0, thoughts 716, tool 0. The large context is an observed CLI statistic, not verified billing or proof of its cause; the earlier direct Server request reported 1,103 prompt tokens. Further repeated paid model calls were deliberately avoided. Evidence: `.test-artifacts/attachment-runtime/vision-e2e/gemini-local/headless-result.json`. This establishes actual native Gemini headless image inference through AIH Server; interactive clipboard submission and other CLI providers' inference remain distinct gates.

Both previous documentation commits `e68aee9b` and `e4ac8fed` are ancestors of the locally synchronized origin/main; the tracking reflog shows a successful push and HEAD/origin/main were aligned before this update. The current Desktop Commander execution environment still fails getpwuid(501), dscl reports eServerError and direct OpenSSH cannot start. The existing GitHub CLI HTTPS authentication check did not succeed, so no credentials or global Git/SSH settings were changed. No production installation, restart, user-database mutation or non-Mac device test was performed.

### Gemini context-cost diagnostics (2026-12-03)

The previous headless probe's reported input 111,697 / total 113,134 matched the actual read-only usage ledger exactly. The bounded same-model window (fixture completion minus 45 seconds through plus 5 seconds) contained 12 rows: input 111,697, output including reasoning 1,437, cached input 0, reasoning 716, total 113,134. The individual input counts were 8,556, 8,621, 8,686, 8,824, 8,976, 9,016, 9,063, 9,274, 9,460, 9,584, 10,765 and 10,872. Exact reconciliation strongly attributes the aggregate to this invocation, although the window query is not a request-ID trace and does not establish the cause of each individual round or an invoice.

A real native Gemini CLI (0.71.1), launched with the previously verified AIH candidate, was pointed explicitly at a temporary authenticated loopback diagnostic endpoint with a synthetic client key. The endpoint returned synthetic responses and usage; it did not forward any model requests. In a fresh invocation of each case, the initial text and @file image requests were 43,805 and 43,982 bytes, respectively. The image case contained 29,116 bytes of serialized system instruction, 13,691 bytes of serialized tool declarations (10 declarations), 1,009 bytes of contents and 166 other protocol bytes. There was one user content, no assistant history, and no image bytes in the first request. These are wire byte measurements, not tokenizer-derived counts. The host settings had zero custom MCP servers; this does not establish which native features account for all system instructions.

A second local-only image probe simulated the model calling the actually advertised read_file tool on the task-owned PNG. The actual CLI read the image and sent a countTokens request (3,473 bytes, including the 2,425-byte PNG), followed by another streamGenerateContent (47,746 bytes, including that PNG, two user contents, one model content and repeated system/tool declarations). Both CLI diagnostic cases returned the mock result with exit 0. This demonstrates the native @file tool round trip and context repetition; it does not prove that all twelve historical calls were image reads. The native interactive paste probe recognized the image and submitted once to the same local-only endpoint, but captured only one 1,401-byte generateContent request without inline image bytes, and no verified terminal mock answer. The fixed diagnostic response may not satisfy the CLI's preliminary model request; an interactive optimization cannot be claimed from this result.

No additional paid model request, production configuration change, authentication change, tool disabling or automatic prompt truncation was performed. For simple visual questions prefer a direct supported multimodal model request; preserve native agent behavior for development workflows. Do not conflate CLI invocation count, upstream usage rows, wire bytes and invoice charges. Evidence (aggregate metadata only): `.test-artifacts/attachment-runtime/context-diagnostics/{wire-summary,tool-roundtrip-summary,interactive-summary,ledger-summary}.json`. [Chinese explanation diagram](../assets/attachment-context-cost.svg).

The prior documentation commit `a18c4002` is now included in locally synchronized origin/main (`29ed2c79`, reflog update by push). The remote execution environment still fails getpwuid(501)/OpenSSH; no new remote refresh or system repair is claimed.

### Agent run attribution (2026-12-03)

Gemini gateway process launches now generate a cryptographically random 128-bit run identifier (`ar_` + 32 lowercase hexadecimal digits), report it to stderr without contaminating JSON stdout, and add `X-AIH-Agent-Run-Id` to Gemini's existing custom headers. Existing API-key authentication, pinned-account headers, provider configuration, prompts and tool declarations remain unchanged. This is one label per CLI launch, not a native session ID or per-user-turn task ID.

The HTTP inference boundary accepts exactly one well-formed run header after client authentication and scopes it with SHA-256 of the authenticated client KeyID and a domain separator. The caller-supplied identifier is advisory analytics metadata, not a security credential or evidence of unique process ownership. The application context carries it independently of session affinity. Canonical HTTP and relaycore ingress are wired; no routing decision reads the run identifier. Other providers do not yet automatically emit it, and WebSocket-specific paths are not covered.

A new schema-managed `usage_agent_runs(usage_id PRIMARY KEY, run_id, client_scope)` relation with a run index links to the existing `usage_ledger` fact via a cascading foreign key. Association, fact and existing read projection commit atomically. No duplicated token facts or guessed historical association. The capability-based schema upgrade adds only the relation and index; existing untagged facts remain readable. If association or projection insertion fails, the entire new fact transaction rolls back.

Management API:

```http
GET /v1/management/usage/agent-runs?run_id=ar_0123456789abcdef0123456789abcdef
Authorization: Bearer <management-key>
```

Exact run-ID lookup, grouped by opaque authenticated-client scope, returns recorded_calls, input/output/cache-read/cache-write/reasoning/total tokens, first/last timestamps and distinct upstream account count. Input already includes cache subsets; output already includes reasoning. Do not add those subsets again. Unknown IDs return an empty array; malformed/duplicate IDs and non-GET methods are rejected, and responses are no-store. Query timeout is five seconds and at most 100 client scopes can be returned. It reports durable successful usage facts only, not all HTTP requests, retries, failed requests, countTokens calls, tool execution count, or an invoice. No frontend panel or per-turn boundary is added in this phase.

Actual Mac acceptance used the newly compiled AIH CLI, real native Gemini CLI, actual Gemini HTTP handler and client-auth middleware, an isolated SQLite store and real atomic management usage projection. The executor emitted deterministic synthetic model events and usage, never called a remote model. In the image probe a real read_file tool round trip produced two recorded calls across two fixture upstream accounts, input 2,300, output 40 (reasoning 10), cache read 200, total 2,340. A second CLI launch generated a different ID. Reusing the first ID with another authenticated client produced a separate scope; invalid tags did not reject inference. Management auth/method/query validation, empty lookup, no-store, original session key, 5 ledger facts vs 4 associations, identical ledger/projection totals and foreign-key integrity passed. The isolated schema probe removed only its own new relation to simulate the previous relevant schema, reopened it, verified preservation of old facts, and injected a failing projection and association insert; both rolled back the new fact and association. Existing account schema/usage, Gemini gateway, account outcome and complete core usageledger/usagestatsapi/relaycore package regressions passed.

Evidence: `.test-artifacts/attachment-runtime/agent-run/{result.json,probe.py,schema-probe.go}`. No new paid inference, production database migration, service restart, or installation. The actual production composition and relay path compile and existing regressions pass; the new correlation-specific joint probe uses a synthetic executor at the real canonical HTTP boundary, not an external upstream or full production Server instance. [中文归因图](../assets/attachment-agent-run.svg)

### Agent Run WebUI query (2026-12-04)

The desktop ModelUsage page and its mobile counterpart mount the same AgentRunUsage component outside the date/model-filtered dashboard results. The user explicitly enters a complete run ID; no query or historical scan is triggered automatically. The UI displays exact integer counts, inclusive input/output totals, cache read/write and reasoning subsets, cache hit rate (cache read / inclusive input), account count and first/last ledger times. Distinct client scopes are displayed separately, not merged; an empty result is not described as zero cost. No estimated bill, task status, or tool count is fabricated. This is still process-launch attribution, not per-user-turn attribution.

The existing management handler is also mounted at `/v0/webui/management/usage/agent-runs` so the browser uses the established same-origin remote Server proxy and management authentication; the original `/v1/management/usage/agent-runs` is unchanged. The browser adapter validates the requested run ID, scope, integer counts, subset consistency, timestamp ordering, unique client scopes, and response size bound. Requests bind to the active credential-free transport scope and use AbortController; profile change, navigation/focus changes, input change and unmount invalidate stale results. No credential in query URLs, no new persisted browser data.

A detached worktree based on `552a1778` with only the six scoped code files overlaid was built with the locked Node 22.21.0 production WebUI pipeline; Server and WebUI builds exited 0 (existing bundle-size warning remains). An isolated real production-flags Server and SQLite fixture with three projected ledger facts returned two distinct client-scope rows with totals 510 and 2,340. HTTP checks passed: management authentication required, inference client key rejected, browser alias returns HTTP 200, exact equality with the original management API, non-GET rejected, invalid ID rejected, production WebUI served. No model call or production database change. Full TypeScript check exited 2 with 61 lines of diagnostics in other files (including existing Umi exports); no diagnostic matched the new component, API adapter, or either modified page. This does not establish a clean repository-wide type check.

Browser verification was attempted via an isolated Chrome profile and CDP; Chrome exited by SIGABRT (-6), before creating the profile or exposing a debugging port. The independent minimal launch reproduced it; no browser screenshots or successful rendered-page checks are claimed. Desktop/mobile layout and stale-response interaction remain browser acceptance gates. No sandbox flags, OS account configuration, or installed service were modified. Remote Server proxy path is reused but a second actual remote Server was not exercised. Evidence: `.test-artifacts/attachment-runtime/agent-run-ui/{web-build.log,browser-verification.log,tsc.log,server-probe.py,browser.cjs}`. The detached worktree is preserved pending repository cleanup approval.

### Gateway provider coverage extension (2026-12-04)

All three gateway launches now share the random 128-bit Agent Run ID generator. Codex adds a managed `model_providers.aih_server.http_headers.X-AIH-Agent-Run-Id` override using the existing subcommand-aware resolver, and prints its ID to stderr as HTTP usage. No persisted Codex settings, authentication commands, account pins, session affinity or WebSocket preferences are changed. Existing managed-config argument validation remains in force. Claude creates one ID for its local gateway proxy; each Canonical inference request receives that ID after the proxy strips any caller-supplied run header. Non-message forwarding strips the label. The Native OAuth selection continues to send only its existing opaque relay token, with the original client key absent. Its lease does not carry a trusted original client identity for this accounting contract, so it is explicitly excluded. Claude's stderr marker says Canonical usage only. A process ID labels a launch, not every user turn.

Mac build and all existing providercli package regressions passed. A real native Claude CLI completed two independent synthetic streaming Messages requests through the actual AIH launcher/proxy with distinct run IDs matching the captured headers. A joint fixture then used actual Anthropic Messages and OpenAI Responses HTTP handlers, authentication middleware, SQLite usage facts and existing atomic projections. Two native Claude launches each recorded one fact with synthetic total 1,120 tokens. A separate authenticated HTTP Responses request carried a known run ID, recorded one fact, and retained its original routing session. Three facts, three associations, matching projection totals. This uses a deterministic synthetic executor, not live upstream inference. An initial fixture omitted canonical item/block lifecycle events, causing retries; the corrected fixture exited zero and its task-owned orphan was terminated. A separate real Claude launch against a synthetic Native OAuth selection returned successfully with the opaque relay token and neither client key nor Run ID in the outgoing inference request.

Codex native HTTP transport remains unverified: the isolated HOME could not resolve the legacy host wrapper receipt; a supported temporary AIH_CODEX_BINARY override to the existing official binary reached thread/start but failed to synchronize managed preferences before sending any requests. The original pre-change AIH binary reproduced the identical error using that same native executable. No repair of the global installation, bypass of managed policy, auth changes, or paid calls were performed. The Responses HTTP ingress and build are verified; this is not native Codex end-to-end acceptance. AGY and OpenCode native direct traffic is outside the gateway ledger; no inferred tags. Native OAuth client identity propagation and WebSocket accounting remain open, along with task-level boundaries and actual remote-platform/browser acceptance. Evidence: `.test-artifacts/attachment-runtime/agent-run-providers/{result.json,baseline-result.json,canonical-result.json,native-oauth-exclusion.json}`.

### Specified accounts and native Responses gateway attribution (2026-12-04)

At the user's direction, Claude account 25 is API-key authenticated and exposes `deepseek-v4.1-flash-1017`; Codex account 44 is OAuth authenticated and exposes `gpt-6.1-terra`. Both are enabled. No Claude OAuth account is available or required for the requested acceptance. Numeric account selectors without `relay` resolve to NativeDirect, not GatewayRelay. Neither account's direct request should be assigned invented gateway-ledger usage.

The native Responses HTTP passthrough handler and Responses WebSocket handler now attach validated Agent Run metadata after authentication, independent of existing remote-session statistics and routing. The WebSocket managed session preserves the authenticated context across hijack, multiple turns and reconnects. No changes to model selection, credential projections, account affinity, or effort alignment. Existing providercli and native Responses HTTP/WS package regressions passed.

An actual loopback WebSocket integration probe exercised the real inbound handler, authentication middleware, upstream Dialer, completed-frame observer, and isolated SQLite ledger with an injected deterministic selection and accounting recorder. Two sequential generate turns on one connection carried model gpt-6.1-terra and effort max to the synthetic upstream. The upstream returned 100 input and 20 output tokens per turn, with cache read 10 and reasoning 5. The run query returned two calls and 240 total; authenticated management HTTP matched. An invalid client key received 401 at handshake, and reconnect with the same authenticated ID produced the third fact (360 total). No external inference was invoked by this fixture. This is not a full production Server composition or actual account-44 upstream verification. The native HTTP boundary is wired and existing regressions passed; no new dedicated native HTTP end-to-end probe is claimed.

Actual specified-account probes used the new candidate CLI and the normal NativeDirect launch commands in temporary workspaces, with headless output only for verification. Claude `25 --model deepseek-v4.1-flash-1017` exited 0. The original stdout parser did not recognize its output envelope, but the exact task-owned native session record independently confirmed the requested model and exact assistant answer AIH_ACCEPTANCE_OK, input 13,743, output 78, cache read/write 0. This was one real CLI invocation and a text inference test, not a vision test. Codex `44 exec --model gpt-6.1-terra -c model_reasoning_effort="max"` exited 1 at the existing managed-preferences synchronization error, before any model or WebSocket request could be verified. No policy bypass, change of account/model, forced alternate relay route, or global preferences modification was made. The production database did not yet contain usage_agent_runs; no production migration or restart was performed. No matching direct-call gateway facts were observed in the short read-only ledger window. Evidence: `.test-artifacts/attachment-runtime/agent-run-ws/{specified-account-result.json,actual.py,probe.go,probe.log}`; the Claude answer/usage was corroborated by the exact temporary-workspace native session record.

### Correction: Codex interactive acceptance harness (2026-12-04)

The user's normal Codex session is functional. A screenshot-provided session was independently corroborated with its exact native rollout metadata and read-only, thread-scoped native log queries: two task-complete events, first model gpt-6.2-sol and then gpt-6.1-terra, both xhigh. Two native Responses WebSocket handshake records reported HTTP 101 during the first turn. The second turn has responses_websocket transport metadata and completed, but these observations alone do not prove its final output used that transport or prove a max-effort completed turn. No private messages, account identity, session ID, secrets or full logs were exported into documentation. This confirms normal real native use, rather than a provider/account outage.

Earlier remote headless/PTY attempts returned managed-preference or account/read workspace-requirement failures in that specific execution environment. These are not evidence that the user's account is broken. A separate harness defect was identified: Codex renders the selected model as GPT-6.1 Terra max while the readiness predicate originally matched only the hyphenated model ID. The actual UI was ready on the existing AIH tmux server. The predicate was corrected and a task-owned max-effort test opened the composer and typed a short test prompt; the harness issued Enter but did not obtain a task-owned rollout or model reply within the observation window. It is not a verified inference submission or completed max-effort request. The temporary test session was removed without touching the user's session. The native gateway WebSocket synthetic integration acceptance remains unchanged. Do not conflate the user's working direct CLI, independent automation harness, and gateway attribution coverage.

### Codex 44 actual max-effort text and vision acceptance (2026-12-04)

The previous readiness and input-injection issues were resolved at the harness level, not by changing user/account configuration. The installed `aih` launcher ran in two task-owned sessions on the existing AIH tmux server, with a unique temporary workspace per invocation. Codex's native positional prompt argument avoids the immediate paste/Enter race. Account 44, model `gpt-6.1-terra`, `model_reasoning_effort="max"` were explicitly requested; native rollout turn metadata verified the model and max effort in both cases. Each invocation produced one task_started, one task_complete and an exact fixture answer. No user's active session was modified. The task-owned sessions and temporary workspaces were cleaned.

| Actual native direct probe | Input | Cached input (subset) | Output | Reasoning (subset) | Total |
|---|---:|---:|---:|---:|---:|
| Text marker | 19,174 | 0 | 30 | 13 | 19,204 |
| Random four-color PNG | 19,397 | 19,328 | 55 | 42 | 19,452 |

The second probe used the native `--image` argument, a random synthetic 640x180 PNG, and a prompt containing no expected colors. Native response-item metadata recorded one image part; the answer exactly matched yellow, blue, orange, green. [Actual fixture](../assets/attachment-codex44-vision.png). This verifies actual native vision with the specified account/model/effort, distinct from a live inference after SSH clipboard paste. Two real invocations, not a guarantee of two underlying network attempts. No automatic retry.

Read-only log lookup scoped to the exact text-probe thread found two responses_websocket transport markers, but no fresh endpoint HTTP 101 record for that thread; the vision thread also had no HTTP 101 marker in the immediate lookup. This corroborates the selected transport metadata, not a verified fresh max-effort WebSocket handshake or an end-to-end production gateway usage fact. The user's earlier exact-session evidence of two HTTP 101 handshakes and xhigh completion, and the separate local gateway WebSocket multi-turn/reconnect accounting probe, remain valid. All these numeric-account invocations use NativeDirect: the observed native Token totals must not be inserted into the gateway ledger as successful upstream usage facts. No production database migration, service replacement or credential modification. Evidence: `.test-artifacts/attachment-runtime/agent-run-ws/{positional-result.json,positional-transport-summary.json,codex44-vision-result.json,codex44-vision-fixture.png}`.

### Native session observation query and full UI acceptance (2026-12-04)

Native Codex and Claude JSONL usage is already collected by the existing scanner into model_usage_records. A new indexed, read-only source-specific query groups existing session_jsonl observations by exact provider and UUID; it excludes all server projections and done snapshots. It preserves reported totals, reconstructs inclusive input/output from disjoint scanner columns, reports cache/reasoning subsets, timestamps and known/unattributed account counts, and bounds model groups to 100. This is not a new ledger, cross-source billing aggregate, or per-launch attribution. Existing canonical dashboard reconciliation remains unchanged. Raw native observations can mirror Gateway facts and must not be added to Run totals. No inferred account ownership or live scanning on query.

The existing management UsageStore is injected into the new handler, with management auth, GET-only exact parameters, no-store and a five-second timeout. Routes: /v1/management/usage/native-sessions and /v0/webui/management/usage/native-sessions. The shared desktop/mobile Agent Run component adds three source selectors; abort/clear on source, input or Server changes. Gateway contract unchanged. Native model details explicitly label observations, not calls, and preserve inconsistent reported totals with a notice.

Real scanner integration copied only three prior task-owned native transcripts into a temporary isolated HOME (not other user sessions): Codex text 19,204, vision 19,452, Claude text 13,821 tokens. Exact input/output/cache totals agreed with native metadata. Repeat scan unchanged; overlapping synthetic server and done rows excluded; usage_ledger remained empty. Real HTTP handler checks passed. No paid request, production scan or DB mutation. Existing core/usageledger, usagestatsapi and selected usage scanner regressions passed.

Detached worktree based on 0494b87f overlaid the seven scoped implementation files only. Isolated Go Server and locked Node 22.21.0 production WebUI builds exited 0; existing bundle-size warning remains. A real isolated Server with synthetic gateway and native rows verified eight integration checks including exact alias equality, management-only authorization, provider isolation, exclusion of overlap and unchanged Gateway Run results. Chrome launched through a task-owned session in the existing user-context tmux service; prior direct environment SIGABRT did not recur. The browser harness initially clicked the input clear button rather than the submit button. Corrected selector and native CDP input/mouse events verified desktop (1280x1100) and mobile (390x844) with real browser queries: separate gateway rows, source-switch clearing, exact native totals and warning, model count, no panel overflow, provider isolation. Both screenshots visually inspected: [desktop](../assets/attachment-native-session-desktop.png), [mobile](../assets/attachment-native-session-mobile.png). Browser exit 0. Evidence under .test-artifacts/attachment-runtime/native-usage/ (actual-scan.log, regressions.log, web-build.log, browser.log, server-probe.py). No production service deployment; worktree retained pending cleanup approval.

Next gate: durable native process Run-to-session/turn binding via existing authenticated provider hook lifecycle, with exact event boundaries and explicit unresolved/overlap handling. Do not assign whole resumed session totals to a new process or infer ownership from cwd/time proximity. This native session query is complete, but automatic process-level attribution is not.
