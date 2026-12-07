# Hermes Agent (`hermes`)
Binary: `hermes` (`~/.local/bin/hermes`)
Version detected (2026-11-29): `Hermes Agent v0.23.3` via `hermes --version` (the version string is cut to fit the table)
Doctor compares the installed version with `resume.CheckedAgainst` (`internal/resume/version.go`): the limit wording was checked against the Hermes v0.23.5 source, not v0.23.3, so on the dev machine doctor shows an info line that the installed binary is older. Update the table entry and this line together when the wording is re-verified.
Transports tested:
- PTY: works in M1. Launched from the bearcub pane in tmux. The banner and prompt render. Detach (`ctrl-a d`, an M1 key replaced by close in M2a) stopped it, and the list returned. Exit: sending ctrl-c twice made it exit with code 0, and the pane showed `hermes · exited (code 0) · press enter to go back`. Enter then returned to the list. Quit (`ctrl-a q`) also worked.
- ACP chat: `hermes-acp` (also `hermes acp`), verified with `hermes-acp` 0.23.5 on 2026-11-29. See below.
- Native / structured mode: not tested.
Quirks observed:
- Startup prints a large ASCII banner and shows "summoning hermes…" while starting, then the prompt.
- The startup footer shows the git branch of the working directory.

## ACP (chat pane)

Verified by hand with newline-delimited JSON-RPC over the child's stdin/stdout (no prompt sent):
- `initialize` → `agentInfo` `{name: "hermes-agent", version: "0.23.5"}` (no `title`, so bearcub shows `Hermes`), `loadSession: true`, `sessionCapabilities` fork/list/resume, and `authMethods` (anthropic runtime credentials, and a `--setup` entry). The `authMethods` are advertised only: bearcub never calls `authenticate` (AGENTS.md rule 5). `session/new` works without it.
- `session/new` (`cwd`, `mcpServers: []`) → `sessionId`, `modes`, `models`, `configOptions`, `_meta`. The pane title shows the current mode name (`Default` on the dev machine).
- Then `available_commands_update` arrives. Startup takes about 8 seconds and stderr is chatty (plugin INFO logs); the pane shows only the stderr tail on failure.
- Not verified: `session/prompt`, streaming, tool calls, permissions. Sending a prompt spends the user's model quota, so none was sent.
- Login: the `session/new` auth error text is unknown. The pane says "Not logged in. Run `hermes` yourself to sign in." when an error looks like an auth error (see `features/acp-chat.md`).

Picker row: `hermes · chat (acp)`, shown when `hermes-acp` is on PATH.

## Config locations
Verified on the dev machine (2026-11-29) with `ls` and a key-name-only probe of `config.yaml`:
- Instructions: `~/.hermes/SOUL.md` (user profile).
- Skills: `~/.hermes/skills/<category>/.../<name>/SKILL.md`, nested up to several levels (160 found on the dev machine). `.archive/` is skipped.
- MCP: `~/.hermes/config.yaml`, key `mcp_servers:` (a YAML map of name to `command`, `args`, `env`). Imported read-only by `agentconfig` (env names only). Shape checked on the dev machine (2026-11-29) with a key-path-only probe: one stdio server, with `command`, a one-item `args` sequence and an empty `env` mapping.
- Not read by the importer: `~/.hermes/auth.json`, `.env`, and the other state files in the directory.

## Auto-resume (UNVERIFIED at runtime)

See `features/auto-resume.md`. No real limit output captured. The detectors (`internal/resume/detect.go`) were checked against the Hermes source tree at `~/.hermes/hermes-agent` (read only; `git describe` gives `v0.23.5`, commit `a428f53`, 2026-11-27). Each string is cited by file and line in `detect.go`, and `TestHermesSourceStrings` holds them. Hermes prints them in its TUI (the transcript and the status line). Over ACP they arrive as the turn's final message text, which chat panes read (see below).

