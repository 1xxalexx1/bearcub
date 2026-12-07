# bearcub — spec

A terminal UI that unifies the coding agents already installed on the machine
(Claude Code, Codex, Mistral Vibe, Gemini/Antigravity, OpenCode, Hermes, ...)
behind one nicer interface, with one place to manage their system prompts,
skills and MCP servers, and herdr-style multi-pane layouts.

bearcub is a **front-end and config manager, not an agent**. It never talks to a
model provider itself. Every model request is made by the real, unmodified
vendor CLI running as a child process under the user's own login.

Working name: `bearcub` (a gathering of agents). Rename freely.

## 1. Goals

1. One TUI to start, watch, and switch between sessions of any installed agent.
2. A good-looking, keyboard-driven chat view for agents whose own UI is poor
   (Mistral Vibe is the motivating case).
3. Multiple panes/tabs/workspaces running agents side by side (herdr-like).
4. A single source of truth for system prompts / instruction files, skills,
   and MCP server definitions, synced out to each agent's native config.
5. API-key presets (OpenCode Zen, OpenCode Go, OpenRouter for now) so an
   agent can be launched against a pay-per-use/API provider in one keypress.
6. Zero ToS exposure: no subscription credential handling, no direct API
   calls from bearcub, no modified binaries.

## 2. Non-goals

- Not a model router, proxy, or API client. bearcub may hold user-supplied API
  keys (see §4.4) but only ever hands them to an agent CLI; it never makes a
  model request itself.
- Not a replacement agent loop. bearcub does not implement tools, edits, or
  permissions logic — the underlying agent does.
- Not hosted / multi-user. Local, personal, single-user.
- No bundling or redistributing vendor CLIs. The user installs them.
- No cloud sync of anything in v1.

## 3. ToS constraints (hard rules)

Researched 2026-11-29. See `docs/tos.md` for quotes and sources. Summary of
what keeps bearcub compliant:

| Rule | Why |
|---|---|
| Spawn the **unmodified** vendor binary (`claude`, `codex`, `vibe`, ...) | Anthropic: "The Claude Code binary must not be modified." Signing in to the unmodified binary with your own subscription is explicitly allowed. |
| Never read, copy, store, refresh, or forward OAuth tokens / session files | Anthropic: developers "may not collect, store, or intermediate Claude.ai credentials or session tokens". Google: using CLI OAuth from third-party software is a violation. |
| Login always happens inside the vendor CLI's own flow | Anthropic: "sign-in ... must complete through Anthropic's own flow." |
| Never call provider HTTP APIs directly, never use vendor SDKs with subscription auth | That is exactly the "third-party harness" pattern that got OpenClaw users blocked/banned. |
| API keys (user's own, from the provider's console) are fine, but only passed to an agent CLI via env/config | API-key auth is the route vendors point third-party tools to. bearcub still never calls the API itself. |
| No Claude Agent SDK / ACP adapters built on it for subscription use | Anthropic's Feb 2026 wording names the Agent SDK as not permitted with consumer OAuth outside their products. Use the `claude` binary itself. |
| Personal, ordinary, individual usage; no reselling, no hosted service | Subscription limits assume "ordinary, individual usage". Commercial distribution with Claude Code preinstalled needs Commercial Terms. |
| Don't use vendor names/logos as bearcub's branding | Trademark / Anthropic's naming guidance. |

Anything that would break one of these rules is out of scope, full stop.

## 4. Architecture

```
┌─────────────────────── bearcub (Go, Bubble Tea) ────────────────────────┐
│  UI layer: workspaces → tabs → panes, chat view, config manager        │
│  ─────────────────────────────────────────────────────────────────────│
│  Session layer: one Session per pane, backend-agnostic event stream    │
│  ─────────────────────────────────────────────────────────────────────│
│  Backends (adapters), one per agent, choose a transport:               │
│    • PTY      — run the agent's own TUI inside a terminal pane         │
│    • ACP      — JSON-RPC over stdio (vibe-acp, gemini --acp, ...)      │
│    • Native   — the CLI's official structured mode                     │
│                 (claude -p --output-format stream-json,                │
│                  codex app-server / codex exec --json)                 │
│  ─────────────────────────────────────────────────────────────────────│
│  Config layer: canonical store (~/.config/bearcub) → per-agent writers  │
└────────────────────────────────────────────────────────────────────────┘
          │ spawns (child processes, user's own env & login)
          ▼
   claude   codex   vibe / vibe-acp   gemini/agy   opencode   hermes
```

### 4.1 Transports

- **PTY (universal fallback).** Every agent works on day one: bearcub embeds a
  terminal emulator (see §6 candidates; `creack/pty` for spawn) and
  renders the agent's real TUI inside a pane. This is the herdr mode.
