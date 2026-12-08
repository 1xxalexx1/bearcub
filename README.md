# bearcub

A terminal UI that runs the coding agents you already have installed (Claude
Code, Mistral Vibe, Hermes, Codex, ...) side by side in panes and tabs, gives
Vibe a native chat view over ACP, and manages their instructions, skills and
MCP servers from one place.

bearcub is a front end, not an agent. It only spawns the unmodified vendor
CLIs under your own login and never talks to a model provider itself. See
[`docs/tos.md`](docs/tos.md).

Status: early. What works and what doesn't is tracked in
[`docs/README.md`](docs/README.md).

Platforms:

- Linux: developed and tested. API keys use the Secret Service keyring.
- macOS: builds and runs the unit tests in CI; not tried interactively. API keys use the macOS Keychain (via go-keyring). With `desktop = true` desktop notifications use `/usr/bin/osascript` (not tried on a Mac yet); `bearcub doctor` warns only if neither osascript nor notify-send is found. The bell notification works everywhere.
- Windows: not supported. `bearcub` on Windows prints that message and exits 1; use WSL.

## Build

Needs Go 1.27 (the `go` command fetches it automatically if you have an
older one with toolchain downloads enabled).

```
go install github.com/1xxalexx1/bearcub/cmd/bearcub@latest   # puts bearcub in $(go env GOPATH)/bin
```

Releases: pushing a tag `v*` makes `.github/workflows/release.yml` build
`bearcub-linux-amd64` and `bearcub-linux-arm64` (CGO off), and attach them
plus a `SHA256SUMS` file to a GitHub release.

Or from a checkout:

```
go build -o bearcub ./cmd/bearcub
./bearcub            # TUI; restores this directory's saved layout
./bearcub --fresh    # TUI, ignore the saved layout
./bearcub --layout pair   # TUI, start with the named layout `pair` (docs/features/layouts.md)
./bearcub --help
```

## Quick start

```
go install github.com/1xxalexx1/bearcub/cmd/bearcub@latest   # or build a checkout, see Build
cd ~/projects/some-repo
bearcub                  # opens a picker pane: j/k move, enter starts an agent
```

- The picker lists the agents it finds on PATH; missing ones sit below a divider.
- `ctrl-a |` splits the pane side by side. The new pane is another picker.
- `ctrl-a ?` lists every key. `ctrl-a :` opens the command palette.
- `ctrl-a q` quits and saves this directory's layout. The next `bearcub` here restores it.

## Keys

Everything goes through the prefix, `ctrl-a` by default (set `prefix` in config.toml; `docs/features/keys.md`):

| Keys | Action |
|---|---|
| `ctrl-a \|` / `ctrl-a -` | split side by side / stacked |
| `ctrl-a h j k l` | move focus |
| `ctrl-a H J K L` | grow the focused pane left / down / up / right (moves the divider 5%) |
| `ctrl-a =` | equalise the splits of the tab |
| `ctrl-a z` / `ctrl-a x` | zoom / close pane (a running pane asks `y` first) |
| `ctrl-a c n p 1-9` | new / next / previous / jump to tab |
| `ctrl-a ,` / `ctrl-a &` | rename / close tab |
| `ctrl-a <` / `ctrl-a >` | move the tab left / right (its number follows) |
| `ctrl-a {` / `ctrl-a }` | swap the focused pane with the previous / next pane (layout order) |
| `ctrl-a !` | break the focused pane out into a new tab (the session keeps running) |
| `ctrl-a R` | toggle auto-resume after usage limits for this pane |
| `ctrl-a r` | restart the focused pane's agent in place (same agent and preset; asks `y` first when it is running) |
| `ctrl-a a` | jump to the oldest pane that needs attention (waiting, limited, or an unseen done/error) |
| `ctrl-a s` / `ctrl-a S` | show or hide the session sidebar / focus it (`j`/`k` move, `enter` jump, `x` close pane, `r` rename tab, `esc` back; `docs/features/sidebar.md`) |
| `ctrl-a C` | config manager pane: canonical store tree, import, plan, apply (asks y), backups, drift (`docs/features/config-manager.md`) |
| `ctrl-a q` | quit (saves the layout; asks `y` first when agents are live) |
| `ctrl-a ctrl-a` | send a literal ctrl-a |
| `ctrl-a :` / `ctrl-p` | command palette (`ctrl-p` in a picker, chat, config or presets pane; in a PTY pane it goes to the agent, and in the presets pane not while a key is being typed) |
| `ctrl-a [` | scrollback: copy mode on the focused agent pane (`k`/`j`, `/` search, `v` select, `y` yank, `q` leave; `docs/features/scrollback.md`) |
| `ctrl-a b` | broadcast one prompt to the idle chat panes and the checked terminal agent panes of this tab (checklist; terminal agents need a y/n; `docs/features/broadcast.md`) |
| `ctrl-a ?` | help overlay: every key binding, the config file and the sections in use (`docs/features/help-overlay.md`) |

