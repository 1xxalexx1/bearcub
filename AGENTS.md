# AGENTS.md

Instructions for any coding agent working in this repo. Read this first, then
`docs/README.md`. You are not expected to know anything else about the
project; the docs are written so you don't have to.

## What this is

bearcub is a Go TUI (Bubble Tea) that runs the user's installed coding agents (Claude
Code, Codex, Mistral Vibe, ...) as child processes and gives them one nicer
interface, multi-pane layouts, and a unified manager for system prompts,
skills, and MCP servers. Full design: `SPEC.md`.

## Hard rules (ToS — never break these)

1. Only spawn the **unmodified** vendor CLI binaries. Never patch, wrap
   internals of, or bundle them.
2. Never read, copy, store, refresh, or forward credentials, OAuth tokens, or
   session/auth files of any agent. Config writers must skip auth fields.
3. Never call a model provider's HTTP API or SDK from bearcub. User API keys
   (provider presets, `SPEC.md` §4.4) live only in the OS keyring or an env
   var reference and are passed only to the child agent process's
   environment: never written to config files, logs, or source.
4. No Claude Agent SDK, and no third-party ACP adapters built on it. Use only
   each vendor's own official CLI entrypoints/modes.
5. Login happens inside the vendor CLI, never in bearcub.

If a feature request needs any of the above, stop and flag it. Background:
`docs/tos.md`.

## The docs directory is mandatory

`docs/` is the project's memory. It must describe the **current** state of
the code, not the plan.

- `docs/README.md` — index + project status table. Update the status table
  whenever a feature changes state.
- `docs/architecture.md` — how the code is actually laid out right now
  (modules, data flow). Update when you add/move modules.
- `docs/features/<feature>.md` — one file per feature: what it does, status
  (`planned` / `in progress` / `working` / `broken`), how to use it, key files,
  known gaps. Create it when you start a feature, update it when you finish.
- `docs/tos.md` — compliance notes and sources. Update if a vendor's terms
  change.
- `docs/agents/<agent>.md` — per-agent adapter notes: binary name, versions
  tested, transports, config file paths, quirks.

A change that alters behavior without updating the matching doc is not done.
Prefer short, factual docs over long ones. Don't document things that don't
exist yet as if they do.

## Working conventions

- Build in small vertical slices following the milestones in `SPEC.md` §7.
  Get one thing running before starting the next.
- Keep app state separate from rendering. Rendering never does I/O.
- Before calling work done: `gofmt -l .` (must print nothing), `go vet ./...`,
  `GOOS=windows go vet ./...`, `go test ./...`, and actually run the TUI for UI changes. Report real results.
- For UI changes, `scripts/smoke.sh` is an optional end-to-end run in tmux with fake agents (README "Testing").
- Adding a module: prefer what's already in `go.mod` and the standard library;
  note new deps and why in the PR/commit message.
- TOML is read and written through `github.com/npikall/toml-edit`. Don't
  splice config text by hand.
- Config writers must show a diff, back up the original, and never touch
  sections they don't own.
- Commits: small, imperative subject lines. Don't commit secrets or local
  agent config dumps.

## Layout

```
SPEC.md        design spec (target state)
AGENTS.md      this file
CLAUDE.md      points here
docs/          current state, per-feature docs
go.mod         Go module github.com/1xxalexx1/bearcub
cmd/bearcub/     entrypoint (main.go)
internal/agents/  agent registry + detection (LookPath, --version)
internal/pty/     PTY child process (creack/pty) + terminal emulator behind an interface
internal/copymode/ copy mode state for a PTY pane (pure: cursor, view, selection, search, yank text; no I/O)
internal/layout/  pane tree and geometry: split, close, rects, neighbors, zoom (pure, no UI)
internal/agentconfig/ read-only importer of agents' instructions, skills, MCP (denylist for auth files)
internal/canon/    canonical store (~/.config/bearcub): prompts, skills, mcp.toml, profiles; import.go (Import), profile.go (SetInProfile)
internal/configcli/ `bearcub config` command line (Run; drives agentconfig, canon and configwrite)
internal/keycli/   `bearcub key` command line (Run; list, set, delete, test for presets)
internal/notify/   [notify] config (pure: Config, Parse, per-pane Limiter, notify-send Args)
internal/configwrite/ per-agent writers: plan, diff, backup, apply, restore, drift; shared.go (helpers for configcli and the pane)
internal/acp/      ACP JSON-RPC client over a child's stdio (initialize, session/new, prompt, set_mode, session/list, session/load)
internal/claudejson/ claude -p stream-json adapter: child process on stdio, NDJSON decoder into events (not run against the real CLI yet)
internal/chat/     chat transcript state for ACP and stream-json panes (pure: Apply, ApplyClaude, no I/O)
internal/mdlite/  Markdown-lite renderer for agent messages: text + width + styles → wrapped styled lines (pure; inline.go, mdlite.go)
internal/sanitize/ shared text rules: Short/Chrome (one-line, escape sequences removed whole, control and bidi stripped, capped) for agent strings in chrome, ShortPath (paths: ~ for home, middle cut keeping the leaf), Redact (token shapes) for stderr and exports
internal/textdiff/ LCS line diff, unified hunks, secret-line masking (pure; Hunks is used by configwrite and chat tool-call diffs, Redact by configwrite and transcript export)
internal/doctor/  `bearcub doctor`: read-only checklist (agents, terminal, keyring probe, config files, notify-send, saved-layout dir); pure logic behind an injected Env, no writes, no secret reads
internal/conductor/ `bearcub conductor`: role-based agent orchestration (config/adapters/planner/wizard pure; git, runner, cli unix-only; see docs/features/conductor.md)
internal/presets/  API-key preset parsing, validation, env resolution (launched from the picker by internal/ui/presetlaunch.go)
internal/workspace/ saved tab/split layout per working directory under $XDG_CONFIG_HOME/bearcub/workspaces (toml-edit; no output, prompts or secrets)
internal/resume/     usage-limit detection and resume timing for auto-resume (pure; reads [resume] from config.toml, see docs/features/auto-resume.md)
internal/safefile/ ReadFile for config-ish files: follows symlinks; refuses a FIFO/device/socket/directory and a file over 1 MiB (shared by resume, ui config readers, presets, canon, workspace, doctor)
internal/secrets/  secret Store interface + OS keyring impl
internal/ui/      Bubble Tea model (tabs in model.go/tabs.go, badges in badge.go, save/restore/quit in persist.go), key mapping, pane commands, frame composition, lipgloss view, chat panes (chat.go, chatview.go, backend.go: ACP and claude backends, claudechat.go: stream-json pane), command palette (palette.go: command registry, filter, overlay), API-key preset launches (presetlaunch.go), resume last session (resume.go), themes (theme.go: Theme, built-ins, NO_COLOR, config theme key), config manager pane (config.go: state, keys, I/O commands; configview.go: rendering), session sidebar (sidebar.go)
```