- **ACP (preferred for "nicer UI").** Agent Client Protocol over stdio, using
  only the vendor's own official ACP entrypoint (e.g. Mistral's `vibe-acp`).
  bearcub renders messages, tool calls, diffs, and permission prompts itself.
  This is how Vibe gets a better face.
- **Native structured mode.** For agents without first-party ACP, use their
  official machine-readable mode (`claude -p --output-format stream-json
  --input-format stream-json`, `codex app-server`). Still the unmodified
  binary, still its own auth.

Each adapter declares which transports it supports; the user picks per pane,
with a sensible default.

### 4.2 Session model

```
Workspace (a project dir) ─┬─ Tab ─┬─ Pane: Session(agent=vibe, transport=acp)
                           │       └─ Pane: Session(agent=claude, transport=pty)
                           └─ Tab ─── Pane: shell
```

- A `Session` exposes a common event stream: `Message`, `ToolCall`,
  `ToolResult`, `PermissionRequest`, `Diff`, `Status`, `Exit`.
- PTY sessions only emit raw terminal output + `Status`/`Exit`.
- Sessions survive tab switches; layouts persist per workspace.
- Agent state indicator per pane (idle / working / waiting for permission /
  done / errored), like herdr's status badges.

### 4.3 Config manager

Canonical store under `~/.config/bearcub/`:

```
~/.config/bearcub/
  config.toml            # bearcub settings, keybinds, theme, enabled agents
  prompts/               # shared instruction fragments (markdown)
  skills/<name>/SKILL.md # canonical skills
  mcp.toml               # canonical MCP server list
  profiles/<agent>.toml  # per-agent overrides: which prompts/skills/mcp
```

Writers translate canonical config to each agent's native location
(examples, verify per version):

| Agent | Instructions | Skills | MCP |
|---|---|---|---|
| Claude Code | `~/.claude/CLAUDE.md` | `~/.claude/skills/` | `~/.claude.json` / `.mcp.json` |
| Codex | `~/.codex/AGENTS.md` | `~/.codex/skills/` | `~/.codex/config.toml` |
| Mistral Vibe | `~/.vibe/AGENTS.md` | vibe skills dir | `~/.vibe/config.toml` |
| Gemini/Antigravity | `GEMINI.md` | extensions | `settings.json` |
| Hermes | profile `SOUL.md` / config | hermes skills dir | hermes config |

Rules for writers:
- **Never touch auth fields or credential files.** Writers only edit the
  sections they own.
- Show a diff and require confirmation before writing.
- Back up the original file first; support `bearcub config restore`.
- Import mode: read existing per-agent config into the canonical store so the
  user doesn't start from zero.
- Drift detection: show when an agent's native config was edited outside bearcub.

### 4.4 API-key provider presets

A **provider preset** is a named recipe: which agent CLI to launch, which
provider/model to select in it, and which env var carries the key. Picking a
preset when opening a pane launches that agent with the key injected.

Initial presets (env var names and provider ids per current docs; verify
against each CLI version and record in `docs/agents/opencode.md`):

| Preset | Agent | Provider id / model prefix | Key env var | Notes |
|---|---|---|---|---|
| `opencode-zen` | `opencode` | `opencode` (`opencode/<model>`) | `OPENCODE_API_KEY` | Pay-per-use. Key from opencode.ai. |
| `opencode-go` | `opencode` | `opencode-go` (`opencode-go/<model>`) | `OPENCODE_API_KEY` | Fixed subscription, billed separately; a Zen-only key may not grant Go. |
| `openrouter` | `opencode` | `openrouter` (`openrouter/<vendor>/<model>`) | `OPENROUTER_API_KEY` | Later: also expose to Vibe (custom provider) and Claude Code (base URL override) if each CLI supports it. |

Key handling rules:
- Keys are stored in the OS keyring (Secret Service on Linux, via the Go
  keyring library in §6), keyed by preset name. Alternative: the preset references
  an env var the user already exports (`key = "env:OPENROUTER_API_KEY"`).
- Keys never go into `config.toml`, the canonical config store, logs, crash
  reports, or any agent's native config file written by bearcub. They exist
  only in the child process environment.
- UI masks keys (`sk-or-…a1b2`) and offers set / replace / delete / test.
  "Test" means launching the CLI and checking it starts authenticated, not
  bearcub calling the API.
- Presets are data (`~/.config/bearcub/presets.toml`), so adding a provider
  later is a new entry, not new code, unless the CLI needs a special flag.

