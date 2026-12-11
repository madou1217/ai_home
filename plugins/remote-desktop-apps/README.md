# Remote Desktop Apps (`remote-desktop.apps`)

AI Home `app.install` v1 plugin for low-latency hardware-accelerated remote desktop streaming:

- **Apollo** (`ClassicOldSong/Apollo`, Windows): Sunshine-compatible streaming host with built-in SudoVDA virtual display (auto-matches client resolution/refresh rate) and privacy screen support; installed in Windows Service mode so UAC and lock-screen sessions stay controllable.
- **Moonlight** (`moonlight-stream/moonlight-qt`, macOS + Windows): Native hardware-decoded client. On macOS, installs into `~/Applications/Moonlight.app` with code-signature verification and seeds non-destructive office-mode defaults. On Windows, installs portable build into `%LOCALAPPDATA%\AIHome\Apps\Moonlight`.
- **Sunshine** (`LizardByte/Sunshine`, macOS + Windows): Upstream streaming host for macOS or Windows hosts.

## Install & Enable

```sh
aih plugin install ./plugins/remote-desktop-apps --require-signed=false
aih plugin enable remote-desktop.apps --accept-permissions
```

After enabling, open **开发工具 → 插件与资源 → AIH 能力插件 → 远程桌面 → 功能**. This plugin owns the desktop connection controls and Apollo / Moonlight / Sunshine installation, opening, and closing. The host API delegates Moonlight lifecycle actions to the enabled `remote-desktop.apps` contribution.

For a named stream, the plugin closes an earlier Moonlight client and verifies the paired host application list before launching. macOS uses LaunchServices in the logged-in GUI session and writes a launcher log under `~/.ai_home/plugin-state/remote-desktop.apps/`. IPv4, IPv6, relay, and overlay connections on the same uplink provide alternatives, not additional bandwidth. Aggregation requires distinct pinned physical interfaces and independently observed public egress addresses.
