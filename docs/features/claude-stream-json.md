# Claude stream-json adapter (`internal/claudejson`)

Status: in progress. The adapter is wired into the chat pane (`features/claude-chat.md`). It has **not been run against the real `claude` CLI**: only `claude --help` and `claude --version` were run, because a real turn spends the user's quota. Tests use a fake child process. All shapes below are UNVERIFIED.

## What it does

Runs the unmodified `claude` binary in its official structured mode:

```
claude -p --input-format stream-json --output-format stream-json --verbose \
  [--include-partial-messages] [--permission-mode M] [--model M] \
  [--permission-prompts host|none] [--session-id ID | --resume ID | --continue]
```

- `Start(ctx, path, dir, env, opts)` starts the child with its own process group. `env` is passed through as given (nil inherits). Nothing reads or sets `ANTHROPIC_API_KEY` or any token, and nothing reads `~/.claude.json` or `~/.claude/.credentials*`. Login stays inside the CLI (AGENTS.md rules 2 and 5).
- The process stays up across turns. `SendUser(text)` writes one stream-json input line per turn:
  `{"type":"user","message":{"role":"user","content":[{"type":"text","text":...}]}}`.
- `Events()` yields decoded output and is closed when the child's output ends. `Done()` is closed when the child has exited. `ExitErr()` returns the exit error after that (nil for exit 0).
- `Stderr()` returns the last 64KB of stderr.
- `Close()` closes stdin, waits 2s, sends SIGTERM to the group, waits 2s, then SIGKILL. Safe to call twice. It returns at most 1s after the child is gone, even when a grandchild holds the pipes: the stderr copy is capped at 1s, and the stdout read end is closed once the reader has waited for input for 1s (so nothing buffered in the pipe is lost). `Events()` then closes.
- `Interrupt()` sends SIGINT to the process group. **Unverified.** The `--help` text lists no `control_request` interrupt for stream-json input, so the signal is the only mechanism. SIGINT may end the child rather than cancel one turn.

## Event set

| Event | Source line | Notes |
|---|---|---|
| `Init` | `system` / `init` | session_id, model, cwd, permissionMode, tools |
| `TextDelta` | `stream_event` / `content_block_delta` with `text_delta` | only with partial messages on |
| `Text` | `assistant`, `text` block | only if that block did not already stream as deltas |
| `Thinking` | `assistant`, `thinking` block | complete block only; `thinking_delta` is dropped |
| `ToolUse` | `assistant`, `tool_use` block | id, name, raw input |
| `ToolResult` | `user`, `tool_result` block | content as text (array content is joined), is_error |
| `Result` | `result` | subtype, is_error, result text, session_id, num_turns, total_cost_usd, duration_ms, usage, raw. Always an event, so the turn ends: a field that does not decode (`duration_ms` as 1234.5 is read as 1234; a cost of 1e400, or a string where a number belongs) is left at zero and noted in `DecodeErr` |
| `Raw` | anything else, or a line that fails to decode | type, subtype, full line, Err for decode failures and lines over 16MB. A `control_request` is `Raw` too, and is also answered (below) |

Dedup: the decoder records each text block (message id + block index) that arrived as a `TextDelta`. When the complete `assistant` message arrives, those blocks are skipped. The record is cleared at each `result`.

Known risk: if Claude Code sends one `assistant` record per content block with the same message id (not verified), the block index in a later record could collide with an earlier streamed block and drop text. Check against a real capture before relying on it.

## Mapping to the transcript

Done in `internal/chat/claude.go` (`Transcript.ApplyClaude`) and `internal/ui/claudechat.go`. Summary:

- `TextDelta`, `Text` → agent message text. `Thinking` → thought.
- `ToolUse` → tool call `in_progress`, title `Name: summary` (see `chat.ToolTitle`). Edit and Write add a diff from their input.
- `ToolResult` → `completed` or `failed` (from IsError), with the content text.
- `Init` → model and session ID (title, `--resume`), permission mode.
- `Result` → turn end, cost and usage in the footer, error notices.
- `Raw` with `Err` → an error notice. Other `Raw` values are ignored.

## Control requests (UNVERIFIED)

A line of type `control_request` (`request_id`, `request.subtype`) asks the host for something. bearcub does not handle any. It answers each one that has a `request_id` with an error response on stdin, so the CLI does not wait for it:

```
{"type":"control_response","response":{"subtype":"error","request_id":"<id>","error":"bearcub does not handle control requests (subtype: <subtype>)"}}
```

