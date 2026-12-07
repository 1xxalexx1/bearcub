# Claude Code (`claude`)
Binary: `claude` (found at `~/.local/bin/claude` on the dev machine)
Version detected (2026-11-29): `2.1.332 (Claude Code)` via `claude --version`
Doctor compares the installed version with `resume.CheckedAgainst` (`internal/resume/version.go`): the limit wording was checked against 2.1.332. A newer install gets a doctor warning, an older one an info line (see `features/doctor.md`). Update the table entry and this line together when the wording is re-verified.
Transports tested:
- PTY: not tested. Launching it would use the user's quota, so it was not launched for M1.
- ACP / native structured mode: not tested (later milestones).
Quirks observed: none, because it was not run. Detection only.

## Config locations
Verified on the dev machine (2026-11-29) with `ls` only:
- Instructions: `~/.claude/CLAUDE.md` (user scope) and `<project>/CLAUDE.md` (project scope).
- Skills: `~/.claude/skills/<name>/SKILL.md` (158 on the dev machine).
- MCP, project scope: `<project>/.mcp.json`, `mcpServers` object. Imported by `internal/agentconfig`.
- MCP, user scope: stored in `~/.claude.json`, which also holds account and OAuth data. bearcub never opens that file (AGENTS.md rule 2), so user-scope servers are reported as skipped.

## stream-json (native structured mode)
Status: adapter in `internal/claudejson`, wired to the chat pane as `claude · chat (stream-json)`. Not run against the real CLI. Details: `docs/features/claude-stream-json.md` and `docs/features/claude-chat.md`.
Permissions (UNVERIFIED): the pane passes `--permission-prompts none`, so tools that need approval are denied rather than waiting. No `--permission-mode` on the first start. shift+tab restarts with `--resume <session_id>` and `--permission-mode` set to `acceptEdits`, `plan` or `manual` only.
Checked (2026-11-29) with `claude --version` (`2.1.332 (Claude Code)`) and `claude --help` only. No prompt was sent.
Flags listed by help and used or considered: `-p/--print`, `--input-format stream-json`, `--output-format stream-json`, `--verbose`, `--include-partial-messages`, `--replay-user-messages`, `--permission-mode` (acceptEdits, auto, bypassPermissions, manual, dontAsk, plan), `--permission-prompts` (host, none; default host), `--model`, `--session-id <uuid>`, `-r/--resume`, `-c/--continue`.
Not in help: `--permission-prompt-tool`, and any stream-json `control_request` interrupt. Interrupt (esc or ctrl-c during a turn) is SIGINT to the process group (unverified).
Quirk from help: in `-p` mode the workspace trust dialog is skipped, so only run it in trusted directories.

## Auto-resume (UNVERIFIED)