Triggers (a usage or rate limit that waits out, reset time where Hermes prints one):
- `rate-limited every one of N attempts`, then `— its usage limit resets in ~5h.` or `~45 min` (`agent/turn_failure_copy.py:214`, `:439`; `format_reset_window` in `agent/retry_utils.py:104`). The `~` is read.
- `is rate-limiting requests right now` (first-attempt lead; with `— its usage limit resets in ~2h.` it has a reset, otherwise `— it looks temporarily unavailable`).
- `Limit resets at 15:42 (in 2h 05m).` (`agent/turn_failure_copy.py:459`, appended after a limit or billing message by `agent/turn_recovery.py:871`). The clock is the reset time.
- `Your Nous account has hit its rate limit; it resets in 2m 14s.` (`agent/turn_api_call.py:267`).
- `The model provider is rate-limiting requests.` (TUI turn-error copy, `ui-tui/src/i18n/en/userMessages.ts:118`; no reset).
- `You've used up the allowance for chatting without signing in. It refreshes in about 5 minutes.` (`hermes_cli/anon_sign_in.py:38`; the spoken wait is not parsed, so it takes the fallback wait).
- A window plan's hard stop, `✕ You've hit your daily limit · resets 15:56 · /topup to add credits` (`agent/credits_tracker.py:287`). The reset is a clock (`15:56`), a weekday with a clock (`resets Thu 09:00`, within a week), or a duration in chat (`resets in 3h`). A date with no clock (`resets Dec 1`) has no reset time.

Spend and billing, kind `spend` (never resumed):
- `Billing or credits exhausted: <summary>` (`agent/conversation_loop.py:610`).
- `<provider> reported that billing, credits, or account entitlement is exhausted for <model>.` (`:581`), and `<provider> reported that your Claude subscription usage is exhausted for <model>` (`:566`, Anthropic extra usage).
- `The model provider reports no credit left` (`ui-tui/src/i18n/en/userMessages.ts:86`).
- `✕ Credit access paused` and `✕ Included usage paused` (`agent/credits_tracker.py:186-188`).
- The TUI billing dialog: `Your Nous credit balance is exhausted`, `<provider> reports your credits or billing are exhausted.` (`ui-tui/src/i18n/en/libText.ts:63`, `:69`).

Not triggers (Hermes retries or moves on, or the line only informs):
- `⏳ Retrying in 4.2s (attempt 2/5)...` (`agent/turn_recovery.py:1529`), and the live wait line `⏳ rate limited — resets in 2h 05m, retrying in 300s` (`:1541`, `:1545`).
- `⏱️ Rate limited. Resets in 2h 05m. Waiting …` (`:1525`).
- `⚠️ Billing or credits exhausted — switching to fallback provider...` and `⚠️ Rate limited — switching to fallback provider...` (`:1744-1756`). The fallback itself is not a stop.
- `⚠️ Model fallback: <model> via <provider> could not respond (rate limit: HTTP 429: …); using <model> via <provider>.` (`agent/chat_completion_helpers.py:2021`).
- `❌ Billing or credits exhausted — …` and `❌ Rate limited after N retries — …` (`agent/turn_recovery.py:1235`, `:1247`): the status line; the final text above is what matters.
- The unverified billing hedge, `Provider reported usage/credit exhaustion (unverified — may be a content-filter rejection)` (`agent/conversation_loop.py:607`, `agent/turn_recovery.py:1231`). It says the error may not be billing, so it is not a spend hit.
- Usage notices: `• You've hit your daily limit · resets 15:56 · now using credits` (`agent/credits_tracker.py:313`), `⚠ 90% of your weekly limit used · resets Thu 09:00` (`:241`), and the `/usage` table (`agent/rate_limit_tracker.py`).

Provider text: the failure summary is `HTTP <code>: <provider message>`, cut to 300 characters (`agent/api_error_summary.py`), printed after `Provider said:` on the final line. The `Provider said:` and `Details:` lines are the raw provider text. Bearcub's prefix rule is not applied to Hermes's own lead phrases (they are matched as phrases), so a Hermes lead echoed inside a provider message would count. Nothing has been seen in the source that does this.

ACP: `hermes-acp` sends the failure copy as `agent_message_chunk` text, and `session/prompt` returns `stopReason: "end_turn"` (`acp_adapter/server.py:1049-1076`). A `session/prompt` that raises sends `Error: <exception>` as message text too (`:866`); that text is an error result and is scanned as one. No JSON-RPC error carries a limit.

Every hermes line is gated the same way in every scan (PTY and chat, `gateMessage` in `internal/resume/detect.go`): the phrase starts its line after the event glyphs (`⎿ ✗ ✕ ● ⚠ ⏳`) and the labels (`Provider said:`, `Error:`, ...), or follows a label on the allow-list below (`hermesProviders`), such as `OpenRouter` or `Anthropic`. A word that is not on the list in front of a lead is prose: `it is rate-limiting requests right now`, `Then rate-limited every one of 3 attempts`, `Still is rate-limiting requests right now`, `Nothing is rate-limiting requests right now`. A phrase quoted with `> `, indented, or inside a sentence (`the docs say credit access paused happens when ...`) is printed text. The Nous wait line `⏳ Your Nous account has hit its rate limit; it resets in 2m 14s.` (`agent/turn_api_call.py:267`) is matched through its `⏳` glyph.

### Provider labels (allow-list)

