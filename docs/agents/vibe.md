# Mistral Vibe (`vibe`, `vibe-acp`)
Binary: `vibe` (`~/.local/bin/vibe`); ACP entrypoint `vibe-acp` (`~/.local/bin/vibe-acp`, version shown as `-`)
Version detected (2026-11-29): `vibe 3.1.3` via `vibe --version`
Doctor compares the installed version with `resume.CheckedAgainst` (`internal/resume/version.go`): the limit wording was checked against Vibe 3.1.3. Update the table entry and this line together when the wording is re-verified.
Transports tested:
- PTY: works in M1. Launched from the bearcub pane (tmux, 120x30 then resized to 90x25). The TUI renders, and resizing re-lays it out. Typed letters (no Enter, no prompt sent). Detached (`ctrl-a d`, an M1 key replaced by close in M2a) and quit (`ctrl-a q`) both ended the child.
- ACP (`vibe-acp`): not tested for ACP (M3). By mistake, a final smoke test launched `vibe-acp` in the pane. The status bar showed it running, and `ctrl-a q` ended it. Its screen was not inspected.
Quirks observed:
- On launch it shows a "new release available" box (3.1.3 → 3.1.5, "Update now" / "Continue with current version"). This is a blocking dialog in the pane.
- Then a "Trust this folder?" dialog for the working directory. Accepting it writes `~/.vibe/trusted_folders.toml`. Bearcub does not touch that file. The test chose "Continue with current version" on the update box, and left the trust dialog unanswered.
- The status bar shows the pane's name and keys. The vibe UI draws over the whole pane, as expected.

## ACP (`vibe-acp`), tested 2026-11-29
Client library: `internal/acp` (see `docs/features/acp-client.md`). Smoke test: `BEARCUB_ACP_SMOKE=1 go test -run TestSmokeVibeACP ./internal/acp/` (initialize and session/new only).
- initialize (protocolVersion 1) → agentInfo `@mistralai/mistral-vibe` 3.1.3; authMethods `[{id: "browser-auth"}]`. bearcub never calls `authenticate`.
- session/new → `sessionId`, `modes` (ask, accept-edits, smart-approve default, auto-approve), `configOptions` (mode, model, thinking), and `_meta.workspace_trust.status` = `untrusted` for the temp dir used by the smoke test.
- Before any prompt, vibe sends `session/update` `usage_update` (vibe extension, kept raw) and `available_commands_update`.
- stdout must be a pipe or socket. A regular file crashes vibe-acp (asyncio), so `acp.Start` uses an `os.Pipe` (not `StdoutPipe`, see `internal/acp/client.go`).
- Not verified yet: the permission flow, the error code for a logged-out session, and the tool-call shapes. No model prompt has been sent from bearcub.

## MCP writes (fake-home tests only)
Status: the bearcub writer edits `~/.vibe/config.toml` (see `features/config-write.md`). Not run against a real `~/.vibe`.
- toml-edit cannot edit one `[[mcp_servers]]` element, so bearcub writes its servers into a text region at the end of the file, between `# bearcub:begin mcp` and `# bearcub:end mcp`. Entries outside the region are never edited; a write is refused if the parsed entries outside the region would change.
- Blocks written: `name`, `transport` (`stdio` or `streamable-http`), then `command`/`args` or `url`.
- Env is NOT written. Verified in the installed vibe 3.1.3 source (read-only): `vibe/core/config/models.py` (`MCPStdio.env: dict[str, str]`) passes the table unchanged to the MCP SDK via `vibe/core/tools/mcp/tools.py` `build_stdio_params`. Nothing in `vibe/core` expands `${VAR}` (no `expandvars`, no `"${"`). So a `${NAME}` reference would be set literally. A canonical server with env names is reported as skipped ("vibe does not expand ${NAME}; add env to this server yourself"), and the user adds its env by hand.
- Transports accepted by vibe 3.1.3 (`models.py`): `stdio`, `http`, `streamable-http`. Both http variants share `url` and auth. bearcub writes `streamable-http`; an existing `http` entry is read as http for adoption, so it is never edited.

