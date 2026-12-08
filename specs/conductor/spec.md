# Conductor: role-based agent orchestration

## Goal
Let the user define, once, which agent harness, model and thinking level fills each role (primary, reviewer, subagent), with ordered fallbacks and an optional multi-opinion panel, and then run a spec through them hands-off, one git worktree per spec.

All of bearcub's hard rules in `AGENTS.md` apply: only unmodified vendor CLIs are spawned, no credentials are read, no model API is called. The conductor chooses WHICH installed CLI runs with WHICH flags; it never talks to a model itself.

## User-facing behaviour
1. **The user sets everything up.** There are no baked-in model names. `bearcub conductor setup` is an interactive wizard (plain prompts, works without the TUI): for each role the user picks a harness from the detected agents (`internal/agents` detection), then types or picks a model, then picks a thinking level. Anything can be skipped (role disabled). Then it offers to add fallbacks for the role (repeat harness, model, thinking) and, for the reviewer, a panel (several harness/model/thinking triples that each give an opinion).
2. **Specs live in the project by default**: `<cwd>/specs/<name>/spec.md`. `specs_dir` in config changes it (relative to the project root, which is the git root of cwd, falling back to cwd).
3. **No parallel limit by default.** `max_parallel` (integer, `0` = unlimited) caps concurrently running spec runs; the user can set it in setup or config.
4. **Fallbacks:** when a role's agent exits non-zero, cannot start, or reports a usage/rate limit (reuse the existing limit detection in `internal/resume`), the conductor moves to the role's next entry and records which one it used. After the last entry the run is marked failed with the reason; nothing loops forever.
5. **Panel (multiple opinions):** a role with `panel` runs each entry on the same prompt, each in its own throwaway worktree off the run's branch, and collects each answer to `<run dir>/opinions/<n>-<harness>.md`; the conductor never merges them, it lists them in the run summary for the primary or the user.

## Config
`~/.config/bearcub/conductor.toml` (user) and `<project>/.bearcub/conductor.toml` (project, overrides per key, tables merged). Example:

```toml
specs_dir = "specs"
max_parallel = 0

[roles.primary]
entries = [
  { harness = "claude", model = "<user choice>", thinking = "high" },
  { harness = "codex",  model = "<user choice>", thinking = "medium" },   # fallback
]

[roles.reviewer]
entries = [ { harness = "claude", model = "<user choice>", thinking = "high" } ]
panel   = [ { harness = "codex", model = "<user choice>" }, { harness = "vibe", model = "<user choice>" } ]

[roles.subagent]
entries = [ { harness = "vibe", model = "<user choice>" } ]
```

`harness` must be a detected or custom agent name. `model` and `thinking` are free text validated only for being non-empty and free of control characters.

## How a model and thinking level reach a harness
A per-harness **adapter table** in `internal/conductor/adapters.go`, user-overridable under `[adapters.<harness>]` in the same TOML: how to express `model` and `thinking` as args or env for that harness's non-interactive/one-shot mode and for its interactive mode. Ship defaults for claude, codex, vibe, hermes, opencode, but VERIFY each against the real CLI's `--help` on this machine where the CLI is installed, and record what you verified and what you could not in `RESULT.md`. A harness with no known way to set thinking gets `thinking` ignored with a visible note in `plan` output, never an invented flag. `bearcub doctor` gains a conductor section: unknown harness, missing binary, harness with no model flag.

## Commands
- `bearcub conductor setup`: the wizard; writes the user file (or `--project` for the project file); never overwrites without showing a diff and asking.
- `bearcub conductor show`: the effective merged config.
- `bearcub conductor plan <spec-name|path>`: dry run. Prints the run directory, branch/worktree names, the role chain with fallbacks and panel, the exact argv for each (with secrets never printed), and any adapter caveats. No processes, no worktrees.
- `bearcub conductor run <spec-name|path> [--dry-run]`: creates a worktree and branch `conductor/<spec-name>` (using `git worktree`, refusing a dirty or missing repo with a clear error), starts the primary as a pane/tab in the running bearcub workspace if one exists, otherwise as a plain child process with output to `<run dir>/primary.log`; on primary success starts the reviewer (panel entries too) with a prompt to review `git diff <base>..HEAD` of that branch and write findings to `<run dir>/review.md`; writes `<run dir>/summary.md` (who ran, which fallback, exit codes, durations, branch, paths). The run directory is `<project>/.bearcub/runs/<spec-name>-<timestamp>/`.
- `bearcub conductor status`: lists runs and their state from the run directories.
Never push, never merge, never touch remotes; the user merges the branch.

## Implementation notes
- New package `internal/conductor` (config + validation + merge, adapters, planner, runner with an injectable process-starter and git interface for tests). `cmd/bearcub` wires the subcommand. Reuse existing packages (`agents`, `resume` limit detection, `layout`/`workspace` for panes, `safefile` for writing config, `notify`).
- Config writes go through `safefile`/`configwrite` conventions already in the repo; the wizard must never write secrets (there are none in this config; reject values that look like keys using the existing `secrets` detector).
- Tests use fake agent scripts on PATH (no real CLIs): fallback on non-zero exit, fallback on a limit message, panel collects N opinions, `max_parallel`, dirty repo refusal, plan output stability (golden), config merge and validation errors, wizard driven from scripted stdin.

## Docs (mandatory, per AGENTS.md)
`docs/features/conductor.md`, status row in `docs/README.md`, `docs/architecture.md` entry, README command list.

## Release (so a workable build is installable)
Add `.github/workflows/release.yml`: on a pushed tag `v*`, build `cmd/bearcub` with `CGO_ENABLED=0` for linux amd64 and arm64, upload `bearcub-linux-amd64` and `bearcub-linux-arm64` plus a `SHA256SUMS` file as release assets using `gh release create`/`upload` with the workflow's `GITHUB_TOKEN` (permissions: contents write). Do not tag or release yourself.

## Out of scope
Any HTTP call to a model provider, reading credentials, MCP server for agents-driving-agents, auto-merging, remote machines, GUI.

## Done when
`go build ./... && go vet ./... && go test ./...` pass; `gofmt -l .` is empty; `bearcub conductor setup` works end to end against fake agents in a temp HOME; `plan` and `run --dry-run` print sensible output; docs and `specs/conductor/RESULT.md` written with real command output and everything unverified listed.
