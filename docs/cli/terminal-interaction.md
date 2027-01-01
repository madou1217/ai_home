# AIH terminal interaction contract

AIH-owned views share the alternate-screen lifecycle, grapheme-aware cell layout,
button-only SGR mouse input and bounded diff painting. Native provider CLIs still
own their own terminal: AIH does not intercept their keys, redraw over their UI or
invent provider-specific interactions.

## Views

| Entry | Interaction |
| --- | --- |
| Bare `aih` | Searchable command navigator from the existing registry: type to search, arrows/mouse select, Enter expands a group or opens a reviewed view, Right shows full usage, Tab cycles all/common/Provider. Child views return to the prior search and selection. Management/native-launch routes are documentation-only; examples and query text are never executed. |
| `aih ls`, `aih <provider> ls` | Tab / Shift-Tab switches status; arrows scroll; Left / Right or PageUp / PageDown pages; `/` filters; mouse clicks status/Provider navigation and page chevrons; wheel scrolls. Click a selected Provider again to clear that scope. |
| `aih app` | Tab toggles list/details; arrows select; Left / Right pages; Home / End jump; click a row to select, wheel to move. Space marks. No click terminates an application. `x` requires a second matching key against the same instance IDs; `X` then `y` is limited to the originally confirmed running IDs, with a confirmation deadline. Paste cancels confirmations. |
| `aih ss`, `aih sessions` | Tab / Shift-Tab cycles projects; in filter input Tab still completes text. Click a row/project to select, wheel to move, Enter explicitly attaches. Help/detail overlays scroll with arrows and page keys. Exiting the radar does not close sessions. |
| Command overview, help, shared HUD reports, usage reports | Long reports share searchable navigation: `/` edits a literal query, Enter locates it, `n` / `N` cycles matches, Tab / Shift-Tab cycles sections. Header and location stay visible; arrows/wheel scroll, Left / Right pages, Home / End jumps. Bottom actions and the position rail have exact mouse targets. `q` closes the viewport and writes the full snapshot at the current physical width. Short reports remain non-blocking unless `AIH_PAGER=1`. |
| Root / Provider / Harness `models` views | Selectable read-only workbench: arrows/wheel choose, Enter opens full scrollable details, `/` searches literal IDs and actual facts, Tab cycles only published-capability filters, y/Ctrl+Y explicitly copies the selected full ID. Wide screens show list/details together; narrow screens wrap IDs and open full-width details. q/Esc closes overlays first; a Server breadcrumb returns to selection. JSON/plain output and complete exit snapshots retain the catalog contract. |
| `aih doctor` | Live read-only workbench: real per-check progress and pass/warn/fail counts, Tab / Shift-Tab status filters, arrows/mouse selection, Enter details, `/` filtering, scrollable recommendations and diagnostics. `f` follows the current check; `r` reruns only after completion. q cancels unfinished work with exit 130; completed exits keep the full report in scrollback. |
| Other finite actions | Start, real stages, elapsed waiting and completion feedback remain visible. No made-up percentages. Their report viewport starts after work is finished. |
| Native launches, protocol streams, JSON, pipes | Native terminal ownership and machine-output contracts are preserved. No pager or mouse modes are injected into JSON or pipes. |

Account quota views share the `↻ <window> <time> · <remaining>` reset format.
Only persisted, positive reset timestamps produce a row; missing data has no
placeholder or blank row. Windows use their actual duration (`5h`, `week`, etc.),
never internal `primary`/`secondary` bucket names. Times are local, without a
zone suffix: `15:04` today, `01-02 15:04` on other dates. Countdown units are
compact (`2h15m`, `3d4h`). An elapsed reset is marked as awaiting synchronization,
not proof that fresh quota arrived. Narrow views wrap instead of dropping data.

## Command navigator