## Config locations
Verified on the dev machine (2026-11-29) with `ls` and a key-name-only probe of the TOML files (no values read):
- Instructions: `~/.vibe/AGENTS.md`.
- Skills: no skills directory found under `~/.vibe`. None are scanned.
- MCP: `~/.vibe/config.toml`, array of tables `[[mcp_servers]]` with keys `name`, `transport`, `command`, `args`, and `url` or `env` when set. Transport values seen: `stdio`, `streamable-http`. Imported by `internal/agentconfig`.
- Not read by the importer: `~/.vibe/.env`, `trusted_folders.toml`, `hooks.toml`, `agents/*.toml`, `cache/`, `logs/`.

## ACP chat pane (M3)
Status: the chat pane starts `vibe-acp` and opens a session. Real prompts were refused, so streaming, tool calls and permissions are unverified (see `docs/features/acp-chat.md`).
Observed on 2026-11-29 with vibe 3.1.3, started from bearcub in a throwaway directory:
- Startup is slow: about 12 seconds from spawn to a ready session on the dev machine.
- Mode switch: `session/set_mode` succeeds (empty result) and sends **no** `current_mode_update`. The change comes as a `config_option_update` whose `configOptions` include `{"category":"mode","currentValue":...}`. Mode names shown by vibe are display names ("Smart Approve", "Ask", "Auto Approve"); IDs are `ask`, `accept-edits`, `smart-approve`, `auto-approve`.
- `usage_update` carries top-level `used` and `size` (tokens). It arrives before any prompt.
- A prompt is echoed back as `user_message_chunk` with the same text. bearcub ignores these echoes, because it adds the user's own message.
- Both prompts sent (one per request, no tool use) were refused with JSON-RPC error `-32603`, message `Vibe budget exhausted.` This is the account's quota, not a folder or login problem. The error is shown in the transcript as `prompt failed: ...`.
- Folder trust: the session response carries `_meta.workspace_trust` (seen in the earlier smoke test). The trust status of the throwaway directory was not checked. The prompts were refused for budget, not for trust, and bearcub does not change the trust file.
Not verified yet: streamed agent text, tool-call and diff shapes from a real turn, the permission request and its option kinds, and the error code for a logged-out session.

## Limits and retries (Vibe 3.1.3 source, not a live limit)

Source: the installed mistral-vibe 3.1.3 package (`mistral_vibe-3.1.3.dist-info`), read only. Its Vibe runtime is `mistralai_vibe_harness-0.1.22` / `mistralai_vibe_local_harness` (provider retry, failure text), and `mistralai` 3.5.0 (SDK error text). Paths below are relative to that `site-packages`. The TUI is the compiled `vibe/_bin/vibe-rs`, not read, so its on-screen text is UNVERIFIED.

Retry (Vibe does it itself, no limit shown):
- `mistralai_vibe_local_harness/vibe/adapters/_retry.py:63-153` `call_with_retries`. Retried statuses: 408, 409, 425, 429, 500, 502, 503, 504, 520, 529 (`_provider_failure.py:197`). A 429 is retried, a 402 is not (`_provider_failure.py:217-237`).
- Wait: the `Retry-After` header when present (uncapped), else exponential backoff with jitter, max 30 s (`_retry.py:199-221`).
- Budget: 300 s total (`_runtime_config.py:429`, `retry_max_elapsed_time_s`), not a count. A wait that would end past the budget is not made, and the error is raised at once (`_retry.py:127-130`).
- While it retries: a log line `Retrying model completion (attempt %d, delay %.2fs): %r` (`_retry.py:139-144`, logger, not a screen message). The notice sent to clients is `ProviderRetry(category, detail=label, ...)` (`_retry.py:145-152`), with `detail` = `HTTP 429` (`_provider_failure.py:45`). In ACP it is the `session/retrying` extension notification `{sessionId, category, detail}` (`vibe/acp/agent.py:772-780`). The bare name is at `vibe/acp/agent.py:408` (`RETRYING_EXT_METHOD = "session/retrying"`), and the ACP client adds the `_`, so the wire method is `_session/retrying` (comment at `agent.py:404-407`). The category is `rate_limited` for 429 (`_provider_failure.py:273-275`). bearcub reads it (`acp.Retrying`; category and detail are both redacted and cut to 40 runes in `internal/acp/ingest.go`) and shows `retrying · rate limited (HTTP 429)` in the chat pane while the turn runs (see `features/acp-chat.md`). It is never a limit hit. Verified against the source only, not against a live retry.
- Give up: the same error is raised, with no reset time and no count shown.