Hermes puts a label in front of its lead phrases (`{label} rate-limited every one of N attempts`, `{label} is rate-limiting requests right now`, `agent/turn_failure_copy.py:214-224`). The label is the provider's display name, or its raw id when the provider has no display name (`provider_label`, `hermes_cli/models.py:1202-1209`). Bearcub reads a lead only when its label is on the list `hermesProviders` in `internal/resume/detect.go`, matched case-insensitively. The list is taken from the Hermes source tree (`~/.hermes/hermes-agent`, read 2026-11-30, 229 entries):
- the canonical provider ids and display names, `hermes_cli/models_catalog_static.py:376-410` (36 rows, for example `openrouter` / `OpenRouter`, `nous` / `Nous Portal`, `anthropic` / `Anthropic`, `zai` / `Z.AI / GLM`);
- the provider aliases, `hermes_cli/models_catalog_static.py:615-646` (for example `z.ai`, `vllm`, `lm-studio`);
- `Custom endpoint`, `hermes_cli/models_catalog_static.py:485`, and the custom plugin's aliases `ollama`, `local`, `vllm`, `llamacpp`, `llama.cpp`, `llama-cpp`, `plugins/model-providers/custom/__init__.py:96`;
- every provider profile under `plugins/model-providers/` (its name, display name and aliases; they enter the picker tables under their display name, `hermes_cli/models_catalog_static.py:414-440`), for example `Google AI Studio` (`plugins/model-providers/google/api_key.py`), `Upstage Solar` and `Ramp Router`.

A label that is not on the list is prose, whatever its case: `Then`, `Note`, `Still`, `Also`, `Nothing` and `Krea` do not lead. A custom provider id that the user configured and that is not in the source list is not read as a lead, so its copy is missed (the safe direction). The list is a snapshot: when Hermes adds a provider, add its id and label to `hermesProviders`. Tests: `internal/resume/hermes_leads_test.go`.

Bearcub's chat pane reads the copy from the turn's final message (`resume.DetectMessage`, called from `endTurn` in `internal/ui/chat.go`). The rule, in `internal/resume/detect.go`: the agent is flagged in `agentTable`, the last agent message is the turn's final content (no tool call, thought or plan after it), its last 12 lines are read with fenced code blocks removed, and the phrase starts its line or follows a label on the allow-list below (`hermesProviders`). Message shapes, each cited where it is built: the exhausted lead `{label} rate-limited every one of {N} attempts` with `— its usage limit resets in ~5h.` or `— it looks temporarily unavailable.` (`agent/turn_failure_copy.py:214-215`, `:439`, and the temporarily-unavailable tail of `exhausted_copy`), the first-attempt lead `{label} is rate-limiting requests right now` (`:223-224`), the clock `Limit resets at HH:MM (in 2h 05m).` after a lead (`:459`, appended by `agent/turn_recovery.py:871`), and the spend lines `Billing or credits exhausted: <summary>` (`agent/conversation_loop.py:610`), `<provider> reported that billing, credits, or account entitlement is exhausted for <model>.` (`:581`) and `<provider> reported that your Claude subscription usage is exhausted for <model>` (`:566`).

The TUI-only copy is not read in messages (`tuiOnlyPatterns`): `The model provider is rate-limiting requests. Your message was not answered.` (`ui-tui/src/i18n/en/userMessages.ts:118`), the other TUI turn-error and dialog lines, and the credit tracker's status notices (`agent/credits_tracker.py:186-188`). `Your message was not answered` is not a line hermes sends over ACP and is not matched alone. Tests: `TestHermesMessageFailureCopy` (`internal/resume/resume_test.go`), and `TestHermesFinalMessageLimitArmsResume`, `TestHermesNormalAnswersDoNotArm`, `TestHermesLimitBeforeToolCallDoesNotArm`, `TestVibeFinalMessageCopyDoesNotArm` (`internal/ui/hermes_test.go`).

Also not checked: the `Limit resets at` clock is printed on a line of its own. A billing message followed by it is a spend cap when the billing line is on the same screen (PTY) or in the same chat turn; the billing line is then seen with the clock. A clock whose billing line has scrolled off the screen is a usage limit.

Resume message: `/retry`, which re-sends the failed turn in Hermes. It is the default for hermes; set `[resume] message` to override it for all agents.

Resume flag (from `hermes --help` only, UNVERIFIED at runtime): `hermes --continue` (the most recent session, or a named one with `--continue NAME`). Registry `ResumeArgs` is `["--continue"]`, so an exited hermes is relaunched with it. Picker row `hermes · resume last`; palette `resume hermes last session`. See `docs/features/session-resume.md`.

## Presets and sessions (M4, M8)
- `hermes · preset <name>` picker rows appear for a preset in `presets.toml` whose `agent = "hermes"`. The key is set only in the child's environment. Checked in tmux: with the key env var unset, the launch stops with `preset <name>: key not set — export <VAR>`. No hermes was started with a key.
- ACP: `session/list` and `session/load` are implemented in `internal/acp`, and the palette entry `resume hermes chat…` uses them because hermes advertises both. Their result shapes were not checked against hermes-acp, so the parsing is UNVERIFIED. No session was loaded from a real store.
