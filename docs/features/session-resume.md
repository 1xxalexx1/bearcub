# Resume the last session (M8)
Status: working for PTY (`--continue` through the picker and palette) and for claude stream-json (`--continue`); ACP session list and load implemented and tested on the fake agent only. Nothing here was run against a real agent with a real session. Flags and shapes are UNVERIFIED where marked.

What it does: Starts an agent in its own "continue" mode instead of a fresh session. bearcub only passes the flag the CLI itself documents. It never picks a session file, reads a session store, or touches auth.

## Three ways

1. **PTY, "resume last"** (picker row `<agent> · resume last`, palette `resume <agent> last session`). Runs the agent with the registry `ResumeArgs`:
   - claude: `claude --continue` (the most recent conversation in the current folder).
   - vibe: `vibe --continue` (the same idea for vibe).
   - hermes: `hermes --continue` (the most recent session; `hermes --help` lists `--continue [SESSION_NAME]`, "Resume a session by name, or the most recent if no name given").
   The rows appear only for agents that have `ResumeArgs` in `internal/agents/registry.go`. Behaviour of the flags at runtime is UNVERIFIED. The pane is saved as a plain PTY pane, so a restore starts a fresh session (gap).
2. **claude stream-json, "resume claude chat (last session)"** (palette, in a new split or this pane). Starts `claude -p --input-format stream-json --output-format stream-json ... --continue` (`claudejson.Options.Continue`). Later restarts of that pane use `--resume <session_id>`, as before. UNVERIFIED against the real CLI.
3. **ACP, "resume <agent> chat…"** (palette, for each agent with an ACP binary). Lists the sessions the agent has for the current folder, then loads the one you pick.
   - `resume <agent> chat…` starts the agent's ACP binary, runs `initialize`, and calls `session/list` with the folder as `cwd`. The folder is the active tab's directory (the start directory unless the tab has its own; see `features/tabs.md`). It then stops the agent again. No prompt is sent. The palette lists the sessions as `resume <agent> chat: <title>` with the update time on the right. Enter on one opens the session in a new split.
   - The listed agent must advertise `agentCapabilities.loadSession` and `agentCapabilities.sessionCapabilities.list`. Otherwise the notice says which one is missing and nothing is listed.
   - The chat pane starts with `initialize` and `session/load` (`sessionId`, `cwd`, `mcpServers: []`) instead of `session/new`. The history comes back as `session/update` events and shows in the transcript like live output.
   - UNVERIFIED shapes (from the ACP draft, not from a real agent): `session/list` params `{cwd, cursor?}`; result `{sessions: [{sessionId, cwd, title?, updatedAt?}], nextCursor?}`; `session/load` result `{modes?, configOptions?}`. Pages are followed up to 20.
   - Client-side filter: bearcub keeps only sessions whose `cwd` equals the folder it asked for (cleaned paths, with symlinks resolved on both sides). A session that reports no `cwd` is kept, since the agent was asked for that folder. Titles are sanitized at ingestion (see `features/acp-client.md`).
   - Hermes advertises `loadSession: true` and `sessionCapabilities.list` in its `initialize` answer (verified by hand, see `docs/agents/hermes.md`), so its entry should appear. Vibe's answer was not checked for these, so its entry may say the capability is missing.

## Limits and rules
- bearcub never resumes a session on its own at start. Only the user's choice (picker row, palette entry) starts a resume. Auto-resume after a usage limit is separate (`docs/features/auto-resume.md`) and uses the same registry flags.
- A resume that finds no session in the folder is the agent's own answer (for PTY agents bearcub cannot see it). For ACP the list is empty and the notice says so.
- Nothing about sessions is saved by bearcub beyond what the workspace already keeps.

## Key files
- `internal/agents/registry.go`: `ResumeArgs` (claude, vibe, hermes)
- `internal/ui/model.go`: `pickRow.resume`, `pickRow.session`, picker rows (`pickerRowsWith`), `launchRow` (resume and session branches)
- `internal/ui/resume.go`: `sessionsListCmd` (probe), `handleSessionsListed`, `chatResumeCmd`, palette session entries, `launchResumeSession`
- `internal/ui/backend.go`, `internal/ui/claudechat.go`: `claudeLaunch.continueLast`, `Options.Continue`
- `internal/ui/palette.go`: `paletteLabel`, `rowCommands`, `launchCommands` (resume entries), listing mode
- `internal/acp/client.go`: `ListSessions` (pages), `LoadSession`, `CanListSessions`; `internal/acp/protocol.go`: `SessionCapabilities`, `SessionInfo`, `ListSessionsResult`, `LoadSessionResult`
- `internal/acp/session_test.go`: list cursor and cwd, load params, relative cwd refused, capability read
- `internal/acp/ingest_test.go`: session list filters other cwds and sanitizes titles (fake agent)
- `internal/ui/resume_test.go`: PTY resume flag args, claude `--continue` through the palette, ACP list then load (fake agent), ACP without list
- `internal/ui/chat_test.go`: fake ACP agent answers `session/list` and `session/load` when `resumable` is set

## Known gaps
- Restored panes do not resume: the workspace keeps only the agent, so a restore starts fresh.
- Session pickers for PTY agents are not shown; the agent's own picker (`claude --resume` with no id) is not used.
- No session list for claude or vibe in the palette (only the flag).
- Tests use the fake agent, never a real session. No prompt was sent to any agent for this feature.
