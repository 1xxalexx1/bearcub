# Doctor (`bearcub doctor`)
Status: working (unit tests with fakes for every branch: agents, terminal, keyring probe, config files, notify, saved-layout directory, exit codes, text and JSON output, no secret in output; the real binary was run on the dev machine, read-only)

What it does: `bearcub doctor` prints a checklist of what bearcub needs and what is missing. Each line is `ok`, `warn`, `fail` or `info`. Every `warn`, `fail` and `info` line has a one-line `fix:` hint. The exit code is 1 when a check fails, else 0. Warnings and info do not fail. `bearcub doctor --json` prints the same checks as JSON (`ok`, `counts`, `checks`). The first line of the text output is `bearcub <version>` (the same string `bearcub --version` prints; see `README.md`, CLI).

It never writes to disk and never reads a secret. It does not start the TUI.

Checks, in order:
- **agents**: each registry agent, then each `[[agent]]` from config.toml, shown as `<name> (custom)` (see `custom-agents.md`). Found on PATH and its version from the picker's own detector (`warn` when not found or the version call fails; a custom agent without `version_args` is found without a version call). An absolute binary that is not usable says why: `<path> is not executable` with the fix `chmod +x <path>`, `<path> is a directory`, or `<path> not found`. The version text is sanitized (no escape sequences or control characters) and the version command reads at most 64 KiB of output. A config problem in the `[[agent]]` tables is one `warn` line under this group with the skipped entries named. For agents with a `resume.CheckedAgainst` entry (claude, vibe, hermes, codex), one more line `<name> auto-resume`, placed after the version line: `ok` when the installed version equals the version the limit wording was checked against (`wording checked against <v>`); `warn` when it is newer: the detail says `<agent> <w> is newer than the version bearcub's limit wording was checked against (<v>); auto-resume may miss a limit`, and the fix is `check a real limit screen with `bearcub limit-check --agent <name>``; `info` when it is older. No line when the version is unknown, the agent is missing or its version call failed, or the agent is a `[[agent]]` custom one. These lines never change the exit code (only `fail` does). See `features/auto-resume.md` for how the table is kept.
For agents with an ACP entrypoint (vibe, hermes), whether it is on PATH. A registry entry that is only another agent's entrypoint (`vibe-acp` for vibe) has no row of its own: its line is the `vibe ACP entrypoint` line. For claude, whether the stream-json mode is available. That check is the binary being found: the mode is not run.
- **terminal**: `TERM` (warn when unset or `dumb`), `COLORTERM` (truecolor or 24bit is ok, unset is info), `NO_COLOR` (set means the mono theme). Terminal size, only when stdout is a terminal (warn below 80x24).
- **keyring**: asks the OS keyring (go-keyring) for a probe item, service `bearcub-doctor`, user `probe`. "Not found" means the keyring answered and is ok. Any other error means it is unavailable (warn), with the hint to install or start gnome-keyring or KWallet, or to use `key = "env:VAR"` presets.
- **config**: `config.toml` (parses `[resume]`, `[notify]`, `theme` and `mouse` with the app's own readers), `presets.toml` (count of presets, or the built-in defaults when absent; the env variable names of any preset with `env` extras, never their values), and the canonical store with `mcp.toml` (counts, or the loader's error). Parse errors come from the existing loaders, which do not echo values. A key-like field in presets.toml fails the check with the loader's message, which never includes the value.
- **notify**: the desktop notifier is looked for only when `[notify] desktop = true`. Otherwise it is info. On macOS it is `/usr/bin/osascript` (or notify-send if installed); elsewhere notify-send. Warns with the matching fix hint when neither is found.
- **saved layouts**: the directory of the saved layout files. Checked with stat only: it exists, is a directory, and has the owner write bit. Nothing is written to test it.

Keyring note: the probe runs the same lookup as a preset read, so on a locked login collection the Secret Service may ask you to unlock it. Nothing is created or changed. The probe item is never written.

Environment: only `TERM` and `COLORTERM` values are printed. No other environment value and no key is ever printed.

How to use:
```
bearcub doctor
bearcub doctor --json
```

Key files:
- `internal/doctor/doctor.go`: `Env` (every outside dependency), `Run`, `Report`, `Render`, `WriteJSON`, `DefaultEnv`.
- `internal/doctor/checks.go`: one function per group; `wordingCheck` for the auto-resume version line.
- `internal/resume/version.go`: `CheckedAgainst`, `VersionOf`, `CompareVersions`.
- `internal/doctor/doctor_test.go`: fakes for the PATH, the agent runner, the keyring, the file system and the terminal.
- `cmd/bearcub/main.go`: `doctorMain` (flags) and dispatch.

Known gaps:
- `config.toml` and `presets.toml` are read through `safefile.ReadFile` (the same checks as the loaders: a symlink is followed; a FIFO, device, socket, directory or a file over 1 MiB is refused with an error that names the file, and the contents are never read). A refused file shows as a failed config check.
- The agent checks do not run the agent's stream-json or ACP mode; "found" is the whole test.
- The version is whatever the agent's `--version` prints. Doctor compares one `x.y.z` with `resume.CheckedAgainst`: a bare one that starts the text, else the one that follows the agent's name (matched without regard to case), else one written with a `v`, else the first (a major of 1000 or more, such as a year, is not a version). A newer version is a warning, not proof that the wording changed; a same-version install is `ok` because the wording was checked against that version, not against a live limit.
- The keyring check uses the real Secret Service on Linux and Keychain or Credential Manager elsewhere. Doctor was run on Linux only; on this dev machine the Secret Service is not on the session bus, so it reports unavailable.
- The saved-layout check looks at mode bits, not at what the file system would allow. A read-only mount behind a writable mode is not seen.