```toml
# ~/.config/bearcub/presets.toml
[[preset]]
name = "openrouter"
agent = "opencode"
model = "openrouter/anthropic/claude-sonnet-5.5"   # default, overridable
key_env = "OPENROUTER_API_KEY"
key = "keyring"            # or "env:OPENROUTER_API_KEY"
```

Subscription-login agents (Claude Code, Vibe) keep working without any
preset: their default launch uses whatever login the CLI already has.

## 5. UI

- Layout: left sidebar (workspaces, sessions with status), main area (panes),
  bottom bar (mode, keys, agent/model, cost/limits if the CLI reports them).
- Chat view for ACP/native sessions: markdown rendering, collapsible tool
  calls, inline diffs, permission prompts as modal with clear allow/deny.
- Prefix-key model like tmux/herdr (default `Ctrl-a`), plus a command palette
  (`Ctrl-a :` or `Ctrl-p`).
- Config manager screen: tree of prompts/skills/MCP, per-agent checkboxes,
  diff preview, apply.
- Themeable; ship one good default dark theme.

## 6. Tech stack

Chosen: Go, with Bubble Tea for the TUI. The terminal emulator is
`tuios.dev/vt` (chosen in M1, see §8).

- Go, `github.com/charmbracelet/bubbletea` (+ `lipgloss`, `bubbles`) for the TUI.
- PTY spawn via `github.com/creack/pty`.
- Terminal emulation: `tuios.dev/vt` v0.3.3 (chosen in M1, see §8). Other
  candidates: `taigrr/bubbleterm` (wraps x/vt, so not used),
  `charmbracelet/x/vt` (replaced, see §8).
- TOML: `github.com/npikall/toml-edit` for all reads and writes. Format
  preserving: comments, blank lines, indentation, and untouched values stay
  byte for byte through `Set`/`Insert`/`Delete`. MIT, no runtime deps, passes
  toml-test for TOML 1.0 and 1.1. It is a young project (0 stars at time of
  writing), so pin the version and keep round-trip tests on our config files.
- JSON via the standard library `encoding/json`.
- ACP: hand-rolled JSON-RPC over stdio (no Go ACP crate is assumed).
- Agent detection via `$PATH` lookups + `--version`.
- API-key storage via the OS keyring (Secret Service on Linux), e.g.
  `github.com/zalando/go-keyring`. Keys never go into config files.

## 7. Milestones

Each milestone is a small shippable slice. Don't start the next until the
current one runs.

- **M0 — skeleton.** Go module, Bubble Tea app loop, quit key, agent
  detection screen listing installed agents + versions.
- **M1 — one PTY pane.** Launch any detected agent in a single PTY pane,
  forward input, render output, resize correctly.
- **M2 — panes & tabs.** Split/close/focus panes, tabs, per-workspace layout
  persistence, status badges.
- **M3 — Vibe via ACP.** Native chat view for `vibe-acp`: messages, tool
  calls, permission prompts. The motivating feature.
- **M4 — API-key presets.** Keyring storage, key management screen,
  `opencode-zen` / `opencode-go` / `openrouter` presets launching `opencode`
  in a pane.
- **M5 — config manager (read-only).** Import existing prompts/skills/MCP
  from installed agents, show them unified.
- **M6 — config manager (write).** Canonical store → per-agent writers with
  diff, confirm, backup, restore.
- **M7 — more structured backends.** Claude stream-json, Codex app-server,
  Gemini/Antigravity ACP, OpenCode's structured mode.
- **M8 — polish.** Command palette, themes, session history/resume via each
  CLI's own resume flags.

## 8. Open questions

Resolved items are kept as a one-line answer with a pointer. Open items are
listed last.

- ~~Terminal emulator library.~~ **Resolved:** `tuios.dev/vt` behind the
  `internal/pty` `Emulator` interface (x/vt mis-parses UTF-8 in OSC titles).
  See `docs/features/pty-pane.md`.
- ~~Slash commands in the chat view.~~ **Resolved:** ACP panes list the agent's
  advertised commands; Claude panes show none. See `docs/features/chat-input.md`.
- ~~Reuse herdr for the pane layer.~~ **Resolved:** built our own pane layer
  (`internal/layout`, `internal/pty`). See `docs/features/split-panes.md`.
- ~~OpenRouter presets for Vibe / Claude Code.~~ **Resolved:** presets take
  generic `env` extras plus `--model` for claude. Provider compatibility is
  unverified. See `docs/features/api-key-presets.md` and `docs/agents/claude.md`,
  `docs/agents/vibe.md`.
- Open: does OpenCode Go need a separate key from Zen, or the same key with a
  Go subscription attached? Docs conflict.
- Open: Gemini CLI was replaced by Antigravity CLI (June 2026). Check its
  current ACP story and terms before writing that adapter.
