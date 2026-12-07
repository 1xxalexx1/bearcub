# ACP client library
Status: working (library), used by the chat pane in `internal/ui` (see `docs/features/acp-chat.md`)
What it does: `internal/acp` is a stdlib-only client for the Agent Client Protocol (JSON-RPC 2.0 over newline-delimited JSON on the child's stdin/stdout). It starts an agent process, runs the initialize / session/new / session/prompt / session/cancel / session/set_mode calls, and delivers streamed session updates and permission requests as typed events. The chat pane (M3) is its first user.
How to use: 
```go
c, err := acp.Start(ctx, "/path/to/vibe-acp", nil, workdir, nil)
defer c.Close()
_, err = c.Initialize(ctx)
sess, err := c.NewSession(ctx, workdir)        // cwd must be absolute
go func() { for ev := range c.Events() { /* SessionUpdate, PermissionRequest, Notification */ } }()
stop, err := c.Prompt(ctx, sess.SessionID, "text")   // blocks until the turn ends
// or, with content blocks (embedded resources need promptCapabilities.embeddedContext):
stop, err = c.PromptBlocks(ctx, sess.SessionID, []acp.ContentBlock{acp.TextBlock("hi"), acp.ResourceLinkBlock("file:///abs/a.go", "a.go", "text/x-go")})
// without blocking: the turn's end comes on Events as a TurnEnd, queued after the turn's last update
c.StartPrompt(sess.SessionID, []acp.ContentBlock{acp.TextBlock("hi")})
// PermissionRequest: ev.(acp.PermissionRequest).Respond(optionID) or .Cancel()
```
Smoke test (starts the real vibe-acp, no prompt sent): `BEARCUB_ACP_SMOKE=1 go test -count=1 -run TestSmokeVibeACP ./internal/acp/`
Key files:
- `internal/acp/conn.go`: `Conn`, JSON-RPC framing, `Call`, `Start` (a request whose response is queued as an event by the reader), `Notify`, the bounded event queue (`droppable`, `push`, `dropOldest`, `pump`), error replies (`queueReply`), `RPCError`
- `internal/acp/events.go`: `Event` types (`SessionUpdate`, `Notification`, `Retrying`, `PermissionRequest`, `TurnEnd`, `Dropped`), `Update` parsing, `PermissionRequest` reply
- `internal/acp/client.go`: `Client`, `Start`, `reap` (pipe drain after exit), `Close` (EOF, SIGTERM, SIGKILL on the process group), typed helpers, `Prompt` and `PromptBlocks`, `StartPrompt` (the turn as a `TurnEnd` event), auth error mapping
- `Conn.Close` fails every pending call at once with `acp: connection closed: closed by bearcub`, and a later call fails the same way. `Client.Close` calls it first, so a turn in flight returns while the child is still being stopped. A pending `Start` gets its end queued by the failure; because `Close` also stops delivery, the chat backend ends a turn whose stream closed without a `TurnEnd` itself (`TestCloseFailsPendingCallsPromptly`, `TestCloseEndsStartedPromptPromptly`, `TestBackendCloseEndsInFlightPrompt`).
- Turn ends are ordered, not timed. The reader queues a `Start` call's end when it reads the response line, so it lands behind every update read before that line. There is no timeout: a slow consumer only delays the end. `TestStartEndFollowsUpdatesWithSlowConsumer` checks it with 300 updates; `TestStartEndsWithErrorWhenStreamCloses` checks that a dead agent ends the turn with an error after the text it sent; `TestConnLeavesNoGoroutines` checks that no goroutine is left behind by Starts that end in each way.
- `internal/acp/content.go`: `ContentBlock` with `TextBlock`, `ResourceLinkBlock`, `EmbeddedResourceBlock` and their wire shapes (from the ACP content spec)
- `internal/acp/protocol.go`: result types for initialize and session/new
Behaviour:
- Unknown `session/update` kinds are kept as `Update.Kind` plus `Update.Raw`, not dropped.
- `_session/retrying` (vibe's provider-retry notice, `{sessionId, category, detail}`) is parsed into a `Retrying` event; `Category` and `Detail` are sanitized in `parseRetrying` (`ingest.go`): the detail is masked, cut to 40 runes, and masked again. A notice with no `sessionId` is dropped. Other unknown notifications still arrive as `Notification` and are ignored by the chat pane.
- Other agent-to-client requests (fs/*, terminal/*) get JSON-RPC -32601.
- The title of a tool call inside a permission request keeps up to 4096 runes (`cleanPermissionToolCall`, `internal/acp/ingest.go`), with escapes, C0/C1 and bidi controls removed. Other tool-call titles, such as those in the transcript, are cut to the 80-rune chrome cap. Test: `TestPermissionRequestTitleIsNotCappedAt80Runes`.
- Lines up to 16MB are accepted. Blank and non-JSON lines are skipped.
- Events are queued, at most 10000 (`maxQueue`), so a slow consumer never blocks `Call`, `Start` or the reader. Each queued event is either droppable or control (`droppable`, `conn.go`):
  - droppable, content: every `session/update` (message and thought chunks, tool calls and their updates, plans, available commands, current mode and the rest), `_session/retrying` (`Retrying`) and unknown notifications (`Notification`). A later update replaces or extends an earlier one, so the newest is what matters;
  - never dropped, control: `PermissionRequest` (the agent is blocked until it is answered) and `TurnEnd` (the end of a prompt). `Dropped` is never queued; the pump makes it.
- When the queue is full (`Conn.push`):
  - a text chunk (`agent_message_chunk`, `agent_thought_chunk`) of the same session and kind is merged into the queued run at the tail, up to 4 MiB per run, so no text is lost;
  - otherwise the oldest droppable event is dropped and counted (`dropOldest` skips control events). The next event sent is preceded by one `Dropped{Count}` event, which `internal/chat` shows as an error notice. The newest events are kept. The queue never holds more than `maxQueue` events.
- Control events are bounded too: at most 1000 (`maxPinned`) may be queued and unread. Past that, a `PermissionRequest` is refused: the agent gets the error reply -32000 `bearcub: too many pending permission requests`, so it is not left waiting. Any other control event past the bound is counted as dropped.
  Tests: `TestControlEventsSurviveAContentFlood` (a permission request and a turn end, then 10100 content updates: both arrive, in order, and the queue stays at its cap), `TestPermissionFloodIsBoundedAndRefused` (1500 unanswered requests: the queue holds at most 1000 and the refused one gets its error reply), `TestQueueIsBoundedAndKeepsLastEvent` (100k plan updates: one marker, the last event delivered), `TestQueueCoalescesChunksWhenFull` (100k 1-byte chunks: at most the two oldest bytes lost).
- Error replies to agent requests (-32601, -32602 for a bad permission request, -32000 for a refused one) go through one writer goroutine with a 64-reply queue, started on first use and stopped when the stream ends or on `Close`. A flood of requests therefore starts no goroutine per request. A reply that finds the queue full is dropped; the agent gets no answer to that request. `TestUnadvertisedRequestFloodKeepsGoroutinesBounded` sends 5000 requests.
- Pipes after the child exits (`Client.reap`): stdout and stderr are `os.Pipe`s read by goroutines, and `cmd.Wait` does not wait for them. After `Wait`, the readers get up to 1s (`drainGrace`) to reach EOF. A grandchild that inherited a pipe (for example a `setsid` helper of a tool) keeps it open, so after that second the read end is closed. A turn still waiting then ends with `acp: connection closed: agent exited`, and the event stream ends. `Stderr()` is complete once the process is reaped. Tests: `TestCloseReturnsWhenGrandchildHoldsPipes` (Close returns within 6s), `TestChildExitEndsTurnWhenGrandchildHoldsStdout`.
- stdout is an `os.Pipe`, not `cmd.StdoutPipe`. `Wait` closes a StdoutPipe as soon as the child exits, which dropped trailing lines the reader had not read yet (`TestStdoutDrainedAfterChildExit`: 3000 lines, 60 runs). The reader now drains to EOF. The child runs in its own process group. Signals are not sent once `Wait` has returned, since the group id may be reused then.
- Login is never performed by bearcub. An auth error becomes `acp.ErrAuthRequired`, which tells the user to log in through the vendor CLI.
Known gaps:
- Auth detection is a heuristic (message contains "auth" or data contains `auth_required`). The exact error code vibe returns for a logged-out session is not confirmed.
- Session filter: `cleanSessions` keeps a session only when its `cwd` matches the requested one after `filepath.EvalSymlinks` on both (falling back to `Clean` when a path cannot be resolved), so a tab opened through a symlink still shows the sessions an agent reports under the resolved path. Test: `TestCleanSessionsMatchesThroughSymlink`.
- Ingestion: every agent-supplied short string shown in chrome is passed through `sanitize.Chrome` where it leaves the wire (`internal/acp/ingest.go`): agentInfo name, title and version, mode names and descriptions, session titles, tool call titles, kinds and statuses, plan entries, available command names and descriptions, permission option names, the current mode name. IDs are never changed. Tests in `ingest_test.go` feed an OSC 52 probe through each path and check no ESC, BEL or newline reaches the result.
- `session/list` (`ListSessions`, follows `nextCursor` up to 20 pages, and keeps only sessions whose `cwd` equals the requested one, cleaned; a session with no `cwd` is kept) and `session/load` (`LoadSession`) are implemented, and `CanListSessions` reads `sessionCapabilities.list`. Shapes are UNVERIFIED against real agents; tests use the fake agent in `session_test.go`. The UI uses them in `internal/ui/resume.go` (see `features/session-resume.md`).
- fs and terminal capabilities are not implemented. `usage_update` (vibe) is read from the raw update by `internal/chat`, not as typed fields here.
- `config_option_update` is not parsed here either; the chat transcript reads its `mode` option from the raw update.
- `Done()` is stdout only. `Stderr()` is complete once the child is reaped (`Client.reap` waits for the stderr copy, up to 1s, before it closes the pipe). Do not read it earlier.
- `Stderr()` returns the raw child text. The UI masks token-shaped strings before it shows them (see `features/acp-chat.md`). Exact secret values are not masked.
- Unix-only (`syscall.Kill` and `Setpgid`).
- Signals go to the child's process group. A grandchild that starts its own session (`setsid`) is not signalled by `Close`; it is only released when its pipes are closed after the drain.
