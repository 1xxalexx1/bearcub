# `bearcub key` command line
Status: in progress (works from the shell, including hidden typed entry at a terminal; not checked against a real OS keyring). The TUI has a presets pane for the same set, delete and test actions (palette `API-key presets`, see `docs/features/api-key-presets.md`); it uses the same `StoreKey` and `DeleteKey` functions as this CLI.
What it does: Lists, stores, deletes and checks the API-key presets from SPEC §4.4 without starting the TUI. It never calls a model API and never prints a full key.

How to use:
```sh
bearcub key list                              # presets, key source, masked status
printf '%s\n' "$KEY" > keyfile && bearcub key set openrouter < keyfile && rm keyfile
bearcub key delete openrouter                 # asks [y/N] at a terminal
bearcub key delete openrouter --yes           # no prompt (required when not on a terminal)
bearcub key test openrouter                   # checks the agent CLI starts with the key set
bearcub key help
```
`set` at a terminal prints `Key for <preset>: `, reads the key with no echo (`term.ReadPassword`), and then applies the same checks as the piped path. The shared `checkKey` trims surrounding whitespace and refuses an empty key, a key with internal whitespace, a control or invisible (Unicode format) character, or invalid UTF-8. Its errors name the source (stdin or the terminal), never the input. Ctrl-C while typing restores the terminal, stores nothing and exits 130. Otherwise `set` reads one line from stdin: a pipe or a redirected file works. Presets with `key = "env:VAR"` are never stored; export `VAR` in your shell.

Hidden input uses `golang.org/x/term` v0.48.0 (which pulls `golang.org/x/sys` to v0.50.0). The terminal check is `term.IsTerminal` on stdin. Pipes and redirected files take the stdin path. `/dev/null` is no longer treated as a terminal, which changes one case: `bearcub key delete <preset> </dev/null` now needs `--yes` instead of reading an empty answer from the prompt.

`test` resolves the key with `presets.Resolve`, finds the agent binary on the PATH from the environment, and runs `<agent> --version` with that environment and a 10 second limit. The agent's output is discarded, so an agent that prints its environment cannot leak the key. It reports "ok" for exit 0, "failed" with the exit status otherwise, and says when the binary is not on PATH. It does not call the provider's API.

`list` also prints `env for <preset>: NAME, ...` for presets with `env` extras. Names only, never values. `list` status values: `set (sk-or-…a1b2)`, `not set`, `env var missing` (for `env:` presets), `keyring unavailable` (the keyring returned an error; the message does not say why).

Presets come from `$XDG_CONFIG_HOME/bearcub/presets.toml` (default `~/.config/bearcub/presets.toml`), or the three built-in presets when the file is missing. See `docs/features/api-key-presets.md`.

Key files:
- `internal/keycli/keycli.go`: `Run`, the list, set, delete and test commands, stdin and hidden-entry reading (`readKeyLine`, `readKeyHidden`, shared `checkKey`), `lookPath` over the given environment, and the exported `StoreKey` and `DeleteKey` that the presets pane calls
- `internal/keycli/terminal.go`: `ReadHidden(fd)`, the no-echo reader. Watches for SIGINT while it waits, restores the terminal and exits 130
- `internal/keycli/keycli_test.go`: in-memory store, fake agent scripts on a fake PATH, a fake `ReadHidden` for the terminal path, no-leak test across all commands (piped and terminal)
- `cmd/bearcub/main.go`: `keyMain` (real keyring, `presets.DefaultPath`, `os.Environ`, `terminalFd` for the TTY check and hidden reader) and the `key` case in `dispatch`
- `cmd/bearcub/dispatch_test.go`: dispatch wiring, using go-keyring's mock

Known gaps:
- The Ctrl-C path is not covered by an automated test. It calls `os.Exit(130)` from a goroutine, so it was checked by reading the code only. Needs a manual check in a real terminal (type part of a key, press Ctrl-C, confirm the echo is back and `bearcub key list` shows nothing new).
- `test` only checks that the binary starts with the key present. It does not prove the key is accepted by the provider.
- Keyring behaviour is tested only through go-keyring's mock. Not checked against a real Secret Service or Keychain session. On the dev machine `bearcub key list` reports `keyring unavailable` in a shell session.
- The agent id is used as the binary name. Agent ids are limited to plain command names, so paths are refused.
- Windows is not handled: `lookPath` checks the exec bit and ignores PATHEXT.
