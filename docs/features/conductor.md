# Conductor (role-based agent orchestration)

Status: working for the config, adapter, plan, setup, run and status commands, and the doctor section; unit-tested with fakes and with fake agent scripts on PATH; `plan` and `setup` also run against this repository's own spec and against real detected agents; no real agent session was ever started by a run (only fake agents ran; see `specs/conductor/RESULT.md` for what is verified and what is not).

What it does: you define once, per role, which installed agent harness fills the role and with which model and thinking level, with ordered fallbacks and, for the reviewer, a panel of extra opinions. `bearcub conductor run <spec>` then runs a spec through them hands-off: one git worktree per spec, the primary implements, the reviewer (and the panel) review `git diff <base>..HEAD` and write their findings into the run directory. bearcub only chooses which unmodified vendor CLI runs with which flags; it never talks to a model provider, never reads credentials, never pushes, never merges, never touches remotes (AGENTS.md hard rules).

Design: `specs/conductor/spec.md` (the spec this implements).

## Commands

```
bearcub conductor setup [--project]   # the wizard (plain prompts, no TUI)
bearcub conductor show                # the effective merged config
bearcub conductor plan <spec>         # dry run: run dir, branch, worktree, argv per entry
bearcub conductor run <spec> [--dry-run]
bearcub conductor status              # the runs of this project and their state
```

- `setup` writes the user config, or with `--project` the project config. It never overwrites without showing the result, a unified diff against the existing file, and a y/N. A changing file is backed up beside it as `<file>.bak` (the previous backup is replaced) and the new one is written atomically with mode 0600. A refused or interrupted (EOF) setup writes nothing. Key-shaped values are refused (the presets secret-shape detector).
- `show` prints the merged configuration as TOML; a config whose harnesses are unknown still prints, and the exit code is 1 with the problem on stderr.
- `plan` starts and creates nothing. It prints the spec path, branch `conductor/<spec-name>`, the worktree, the run directory pattern, the review diff base, every role's fallback chain, the panel, the exact argv of every step (the prompt argument shown by size, never printed in full: the prompt inlines the spec text, capped at 64 KiB, else it references the file), each step's log and output paths, the adapter caveats, and warnings for harnesses that are not installed.
- `run` refuses a repository with uncommitted changes to tracked files (untracked files, including `.bearcub/` itself, do not block), refuses an existing `conductor/<spec>` branch or worktree, and applies `max_parallel`. It cuts `<project>/.bearcub/worktrees/<spec-name>` on branch `conductor/<spec-name>` from HEAD, records the base SHA, then:
  1. runs the primary entries in order in the worktree. A non-zero exit, a start failure, or a usage/rate limit in the child's output tail (read with `internal/resume`'s detectors, the harness's family) moves to the next entry and records why. The current attempt always writes `primary.log`; a failed attempt's log is kept as `primary-<n>-<harness>.log`.
  2. on primary success, runs the reviewer entries the same way (`review.log`, `review-<n>-<harness>.log`), with a prompt to review `git diff <base>..HEAD` and write `<run dir>/review.md`.
  3. runs the reviewer panel: each entry on the same prompt, each in its own throwaway worktree `<project>/.bearcub/worktrees/<spec>-panel-<n>` detached at the run branch, writing `<run dir>/opinions/<n>-<harness>.md`; the worktree is removed after the entry (a failure is recorded, not fatal, and the remaining opinions are still collected). The conductor never merges the opinions; `summary.md` lists them for the primary and the user.
  4. writes `<run dir>/summary.md` (state, who ran, which fallback and why, exit codes, durations, branch, worktree, base, spec, paths, the subagent note) and `state.json`.
  `--dry-run` prints the plan and creates nothing.
- `status` lists the run directories of the project (newest first) with their state (`running`, `done`, `failed`), the primary harness that succeeded, the branch, and the failure reason when there is one.

The run directory is `<project>/.bearcub/runs/<spec-name>-<timestamp>/`. The project root is the git root of the working directory, falling back to the directory itself (only `run` needs a repository; the others work anywhere).

Exit codes: 0 ok, 1 error, 2 usage. A failed run exits 1.

## Roles and config

