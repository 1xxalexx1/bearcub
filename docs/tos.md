# ToS compliance notes

Researched 2026-11-29. Not legal advice. Re-check when a vendor changes terms.

## Verdict

Running the **unmodified** official CLIs as child processes, with the user
signed in through the CLI's own login and bearcub never touching tokens or
calling APIs, is the pattern vendors allow. What gets people banned is
extracting subscription OAuth tokens and using them from a third-party
harness (the OpenClaw pattern). bearcub must never do that.

## API keys

The user's own API keys (OpenCode Zen/Go, OpenRouter, ...) are the route
vendors point third-party tools to, so presets are fine. bearcub still never
makes the API call itself; it passes the key to the agent CLI's environment.
Keep usage within each key provider's own terms (no reselling/sharing keys).

## Anthropic (Claude Code)

From https://code.claude.com/docs/en/legal-and-compliance :

- Allowed: the restrictions do not prevent "an end user from signing in to the
  unmodified Claude Code binary with their own Claude subscription".
- Forbidden: "developers may not collect, store, or intermediate Claude.ai
  credentials or session tokens — sign-in to a Claude account must complete
  through Anthropic's own flow."
- Forbidden: offering Claude.ai login in your own app, or routing requests
  through Free/Pro/Max/Ultra credentials on behalf of users.
- "The Claude Code binary must not be modified."
- Products using the Agent SDK should use API-key auth. Feb 2026 reporting
  quotes Anthropic saying subscription OAuth in other tools "including the
  Agent SDK" violates the Consumer Terms. => bearcub uses the `claude` binary,
  not the SDK.
- Plan limits assume "ordinary, individual usage".
- Preinstalling/running Claude Code in your products needs Commercial Terms.
- Subscriptions stopped covering third-party tool usage on 2026-04-04
  (secondary reporting).

## Google (Gemini CLI / Antigravity)

From https://geminicli.com/docs/resources/tos-privacy :

- Directly accessing the services powering Gemini CLI using third-party
  software (example: OpenClaw with Gemini CLI OAuth) is a violation and can
  lead to suspension. Many 403 ToS bans reported on the Google AI forum.
- Gemini CLI was replaced by Antigravity CLI on 2026-06-18. Open forum
  questions ask whether wrapping the official `agy` CLI is fine; no official
  answer found. Treat as slightly grey: spawn the official binary only, never
  touch its auth.

## OpenAI (Codex)

- No explicit policy found on GUIs wrapping Codex CLI. Signing in with ChatGPT
  applies ChatGPT Terms of Use, which restrict automated extraction of output.
  Codex ships official programmatic modes (`codex exec --json`,
  `codex app-server`) intended for integration; using those via the
  unmodified binary is the low-risk route. T3 Code does exactly this.

## Mistral (Vibe)

- Apache-2.0 CLI. Official ACP entrypoint `vibe-acp` exists for editor
  integrations (Zed lists it). Using it is the intended integration path.

## Sources

- https://code.claude.com/docs/en/legal-and-compliance
- https://www.theregister.com/2026/02/20/anthropic_clarifies_ban_third_party_claude_access
- https://aihackers.net/posts/anthropic-claude-code-oauth-policy-feb-2026/
- https://geminicli.com/docs/resources/tos-privacy
- https://discuss.ai.google.dev/t/is-invoking-the-official-antigravity-cli-agy-print-from-a-third-party-developer-tool-an-acceptable-use/175462
- https://help.openai.com/en/articles/11369540
- https://community.openai.com/t/building-a-browser-to-codex-bridge-via-codex-mcp-server-tou-clarification-needed/1375345
- https://docs.openclaw.ai/providers/opencode (OpenCode Zen/Go key + provider ids, secondary)
- https://docs.docker.com/ai/docker-agent/providers/opencode-zen/
- https://github.com/anomalyco/opencode/issues/17541 (Zen key vs Go)
- https://docs.mistral.ai/mistral-vibe/introduction
- https://zed.dev/acp/agent/mistral-vibe
- https://raw.githubusercontent.com/pingdotgg/t3code/main/README.md

## Auto-resume on usage limits

`features/auto-resume.md`. Opt-in per pane (`[resume] enabled`, or `ctrl-a R`). When an agent reports a limit and a reset time is known, bearcub waits for it, then types the configured message (default `continue`) into the agent's own unmodified CLI on the user's own session, once per reset. Bearcub does not bypass or work around a limit, does not switch accounts, keys or presets to get past it, does not call any model API, and does not read credentials. Relaunching an exited agent uses only its own resume flag (`--continue`). Repeated attempts are capped (`max_attempts`) and backed off.