Added with `features/auto-resume.md`. Nothing below was captured from real Claude Code output yet.
- Resume flag on relaunch after an exit: `claude --continue` (registry `ResumeArgs`). `claude --help` lists `-c, --continue` as "Continue the most recent conversation in the current directory". Picker row `claude · resume last` (PTY), and palette `resume claude chat (last session)` for stream-json (`Options.Continue`). Both UNVERIFIED at runtime. Unverified: that it continues the last session in the pane's directory.
- Built-in limit detectors (`internal/resume/detect.go`). The Claude wording is checked against the strings of the installed Claude Code 2.1.332 binary (read-only `strings`, not a live limit event). The table is `TestClaude2132BinaryWording` in `resume_test.go`, with the strings line of each form in its comments. The on-screen layout is still unverified. Usage limits: "You've hit your limit", "You’ve hit your session limit", "You've hit your 5-hour limit", each optionally with " · resets 3pm" or " · resets Dec 1, 3pm" (a date more than a day away) on the same line; the apostrophe may be ASCII or curly. Spend caps, never auto-resumed: "You've hit your monthly spend limit", "You’re out of usage credits", "You're out of extra usage", "Your organization is out of usage credits.". Informational lines ("You've used 90% of your weekly limit", "Approaching weekly limit", "Your usage limit has reset") and Claude's own retries are not triggers. Fast-mode limits ("You've hit your fast limit · resets in 2h", "Fast limit reached, fast mode paused") are not triggers either: fast mode is a separate high-speed rate limit, and Claude falls back to normal speed and keeps working, so typing "continue" would start an unwanted turn. Also kept: the generic "usage limit reached" family and "Your limit will reset at <time>".
- Claude Code's own setting "Continue automatically at usage limit" (`autoContinueAtUsageLimit`, on by default) can continue a limited session by itself. bearcub's fire-time screen re-scan cancels a pending resume once the limit line is gone. Suggestion: leave bearcub's auto-resume off for `claude` panes while Claude's setting is on. Not verified on a live limit.
- Status-code lines are events only in Claude's own API error forms: `API Error: 429`, `API Error (429)` and `Request rejected (429)`, at the start of their line, with or without the `⎿` connector. Under `⎿`, and as bare lines, `HTTP 429: ...`, `Error: 429 ...` and `429 Too Many Requests` are tool output or other text, not limits (`  ⎿  Error: 429 while fetching issues`, `  ⎿  HTTP 429: API rate limit exceeded`), so they are not matched for claude (`!claude` rules in `detect.go`). A 429 in prose, JSON or a log line (`I changed the client so it handles HTTP 429 responses`, `  "code": 429,`, `status=429 backing off`) is not an event. `API Error (429), retrying in 5s` is Claude retrying by itself, not a hit. The live form of these lines is not captured.
- Family rule (guard 5, `features/auto-resume.md`): a pane is read by its agent family, not its pane name. A custom `[[agent]]` with `binary = "claude"` (for example `claude-work`) gets these rules, so a tool-result `429` line does not arm it. A custom agent that runs another binary, such as `mytool`, does not get them. A wrapper script, such as `binary = "/opt/x/claude-wrap.sh"`, gets the generic rules unless its entry says `family = "claude"` (`docs/features/custom-agents.md`); with `family = "claude"` it gets these rules. Write the family on a wrapper that runs claude, or its tool-result lines are read as other agents' output. `[[resume.pattern]]` `agent` matches the family or the agent's own name. Tests: `TestGuardCustomClaudeBinaryUsesClaudeRules`, `TestGuardCustomNameClaudeWithOtherBinaryIsNotClaude`, `TestWrapperWithFamilyClaudeReadsWithClaudeRules`, `TestWrapperWithoutFamilyReadsWithGenericRules` (`internal/ui/`). Symlinks are not followed.
- Typed resume: the configured message plus Enter, into the running TUI.
- stream-json pane: a limit on an exited process restarts claude with `--resume <session_id>` and sends the message. Unverified.

## Using an API provider (UNVERIFIED)

Presets (`docs/features/api-key-presets.md`) can run `claude` with an API key instead of the subscription sign-in. `claude --help` does not list environment variables, so the names below come from the Claude Code docs, not from the binary. UNVERIFIED on the dev machine:
- Claude Code reads `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` and `ANTHROPIC_BASE_URL` from its environment. `claude --help` (`--bare`) confirms that API-key auth there is `ANTHROPIC_API_KEY` or `apiKeyHelper`.
- Which provider endpoints are compatible with Claude Code is UNVERIFIED. Nothing here shows that OpenRouter or any other third-party endpoint works. Test a provider before relying on it.
- A preset uses `key_env = "ANTHROPIC_AUTH_TOKEN"` (or `ANTHROPIC_API_KEY`) for the key, `env = { ANTHROPIC_BASE_URL = "..." }` for the endpoint, and `model = "..."` for `claude --model`. The `--model` flag is in `claude --help`.
- Compliance: `docs/tos.md` says API keys are the route vendors point third-party tools to, and that the unmodified `claude` binary must not be modified. bearcub only passes the key to the child's environment. Subscription sign-in stays inside `claude`.
