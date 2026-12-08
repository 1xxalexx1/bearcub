# Conductor implementation result

Date: 2026-12-08. Branch `conductor` (this worktree). All commands below were
run on this machine; everything else is listed under "Unverified" at the end.

The spec is `specs/conductor/spec.md`. Nine commits implement it, one per
step: config+validation+merge, adapters, planner+`plan`, wizard `setup`,
runner+`run`/`status`, doctor section, docs, release workflow, this file.

## Gates (real output)

```
$ go build ./... && go vet ./... && gofmt -l . && go test ./...
(all 28 packages ok; gofmt prints nothing; exit 0)

$ GOOS=windows go vet ./...        # ok (the pure config/adapter/planner files
$ GOOS=freebsd go vet ./...        #  compile; git/runner/cli are unix-only)

$ go test ./internal/conductor/ ./internal/doctor/ -count=1
ok  github.com/1xxalexx1/bearcub/internal/conductor  1.046s
ok  github.com/1xxalexx1/bearcub/internal/doctor     0.013s
```

The conductor and doctor test suites cover: config parse (strict unknown-key
errors, secret-shape refusal, control-char refusal), merge per key, adapter
overrides and placeholder rules, plan rendering (golden), spec resolution,
prompts (inline cap, review diff, panel numbering), the wizard driven from
scripted stdin (fallbacks, panel, retries, refusal, interruption, secret
rejection, diff+backup), the runner (happy path, fallback on non-zero exit /
on a limit / on a start failure, all-entries-fail, panel failure recorded
not fatal, dirty repo refusal, missing repo, existing branch, max_parallel,
interrupted, status listing) and the CLI commands end to end with fake agent
scripts on PATH.

## Adapter verification against the installed CLIs

Verified from each installed CLI's `--help` on this machine (2026-12-08):

