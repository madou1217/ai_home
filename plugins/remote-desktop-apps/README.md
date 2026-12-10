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

After enabling, apps appear under **Toolkit → 应用管理** and pair with **Toolkit → 远程桌面** (`networkfabric` QUIC Stream + Datagram bridge).