Roles: `primary` (implements the spec), `reviewer` (reads the diff), `subagent` (configured for the primary's own use; the runner records it in `summary.md` and does not launch it, because the spec defines no subagent step). Anything can be skipped: a role with no `entries` is disabled.

Config files: `~/.config/bearcub/conductor.toml` (user, `$XDG_CONFIG_HOME` respected) and `<project>/.bearcub/conductor.toml` (project). The project file overrides per key; tables merge per key. Both are read through `safefile` and parsed with toml-edit; unknown keys are errors (a typo is reported, not ignored). Secret-shaped values are refused: there are no credentials in this file.

```toml
specs_dir = "specs"      # relative to the project root; .. and absolute paths refused
max_parallel = 0          # 0 = unlimited cap on concurrently running runs (best effort: counted from state files, no lock)

[roles.primary]
entries = [                        # ordered fallback chain; 16 max per list
  { harness = "claude", model = "opus", thinking = "high" },
  { harness = "vibe",  model = "mistral-large", thinking = "high" },  # fallback
]

[roles.reviewer]
entries = [ { harness = "hermes", model = "anthropic/claude-sonnet-4.6", thinking = "high" } ]
panel   = [ { harness = "vibe", model = "mistral-large" } ]  # extra independent opinions

[roles.subagent]
entries = [ { harness = "vibe", model = "mistral-large" } ]
```

`harness` must be a detected built-in agent name or a `[[agent]]` custom name (validated against `internal/agents` detection). `model` and `thinking` are free text, validated only for being non-empty, one line and not secret-shaped.

## Adapters

A per-harness adapter table says how `model`, `thinking` and the one-shot prompt reach a harness, as argument templates (and optional `KEY=value` env templates) with `{model}`, `{thinking}` and `{prompt}` placeholders. The model and thinking templates apply to the harness's one-shot mode and its interactive mode alike (for the shipped harnesses the same flags do both).

Shipped defaults, verified against the installed CLI's `--help` on the dev machine (2026-11-30) where installed:

| harness | model | thinking | one-shot | verified |
|---|---|---|---|---|
| claude | `--model {model}` | `--effort {thinking}` | `-p {prompt}` | yes (`claude --help`, 2.x) |
| vibe | `--model {model}` | `--thinking {thinking}` | `-p {prompt}` | yes (`vibe --help`) |
| hermes | `-m {model}` | `--reasoning {thinking}` | `-z {prompt}` | yes (`hermes --help`) |
| codex | `--model {model}` | `-c model_reasoning_effort={thinking}` | `exec {prompt}` | NO (not installed; from the codex CLI's documented interface) |
| opencode | `--model {model}` | none known | `run {prompt}` | NO (not installed; no thinking flag known, thinking is ignored) |

A harness with no known thinking flag gets `thinking` ignored with a visible note in `plan` output and a doctor warning, never an invented flag. A harness with no known one-shot form is refused by `run` (nothing can be sent). Overrides, per key over the default:

```toml
[adapters.mycustom]
model_args    = ["--m", "{model}"]     # at least one element must contain {model}
thinking_args = ["--reasoning", "{thinking}"]
oneshot_args  = ["run", "{prompt}"]    # must contain {prompt}
env           = ["MYCUST_MODEL={model}"]
note          = "shown in plan output"
```

A `[[agent]]` custom agent's fixed `args` come after its binary and before the adapter flags. Its limit-detection family is its `family` when set, else its own name, so the `*` built-in detectors still apply.

## Specs

`<project>/<specs_dir>/<name>/spec.md` by default (`specs_dir` is relative to the project root). A path is taken as the spec file itself when it contains a separator or ends in `.md`; the spec name (the branch suffix) is the directory base of a `spec.md`, else the file stem. Names are lowercase letters, digits, `.`, `_`, `-`.

## Doctor

`bearcub doctor` has a `conductor` group after `config`: the user and project files parse and merge (`fail` on a broken file, `info` when not configured), every configured harness is a known agent (`fail` on an unknown name), a known name with a missing binary is `warn` (still a valid fallback target), and adapter caveats are `warn`: no one-shot form, or a model set with no model flag known.

## Known gaps

- The primary always runs as a plain child process with output to `<run dir>/primary.log`. The spec's "starts the primary as a pane/tab in the running bearcub workspace if one exists" is not wired: the TUI has no listener for external run requests. A pane integration would need new IPC.
- `max_parallel` counts running states from the run directories; two runs started in the same instant can both pass, so the cap is best effort.
- The child is killed (SIGKILL via exec.CommandContext) when the conductor process is interrupted; the failed attempt is recorded as-is.
- `review.md` and the opinions are whatever the agents write; the conductor only records whether the file appeared.
- The reviewer reads `git diff <base>..HEAD`; if the primary made no commit, the diff is empty and the review says so.

Key files: `internal/conductor/` (`config.go` parse/validate/merge, `adapters.go` the adapter table and argv building, `planner.go` the plan, prompts and rendering, `toml.go` config serialization, `wizard.go` setup, `git.go` the git interface, `runner.go` the run and its state, `cli.go` the command line), `internal/doctor/conductor.go`, `cmd/bearcub/main.go` (`conductorMain`).