Given up (resume candidates):
- HTTP 429, after the budget or the caller gives up. The SDK text is `API error occurred: Status 429. Body: <provider body>` (`mistralai/client/errors/sdkerror.py:14-36`, raised from `mistralai/client/chat.py:1012`). If the harness knows the provider and model, ACP maps it to `RateLimitError`, code `-31001`, message `Rate limit exceeded for <provider> (model: <model>).` (`vibe/acp/exceptions.py:94-101`, `:192-195`). bearcub shows the RPC error as `acp: rpc error -31001: Rate limit exceeded for ...`. Detector: "Rate limit exceeded for <provider> (model: ...)" (rate limit, resumed on the fallback wait). The api-error form of the status-code rule (`API error occurred: ... Status 429`) also catches the SDK line.
- The reset time: none printed. `Retry-After` is used for the wait and never shown. The only reset-like value is a `retry_at` in the protocol state (`vibe/app_server/models.py:414-419`), which no text carries.

Spend (never resumed):
- HTTP 402 becomes code `model_billing_denied`, and its message is the provider's own explanation (the body's `message`/`error`), or the full status text if there is none (`mistralai_vibe_local_harness/vibe/_completion.py:991-1004`, `_stream_failure`; `:1044` adds `httpStatus`). ACP has no mapping for this code, so it is `InternalError` `-32603` with that text (`vibe/acp/exceptions.py:223-224`). That matches the real capture below.
- Detector: "budget exhausted" (spend, `KindSpend`). The text comes from the provider's body, so the exact wording is the observed capture, not a Vibe string.
- `vibe/app_server/_unified_harness_backend_adapter.py:17497-17504` also maps `USAGE_LIMIT` (`models.py:436`) for status 402 under code `model_stream_failed`. The Python source never emits that pair (402 is `model_billing_denied`), so this branch is not reached by the stream path. Goal notice `Goal stopped: no credit left` (`vibe/app_server/_goal_notices.py:65`) is tied to `USAGE_LIMIT`, so it is not reached either.

Plan limits (not resumed; waiting does not clear them):
- `The goal is waiting: <model> requires a plan upgrade. Pick another model to continue.` (`vibe/app_server/_unified_harness_backend_adapter.py:7052-7054`, a goal notice) and `<model> requires a plan upgrade` (FORBIDDEN, `reason: model_requires_upgrade`, `:11249-11250`). Vibe's upgrade URL is in `vibe/app_server/_account.py:90-92`. No detector.

Observed over ACP (2026-11-29, 3.1.3, from the earlier smoke test): both prompts were refused with `-32603`, message `Vibe budget exhausted.`. That is the 402 path above. Bearcub's detector treats it as spend, so it is never resumed.

Resume flag on relaunch after an exit: `vibe --continue` (registry `ResumeArgs`; `vibe --help` lists `-c, --continue`). Picker row `vibe · resume last` (PTY). Unverified.
ACP session list (`session/list`) and load (`session/load`): the palette entry `resume vibe chat…` lists sessions only when vibe-acp advertises `loadSession` and `sessionCapabilities.list`. Not checked against vibe-acp yet. Chat (`vibe-acp`) panes are not relaunched; they get the message as a new prompt when the process is still alive.

## Using an API provider (UNVERIFIED)

`vibe --help` shows no provider or endpoint settings and no environment variables except `VIBE_CWD` (for `--workdir`). `vibe --setup` sets an API key. Where provider config lives and which env vars vibe reads are UNVERIFIED.
- A preset can still set `key_env` and `env` extras, and bearcub passes them to `vibe`. Whether vibe reads any of them is UNVERIFIED.
- The preset's `model` is not passed to interactive `vibe`. `--model` in `vibe --help` applies to headless mode only, so `LaunchArgs` does not add it.
- Provider compatibility is UNVERIFIED. Test with a real key before relying on it.
