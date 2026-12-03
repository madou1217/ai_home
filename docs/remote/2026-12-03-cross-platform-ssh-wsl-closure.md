# Cross-platform SSH closure: Windows, POSIX, and WSL

## WSL target addressing

A WSL distribution can be saved as an ordinary SSH connection with a logical host:

- Host: `wsl://Debian` (replace `Debian` with the exact name from `wsl.exe --list --verbose`)
- Port: `22`
- User: the Linux account inside that distribution
- Authentication: the same supported SSH auth modes as other targets (`agent`, key, key-file, or password)
- Jump / egress connection: the Windows SSH connection that owns the WSL distribution

`wsl://` is a logical target, not a DNS hostname. The SSH transport resolves it on the Windows jump host for every new dial by executing `wsl.exe -d <distribution> -e sh -lc 'hostname -I'`, selecting a usable IPv4 address first (IPv6 is the fallback), then opening a `direct-tcpip` channel to that address and the requested port. The logical `wsl://<distribution>:<port>` identity is retained for host-key pinning, so WSL NAT address changes do not change the trusted host identity. A changed SSH host key is still rejected.

This avoids a fixed WSL NAT address and avoids installing a persistent Windows `netsh portproxy` rule. The WSL target must have an SSH server listening on the requested port and the selected Windows SSH server must permit TCP forwarding. If the WSL distribution is stopped, resolving the target starts it through `wsl.exe`; callers remain responsible for the distro's SSH service being enabled and available.

## Windows shell execution

Windows remote commands are run through an encoded PowerShell wrapper. Arguments are PowerShell-quoted; simple named-parameter tokens are preserved as parameter syntax so cmdlets such as `Get-ChildItem -Path ...` and `Resolve-DnsName -Name ...` bind correctly. On POSIX hosts, a missing PowerShell executable triggers the POSIX `RunArgv` fallback. Directory discovery probes POSIX first and uses a `cmd.exe`-compatible Windows fallback rather than mixing POSIX `&&` / `||` with PowerShell syntax.

## Live acceptance on 2026-12-03

The Mac mini used its saved SSH connections and AIH's host-key trust callback. No existing connection credentials or known-host records were changed; the test harness copied the known-host ledger to a temporary database and removed it after each run.

- Windows OpenSSH: command execution, 532-entry user-directory browse, PowerShell cmdlet invocation, and IPv6 SSH (`[fd12:1:1:1:898:d14e:65f5:f]:22009`) passed.
- Linux OpenSSH: command execution, 29-entry home-directory browse, and IPv6 SSH (`[fd12:1:1:1:898:d14e:65f5:f]:22008`) passed.
- macOS: local SSH self-connection and read/write/rename/delete checks passed. No separate MacBook was present in the saved connection list or Bonjour SSH service discovery, and the paired Desktop Commander device named `Mac` was offline. MacBook-specific live acceptance therefore remains pending its host/credentials. To add one, enable **System Settings → General → Sharing → Remote Login** on the MacBook, restrict allowed users, then save its LAN/Tailnet hostname or IP, SSH user, port 22, and key/agent authentication in AIH. macOS uses the same POSIX SSH path; no Mac-specific transport fork is needed.
- WSL 2: Debian 13 (WSL 2.6.3.0, kernel 6.6.87.2) was reached from the Mac through the Windows SSH jump using both its live NAT address and `wsl://Debian`. SSH command execution, POSIX home-directory browsing (64 entries), and `Runner.Run` passed. The distro's SSH server had public-key authentication enabled and password authentication disabled. The test terminated Debian after completion.
- Reconnect: an isolated TCP fault-injection proxy dropped the first SSH transport and observed a second connection restoring the remote command on Windows, Linux, and macOS. A separate Windows PTY normal-exit check completed without an unwanted reconnect; ambiguous SSH exit packets are now checked against the underlying transport before retrying.
- Web UI: the production Umi build passed; the 10 existing web unit tests passed; targeted ESLint for `SshHostsPanel.tsx` passed. Full-project ESLint and standalone `tsc --noEmit` still report unrelated errors in untouched files, so they are not recorded as clean.

Final cross-builds passed both before and after syncing the latest `origin/main`, for Darwin/arm64, Windows/amd64, Linux/amd64, and Linux/arm64: SSH test packages (including `webuisshwriteapi`), `cmd/aih`, and `aihserver`. The post-sync macOS/arm64 SSH regression, race tests, and `go vet` passed; a dedicated host-key identity test confirms `wsl://Debian` remains stable when its NAT IP changes. The Umi production build, all 10 existing web unit tests, and targeted ESLint for `SshHostsPanel.tsx` passed. Full-project ESLint and standalone `tsc --noEmit` still report unrelated errors in untouched files, so they are not recorded as clean. Logs and cross-build artifacts are retained in the local ignored directory `.test-artifacts/ssh-cross-platform-closure-20261203/`.

## CI lint baseline and incremental gate

The PR's first GitHub Actions run reported 828 ESLint errors. Re-running the exact `pnpm run lint` command at the PR base commit `7305f7651e5c17518ef00a2d9b5ee1255ce327ff` reproduced the same 828 errors, confirming they predate this SSH change. The changed `web/src/pages/SshHostsPanel.tsx` passes ESLint independently. The web workflow now applies the same ESLint rules to changed TS/TSX files as a blocking incremental gate; the full `pnpm run lint` command remains available for repository-wide debt cleanup and is not represented as clean. A subsequent CI install exposed an unrelated floating-version race: `@umijs/max` resolved to 4.7.44 while `@umijs/bundler-webpack@4.7.44` was not yet published. The project intentionally omits lockfiles, so `web/package.json` now pins `@umijs/max` to the already validated 4.7.43 release rather than allowing an incomplete upstream release to break installs.

## Remaining external prerequisite

A MacBook-specific live connection cannot be claimed until a MacBook SSH host is available and its user/key are configured. The same POSIX SSH path is used for macOS targets; the Mac mini self-connection validates the local macOS client/server path but is not a substitute for a second physical Mac.