- claude 2.1.339: `--model <model>`, `--effort <level>` ("low, medium, high,
  xhigh, max"), `-p, --print` non-interactive. So thinking maps to `--effort`
  (there is no `--thinking` flag); the plan prints that note.
- vibe 3.2.1: `--model <ALIAS>`, `--thinking <LEVEL>` ("off, low, medium,
  high, xhigh, max, or a level the model lists"), `-p, --prompt` headless.
- hermes 1.0.0: `-m, --model MODEL`, `--reasoning LEVEL` ("none, minimal,
  low, medium, high, xhigh, max, or ultra"), `-z, --oneshot PROMPT`.

NOT verified by execution (see Unverified): the flags are taken from each
CLI's help text; no one-shot run against a real CLI was ever made by the
conductor.

## Live runs (fake agents, no real CLI session)

`setup` end to end against fake agents in a temp HOME: a fake `claude` script
on PATH plus a custom `[[agent]] fakebuddy` were both offered as detected
harnesses; answering the wizard wrote `conductor.toml` (mode 0600):

```
specs_dir = "specs"
max_parallel = 0

[roles.primary]
entries = [
  { harness = "claude", model = "opusmax", thinking = "high" },
  { harness = "fakebuddy", thinking = "low" },
]

[roles.reviewer]
entries = [
  { harness = "hermes" },
]
```

`plan` against this repository's own spec (`specs/conductor/spec.md`, with a
scratch user config):

```
$ bearcub conductor plan conductor
conductor plan: conductor

spec:      /…/conductor/specs/conductor/spec.md
branch:    conductor/conductor
worktree:  /…/conductor/.bearcub/worktrees/conductor
run dir:   /…/conductor/.bearcub/runs/conductor-<timestamp>/
review diff: git diff <base>..HEAD (recorded when the run starts)

primary:
  1. "claude" "--model" "opus" "--effort" "high" "-p" "<prompt: 7422 bytes, starts "You are the primary agent of a bearcub conductor run.">"
     log:    primary.log
     note:   thinking is passed as --effort (claude --help)
  2. "vibe" "--model" "mistral-large" "--thinking" "high" "-p" "<prompt: 7422 bytes, …>"
     log:    primary.log
     (fallback: used when entry 1 fails, cannot start or hits a limit)

reviewer:
  1. "hermes" "-m" "anthropic/claude-sonnet-4.6" "--reasoning" "high" "-z" "<prompt: 703 bytes, …>"
     writes: review.md
     log:    review.log
  panel:
    1. "vibe" "--model" "mistral-large" "-p" "<prompt: 867 bytes, …>"
       writes: opinions/1-vibe.md
       log:    opinions/1-vibe.log
```

`run` with fake agent scripts on PATH in a fresh repo (fake claude/hermes/vibe
that write the findings file their prompt names; the fake primary also makes a
commit in its worktree):

```
$ bearcub conductor run demo
conductor: run demo: branch conductor/demo, worktree /tmp/cdemo/.bearcub/worktrees/demo, base 86bfead…
conductor: primary: claude (entry 1) starting in /tmp/cdemo/.bearcub/worktrees/demo
conductor: reviewer: hermes (entry 1) starting in /tmp/cdemo/.bearcub/worktrees/demo
conductor: reviewer: vibe (entry 1) starting in /tmp/cdemo/.bearcub/worktrees/demo-panel-1
conductor: run demo done: conductor/demo (review and panel in /tmp/cdemo/.bearcub/runs/demo-20261208-201757)

$ bearcub conductor status
run                                state    primary            branch
demo-20261208-201757               done     claude             conductor/demo
```

The run directory held `primary.log`, `review.log`, `review.md`,
`opinions/1-vibe.md`, `opinions/1-vibe.log`, `state.json`, `summary.md`.
The branch had the fake primary's commit (`git log --oneline conductor/demo`:
`e0559cb demo: add hello.txt`); the panel worktree was removed after its entry
(`git worktree list` shows only the main and run worktrees); `state.json`
recorded `"state": "done"`, both findings files as `"wrote": true`, and the
durations.

Fallback, live (fake claude exits 1, vibe succeeds):

```
conductor: primary: entry 1 (claude) failed: primary (entry 1, claude) exited 1
conductor: primary: falling back to entry 2 (vibe)
summary.md: - harness: vibe (entry 2 of the fallback chain)
            - fallback: entry 1 (claude) failed: primary (entry 1, claude) exited 1
run dir:     primary-1-claude.log kept beside primary.log
```

The same path was exercised in unit tests for a start failure (binary missing)
and for a limit (fake output `API Error: 429` read by the real
`internal/resume` detectors wired through `detectLimitFunc`; the state
records `limit hit (API Error: 429)`).

`doctor` conductor section, live (config naming claude/vibe/hermes, run with
a PATH without them to show the missing-binary warning; with the real PATH
the same config prints `ok config parses (roles, adapters)` and
`ok harnesses 3 distinct harnesses, all installed`):

```
conductor
  [ok  ] config                 parses (roles, adapters)
  [warn] harness claude         not installed (a step using it cannot start and falls through to the next entry)
           fix: install it, or move it after an installed entry
  …same for vibe and hermes…
```

Also verified live: `show` (merged output), `run --dry-run` (plan output,
nothing created), dirty-repo refusal (`the repository is dirty: commit or
stash your changes first (the run branch is cut from HEAD)` — only tracked
files count; `.bearcub` untracked files do not block), and an existing-branch
refusal.

## Cost note

While bringing up the PATH-based test, one test run accidentally resolved
`claude` to the real CLI (the fake script directory was not populated first)
and started up to four real `claude -p` sessions on a throwaway repo (~44 s
wall time) before the guard that refuses harnesses outside the fake bin dir
was added. That is the only real agent usage in this work; every other run in
tests and demos used fake scripts. Quota impact: those sessions may have
billed a small amount.

## Unverified (honest list)

- No real agent session was ever run by `bearcub conductor run`. Every
  execution test and demo used fake scripts; the run flow against claude,
  vibe or hermes as real primaries/reviewers is UNVERIFIED.
- codex and opencode are not installed on this machine: their adapter
  defaults (`codex --model/-c model_reasoning_effort=/exec`, `opencode
  --model/run`, no thinking flag known for opencode) come from each CLI's
  documented interface, not from a `--help` here. The plan and doctor mark
  them UNVERIFIED.
- The adapter flags were verified from `--help` text only: whether the real
  CLIs accept the exact combined argv in one-shot mode (for example
  `claude --model X --effort high -p "<prompt>"` or
  `hermes -m X --reasoning high -z "<prompt>"`) was never executed.
- The spec's "starts the primary as a pane/tab in the running bearcub
  workspace if one exists" is NOT wired: the TUI has no listener for external
  run requests, so the primary always runs as a plain child process with
  output to `<run dir>/primary.log`. A pane integration needs new IPC.
- The `[[agent]]` custom-agent limit family (`family`) is wired into the
  detector but no custom agent was run against a limit text.
- `max_parallel` is best effort: it counts `running` states from the run
  directories with no lock, so two runs started in the same instant can both
  pass.
- The release workflow (`.github/workflows/release.yml`) was never executed:
  no tag was pushed, no release created (per the task rules). Its YAML is
  valid (`python3 -c "import yaml; yaml.safe_load(...)"`) but the `gh release`
  steps run only in GitHub.
- Windows and FreeBSD: only `GOOS` cross-vet was run (as the repo's CI does);
  no binary was run there.
- The reviewer/panel prompts ask the agents to write `review.md` and
  `opinions/<n>-<harness>.md` themselves; only fake agents (which do write
  them) were observed. A real agent that does not write the file is handled
  (the state records `wrote: false`, the summary says "not written"), but
  that path was not seen with a real CLI.
