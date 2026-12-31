# AIH terminal interaction contract

AIH-owned views share the alternate-screen lifecycle, grapheme-aware cell layout,
button-only SGR mouse input and bounded diff painting. Native provider CLIs still
own their own terminal: AIH does not intercept their keys, redraw over their UI or
invent provider-specific interactions.

## Views

| Entry | Interaction |
| --- | --- |
| `aih ls`, `aih <provider> ls` | Tab / Shift-Tab switches status; arrows scroll; Left / Right or PageUp / PageDown pages; `/` filters; mouse clicks status/Provider navigation and page chevrons; wheel scrolls. Click a selected Provider again to clear that scope. |
| `aih app` | Tab toggles list/details; arrows select; Left / Right pages; Home / End jump; click a row to select, wheel to move. Space marks. No click terminates an application. `x` requires a second matching key against the same instance IDs; `X` then `y` is limited to the originally confirmed running IDs, with a confirmation deadline. Paste cancels confirmations. |
| `aih ss`, `aih sessions` | Tab / Shift-Tab cycles projects; in filter input Tab still completes text. Click a row/project to select, wheel to move, Enter explicitly attaches. Help/detail overlays scroll with arrows and page keys. Exiting the radar does not close sessions. |
| Command overview, help, shared HUD reports, usage reports | Reports taller than the terminal open a read-only viewport. Tab / Shift-Tab jumps sections; arrows/wheel scroll; Left / Right pages; Home / End jumps. `q` closes the viewport and writes the result snapshot into normal scrollback. Short reports remain non-blocking. |
| `aih doctor` and other finite actions | Start, real stages, elapsed waiting and completion feedback remain visible. No made-up percentages. The report viewport starts only after work is finished. |
| Native launches, protocol streams, JSON, pipes | Native terminal ownership and machine-output contracts are preserved. No pager or mouse modes are injected into JSON or pipes. |

Account quota views share the `↻ <window> <time> · <remaining>` reset format.
Only persisted, positive reset timestamps produce a row; missing data has no
placeholder or blank row. Windows use their actual duration (`5h`, `week`, etc.),
never internal `primary`/`secondary` bucket names. Times are local, without a
zone suffix: `15:04` today, `01-02 15:04` on other dates. Countdown units are
compact (`2h15m`, `3d4h`). An elapsed reset is marked as awaiting synchronization,
not proof that fresh quota arrived. Narrow views wrap instead of dropping data.

## Local and remote account lists

`aih ls` retains the local, read-only SQL fast path. Use
`aih server ls` is an interactive browser on capable terminals. It includes the
local account pool and saved Servers. Use Up/Down, Tab/Shift-Tab, paging keys or
mouse-wheel to choose; Enter or a click opens the same account view used by
`aih ls`. In that view, q/Esc returns to the selector (Esc first clears a filter
or closes help), and the `‹ Server` breadcrumb is clickable. q/Esc in the
selector exits. `/` filters names, IDs and endpoints; `r` reloads saved profiles.
Selection is navigation only: it never activates a profile. The default marker
is not a live connectivity check. Failed reads return to the selector with an
inline retry action; slow reads show a cancellable loading indicator.

`aih ls --server` opens that same selector. Provider and account filters carry
through, so `aih codex ls --server` and `aih ls --scope 'code*' --server` do not
require a separate remote workflow. A value is required in non-interactive or
JSON mode; `aih server ls --json` remains a non-interactive profile inventory.

`aih ls --server "Windows - MeaDeo"` (or its stable profile ID / unique name
substring) to render the same account-pool view from that saved Server.
`aih codex ls --server windows`, `aih ls codex 4 --server windows`, `--scope`,
`--json`, filters, status tabs, mouse navigation and pagination work together.
`--server active` explicitly reads the active profile; omitting `--server` still
means local. This flag never changes the active profile or default account.

The remote source reads the existing public account-page projection and cached
runtime states with bounded concurrency. It does not export credentials, read
local account/usage/activity files, refresh upstream quota or mutate the remote
Server. Remote refresh runs every 10 seconds; `r` rereads the persisted data.
The source name remains visible in the view and is included as `source` in remote
JSON; local JSON retains its existing keys. Runtime read failures are unknown,
not healthy. A direct command's initial connection failure exits with an error, never local data;
the browser keeps the failure inline for retry or another selection.
A failed later refresh retains the last snapshot with a visible failure marker.
Remote numeric-account completion fails closed instead of suggesting local IDs.
The current public API has no live request-activity stream: remote lists hide
that status tab/counter instead of displaying a misleading local or zero value.

## Compatibility and escape hatches

- `AIH_TUI=0`: use ordinary snapshots rather than full-screen views.
- `AIH_PAGER=0`: do not open the long-report viewport.
- `AIH_MOUSE=0`: retain keyboard interaction without taking over mouse input.
- `AIH_MOTION=0` or `AIH_REDUCED_MOTION=1`: stop decorative frame advancement.
- `NO_COLOR`: remove color; account/session/application views retain keyboard input.
- `TERM=dumb`, legacy VT100/VT220 and unrecognized capabilities use stable
  snapshots instead of unsupported screen/mouse operations. ASCII/font fallback
  remains owned by the existing terminal-text layer.
- Truecolor, 256-color and basic palettes progressively degrade. Browser SVG
  blur/glow and fractional typography are not promised on character terminals.
- Screen exit stops and joins input before restoring modes. On Windows the
  console reader and background probe consume actual console input records
  after a bounded wait. Resize/focus records do not cause a blocking key read,
  and stop joins the single reader before handing input to a child.

The terminal renderer reserves the final physical column to prevent delayed
wrapping/bottom-right scrolling. Resize invalidates the full frame cache; steady
frames write only changed lines. Normal exit restores the original screen,
cursor, paste mode and mouse mode. SIGKILL, terminal emulator bugs and physical
font support are outside a process's restoration guarantees.

## Command inventory and evidence boundary

`aih --help` lists the 48 root entries and 16 Providers. `aih man` expands the
command tree into 672 reference entries (including Provider actions and launch
syntax, not 672 different executables). `man aih` renders the same command tree
as a standard roff manual page installed next to the launcher (`<prefix>/share/man/man1/aih.1`).
The overview counts come directly from that same command tree.

The public `site/assets/cli-showcase.svg` is now a cell rendering of actual
`aih --help` output captured in a 120x34 PTY, not an invented browser mockup.

Real-run evidence for the December 31, 2026 remediation is under
`.test-artifacts/terminal-ux-20261231/`. That ignored directory includes a complete
command-path/status inventory, raw ANSI captures, viewport/resize interactions,
Windows ConPTY observations, source and artifact hashes, and the final report.
Source coverage is not the same as executing every business action. Destructive
commands, real account/model launches and production deployment require their
own business acceptance and are not inferred from rendering checks.