The shape is what the stream-json control protocol is understood to use. **It has not been checked against a real CLI run.** The answers go through a writer goroutine with a 64-line queue, so a slow stdin never blocks reading. A child that floods requests past that queue gets no answer to the extra ones. Test: `TestControlRequestIsAnsweredWithError`.

## Permissions

`claude --help` says that with `-p` the CLI cannot ask interactively:

- `--permission-mode` choices: `acceptEdits`, `auto`, `bypassPermissions`, `manual`, `dontAsk`, `plan`. `default` is not listed.
- `--permission-prompts`: `host` (default; the SDK host or `--permission-prompt-tool` answers) or `none` ("nobody: anything that would prompt is denied automatically; the permission mode still decides everything else").
- `--permission-prompt-tool`: **not listed** in this CLI version's help, so it is not used.
- `--allow-dangerously-skip-permissions` and `--dangerously-skip-permissions`: not used.

A result whose fields do not all decode still ends the turn; the part that did not read is shown as an error notice `result partly unreadable: …` (`claudejson.Result.DecodeErr`, sanitized and cut to 200 runes).

The ACP permission box (`features/acp-chat.md`: its contents, the `v` view, the session filter and the cancel outside a turn) does not apply to this pane: with `none` no permission request reaches it.

Decision (UNVERIFIED until a run shows it): the chat pane always passes `PermissionPrompts: "none"`, so a tool that needs approval is denied and the turn continues instead of hanging. The first start passes no `--permission-mode`, so the user's configured mode applies. The pane's shift+tab cycle passes only `acceptEdits`, `plan` or `manual`, each by restarting the process with `--resume`. `Options` accepts any listed mode, but the UI never passes `bypassPermissions` or `dontAsk`; a test checks that.

## Tests

`go test -count=1 -race ./internal/claudejson` runs:

- Decoder tests on hand-written lines: sequence, no duplicate text, result fields, error subtype, unknown type to Raw, malformed line to Raw with Err, string user echo ignored, array tool_result content, thinking without deltas, dedup reset at result, 1MB and over-16MB lines, user-line byte format.
- Process tests against a fake child (the test binary re-executed with `CLAUDEJSON_FAKE=<mode>`): scripted turn with SendUser echoed back, Close kills a SIGTERM-ignoring child (about 4s), stderr tail stays within 64KB, a 1MB assistant line and an unknown type through the pipe, Interrupt reaches the group, SendUser after Close returns ErrClosed, argv building and invalid-option errors. Grandchild tests: a `setsid` grandchild holding the pipes does not stop Close (`TestCloseReturnsWhenGrandchildHoldsPipes`) or the event stream after the child exits (`TestChildExitClosesEventStreamWhenGrandchildHoldsStdout`); the fake records the grandchild's pid in a file, and the test kills it. A result with a fractional duration or an out-of-range cost still ends the turn (`TestResultWithFractionalDurationAndHugeCostStillEndsTurn`).

Fixtures are hand-written from the stream-json shape as remembered from docs. **They are not captured from a real run of the CLI.** See `fixtures_test.go`.

## Flags checked

From `claude --version`: `2.1.332 (Claude Code)`. From `claude --help`: `-p/--print`, `--output-format` (text, json, stream-json), `--input-format` (text, stream-json), `--verbose`, `--include-partial-messages`, `--replay-user-messages` (needs stream-json in and out), `--include-hook-events`, `--forward-subagent-text`, `--permission-mode`, `--permission-prompts`, `--model`, `--effort`, `--session-id <uuid>`, `-r/--resume`, `-c/--continue`, `--fork-session`, `--no-session-persistence`, `--max-budget-usd`, `--tools`, `--allowedTools`, `--disallowedTools`, `--mcp-config`, `--strict-mcp-config`, `--setting-sources`, `--settings`, `--system-prompt`, `--append-system-prompt`. The help also notes that the workspace trust dialog is skipped in `-p` mode.

## Key files

- `internal/claudejson/events.go`: event types, package doc
- `internal/claudejson/decode.go`: line decoder and dedup state
- `internal/claudejson/process.go`: Options, argv, Start, Close, Interrupt, ExitErr, SendUser, line reader, stderr tail
- `internal/claudejson/*_test.go`: tests and fake child
- `internal/ui/backend.go`, `internal/ui/claudechat.go`: the pane side (`features/claude-chat.md`)

## Gaps

- Not run against the real CLI. Shapes of stream_event, usage fields, cost and result errors are unverified.
- Interrupt uses SIGINT, which is unverified.
- No permission answering. `--permission-prompt-tool` is absent from help.
- Subagent output (`parent_tool_use_id`) is not separated. `--forward-subagent-text` is off.
- `Options.Continue` is passed through but nothing in the UI uses it.