## Features

### Auto-resume

When an agent hits a usage or rate limit, bearcub can wait for the reset and type
`continue` into it, once. It never switches accounts or keys, retries early, or
works around a limit. Turn it on with `[resume] enabled = true`, or per pane
with `ctrl-a R`. A running terminal agent gets the message only after its screen
has been still for 5 seconds with no y/n or choice prompt; spend caps never
resume. The palette's `auto-resume: pause all` holds every resume in the session
until `auto-resume: resume all` (not saved; a fresh start is unpaused). The palette's
`auto-resume history` lists this session's last 200 events (memory only). Limit
wording is not yet seen in a live limit: see `docs/features/auto-resume.md`.

### Limit check

`bearcub limit-check` runs the same limit detection on text you give it (a captured
screen, a final message, an error) and says what auto-resume would do. It launches
nothing and types nothing. See `docs/features/limit-check.md`.

### Picker

`j`/`k` and `enter` start an agent. Besides the found agents, the picker lists
`<agent> · resume last`, `<agent> · preset <name>` (an API-key preset, shown only when the
agent is found; the key goes only to the child), and from the palette `resume <agent> chat…` (ACP
sessions for this folder). See `docs/features/session-resume.md`,
`docs/features/api-key-presets.md` and `docs/features/agent-detection.md`.

### Chat panes

`enter` sends, `alt+enter` newline, `shift+tab` cycles modes, `esc` cancels a
turn. In an ACP chat, `/` lists slash commands, `@` lists project files, and
`@path` attaches a file to the prompt. Palette `export chat transcript` writes
the focused chat to `$XDG_DATA_HOME/bearcub/transcripts/` as Markdown. See
`docs/features/chat-input.md` and `docs/features/transcript-export.md`.

### Tabs and directories

Each tab has a working directory, set with palette `new tab in directory…` or
`set tab directory…`. New panes start there; running panes keep theirs. It is
saved with the layout. See `docs/features/tabs.md`.

### Palette

`ctrl-a :` works everywhere (`ctrl-p` in a picker, chat, config or presets pane). Besides the key
commands it has `toggle mouse`, `theme: default|light|mono` (both not saved),
`rescan agents`, and `copy last agent reply` / `copy last code block`. See
`docs/features/command-palette.md`.

### Presets

`$XDG_CONFIG_HOME/bearcub/presets.toml` (default `~/.config/bearcub/presets.toml`)
names API-key presets. A key lives in the OS keyring or in an env var you export,
and goes only into the child agent's environment. The palette's `API-key presets`
pane shows each key's status (set, missing, keyring unavailable, env var unset)
and can set, delete, test or launch a preset. Keys are never shown. CLI:
`bearcub key`. See `docs/features/api-key-presets.md`.

### Layouts

Palette `save layout as…`, `open layout…` and `delete layout…` manage named
layouts; `open layout…` opens one as new tabs from any directory. From the shell:
`bearcub --layout NAME` and `bearcub layout list|show|delete`. Files are in
`$XDG_CONFIG_HOME/bearcub/layouts`. See `docs/features/layouts.md`.

### Conductor

`bearcub conductor` runs a spec through the agents you pick per role
(primary, reviewer, subagent), each with a model, a thinking level and
ordered fallbacks, plus a reviewer panel of extra opinions. One git worktree
per spec; the primary implements, the reviewer reads the diff. Never pushes,
never merges. See `docs/features/conductor.md`.

### Mouse

On by default: click a pane or tab label, use the wheel in chats and pickers.
Clicking a picker line moves its cursor; clicking it again starts the agent.
The wheel over an agent pane that has not asked for mouse input scrolls its
history (copy mode, `docs/features/scrollback.md`); an agent that asked gets the
events. Hold shift to select text in the terminal. See
[`docs/features/mouse.md`](docs/features/mouse.md).

## CLI

```
bearcub [--fresh | --layout NAME]                     # the TUI (--fresh ignores the saved layout; --layout starts with a named one)
bearcub --help                                        # every command and flag
bearcub --version                                     # bearcub version, commit and Go version (also: bearcub version)
bearcub config import|show|plan|apply|restore|drift   # unified agent config
bearcub key list|set|delete|test                      # API-key presets (OS keyring)
bearcub doctor [--json]                               # read-only setup check; exit 1 on a failed check (docs/features/doctor.md)
bearcub layout list|show NAME|delete NAME             # named layouts (docs/features/layouts.md)
bearcub limit-check --agent NAME [--mode pty|message|error] [FILE]   # what auto-resume would do with captured text (docs/features/limit-check.md)
bearcub conductor setup|show|plan|run|status         # role-based agent orchestration (docs/features/conductor.md)
```

`apply` always shows the diff, asks first, and backs up what it changes;
`bearcub config restore` undoes it.

## Config