A capable interactive terminal opens navigation when `aih` has no arguments.
Explicit `aih --help` and `aih help` still open the report overview. Pipes,
`TERM=dumb`, `AIH_TUI=0` and `AIH_PAGER=0` retain non-blocking overview output.
Discovery does not read the account database or bootstrap a management key.

The browser derives fixed literal command paths and documentation from the
existing completion registry, not a second command inventory. Type keywords to
match paths, aliases, descriptions and flags; exact paths rank first. Enter
expands children; Right opens complete usage. Tab/Shift-Tab selects all, common
or Provider groups. Page keys, Home/End, a clickable breadcrumb, row selection,
double click, scrollable details/help and bounded list motion share the terminal
input and width rules. Escape backs out one layer; Ctrl+C exits with 130.
Ctrl+Y explicitly copies only the selected fixed entry, never an example or
query; clipboard failure/timeout is inline. Ctrl+O opens an explicitly reviewed
default view even when the entry also has children.

Visibility and execution are separate: only reviewed read-only/interactive view
arguments can launch from navigation. Adding a registry entry cannot silently
make it executable. Destructive/configuration/export/install/native-launch
routes show documentation; no free-form search text is executed or shell-split.
Children run the actual installed executable with real terminal descriptors.
The parent input pump is fully stopped first, so there are no nested readers.
A child-local `AIH_PAGER=1` keeps short reports open for inspection. Normal and
signal exits restore termios, cursor, mouse/paste state and original navigation.
Normal child exits must not restore the alternate-screen cursor twice; only
signal-killed children need the parent's emergency alternate-screen restoration.

## Local and remote account lists

`aih ls` retains the local, read-only SQL fast path.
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
- `AIH_PAGER=0`: do not open the report viewport. `AIH_PAGER=1` also opens short human reports.
- `AIH_MOUSE=0`: retain keyboard interaction without taking over mouse input.
- `AIH_MOTION=0` or `AIH_REDUCED_MOTION=1`: stop decorative frame advancement.
- `NO_COLOR`: remove color without disabling keyboard/mouse navigation in account, session, application, help and shared HUD views. Use `AIH_TUI=0` or `AIH_PAGER=0` for non-interactive snapshots.
- `TERM=dumb`, legacy VT100/VT220 and unrecognized capabilities use stable
  snapshots instead of unsupported screen/mouse operations. ASCII/font fallback
  remains owned by the existing terminal-text layer.
- Truecolor, 256-color and basic palettes progressively degrade. Browser SVG
  blur/glow and fractional typography are not promised on character terminals.
- Screen exit stops and joins input before restoring modes. On Windows the
  console reader and background probe consume actual console input records
  after a bounded wait. Resize/focus records do not cause a blocking key read,
  and stop joins the single reader before handing input to a child.

## Live diagnosis

`aih doctor` uses the existing diagnostic `OnProgress` observer. A pending check
is never presented as passed, a canceled run is never reported as healthy, and
no automatic repair is executed. Progress is measured completed-item count, not
a fabricated health score or percent estimate. Large-database checks remain
visibly active while users can inspect earlier results.

Wide terminals show check selection beside full detail. Narrow terminals retain
the list and use Enter/click to open a wrapped detail view; Escape returns.
Page keys and the wheel scroll recommendations and published structured detail.
Filters match localized labels, original check names, IDs and result text.
Completed views stop idle redraws. The ordinary warning/strict exit contract is
preserved. Ctrl+C cancels with 130; process signals retain conventional codes.
`--json`, pipes, `AIH_TUI=0` and `AIH_PAGER=0` do not open the live workbench.

## Report layout and motion

Shared report headers are sticky. A search result and a section selected near
the last page retain a visible focus marker even when their final viewport
shares rows with the preceding section. Empty searches are explicit; paste is
accepted only as query text and cannot trigger shortcuts. Query size is bounded.
Search is case-insensitive literal text, not a regular-expression interpreter.
Soft-wrapped model IDs retain matching and highlight fragments when the window
narrows; blank lines and card boundaries stop cross-row matching.

