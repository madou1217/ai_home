# Windows native tray acceptance

This driver links the production `LauncherTrayPopover.cs`, creates real WinForms windows, and sends real Windows input to its own verified windows. It is a release acceptance tool, not a mocked UI or an offscreen rendering test.

The driver requires an unlocked interactive Windows input desktop. It refuses to send input when the foreground HWND or mouse target does not match its own acceptance windows. A missing desktop, failed assertion, wrong architecture, or wrong requested DPI produces a nonzero exit code. The driver does not change Windows display settings.

## Build

Use the same native architecture as the execution machine:

```powershell
dotnet publish scripts/package/launcher-acceptance/windows/AihTrayAcceptance.csproj -c Release -r win-x64 --self-contained true -p:PublishSingleFile=true -p:EnableCompressionInSingleFile=true -o "$env:RUNNER_TEMP/aih-tray-driver"
```

For a native ARM64 runner, use `win-arm64`.

## Run

```powershell
$evidence = "$env:RUNNER_TEMP/aih-tray-evidence"
$p = Start-Process "$env:RUNNER_TEMP/aih-tray-driver/aih-tray-acceptance.exe" -ArgumentList @("--expected-arch=X64", "--expected-screens=1", "--output=$evidence") -Wait -PassThru
Get-Content "$evidence/acceptance.log"
if ($p.ExitCode -ne 0) { throw "Native tray acceptance failed ($($p.ExitCode))" }
if (-not (Select-String -LiteralPath "$evidence/acceptance.log" -SimpleMatch "PASS_COMPLETE_NATIVE_INTERACTIVE" -Quiet)) { throw "Native tray acceptance did not complete" }
```

For ARM64 use `--expected-arch=Arm64`. Set a workflow step timeout so an unresponsive desktop cannot occupy a runner indefinitely.

Optional arguments:

| Argument | Meaning |
| --- | --- |
| `--expected-dpi=96` | Require actual HWND DPI to be 96 (100%). Other common values: 120 / 125%, 144 / 150%, 192 / 200%. It does not simulate or set DPI. |
| `--expected-screens=2` | Require at least two displays reported by Windows, then exercise every display. |
| `--output=<directory>` | Write the log and actual screen captures here. |
| `--label=<name>` | Without an explicit output path, use `tray-acceptance-<name>` beside the executable. |

## Evidence

`acceptance.log` records OS and native process architecture, input desktop, display bounds/work areas, actual `GetDpiForWindow` and WinForms DPI, card dimensions, and each result. PNG files are captured from the real screen with `Graphics.CopyFromScreen` after verifying the card is the foreground window.

The native flow covers early and late outside clicks; an outside click on a deliberately nonactivating target (including delivery of that click); Escape; Up/Down/Tab navigation; Enter and Space callbacks exactly once; all four monitor corners; repeated toggle; and cancellation of a delayed show.

These results establish the production card's behavior on the displays and architectures logged by that run. Full helper integration, Explorer tray-icon routing, and intentional supervisor shutdown must also be accepted using the complete helper. A cross-compiled binary alone is not an execution result.
