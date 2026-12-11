<p align="center">
  <img src="docs/assets/banner.png" alt="herdr dash: a live map of every herdr project and agent thread" width="100%">
</p>

<p align="center">
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-fce8c3"></a>
  <a href="go.mod"><img alt="Go 1.26" src="https://img.shields.io/badge/go-1.26-00ADD8?logo=go&logoColor=white"></a>
  <img alt="Single binary" src="https://img.shields.io/badge/single%20binary-no%20build%20step-98bc37">
  <img alt="Writes through herdr-projects only" src="https://img.shields.io/badge/writes-allow--listed-fbb829">
  <a href="#try-it-in-30-seconds"><img alt="Demo: make demo" src="https://img.shields.io/badge/demo-make%20demo-68a8e4"></a>
</p>

<p align="center"><b>See every agent at a glance: who's working, who's stuck, who's waiting on you. Answer them from your browser.</b></p>

<p align="center">
  <img src="docs/screenshots/hero.webp" alt="The live graph: working threads pulse green, blocked ones glow red; clicking a node opens its panel with the agent's screen and quick replies" width="100%">
</p>

herdr dash is a live, animated web dashboard for
[herdr](https://github.com/herdrdev/herdr) projects
([herdr-projects](https://github.com/eliasstravik/herdr-projects)). Projects
are hubs and their agent threads orbit them, colored by state, sized by how
recently they moved. One glance tells you what is
moving, what is done and what needs you. From the same page you can answer a
permission prompt, send a follow-up, ack a report or ping a coordinator,
always through `herdr-projects` and its safety checks.

> The screenshots and the demo use made-up projects and agents
> (`acme-labs/…`). Nothing in them is real.

## Features

### A live map of your herd

<img src="docs/screenshots/overview.png" alt="Overview graph of seven fictional projects and 37 threads">

- **Projects are hubs, threads are nodes.** Green pulse = working, amber glow =
  waiting on you, red = blocked on a prompt, blue = ready for review, cyan =
  landing (PR approved), tan = idle, gray = resolved. Bigger = more recent.
- **Live over SSE.** One shared collector polls herdr; every open tab updates
  at once. No file watchers, no database.
- **Filters** by state, time window and free-text search. Times show in
  the viewer's time zone. The map shows open threads by default; resolved
  ones (counted in the legend) show for the Resolved filter, **Any time**
  or another time window, and a search.
- **Project focus** on any number of projects at once: tick them in the
  picker (**P** opens it, type to filter; All, None, Only), or Ctrl/Cmd or
  Shift+click a project on the map. Chips show the focus, × removes one;
  nothing ticked shows everything. The graph, Needs-you strip, search
  results and the System strip's agents, queue and processes follow it
  live; unfocused projects hide, or fade with **Fade others**. The focus
  survives reloads and lives in the URL (`?focus=a,b`) for bookmarks.
- **Agent filter** (**A**): tick the harnesses actually running (claude,
  codex, opencode, …) or one model or profile under each, with a live
  count of active threads and coordinators. The agent is the one seen in
  the pane, else the recorded one; ≠ marks where they disagree. It ANDs
  with the project focus and time window across the graph, Needs-you,
  Threads tab, Master window (rows, counts, CPU, RAM), System strip,
  Memory map (others dimmed) and search. The picker's **Landscape** table
  shows, per agent and model, threads working / waiting / idle,
  coordinators, projects, CPU and RAM; click a row to show only it. Chips
  with ×, All and None; kept on reload and in the URL (`?agent=codex,opencode`).
- **Go to a project**: click a focus chip to pan and zoom the map to that
  project and pulse its nodes (click again to open its coordinator); hover
  lights it and dims the rest. Chips take Tab, ←/→, Enter and
  Delete/Backspace; on a phone tap goes and long-press removes. **Fit all**
  frames every focused project. The picker's **Go** (or **G**), a System
  strip agents row and hovering a Needs-you item do the same. Only the view
  moves; the layout is not reheated.
- **Content search** finds threads by what was said or done in them, not
  just their titles (see [Content search](#content-search)).

### Unblock agents without switching terminals

<img src="docs/screenshots/thread-blocked.png" alt="Thread panel for a blocked thread: the agent's permission prompt on screen, quick-reply buttons and a chat box">

- **The agent's screen, live**, streamed into the panel (every 3s, faster
  right after you send something).
- **Prompt cards**: when the pane is blocked on a permission prompt ("run
  this command?", "edit this file?", "fetch this URL?"), a question menu
  (single or multi-select, with "Type something"), a trust dialog or a y/n
  confirmation, a card above the screen shows the question, the command,
  file and diff or URL, and one button per option, labelled with its text.
  Lasting grants ("don't ask again", "always allow") are marked but stay
  available. A click presses that option's keys once, only if the pane still
  shows that same prompt in the same pane; the server then watches the pane
  and the card says whether the prompt cleared, or that it still shows
  (nothing is resent). Claude Code, Codex (also on its alternate screen) and
  opencode screens are read, including commands and labels the agent wrapped
  over several lines; anything else falls back to the quick replies.
  Claude Code's richer menus work as in the pane: question tabs (←/→ between
  questions), option previews with notes (`n`), plan approval with the plan
  shown and a field for "Tell Claude what to change", and "Tab to amend"
  ("No, and tell Claude what to do differently", "Yes, and tell Claude what
  to do next"). A "Type something" row is a field: the text, over several
  lines for Claude Code (Shift+Enter), is typed literally after the row is
  picked, then Enter; in a multi-select it is typed without Enter (Enter would
  untick it) and Submit sends the set (in opencode, Submit goes to its
  Confirm step; that review is a card of its own). Text already typed in the pane shows
  read-only and is never typed over; while a field in the pane has the
  keyboard, options are reached with arrows instead of digits.
- **Prompts clear on the next reading**: a prompt window and its Needs-you
  entry go as soon as the pane no longer shows the prompt (answered in the
  pane, from another tab, or the agent moved on), the pane closes or the
  agent exits, also after an answer timed out or a hidden tab comes back.
- **Dialog windows**: each agent waiting on a permission or a question gets
  its own floating window with the card, opened by itself for a new prompt
  (⚙ → "Open a window for each new prompt" turns that off). Several can be
  open at once; they have no backdrop, so the graph stays usable. Click to
  bring one to front, drag it by its title bar (mouse or touch), `–`
  minimises it to the tray at the bottom, `×` closes it, `Alt+W` cycles
  through them. The focused one takes the pane's menu keys: `↑` `↓` move its
  highlight (which follows the pane's when that moves), `Enter` picks, digits
  `1`–`9` pick directly, `Space` ticks a multi-select row, `Tab` adds text
  to Yes/No, `n` adds notes to a preview, and `Esc` is the pane's Esc (deny
  or cancel; it closes windows whose prompt has none).
  Positions are kept per window. A thread's or coordinator's screen and chat
  open in the same kind of window (Shift+click its node, `⧉` on its strip
  chip or in the panel), so several can be watched side by side; they come
  back after a reload, and the three front-most stream their screens.
- **Open, your way**: a Threads card's *Open* opens the thread's window
  beside the card (or brings it back to the front); its `▾` menu opens it in
  a window, the panel, or a **pop-out**: a browser window of its own
  (`/thread/<slug>/<id>`, `/coordinator/<slug>`) with just that window,
  full-size, streaming live, for a second monitor; it closes itself once
  the thread is resolved. Ctrl/Cmd- or middle-click pops out; on a phone
  the pop-out is a new tab, and the desktop app opens it in the default
  browser. "Make this the default" in the menu, or ⚙ → "Open threads in",
  sets how every place opens a thread (graph, Needs-you strip, Threads
  cards, reports, Master window, Memory map, System list, search); without
  one, Threads cards, the Master window and Memory map tiles open windows
  and the other places the panel, as before.
- **Tray and docks**: the tray takes any number of windows (it wraps; `+N`
  lists the rest); drag its buttons to reorder them and its `⠿` grip to move
  it to another edge or corner. Windows dock right, left or bottom: drag one
  onto an edge, press its `⇥` button or `Alt+Shift+D` (right → left → bottom
  → floating). A dock holds any number, as tabs or a resizable split; drag a
  tab or pane to reorder it, out to float it, or into another dock;
  `Alt+]` / `Alt+[` step through tabs. Order, docks and the tray's place are
  kept across reloads. On a phone windows are full-screen sheets with a
  Back button, one at a time; docked ones are tabs of one sheet; More lists
  them all (phones have no tray). **Minimise all** in the tray (or
  its list, or `Alt+Shift+M`) hides every window, dock and the side panel
  so the graph gets the whole screen; **Restore all** brings back the same
  layout, also after a reload. New permission prompts still pop up.
- **Quick replies** (`1` `2` `3` `Enter` `Esc` `↑` `↓` …) show up when the pane
  is blocked. Or type an answer.
- **Chat**: send a follow-up prompt, with images if you like (see
  [Images](#images-in-a-message)). **Next**: forward one of the thread's
  own suggested next steps with one click.
- **When the agent dies**: a thread or coordinator whose agent exited
  (crashed, killed, `/exit`) while its pane stays gets a dashed red ring on
  its node, an "exited" count in the System strip's Agents pill, and in the
  panel and windows a banner, **Restart agent…** (`thread restart`, same
  profile, a fresh session) or for a coordinator **Resume session** (`open`,
  which resumes the recorded session when the harness can), **Resolve
  thread…**, and a command line for the shell left in the pane: Enter runs
  the text as one bracketed paste, Shift+Enter adds a line, ↑/↓ walk the
  history, Ctrl+C (button, or in the empty field) interrupts. **Keys mode**
  (the panel) forwards every key press; on a live agent it asks first.
- **View and Raw** (thread and coordinator windows; the header's switch or
  `Alt+Shift+R`, kept per window, View by default). **View** is made for a
  browser: nothing reaches the pane but what the input box sends (Enter;
  Shift+Enter adds a line; ↑/↓ walk what you sent) and prompt answers you
  click. Scrolling is the page's own, over everything loaded: scroll to the
  top to load earlier lines (herdr reads back at most 1000 lines; the window
  keeps up to 10,000 it saw arrive). Output that arrives while you are
  scrolled up never moves you: **↓ Jump to latest (N new)** or `End` takes
  you there, and a burst bigger than one live read is filled in from
  history. **Raw** is a terminal: every key goes to the pane (arrows, Tab,
  Ctrl keys, Esc), the view follows the pane, an orange border and a RAW
  badge show it, and `Esc Esc` or the switch leaves. herdr takes no mouse
  input, so the wheel only scrolls the page's copy. Raw mode on a working
  agent asks first.
- **Times** (View mode, in windows and the panel): a muted `HH:MM` in local
  time beside the first row of each message, the full date and time on
  hover, for Codex, Claude Code and opencode alike. Times come from the
  agent's own transcript (Codex rollout JSONL, Claude JSONL, opencode's
  database, read-only), lined up with rows by order and the start of each
  message; a message with no confident match gets none. With no readable
  transcript, a dimmer `~HH:MM` shows when the window first saw the row
  arrive. The screen's **Times** button sets one window; **Times** in the
  filter bar sets every window (on by default; it clears their own choices). Transcripts
  are read incrementally and only while a window with Times on streams.
- Task, latest report (sanitized markdown), PR and branch links, and
  copyable jump commands (`herdr agent focus …`) to reach the pane in your
  terminal.
- **Dock the panel** right, left or bottom and drag it to size; the graph
  refits around it, and the choice sticks per browser.

### Coordinator panel

<img src="docs/screenshots/coordinator.png" alt="Coordinator panel of a fictional project: goal, settings, safety summary, the coordinator's screen and a message box">

Click a project hub for its coordinator: status, goal, settings and safety
summary, the coordinator's progress line and live screen, a message box,
the open threads, their latest reports (newest first), `TASKS.md`, the
`MEMORY.md` index and the inbox count.

Use **Clear filters** to return to all threads after searching or filtering.
Use **Fit graph** to bring the visible projects back into view after panning or zooming.

### Triage what needs you

<img src="docs/screenshots/triage.png" alt="Needs-you queue in select mode with three review threads picked, Ack selected and Snooze buttons">

- **Threads view** in each coordinator's panel (and a *Threads* tab in its
  window): one card per thread, grouped Needs you → Review · PR open →
  Working → Queued → Idle → Done, with a labelled colour chip, reported
  progress, profile/model, age and PR. Each card shows its latest event
  (report, PR opened/updated/failing/merged, idle, waiting, resolved,
  progress) and expands to a colour-coded timeline, newest first. A summary
  strip counts and filters the stages, shows overall progress and what is
  blocked on you; search covers titles and events; new events since you
  last looked are marked. *Report* opens the rendered report in a window.
  Built from the inbox items herdr-projects already writes: no extra
  commands. When a thread gets new work (a follow-up from the coordinator,
  a routine or Dash, or its agent going from idle or done back to working),
  its progress starts over: "New work · no estimate yet" with the start
  time, on the card, the graph, the side panel and the Master window, until
  the agent reports again; the previous run's final percent stays in the
  timeline (`--new-work-after` sets how long an agent must rest first).
- **Needs-you queue** grouped by severity (blocked, waiting, review,
  landing), with counts and collapsible groups. The queue scrolls vertically beside
  the map on desktop and above it on smaller screens. Blocked or "needs you"
  coordinators show here too. A blocked item shows a short prompt summary
  ("Permission: Bash make test", "Question: Which DB?") and an *Answer*
  button that opens its dialog window, without the panel; every item has a
  `⧉` button that opens it in a window.
- **Notifications** (opt-in, ⚙ → "Notify me of new prompts"): a browser
  notification when a new prompt appears, with its summary.
- **Select mode**: pick several threads, then *Ack selected* or *Snooze 1
  day*. *Ack all review…* clears a project's review pile by age.
- Acked and snoozed threads hide by default; a filter brings them back.

### Works on your phone

<p>
  <img src="docs/screenshots/phone-overview.png" alt="Phone: the Needs you tab, what waits on you first" width="240">
  &nbsp;
  <img src="docs/screenshots/phone-prompt.png" alt="Phone: a permission prompt answered with big buttons" width="240">
  &nbsp;
  <img src="docs/screenshots/phone-panel.png" alt="Phone: a blocked thread's panel, its prompt and chat first" width="240">
</p>

On a phone (700 px wide or less) the page shows one view at a time, picked
from a tab bar at the bottom, in thumb reach: **Needs you** (the home tab:
what waits on you, most urgent first, each prompt with an **Answer** button),
**Threads** (every thread by project, its state in words), **Map** (the
graph, only drawn here), **Decisions**, and **More** (search and filters,
System and usage, Master, Memory, Routing, Night mode and its log, help, the
open windows). The header is one row. A thread, a coordinator or a window
opens as a full-screen sheet with **Back**; its input box stays above the
on-screen keyboard. Every control is at least 44 px, fields use 16 px text
(no zoom on focus), and the safe areas are respected. Prompt windows do not
open by themselves on a phone. Tablets and desktops keep the full page.
Answer a stuck agent from the couch.

## Try it in 30 seconds

Needs Go 1.26+, bash and perl. No herdr install needed:

```sh
git clone https://github.com/0xArchiviste/herdr-dash
cd herdr-dash
make demo          # http://127.0.0.1:8792
```

The demo runs the real binary against fictional data in [`demo/`](demo/)
(7 projects, 37 threads in every state). Stand-in `herdr`, `herdr-projects`
and `gh` scripts in `demo/bin/` come first on `PATH`, so buttons work and
nothing real is read or changed. `make demo DEMO_ADDR=127.0.0.1:9000` picks
another port.

## Quick start

Needs [herdr](https://github.com/herdrdev/herdr) with the
[herdr-projects](https://github.com/eliasstravik/herdr-projects) plugin, Go 1.26+, and
optionally `gh` (to find PRs herdr-projects has not recorded yet).

```sh
make build && ./bin/herdr-dash     # http://127.0.0.1:8791
```

### Run it as a systemd user service

```sh
make install       # copies to ~/.local/bin, installs deploy/herdr-dash.service, enables + restarts
loginctl enable-linger $USER       # optional: start without a login session
journalctl --user -u herdr-dash -f # logs
```

Extra flags go in `~/.config/herdr-dash/env`, e.g.
`HERDR_DASH_ARGS=--addr 0.0.0.0:8791`, and so do the voice settings
(`CLOUDFLARE_API_TOKEN=...`; keep the file mode 600, see [Voice](#voice)).
The unit caps CPU at 25% and memory at 256M.

### Desktop app

`make desktop-linux` (or `desktop-windows`, `desktop-darwin`) builds a native
window around the same dashboard. It connects to the running service, or
embeds a server when none answers. It loads the local voice model at startup
so the first command does not wait. On Windows it reaches the Dash in WSL at
`http://127.0.0.1:8791`. See [desktop app](docs/desktop.md).

### Configuration

| Flag | Env (a flag wins) | Default |
| --- | --- | --- |
| `--addr` | `HERDR_DASH_ADDR` | `127.0.0.1:8791` |
| `--root` | `HERDR_DASH_ROOT`, then `HERDR_PROJECTS_ROOT` | `~/.herdr-projects` |
| `--herdr-projects` | `HERDR_DASH_HERDR_PROJECTS` | on `PATH`, else the herdr plugin build under `~/.config/herdr/plugins/` |
| `--read-model` | `HERDR_DASH_READ_MODEL` | `cli`: runs `herdr-projects list` and `thread list`; `go` reads the root in process (`internal/projects`, same output, about 20x faster) |
| `--read-only` | `HERDR_DASH_READ_ONLY` | off: refuses every write when on |
| `--auth` | `HERDR_DASH_AUTH` | `none` (the only mode so far) |
| `--public-url` | `HERDR_DASH_PUBLIC_URL` | none; an `https://host[:port]` in front of this server, see Voice |
| `--write-burst`, `--write-per-min` | | `10`, `30` |
| `--herdr`, `--gh` | | `herdr`, `gh` |
| `--claude-dir`, `--codex-dir` | | `~/.claude/projects`, `~/.codex/sessions` |
| `--poll`, `--threads-every`, `--quiet-every`, `--gh-every` | | `5s`, 3× poll, `5m`, `10m` |
| `--threads-max-age` | | `1m`; a project whose files and panes did not change is re-listed this often |
| `--pprof-addr` | `HERDR_DASH_PPROF_ADDR` | off; a loopback address such as `127.0.0.1:6060` serves Go's profiler |
| `--proc` | `HERDR_DASH_PROC` | `/proc`; `off` hides machine and process numbers (see [System](#system)) |
| `--cgroup` | `HERDR_DASH_CGROUP` | `/sys/fs/cgroup`; cgroup v2 root for the herdr server's memory limits (see [Memory map](#memory-map)) |
| `--pss-every`, `--mem-history-every` | | `30s`, `15s`; `--pss-every 0` turns PSS off (RSS only) |
| `--routing-config` | `HERDR_DASH_ROUTING_CONFIG` | `$XDG_CONFIG_HOME/herdr-projects/routing.toml`, else `~/.config/herdr-projects/routing.toml` (see [Agent routing](#agent-routing-preview)) |
| `--fleet-config` | `HERDR_DASH_FLEET_CONFIG` | `$XDG_CONFIG_HOME/herdr-projects/fleet.toml`, else `~/.config/herdr-projects/fleet.toml` (see [Master window](#master-window)) |
| `--fleet-audit` | `HERDR_DASH_FLEET_AUDIT` | `<root>/.fleet/audit.jsonl`; the bulk actions' audit log |
| `--fleet-confirm-ttl` | | `2m`; how long a bulk-action preview can be run |
| `--frozen-state` | `HERDR_DASH_FROZEN_STATE` | `$XDG_CONFIG_HOME/herdr-dash/frozen.json`, else `~/.config/herdr-dash/frozen.json`; frozen projects, checkpoints in `checkpoints/` beside it; `off` keeps them in memory (see [Frozen projects](#frozen-projects)) |
| `--night-config` | `HERDR_DASH_NIGHT_CONFIG` | `$XDG_CONFIG_HOME/herdr-dash/night.json`, else `~/.config/herdr-dash/night.json` (see [Night mode](#night-mode)) |
| `--decisions` | `HERDR_DASH_DECISIONS` | `on` (it needs a model: `--decisions-profile` or `--decisions-url`); `off` turns the [Decisions inbox](#decisions-inbox) off |
| `--decisions-state` | `HERDR_DASH_DECISIONS_STATE` | `$XDG_STATE_HOME/herdr-dash/decisions.json`, else `~/.local/state/herdr-dash/decisions.json`; `off` keeps it in memory |
| `--decisions-profile` | `HERDR_DASH_DECISIONS_PROFILE` | none; a herdr-projects profile running opencode on a local model (`provider/model`): its provider's base URL and key are read from the opencode config |
| `--decisions-url`, `--decisions-model` | `HERDR_DASH_DECISIONS_URL`, `HERDR_DASH_DECISIONS_MODEL` | none; an OpenAI-compatible endpoint (`…/v1`) instead of the profile's, key in `$HERDR_DASH_DECISIONS_KEY` |
| `--decisions-quiet`, `--decisions-every` | | `1m`, `5m`; recompute once a conversation is quiet this long, at most this often per project |
| `--decisions-workers`, `--decisions-tokens` | | `1`, `30000`; model calls at once (at most 2), and about how much conversation one call sends |
| `--usage` | `HERDR_DASH_USAGE` | `auto`; `off`, or a list like `claude,codex` (see [Usage](#usage)) |
| `--memex` | `HERDR_DASH_MEMEX` | `off`; `memex` (on `PATH`) or a path turns on transcript search |
| `--memex-timeout`, `--memex-per-min` | | `2s`, `30` |

## How it works

```
 herdr, herdr-projects, gh ──(read-only commands)──┐
 PROJECT.md, TASKS.md, threads/*.md ───────────────┼──▶ collector ──SSE──▶ browser
 transcript mtimes ────────────────────────────────┘                          │
                                                                              │
 herdr-projects thread prompt|keys|ack|next|resolve ◀── allow-listed POST ────┘
 herdr-projects coordinator prompt
 herdr pane send-keys|send-text (blocked coordinator, verified pane only)
```

### Reads

| Source | Used for | Cadence |
| --- | --- | --- |
| `herdr-projects --root R list` | projects, counts | 15s, only when a project's files or the panes changed (at least every 1m) |
| `herdr-projects --root R thread list SLUG --json` | threads, group, activity, PR | 15s, only when the project's `threads/`, `.state/`, list line or thread panes changed (at least every 1m; 5m for all-resolved projects) |
| `PROJECT.md` front matter | project name, goal, settings | with the list |
| `herdr pane list` | live agent status, session id, coordinator "needs you" (`hp_sub`) | 5s |
| `~/.claude/projects/*/ID.jsonl`, `~/.codex/sessions/Y/M/D/*ID.jsonl` mtime | last activity | 5s (stat only, paths cached) |
| `herdr pane read PANE --source recent --lines 60 --format ansi` (`--source detection` when that is blank: an alternate-screen agent such as Codex) | the agent's screen, and the prompt card of a blocked pane | while a panel or window is open: 3s, 0.7s after a send; blocked panes only: 5s; after an answer, every 0.25s for up to 3s to confirm the prompt left |
| `.state/coordinators.json`, `.state/coordinator.json` | coordinator pane (never guessed: same session, or the recorded pane still in the project folder) | with the list |
| `herdr-projects --root R progress --pane PANE` | coordinator progress line | coordinator panel open: 10s |
| `herdr-projects --root R safety show SLUG` | safety summary | coordinator panel open, cached 1m |
| `TASKS.md`, `MEMORY.md`, `inbox/*.md`, `threads/t-NNNN.md`, `.task.md` | panels | panel open: 10s |
| `gh pr list --repo R --state all` | PRs herdr-projects has not recorded yet | 10m, only repos with such threads |
| `threads/t-NNNN{.task,,.next}.md`, `PROJECT.md`, `TASKS.md`, `MEMORY.md` | content search | on search only (stat, re-read when the mtime changed) |
| `memex search --non-interactive --mode lexical …` (opt-in) | content search in transcripts | on search only |

The stream is incremental: a page gets one snapshot when it connects, then
a `delta` event per change carrying only the projects and threads that
changed, were added or were removed, numbered so that a page that missed
one reconnects for a fresh snapshot. Nothing is sent while nothing changes.
The snapshot leaves resolved threads out (each project still counts them);
a view that shows them fetches `GET /api/threads?state=resolved[&project=SLUG]`
once and later deltas keep them current. `GET /api/state` still returns
every thread. A hidden page closes its stream and panel feeds and
reconnects when shown again; the stream is gzipped for browsers that accept
it.

The state carries a build id (a hash of the embedded frontend). After
`make install`, open pages see it change when the stream reconnects, show
"Updated — reload", and reload by themselves once nothing is being typed.

State colors follow herdr-projects' own grouping (`group_token`), split into
blocked vs waiting by the live pane status.

With `--read-model go` the two `herdr-projects` reads above are replaced by
`internal/projects`, a Go port of herdr-projects 0.2.35's read side (see
`THIRD_PARTY_NOTICES.md`): it parses the same files and prints the same
`list`, `overview`, `context` and `thread list --json` text, and asks each
herdr session once per refresh instead of once per project. It never writes.

### Writes, and why they are safe

Every write goes through `herdr-projects`, never raw `herdr agent` commands,
so its refusals (blocked agent, text already in the input box, trust
screens) still apply.

| In the page | Runs |
| --- | --- |
| Chat: send a follow-up | `thread prompt SLUG ID --text-file -` (text on stdin) |
| Chat: quick replies / typed answer when the pane is blocked | `thread keys SLUG ID KEY... [--text=TEXT]` |
| Prompt card: an option | `thread keys SLUG ID KEY...`, then for an option that takes text `thread keys SLUG ID enter --text=TEXT` |
| Next list: Send | `thread next SLUG ID --line N` |
| Ack, Ack selected, Ack all review | `thread ack SLUG ID` |
| Resolve (after a confirm dialog) | `thread resolve SLUG ID` |
| Coordinator panel: message | `coordinator prompt SLUG --text-file -` |
| Coordinator panel: prompt card, keys (blocked only) | `herdr pane get PANE`, then `herdr pane send-keys PANE KEY...` (and `send-text` for typed answers) |
| Agent exited: Restart agent… (after a confirm dialog) | `thread restart SLUG ID`; a coordinator: `open SLUG` (Resume session) |
| Agent exited: command line, Ctrl+C, keys mode | `herdr pane get PANE` and `herdr pane process-info --pane PANE`, then `herdr pane send-text PANE BYTES` |

- **Server side:** POST with a JSON body only, same-origin only; slug, id,
  keys and line validated (keys: `enter esc up down left right tab space
  backspace y n 0-9`, no ctrl chords); text length and control characters
  checked; prompt text goes on stdin, never into argv or a shell; one write
  at a time, a token bucket (`--write-burst` 10, `--write-per-min` 30), and
  every action logged. `--read-only` turns all of it off.
- **Never resent:** `agent_blocked` and `prompt_unconfirmed` are shown, not
  retried; an unconfirmed prompt gets a manual "Press Enter" button.
- **Prompt answers:** the page sends only the prompt's signature and the
  option's number. The server re-reads the pane, parses it again, refuses
  if it shows another prompt (or none) now, and presses the keys from its
  own parse.
- **Coordinators:** herdr-projects has no key command for them, so a blocked
  coordinator is answered with `herdr pane send-keys`, only on the pane the
  panel identifies (never guessed), only after `herdr pane get` shows the
  same agent session still blocked, with the same key allow-list, and
  logged. Trust screens stay the user's to answer in the pane.
- **Dead panes:** herdr-projects has no command for typing into a shell, so
  the command line uses `herdr pane send-text` on the thread's recorded pane
  or the identified coordinator pane only, after `herdr pane get` shows, right
  then, that no agent runs there (refused with `agent_alive` otherwise).
  A killed agent leaves its keyboard modes behind (kitty keyboard protocol),
  so herdr's key encoder would send bash Ctrl+C and arrows as escape codes it
  cannot read: keys go as the plain bytes a shell expects. Text goes as one
  bracketed paste when the foreground is a shell, else as one line. Keys mode
  on a live agent is an explicit switch, uses herdr's key encoder, and never
  reaches a trust screen. Every write is logged with what was sent.
- Snooze is per browser (localStorage) and changes nothing on disk.

### Images in a message

Paste (Ctrl/Cmd+V), drop, or attach (📎; a phone offers the camera and
photos) images in a thread's or coordinator's chat box, in the panel or a
window. Thumbnails show until sent; × takes one out. Up to 6 a message,
10 MB each, PNG, JPEG, GIF or WebP.

Agents run in terminal panes and cannot take a clipboard image, so Dash
stores each image as a file the agent can read and names it in the
message: `Images: @/abs/path (attached in Dash)` for Claude Code (attached
on submit, no tool permission), a plain absolute path for Codex (its image
viewer) and opencode (its Read tool; only a model that accepts images sees
it, so the box says so). Any other harness, or a thread on another machine,
gets a disabled 📎 and a reason, never a useless path.

- **Where:** a thread's own folder, `.herdr-project/<slug>-<id>/uploads/`,
  inside the folder the agent works in (no "read outside the project"
  prompt; herdr-projects keeps `.herdr-project/` out of git and removes it
  with the worktree). A coordinator's go in the project's `uploads/`.
- **Checks:** the same write guard as other writes (same origin, JSON,
  `--read-only`); the type comes from the bytes, never the name, so SVG or
  HTML is refused; random names (`dash-img-<32 hex>.<ext>`), mode 0600, a
  0700 folder when Dash makes it; nothing is served back (thumbnails are the
  page's own copies).
- **Cleanup:** at start and hourly, Dash removes its uploads older than 7
  days, and all of a resolved thread's. It only ever deletes files it named.

## Voice

Dictation into every chat box and voice navigation, both optional
(`static/voice.js`). Press `?` for the keys and commands; the ⚙ button sets
the keys (stored per browser).

- Dictation: a mic next to each chat box, or `Alt+M` (toggle, or hold to
  talk), writes into the box with the live interim transcript shown under it.
  It never sends.
- Voice navigation: `Alt+V` or the floating mic (bottom left, also on phones).
  "open nebula api", "show thread 3 in payments service", "show blocked / waiting /
  review", "next / previous", "search widget", "close panel", "focus chat",
  "dock bottom / left / right", "help", "stop listening". "ack this",
  "resolve this" and "send" ask yes/no first (by voice or click).
- With a blocked thread or coordinator open: "yes / allow", "no / deny",
  "option two" answer its prompt card; "always allow" / "don't ask again"
  asks yes/no first.
- Commands are resolved in the page by a small grammar with fuzzy matching
  against project and thread names. Only phrases it cannot place go to the
  server, which asks a Cloudflare Workers AI decision model
  (`@cf/cloudflare/clef-flash`) to pick one of the page's candidate actions or
  "none" (1.5s timeout, cached, rate limited).
- Speech: the browser's Web Speech API where it exists (Chrome and Edge send
  the audio to Google or Microsoft; Safari may recognize on the device).
  Without it (Firefox), or when chosen in settings, the clip is recorded,
  posted to the server and transcribed by Workers AI Whisper
  (`@cf/openai/whisper-large-v3-turbo`).
- The microphone needs HTTPS (or localhost). On a tailnet, e.g.
  `tailscale serve --bg --https=8793 http://127.0.0.1:8791`.
  Set `--public-url https://<machine>.<tailnet>.ts.net:8793` and plain-http
  page loads from other machines are redirected there (302, path and query
  kept); requests from the proxy itself (loopback, or `X-Forwarded-Proto:
  https`) and all API, stream and asset requests are not, so open tabs keep
  working, and their voice buttons link to the secure version.

Server side (env only, it holds a secret; both features are off without it):
`CLOUDFLARE_API_TOKEN` (Workers AI permission), `CLOUDFLARE_ACCOUNT_ID`,
`HERDR_DASH_INTENT_MODEL` and `HERDR_DASH_STT_MODEL` (a model id, or `off`).
The token is only sent to Cloudflare, never to the page.

### Local engine

Set `HERDR_DASH_STT=local` and choose **Local model on this machine** in
voice settings. The only local model is
[NVIDIA Parakeet TDT 0.6B v3](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v3),
using the k2-fsa int8 ONNX conversion through sherpa-onnx 1.13.8 on CPU.
There is no automatic fallback to browser or cloud transcription.

TDT v3 processes buffered utterances rather than cache-aware streaming.
The adapter re-decodes the current utterance every two seconds for a
replaceable preview. A 1.2-second pause, the stop button, or the 20-second
utterance limit commits one final segment. Dictation replaces the selection
at the cursor and never sends the chat. Audio is 16 kHz mono float32 over
`/api/voice/stream`, relayed to a loopback-only Python sidecar. The microphone
starts after the model is ready, so cold loading cannot drop the first words.

Setup:

- `make stt-install` installs a pinned Python runtime in
  `~/.local/share/herdr-dash/stt-runtime` (uses uv and Python 3.12, or an
  existing compatible Python with venv/pip).
- `make stt-fetch` downloads and verifies the model before enabling voice.
  First use can also download it; allow up to five minutes on a slow link.
- Add `HERDR_DASH_STT=local` to the service environment and restart Dash.

Weights are CC-BY-4.0: original model by NVIDIA, quantized ONNX conversion by
[k2-fsa/sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx).
The converted archive is 487,170,055 bytes (about 465 MiB), verified against
SHA-256 `5793d0fd397c5778d2cf2126994d58e9d56b1be7c04d13c7a15bb1b4eafb16bf`.
The archive and weights remain outside the repository. Downloads are staged
and published only after verification; older local-engine files are ignored.
See [local voice validation](docs/local-voice.md) for provenance and measurements.

| Setting | Meaning |
| --- | --- |
| `HERDR_DASH_STT` | `local` enables the engine (default off) |
| `HERDR_DASH_STT_IDLE` | Stop after the last session closes (default `2m`) |
| `HERDR_DASH_STT_THREADS` | CPU inference threads (default 2, range 1–8) |
| `HERDR_DASH_STT_DIR` | Model cache parent directory |
| `HERDR_DASH_STT_PYTHON` | Override the installed runtime's Python executable |

With user systemd available, the sidecar uses `MemoryMax=2G` and
`CPUQuota=200%`; otherwise it runs directly. Voice navigation has an optional
browser speech-detection toggle: it keeps the microphone open while enabled,
but suppresses quiet audio frames before sending them. This is an energy
threshold, so background noise and quiet speech can affect detection. No
external browser scripts or models are downloaded for this toggle.

## Usage

A strip in the header shows what is left on your agent plans: Claude Code's
5-hour and weekly limits, Codex's rate-limit windows and credits, and the
opencode provider's balance. Green, amber and red as it runs low; click for
reset times (in your local time) and when the numbers were last true
(`static/usage.js`, `usage.go`). Each source is detected on its own and
left out when its files are absent:

- **Claude**: Claude Code's own cached `/usage` answer in `~/.claude.json`
  while it is fresh, else the endpoint Claude Code calls, with the OAuth
  token from `~/.claude/.credentials.json`. The token is only read: never
  refreshed or written, and not used once expired. When the call fails the
  last cached answer is shown as historical data. The header says `stale`
  without capacity gauges when the observation is older than the network
  interval or any observed reset has passed. Details preserve the last
  observed usage and explain failures (including expired credentials).
  Passed resets never imply an unused new window. The browser also ages
  observations if polling fails. No usable answer means `n/a`.
  These are account plan observations from Claude Code's local cache or
  `https://api.anthropic.com/api/oauth/usage`, not a per-thread token budget
  or a guarantee that the next request will be accepted. The endpoint is
  the one used by Claude Code and its schema may change. If credentials
  expire, run Claude Code to renew them; Dash does not renew them itself.
- **Codex**: the last `rate_limits` event in the newest session file under
  `~/.codex/sessions`. No network.
- **opencode**: the configured model's provider. OpenRouter's `/credits`
  when that is the provider; "unavailable" for providers without a balance
  API.

Nothing is read until a page asks; local files are re-read at most every
`--usage-every` (`2m`), providers called at most every `--usage-net-every`
(`5m`, 3 s timeout), one read per source at a time. Credentials go only to
the provider's own endpoint, never to the page or the log. Paths:
`--claude-home`, `--claude-state`, `--codex-dir`, `--opencode-config`,
`--opencode-data` (each with a `HERDR_DASH_*` env), defaulting to
`$CLAUDE_CONFIG_DIR` / `~/.claude`, `~/.codex/sessions` and opencode's XDG
directories.

## System

Next to the usage strip, a second strip shows the machine and the herd
(`static/system.js`, `sysstat.go`): CPU, RAM and swap, active agents
(working, waiting on you, idle) and the launch queue. It turns amber at 80%
and red at 95% (of a core, of RAM, or of a project's
`max_parallel_threads`). Click it for per-core sparklines, load average,
each project's open threads against its limit, the CPU and RSS of every
pane's processes heaviest first, and the queue in order with project,
profile and wait time. Clicking a process or queue row opens its thread.

- **Machine**: `/proc/stat`, `/proc/meminfo`, `/proc/loadavg`. On WSL these
  are the WSL VM's numbers, and the page says so.
- **Processes**: a process belongs to a pane when its environment carries
  herdr's `HERDR_PANE_ID`. The pane maps to its thread or coordinator.
  Dash marks its own children (`HERDR_DASH_ROLE`), so the Dash service and
  the voice sidecar get rows of their own. Each environment is read once.
  After that, every sample reads one `stat` file per pane process.
- **Queue**: threads `herdr-projects thread list` already reports as
  starting, waiting for the ticker to start the agent (`prompt_pending`),
  retrying (`launch_attempts`), stuck or failed. No extra calls.
  herdr-projects starts accepted threads at once; `max_parallel_threads`
  only warns, so the queue shows launches, not slot waits.

Samples ride the collector's pane tick (`--poll`) and run only while some
page holds the event stream open. Pages close it while hidden. A frame goes
out only when it changed. Without `/proc` (macOS, Windows) or with `--proc off`,
the strip says the numbers are unavailable; agents and the queue still show.

## Memory map

The **Memory** button in the filter bar, or the System strip's RAM figure,
opens a treemap of what holds memory (`static/memory.js`, `memmap.go`):
machine → project → thread or coordinator → agent process → its child
processes. Leftovers (resolved threads whose agents still run) and orphan
agent panes sit under their project, the Dash service and the voice sidecar
in a group of their own, and every process outside a herdr pane in **Not
herdr**, grouped by name. Area is memory; colour is the owner's state, as on
the graph. It is a window like the others: dock it, resize it.

- Click zooms one level in; the breadcrumb or `Esc` zooms out. Hover for
  RSS, PSS, CPU, process count, age, state and cwd. Double-click a thread or
  coordinator to open its window. Leftover tiles have **Close leftover…**,
  the same confirmed, re-checked and audited close as the thread view's; the
  map can close nothing else.
- Clicking a tile rings its node on the graph; selecting a node marks its
  tile. **Size: memory** on the map's toolbar sizes thread nodes by their
  processes' RSS instead of recent activity.
- **Area**: PSS (`smaps_rollup`: shared pages split between the processes
  that map them, so sums add up) where it can be read, else RSS; RSS on
  demand. RSS sums overcount shared pages. Neither counts page cache; the
  cgroup's `memory.current` does.
- **Totals**: used, available, cache (page cache, buffers, reclaimable
  slab), swap, memory pressure (`/proc/pressure/memory`, last 10 s), and the
  cgroup herdr's panes run in (the herdr server's unit) with `memory.current`
  against `memory.high` and `memory.max`, peak and OOM kills. It turns amber
  at 75% of `memory.max` and red at 85% or at `memory.high`.
- **History**: a sparkline per project and the top growers over the last
  30 minutes, from the System strip's per-pane RSS, one point per
  `--mem-history-every`, kept in memory (120 points) and never on disk.
- **Phone**: a list of the zoom level's children with bars, heaviest first.

Cost: the map rides the System strip's sampler. Only while a Memory map is
on screen (and its page visible) does the walk also read the `stat` of
processes outside panes, each process's cwd and cgroup once, and
`smaps_rollup` at most every `--pss-every`. The page gets the whole frame
when it opens the map's stream (`/api/memory/events`), then only what
changed.

## Master window

The **Master** button (filter bar) opens the whole fleet in one window: a ranked **Attention** list on top (blocked or waiting
coordinators, threads waiting on you, failed or stuck launches, missing or
exited coordinators, review piles of 10 or more unacked reports; priority
projects rank first within a kind), and a table with one row per project:
coordinator state, threads per stage, needs-you count, unacked reports,
failed or stuck launches, the priority flag, CPU and RAM of its agents (from
the System strip) and last activity. Sort by any column, filter by state or
name; the project focus applies. Click a row to open that coordinator's
window; tick rows (Shift for a range) to copy a plain-text summary or act on
them. A narrow window or a phone shows cards. It is a dockable window like
the others.

`GET /api/fleet` serves it from what Dash already holds (the snapshot and
the last `/proc` frame), so it runs no command; the page refetches when the
snapshot or the system frame changes. The table is built by
`internal/fleet` against a small `Source` interface, so the planned Go read
model can feed it directly. The priority flag comes from `fleet.toml`
(display only for now):

```toml
version = 1
enabled = true          # false: previews only, nothing executes

[limits]                # the defaults
batch_without_confirm = 5
batch_max = 30
actions_per_minute = 10 # fleet-wide
broadcast_cooldown_minutes = 10

[projects.my-project]
priority = true

[projects.production-node]
mode = "read-only"      # reads and nudges only; "off" hides it from bulk actions
```

A `fleet.toml` that does not parse turns bulk actions off.

### Bulk actions

With rows ticked, the action bar offers **Nudge**, **Message…**, **Open
coordinator**, **Pause**, **Resume**, **Set…** (`max_parallel_threads`,
`nudge`, `mute`), **Priority…**, **Sweep (dry run)**, **Freeze…** and
**Unfreeze…** (see [Frozen projects](#frozen-projects)). Nothing else
exists: no merge, resolve, delete, rename, archive, key press, safety or
profile change or update, and sweep never removes anything.

Every action first shows a **dry-run plan**: per project the exact
`herdr-projects` command (or the `fleet.toml` change), what changes, its
undo, or why it is refused (opted out, read-only, paused, archived, busy
coordinator, already in that state, over a limit) or queued. A preview runs
no command. **Run** needs the preview's token: single use, valid for two
minutes (`--fleet-confirm-ttl`), and bound to the plan's hash, which is
recomputed at run time; if the fleet changed in between, the run is refused
and a fresh plan is shown. Tiers:

- **Tier 0** (nudge, sweep dry run): runs without a typed confirmation, also
  on read-only projects.
- **Tier 1** (open, pause, resume, set, priority): reversible; each project
  records its undo (the previous value for a setting). **Undo…** on the
  results previews the inverse and refuses projects that changed since.
- **Tier 2**: any message, freeze or unfreeze, more than
  `batch_without_confirm` projects, or raising `max_parallel_threads`: you
  type the count back to run it.

Steps run one at a time with live per-project results; three failures in a
row stop the batch (the rest is "not attempted"). Runs pass the same guard
as every other write (`--read-only`, same-origin JSON, the write bucket).

**Message…** shows the exact text, prefixed `[fleet master, relaying the
user]`, and the recipients. It is typed only into a coordinator that is idle
(or done) and whose state has not changed for 60 seconds; a working or
blocked one, or one that just changed, is **queued**, listed above the table
with **Send now** (which still refuses a busy coordinator). One coordinator
gets at most one broadcast per cooldown. The nudge is a fixed line, typed
only into idle coordinators.

The **Audit** tab shows the log, filterable by action, result, project or
batch and day, and exports JSON. It is append-only JSONL at
`<root>/.fleet/audit.jsonl` (`--fleet-audit`), one line per project per
action with who, when, the command, the preview hash and token, the result
and the undo; lines older than 90 days are dropped. The actions run through
an `Actuator` interface (`internal/fleet`): today herdr-projects
subcommands, later the Go manager natively.

### Frozen projects

Freezing frees the memory of projects you are not working on, and keeps them
off until you say otherwise. **Freeze…** is in the Master window's action
bar, on each row (❄) and in the coordinator panel; every path shows the same
tier-2 preview: per project what will be stopped (coordinator, threads,
leftovers), the RAM it frees (the System strip's RSS of those panes), and the
exact commands. A project with an agent working or waiting on a prompt is
refused unless you tick **Stop working agents too**. A freeze

1. writes a checkpoint (`checkpoints/<slug>-<time>.json` next to the state
   file): each thread's id, title, profile, pane, folder and native session
   id (herdr's `agent_session`, the one Memory Guard records), and the
   coordinators';
2. pauses the project (`herdr-projects pause`): the ticker skips a paused
   project entirely, so no open, nudge, routine, auto-resolve or launch;
3. closes its thread, leftover and coordinator panes (`herdr pane close`).
   herdr restores only the panes in its session, so closed ones stay closed
   after a herdr or WSL restart. A pane herdr will close only with its whole
   worktree group is left open and reported; close it in herdr;
4. records the project in Dash's state file, `frozen.json`
   (`--frozen-state`), and writes one audit line.

**Unfreeze…** resumes the project and reopens its coordinator
(`herdr-projects open`, which resumes its recorded session). Choose
**Coordinator, and the threads that ran** to also bring back the
checkpoint's open threads: a native resume (`claude --resume`, `codex
resume`) in a new pane in the thread's folder where the session id is known,
else `herdr-projects thread restart` (a fresh agent with its brief). A plain
**Resume** of a frozen project is refused: unfreeze it instead.

Frozen projects are hidden from the map; **❄ Frozen: hidden/shown** in the
map's toolbar shows them dimmed with a ❄ above the hub, and the **Frozen
projects** state filter shows only them. The Master window has a Frozen
column, a **Frozen** filter and an Attention item when a frozen project has
live panes again (Dash also logs those at start). **Freeze candidates**
lists projects with no activity for 14 days (`[freeze] candidate_days` in
`fleet.toml`) and nothing working or waiting on you, with their RAM:
suggestions only. The Memory map shows the RAM freed by freezing, an
estimate taken at freeze time. `herdr-dash --freeze-register a,b` records
projects you paused and closed by hand (no checkpoint) and exits.
`GET /api/frozen` lists the frozen set, live-pane warnings and the RAM freed.

## Night mode

**🌙 Night mode** in the top bar lets the dashboard answer permission
prompts while you sleep, so agents do not hang until morning. It ships
**off**. Switch it on now (optionally with an auto-off time, e.g. 08:00) or
give it a nightly window (e.g. 23:00 to 08:00, the server's local time).
While it is on, a banner on every page (pop-outs, the desktop app and
phones too) says so with tonight's counts.

It runs in the server with the collector, so it works with no page open,
and reads only the panes the collector already parses (blocked ones).

- **What it answers:** permission prompts from Claude Code, Codex,
  opencode and the other parsed harnesses, in threads and (by default)
  coordinators, in all projects or chosen ones (**Use the project focus**
  takes the focus picker's projects). It picks the **allow once** option
  ("Yes", "Yes, just this once", "Allow once"), never a lasting grant
  ("don't ask again", "always", auto mode, trust). A harness with no
  allow-once option gets its plain allow option if that is not a lasting
  grant, logged as such; otherwise the prompt is left.
- **Questions** (off by default): a question whose options mark exactly one
  "(Recommended)" gets that option; any other question is left. Plan
  approvals, trust screens, y/n confirmations and anything ambiguous are
  always left.
- **Guardrails:** a deny list of command patterns that are never approved
  (rm -r of `/`, `~` or outside the thread's worktree, force pushes to main,
  `git reset --hard` on main, deleting branches or repos, dropping
  databases, `herdr-projects update`, credential and secret files, `sudo`,
  `curl | sh`, `systemctl stop/disable`, `wsl --shutdown`), editable in the
  settings (regular expressions, case ignored); a loop limit (a pane that
  asks more than 20 times in 10 minutes is flagged and not answered again
  that night); and the same checks as answering from the page: the prompt
  must have looked the same for a few seconds, a fresh read must still show
  it, the thread or coordinator must still own the pane with the same agent
  session, and the keys come from the server's own parse.
- **Night log:** a window listing what was left for you (and why, with
  "still waiting" on prompts still on screen), the loops flagged, and every
  approval (time, project, thread, command or tool, option). Each decision
  is also an `op: "night-approve"` line in the fleet audit log
  (`--fleet-audit`). When a night ends the page shows a summary toast, once
  (also when it is first opened the next morning).

## Decisions inbox

When agents report one after another, the decisions a coordinator asked you
for get buried. **Decisions** in the top bar counts what you still have to
give direction on, across projects, and opens a window that lists it: one
card per decision, grouped by project, with the question, the options and
default when the coordinator gave them, how long ago it was raised, and
**↗ Source**, which opens that coordinator's window found at the message.
It is read-only: answer the coordinators as usual.

- **It updates itself.** When a coordinator's conversation changes and then
  stays quiet for a minute (at most every 5 minutes per project), its
  recent turns (about 30k tokens) and the previous list go to a local model,
  which returns the current open decisions. What you answered or the
  coordinator dropped closes, fades out in place with the reason ("you
  answered: defaults", "coordinator dropped it") and stays a day under
  "Closed today". IDs stay stable across recomputes, so cards do not
  flicker.
- **Source:** the coordinator's conversation only: its native transcript
  (Claude Code, Codex, opencode), else its pane's history. Not thread
  reports or inbox items.
- **The model:** a local one, named by a herdr-projects profile that runs
  opencode on it (`--decisions-profile`, e.g. a self-hosted Qwen behind
  LiteLLM) or by `--decisions-url`; without either the inbox stays off. The
  base URL and key are read from the opencode config at run time, sent only
  to that endpoint and never logged or served. One call at a time, temperature 0, a
  strict JSON schema; an item that cites no message of the input is dropped.
  No Claude or Codex quota is used. When the endpoint is down the last list
  stays, marked "stale since …".
- **Scope:** the window and the counter follow the project focus and the
  Agent filter (the coordinator's agent); frozen projects are skipped and
  never sent.
- **Local only:** the list is kept in `--decisions-state` (0600).
- **Evaluating a model:** `herdr-dash decisions-eval [-v] case.json…` runs
  the same prompt and checks against the real endpoint on hand-labelled
  excerpts and reports precision and recall (the case format is at the top
  of `decisions_eval.go`). Keep real excerpts out of the repository.

## Agent routing (preview)

The **Routing** button (filter bar) opens a window that edits which agent a
new thread would get, per mode: **Planning**, **Coding** and **Crawl +
summary**. Each mode has an ordered list of candidates (a provider, a
herdr-projects profile, optionally a model, a reasoning effort and a
context size). Nothing is built in: the lists are yours, and
`docs/routing.example.toml` is only an example.

This is stage 1: **preview only**. herdr-projects does not ask Dash before
a launch yet, so saving changes no launch and never touches a running
agent. Saving writes `routing.toml` and nothing else.

- **Scopes**: global, a project, a thread. For each mode the first scope
  with its own list (thread, then project, then global) supplies the whole
  list; lists never merge. A scope without a list shows the inherited one,
  read-only, with *Override here*; *Reset to inherited* drops an override.
  `enabled` inherits on its own, project then global, default off. No file,
  or routing off, means legacy launches: PROJECT.md `thread_profile`.
- **Add** picks from a searchable list (type to filter, ↑ ↓ and Enter,
  Escape; a bottom sheet on a phone): a herdr-projects profile, or a
  provider's model. The models are the ones whose sizes Dash knows (Claude
  Opus, Sonnet, Haiku and Fable), the models Codex lists in its own
  `models_cache.json` (its display name, levels and window; models Codex
  hides only when something names them), the models your profiles name,
  the Codex `config.toml` model and the opencode config's provider models,
  each with a readable name and its raw id. *Other…* takes any other model id by
  hand, checked before it is added.
- **Reasoning and context** are set per card: only the effort levels the
  model accepts (Claude low to max; Codex each model's own levels from
  `models_cache.json`, such as low to ultra, else minimal to xhigh; none
  for opencode), defaulting to the profile's own effort, and a context size
  where the model offers more than one (Claude 200k or 1M), else the size
  is shown. They are saved (`effort`, `context` in tokens) and shown in the
  preview; they apply when the herdr-projects launch hook lands. The server
  refuses an effort or a size the harness or model does not offer and names
  the field.
- **Reorder** by dragging a card or with its ↑ ↓ buttons (keyboard
  friendly). Edits stay a draft until *Save*.
- **Why this choice?** asks the server which candidate a new (or a given)
  thread in a project would get, from the saved policy and current usage,
  with a reason for every candidate it skipped. The same engine answers
  `herdr-dash routing preview --project SLUG --mode coding [--thread t-0001] [--json]`
  without a server (the server flags apply).
- **Usage decides, carefully.** Claude and Codex candidates need a fresh
  reading (newer than `usage.max_age_seconds`, default 900, not past its
  reset or expiry) with every window under `usage.avoid_at_percent`
  (default 90). Unknown or stale usage skips to the next candidate; if none
  qualifies the thread would queue. Any configured herdr-projects profile
  may be a candidate, for any harness and provider: an opencode profile can
  run a self-hosted model or a metered one (7API, RefuseLess, OpenRouter…).
  opencode has no plan windows, so no meter is not a reason to skip: it is
  allowed with a note. Where a balance can be read (an OpenRouter-style
  `/credits`), it is shown, and an empty balance skips the candidate.
- **Billing is shown, not enforced.** Every card, the Providers list and
  each preview reason say how a candidate is paid for: **self-hosted**,
  **subscription** (Claude and Codex plans), **metered** (paid per token;
  the reason reads "paid: metered provider …") or **unknown**. For opencode
  the provider is the first part of the model id (`7api/…` → `7api`); its
  kind comes from `providers.<id>.billing` in `routing.toml`, else a short
  built-in list of per-token services (OpenRouter, RefuseLess, 7API), else a
  local or private base URL in the opencode config (self-hosted), else
  unknown. Addresses and keys stay on the server.
- **Exclude from auto-routing** (Providers section, default off) skips every
  candidate of one provider, with a reason. It is stored as
  `providers.<id>.exclude = true` in `routing.toml`; clearing it removes the
  key.
- **Not enforced**: Claude and Codex internal subagents; only helpers herdr
  launches will be routed. Caps are reserved (`caps` tables are kept and
  reported, not enforced).

The file is hand-editable. Saves are atomic (lock file, revision check,
temp file, fsync, rename, mode 0600); a save from a stale tab or after a
hand edit is refused as a conflict, and an invalid file or an unknown
`version` is never rewritten. A symlinked `routing.toml` is read but not
replaced, and a directory others can write is refused. Comments are not
kept when Dash saves. Writes share the guard of every other action
(read-only mode, same-origin JSON, the write rate limit).

## Content search

The search box has two modes; the button next to it or **Alt+C** switches
(remembered per browser), **/** focuses it.

- **Title**: filters the graph by thread titles as you type, in the page.
- **Content**: finds threads by what was said or done in them: their task,
  report and Next files, and a project's `PROJECT.md`, `TASKS.md` and
  `MEMORY.md`; with `memex` turned on, agent transcripts and memories too.
  Results list the thread or project, the source, the time and a
  highlighted snippet; matching nodes light up in the graph and a click
  opens the panel.

Content search runs only on Enter or after a 400 ms pause with 3+ characters.
The file index lives in memory and is refreshed by mtime on search, never in
the background, so an idle dashboard costs nothing more. memex runs lexical
searches only, one process at a time (a newer search cancels the older one),
with a 2 s limit, a per-query cache and a rate limit. Transcript hits are
mapped to threads by the live pane's session, then by working directory (a
thread's worktree or folder, a project folder); hits from a project's repo
show under the project, others are dropped. Add-ons (voice) can call
`hd.search(text, { mode: "content" | "title" })`.

Transcript search is **opt-in** (`--memex memex`) because `memex search`
first ingests the transcripts written since its last run. Warm, a search
costs ~0.1 s and ~50 MB; after a backlog it was measured at 6.7 s, 8 s of CPU
and 670 MB, which the service's `CPUQuota=25%` / `MemoryMax=256M` turn into
timeouts or an OOM kill. With `auto_index_on_search = false` in
`~/.memex/config.toml` (and memex's own indexing keeping the index fresh),
searches stay read-only and fast.

## FAQ

**Is there authentication?**
Not yet. herdr dash binds to `127.0.0.1` by default. It shows task text,
reports and live pane screens, and it can prompt your agents, so only expose
it (`--addr 0.0.0.0:8791`) on a network you trust, such as a tailnet or a
LAN behind your router. Use `--read-only` if you want a view-only dashboard.

**Does it slow my agents down?**
No. One collector serves every tab. It stats transcripts instead of reading
them, reads pane screens only while a panel is open, and asks `gh` only
about branches without a recorded PR. The systemd unit runs it at `Nice=10`
with a 25% CPU cap.

**Which agents does it understand?**
Whatever herdr runs: Claude Code, Codex and opencode threads all show up.
Last-activity times are sharper for Claude Code and Codex, whose transcripts
it can stat.

**How do I retake the screenshots?**
`make screenshots` runs the demo and drives it with Playwright into
`docs/screenshots/`; ffmpeg, if installed, shrinks the PNGs and encodes
`hero.webp`. The demo data lives in `demo/gen.mjs` (`node demo/gen.mjs`
regenerates it).

## Development

```sh
make check
```

Runs `go vet`, `node --check`, `go test`, and the Playwright E2E in `e2e/` against the
fixtures in `testdata/` and the demo, with stubbed `herdr-projects`, `herdr`
and `gh`. It asserts the API, sanitization, SSE, the page (graph, strip,
panels, filters, phone layout), the exact `herdr-projects` command each
action runs, that injection attempts, GET, non-JSON and cross-origin writes
are refused, the rate limit, that nothing outside the allow-list ran, and
that the demo names nothing real (no home paths, emails, IPs, real orgs or
real project names). `go test` runs the prompt parser on screens taken
from real Claude Code, Codex and opencode panes (`testdata/prompts/`);
`e2e/prompts.test.mjs` drives the cards, the exact keys, the prompt-cleared
check and the coordinator path; `e2e/prompt-keys.test.mjs` drives the
window's keyboard, typed answers, multi-select, tabs, amend, plan approval
and previews on screens taken live from Claude Code; `e2e/prompt-stale.test.mjs`
checks that answered or vanished prompts leave the windows and the strip; `e2e/windows.test.mjs` drives the dialog and
thread windows (several at once, drag, tray, Esc, Alt+W, reload, phone
sheets) and the answer confirmation on 76-column Claude Code and Codex
screens; `e2e/minall.test.mjs` drives Minimise all / Restore all. `e2e/voice.test.mjs` drives voice with a mocked
`SpeechRecognition`, Chromium's fake microphone and a fake Workers AI:
dictation, the commands, the confirmations, the intent fallback and that the
token never reaches the page. `e2e/usage.test.mjs` runs the usage strip
against fixture credentials and sessions and a stub provider server: the
request shape, caching, timeouts, disabled and unavailable states, and that
no credential reaches the page, the API or the log. Screenshots and the API snapshot land in
`e2e/artifacts/`; `node e2e/screenshot.mjs URL DIR` screenshots a running
instance.

`make golden` (part of `make check`) is the cross-binary golden suite: it
generates fictional projects roots covering every thread state, inbox kind,
routine, profile and malformed file it could think of, runs the Rust
herdr-projects 0.2.35 binary and `internal/projects` on them with the same
stub herdr, and requires the same bytes (TOML parser error wording aside).
It finds the binary in `HP_RUST_BIN`, else the installed herdr plugin, and
skips with a message when there is no 0.2.35 build. `HP_RUST_BIN_OLD`
adds a report of where another Rust build differs. Results land in
`e2e/artifacts/golden/`; `e2e/readmodel.test.mjs` checks that Dash shows
the same state with `--read-model go` as with the CLI.

## License

[MIT](LICENSE) © 2026 0xArchiviste

## Install as a herdr plugin

```sh
herdr plugin install 0xArchiviste/herdr-dash
```

The install builds the binary with `go build` (Go 1.26 on PATH). Then run the
actions *herdr dash: start*, *open*, *status* or *stop* (e.g.
`herdr plugin action invoke open --plugin 0xarchiviste.herdr-dash`). Put flags such as
`HERDR_DASH_ADDR=0.0.0.0:8791` or `HERDR_DASH_ARGS=--read-only` in
`$(herdr plugin config-dir 0xarchiviste.herdr-dash)/env`, and touch `autostart`
in that directory to start the dashboard with herdr. If you already run it as
the systemd service (`make install`), the actions detect it and leave it alone.
