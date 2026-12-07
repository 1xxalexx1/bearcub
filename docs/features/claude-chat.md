# Claude Code chat pane (stream-json)
Status: in progress. Built and unit-tested with an in-memory fake backend and the claudejson fake child. **Not run against the real `claude` CLI.** Running it would spend the user's subscription, so only `claude --help` and `claude --version` were run. Every claim about what claude prints or accepts below is UNVERIFIED until a real capture exists.

What it does: a second chat row for Claude Code. The picker shows `claude · chat (stream-json)` when `claude` is found (`agents.Spec.StreamJSON`). Enter on it starts the unmodified binary as `claude -p --input-format stream-json --output-format stream-json --verbose --include-partial-messages --permission-prompts none`, and renders its events in bearcub's chat pane: transcript, tool calls, diffs, notices, a footer with the cost of the last turn. The ACP chat (`vibe · chat (acp)`) and the PTY row are unchanged. The palette's `copy last agent reply` and `copy last code block` work on this pane too (see `features/command-palette.md`); the text is the same Markdown source the transcript renders from. Not run against the real CLI, so the content of those replies is unverified.

How to use:
- Pick `claude · chat (stream-json)` and press enter. The title reads `Claude Code · chat · <model> · <permission mode>` once claude's init event arrives; before that `Claude Code · chat`.
- Type and press `enter` to send a turn. `alt+enter` inserts a newline. A prompt while a turn runs is refused.
- One claude process stays up across turns. Its stdin takes one user message per turn.
- `esc` or `ctrl-c` during a turn sends SIGINT to the process group (`Interrupt`). UNVERIFIED: claude may end the process instead of only the turn.
- `shift+tab` cycles the permission mode through `acceptEdits` → `plan` → `manual` → `acceptEdits`. Each change restarts the process with `--resume <session_id>` and the new `--permission-mode`. Refused while a turn runs or before claude has reported its session. With no live process, the mode applies to the next start.
- `ctrl-o` expands tool calls and thoughts. `pgup`/`pgdn`/`end` scroll.
- If the process ends between turns (exit 0), the pane keeps its transcript and says `not running`. The next prompt starts claude again with `--resume <session_id>`.
- If it exits non-zero, the pane shows the error and the last lines of stderr, with token-shaped strings masked (`internal/ui/redact.go`). The stderr tail (`claudejson` `tailBuffer`, 64 KiB) starts at a whole line, as in `acp-chat.md`: a partial line cut at the head is dropped. The next prompt also restarts it with `--resume`.

Permissions (UNVERIFIED, decided from `claude --help`):
- `-p` mode cannot ask interactively. The help text lists `--permission-prompts none`: "anything that would prompt is denied automatically; the permission mode still decides everything else". bearcub always passes `none`, so a tool that needs approval is denied and the turn goes on. It never waits for an answer that bearcub cannot give.
- No `--permission-mode` is passed on the first start, so the user's configured mode applies.
- The shift+tab cycle only uses values listed in `--permission-mode` help (`acceptEdits`, `plan`, `manual`). `bypassPermissions`, `dontAsk` and `auto` are never offered or passed by bearcub. A test checks the start options the cycle and the restarts build.
- `--permission-prompt-tool` is not in the help and is not used. The waiting badge never shows for claude panes.
- `--allow-dangerously-skip-permissions` and `--dangerously-skip-permissions` are not used.
- The workspace trust dialog is skipped in `-p` mode (help text). Only run the pane in directories you trust.

Event mapping (`internal/chat/claude.go`, `internal/ui/claudechat.go`):
- `TextDelta` / `Text` → agent message text (chunks join into one item), rendered as Markdown (see `features/markdown.md`).
- `Thinking` → thought (collapsed by default).
- `ToolUse` → tool call, status `in_progress`, title `Name: summary` where the summary is the command (Bash), file path (Edit, Write, Read), pattern (Grep, Glob), URL or query. Edit and Write also get a diff from their input, shown as hunks (see `features/acp-chat.md`).
- `ToolResult` → the same call becomes `completed`, or `failed` when `is_error`, with the result text.
- `Init` → model and session ID for the title and for `--resume`; the mode is set from `permissionMode`.
- `Result` → turn end. `success` is `done`. An error result (`is_error` or a subtype other than success) is `failed` with a notice `turn failed (<subtype>): <text>`. The footer shows `last turn $<cost> · <in> in · <out> out` from `total_cost_usd` and `usage`. Field names are from the API shape and UNVERIFIED for stream-json.
- `Raw` with a decode error → an error notice. Other unknown lines are ignored.

Auto-resume: the text of agent messages is checked for limits while a turn runs, as in ACP chats. A failed result, or the stderr and error of a non-zero exit, is checked too. When the auto-resume fire comes and the process has ended, the pane starts claude with `--resume <session_id>` and sends the configured message. Detector text for claude is still UNVERIFIED (see `features/auto-resume.md`).

Persistence: the saved layout records the pane as a chat leaf with `transport = "stream-json"`. On start it relaunches the same row, or leaves the pane as a picker with `could not restart claude: not found` when claude is gone.

Tests:
- `internal/chat/claude_test.go`: event mapping, tool titles and truncation, diffs, the init mode.
- `internal/ui/claude_test.go` (in-memory `fakeClaude` implementing `chatBackend`):
  picker row shown only when claude is found; start flags (`none` prompts, no mode, no resume); title; a turn with streamed text, a tool call and cost; error result; process exit between turns then restart with `--resume`; shift+tab restarts with `--resume` and never passes bypass or dontAsk; shift+tab refused during a turn; esc sends Interrupt; limit on an exited process → auto-resume restarts with `--resume` and sends the message; limit in a result arms auto-resume; start failure; exact view size; restore row lookup.
- `internal/claudejson`: process and decoder tests with a fake child (see `features/claude-stream-json.md`).

Key files:
- `internal/ui/backend.go`: `chatBackend` interface, `acpBackend`, `claudeBackend`, `claudeOptions`, `nextClaudeMode`, `claudeModes`.
- `internal/ui/claudechat.go`: start and restart commands, event handling, turn end, process end, mode cycle, title.
- `internal/ui/chat.go`: the shared chat pane (messages carry the backend; events from a replaced backend are dropped).
- `internal/chat/claude.go`: claudejson events to transcript items.
- `internal/claudejson/`: the adapter (argv, process, decoder).

Known gaps:
- Nothing verified against the real CLI: event shapes, `usage` and cost fields, the interrupt behaviour, the limit text, whether `--resume` of a session works from a new process, and whether `manual` is accepted as a mode in practice.
- `esc` is SIGINT to the process group. If claude exits on it, the pane shows an error for that turn.
- No `control_request` interrupt or permission answering.
- Subagent output (`parent_tool_use_id`) is not separated; `--forward-subagent-text` is off.
- The mode cycle restart takes the time of one process start. Session state beyond `--resume` is not restored by bearcub.
- Slash commands are not offered: the init event decoded by `internal/claudejson` carries no command list, so there is no completion popup. `@file` text goes as typed (claude resolves it). `--model` choice and MCP options are not offered in the UI.

## Resume last session (M8)

The palette entry `resume claude chat (last session)` starts claude with `--continue` (`Options.Continue`). Later restarts of the pane use `--resume <session_id>`. Not run against the real CLI. See `session-resume.md`.
