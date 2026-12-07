# Transcript export
Status: working with unit tests (path rules, file name, Markdown structure, token masking everywhere text is written, redaction of diffs and notices, exclusion of stderr, tool output and env, fence length, mode 0600, no overwrite, the palette entry through the real Cmd and its result). Not yet exported from a live agent session.

What it does: the palette entry `export chat transcript` (on a focused chat pane; no key) writes the pane's transcript as Markdown and shows the path in the status line: `transcript written to <path>`.

Where: `$XDG_DATA_HOME/bearcub/transcripts/` when `XDG_DATA_HOME` is an absolute path, else `~/.local/share/bearcub/transcripts/`. A relative `XDG_DATA_HOME` is ignored. The directory is created with mode 0700 if missing.

File name: `<agent>-<YYYYmmdd-HHMMSS>.md` (local time, agent name reduced to letters, digits, `-` and `_`). A second export in the same second gets `-2`, `-3`, and so on; an existing file is never overwritten.

Writing: the Markdown is built from the transcript in the update loop, then written by a Cmd to a temporary file in the same directory, synced, given mode 0600, and linked into place with `os.Link`, which fails if the name exists. Where hard links are not supported, the export creates the name with `O_CREATE|O_EXCL` (an empty placeholder it owns), then renames the temporary file over that placeholder. A file that is there, or that appears before the rename, is never replaced: the export moves on to the next suffix. A reader never sees a partial file (the fallback swaps in the full file in one rename), and no temporary file is left behind.

Contents:
- A header with the agent name (its title when it has one), the date, and the working directory.
- `## You` for each user message; `## Agent` for each agent message, raw Markdown as the agent sent it (token-shaped strings masked).
- Thoughts in a collapsed `<details>` block.
- Tool calls: `### Tool call: <title>` with status and kind. Each file change is a ```` ```diff ```` block: the whole file as hunks, with secret-looking lines masked by `textdiff.Redact`. The fence is longer than any backtick run in the diff. A change too large to diff is noted.
- `## Plan` with the plan entries.
- Notices as blockquotes.

Token masking: every string written to the file (user and agent text, thoughts, tool titles, kinds, statuses, diff paths and lines, plan entries, notices, the header's agent and directory) goes through `sanitize.Redact`. Token shapes: `sk-…`, `ghp_`/`gho_`/`ghu_`/`ghs_`/`ghr_…`, `github_pat_…`, `xox…-` (Slack), `AKIA…` (AWS access key ids) and `Bearer <token>`. Generic rules: a value after a secret-ish name (`api_key`, `access_token`, `secret`, `private_key`, `*_API_KEY`, `*_TOKEN`, `*_SECRET`, `*_KEY`; a password from 8 characters) with `=`, `:` or a space, a value of 16 or more characters, and a `key`, `api_key`, `token` or `access_token` URL query value; a standalone run of exactly 32 hex digits with a digit and a letter. Git SHA-1 (40), sha256 (64) and dashed UUIDs are not masked. Each match is written as `••••`. The same function masks the stderr and error text shown in chat panes.

Never included: the tool call's output text, agent stderr (including the stderr tail a failed chat shows), environment variables, keys or credentials.

Key files:
- `internal/ui/export.go`: `transcriptDir`, `transcriptFileName`, `transcriptMarkdown` (pure), `writeTranscriptFile`, `exportTranscript`, `exportCmd`.
- `internal/sanitize/sanitize.go`: `Redact` (aggressive token masking for display and export; every match is masked, placeholders included, and `Bearer` masks the whole following value) and `Short`/`Chrome` (one-line display strings). `SecretShaped` is the precise check for skill import and is not used here.
- `internal/ui/export_test.go`: the tests listed above.
- `internal/chat/transcript.go`: `Notice.Stderr` and `AddStderr`, which keep stderr out of exports.

Known gaps:
- Token masking is by shape and by name only. A secret that has neither a listed shape nor a secret-ish name before it is written as is.
- Diffs are masked by line content, as in `textdiff.Redact`. A secret in a line that does not look like one is not masked.
- Tool call output is left out entirely, including output that is useful for reading the session later.
- Exports are not updated after they are written; export again for a longer transcript.