`~/.config/bearcub/config.toml` (optional):

```toml
prefix = "ctrl-a"      # the prefix key: ctrl-a..ctrl-z except ctrl-c/h/i/j/m (also not ctrl-[); ctrl-] and ctrl-\ are allowed (docs/features/keys.md)
theme = "light"        # default | light | mono (NO_COLOR forces mono); also `theme: <name>` in the palette
window_title = true    # false: bearcub never sets the terminal window title (`bearcub · <tab> · <agent>`, `● ` when a pane needs you; docs/features/window-title.md)
mouse = true           # false starts with mouse capture off (text selection works without shift); `toggle mouse` in the palette
sidebar = false        # true shows the session sidebar at start (ctrl-a s toggles it); hidden under 70 columns
sidebar_width = 24     # sidebar columns, border included, 16..40
scrollback = 5000      # history lines kept per agent pane; default 5000, 0 keeps none, max 100000 (docs/features/scrollback.md)
confirm_quit = true    # ctrl-a q asks "quit bearcub and stop N agents (M working)? y/n" when agents are live; false quits at once (docs/features/keys.md)
confirm_close = true   # ctrl-a x and the sidebar x ask y before closing a running pane; false closes at once
[notify]               # attention for panes you are not looking at; see docs/features/notifications.md
bell = true            # BEL on each notification
desktop = false        # desktop notification (title: event kind; body: agent and tab name, plus a short detail for resumed and gave_up): osascript on macOS, else notify-send
on = ["waiting", "done", "error", "limit", "resumed", "gave_up"]
# an explicit on list written before resumed and gave_up existed does not announce them: add both to get resume notifications
pty_idle_done = false  # heuristic: PTY agent idle after 20s of work counts as done
quiet_seconds = 10     # at most one notification per pane in this many seconds (0 to 3600)
focus_tracking = true  # report terminal focus; a visible pane counts as unwatched while the window is blurred
[resume]
enabled = false         # default: auto-resume new panes after usage limits (ctrl-a R toggles a pane)
message = "continue"    # one line, typed then Enter; unset, hermes gets "/retry" (it re-sends the failed turn) and the others "continue"
fallback_wait = "30m"   # wait when the output has no usable reset time; doubles each attempt, capped at 6h
max_attempts = 5        # per limit episode, 1 to 100
jitter = "60s"          # extra wait after a reset time
[[resume.pattern]]      # extra limit detectors, added to the built-in ones (optional, repeatable)
agent = "claude"        # agent name, or "*" for all
regex = "cap reached"   # case-insensitive
[[agent]]               # your own PTY agent in the picker (optional, up to 16; docs/features/custom-agents.md)
name = "aider"          # [a-z0-9][a-z0-9._-]{0,31}, not a built-in name
binary = "aider"        # on PATH, or an absolute path; a leading ~/ is $HOME; run directly, no shell
args = ["--no-auto-commits"]              # optional: literal argv on every launch
resume_args = ["--restore-chat-history"]  # optional: adds "aider · resume last"
version_args = ["--version"]              # optional: absent means no version probe
```

Details: [`docs/features/`](docs/features/).

## Testing

CI: `.github/workflows/ci.yml` runs on every push and PR to `main`: on Ubuntu gofmt, `go vet`, `go test -race` and a build, and on macOS `go vet`, tests and a build. The Ubuntu job also cross-builds for Windows (the refusing stub) and vets for FreeBSD.

### Testing a real limit screen

Without starting or typing into anything, capture the pane and ask bearcub what it
would do with it:

```
tmux capture-pane -p -t <pane> | bearcub limit-check --agent claude
```

Add `--verbose` to see each line considered and why it was rejected, and
`--exit-code` in a script (3 for a resumable limit, 4 for a spend cap). See
`docs/features/limit-check.md`.

`scripts/smoke.sh` runs bearcub end to end in a private tmux server (tmux 3.2 or
newer, and go) with fake `claude` and `hermes` scripts. No real agent is
started. It checks the picker (found and missing agents), launch, a split, a
broadcast (the bracketed paste and Enter reach the child), quit and restore from
the workspace file, and SIGTERM (exit 143, children gone). Each wait is bounded.
The first failing check prints the pane capture and exits 1; `--help` lists the
steps.

- `SMOKE_SLOW=1` adds step 5, auto-resume after a fake usage limit. It takes about
  a minute and a half, because the fake limit resets a minute or so ahead.
- `SMOKE_KEEP=1` keeps the temp dirs and prints their paths at exit.
- `SMOKE_FORCE_FAIL=step1` (or `step8`) makes that step's lookup find nothing, to
  check the FAIL path: the FAIL line and the capture are printed, exit 1.

It is not run in CI. It needs Linux with GNU coreutils (`timeout`, `date -d`,
`/proc`), tmux 3.2 or newer, bash, and go to build bearcub. It does not run on
macOS as it is.