Command overview rows retain full descriptions and aliases. Deferred HUD blocks
rebuild command columns, metric tiles, chips, key/value grids and footers at the
current width instead of cropping a previously formatted wide grid. Key/value
text wraps without dropping SGR colors; prose uses Unicode line-break boundaries.
Narrowing a window must not remove entries from its former right-hand column.

Navigation motion is a bounded 130ms ease-out, not a continuous idle animation.
Rapid navigation retargets the current transition; large jumps animate only a
short final distance. Reduced-motion settings snap to the destination. Resting
reports produce no redraw bytes. Each process resolves the terminal background
once; a composed help/HUD plus viewport does not repeat the OSC 11 probe.
NO_COLOR views do not need a background probe.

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

## Consistent Server selection for model catalogs

Use the same shortcut as account lists; the long `remote target` commands remain
available, but are not necessary to inspect a cached model catalog:

```sh
aih codex models --server windows
aih provider models agy --server "Windows - MeaDeo"
aih harness pi models --provider codex --account 4 --server windows
aih pi models --server windows
aih codex models --server
```

Exact saved names, IDs, endpoints, unique name substrings and `active` share the
account-list resolver. Ambiguous names fail explicitly; requested Server failure
never falls back to local data. No profile activation, default/account mutation,
upstream quota/model refresh or native CLI launch occurs.

A bare `--server` opens the existing Server selector with Provider/Harness/account
scope preserved. Enter/click opens models; q/Esc or the clickable `‹ Server`
breadcrumb returns (Esc first closes help/search). Ctrl+C exits with 130. Loading
is cancellable and animated, with one shared input/screen owner throughout.
Model IDs and actual optional capabilities keep the existing literal search,
match anchoring, mouse rail, bounded scroll motion and resize-safe reflow.
Short direct reports still finish automatically unless `AIH_PAGER=1`; a report
opened from the selector stays inspectable. JSON/pipes require a Server value;
`NO_COLOR` keeps interaction, while `AIH_TUI=0`, `AIH_PAGER=0` or `TERM=dumb` use
ordinary output. Completion supplies saved profiles, not local account numbers
masquerading as a remote Server's accounts.

## Model workbench and direct catalog entry

`aih models` opens the current management connection's cached catalog. The
parallel forms below have the same scope and source semantics; existing Provider
and Harness forms remain valid:

```sh
aih models codex
aih models codex 4 --server windows
aih models --provider codex --account 4 --server "Windows - MeaDeo"
aih models --server
```

No Provider means the actual cached pool, not a guessed default Provider.
Numeric accounts still require Provider; an accountRef can resolve at the target.
Provider/account arguments cannot be silently repeated. Root `models` is a
reviewed read-only entry in the searchable command navigator, not a native launch.

The workbench selects models without changing any default. Enter inspects data;
y/Ctrl+Y copies exactly the selected public ID through the local system clipboard
command, asynchronously and with a timeout. Clipboard contents are not pasted
into another terminal and no model is launched. Control-character IDs are not
copied. No selection/query becomes a shell command or a remote clipboard request.

Capability tabs are derived solely from the result: image input, image output,
and reasoning tiers appear only when at least one model has those published
facts. Search and capability filtering compose; a selection remains by ID when
possible. Paste is a literal query, not keystrokes/actions. A row click selects;
a deliberate double click opens details. The sidebar and full-width detail pane
show complete IDs, actual capabilities, ownership and account references only
when present. Arrows/page/Home/End and mouse-wheel scroll details/help; Esc/q
returns to the list without losing search or selection. Normal list navigation
uses bounded motion; reduced-motion snaps; resting views emit no redraw bytes.

The old complete catalog HUD remains the final snapshot and ordinary-output path;
JSON is unchanged. Short direct reports remain nonblocking unless `AIH_PAGER=1`.
