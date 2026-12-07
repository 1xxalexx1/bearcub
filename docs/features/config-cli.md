# Config CLI (`bearcub config`)
Status: working

What it does: the `bearcub config` command line over the config backend. Its import, plan, apply, restore and drift logic is shared with the config manager pane (`config-manager.md`); the command output and exit codes are unchanged. `cmd/bearcub/main.go` dispatches `bearcub config ...` to `configcli.Run` before any TUI setup and exits with its code. `bearcub --help` / `-h` prints the TUI flags and the config subcommands.

Commands (args after `bearcub config`):
- `import [--agents claude,codex,vibe,hermes] [--project] [--yes] [--force] [--verbose]`: read existing agent config into the canonical store, in two steps. First it reads and prints what it read (`Files read`, `MCP servers` with each server's source file, a warning line for a project server, a shell command or a relative command) and the profiles line. Then it asks `Save this import to <canon>? [y/N]`, and saves only on `y`. `--yes` saves without asking. Without a terminal and without `--yes` it refuses before reading anything. A declined import prints `Aborted. Nothing written.` and exits 1; the store is not created.
  - Home files only by default. `--project` also reads the working directory's `.mcp.json` and `CLAUDE.md`; their servers stay project-scoped (see `config-write.md`). Without it, nothing under the project is opened. Before anything is read, the command lists the candidate files with their type and size (`Files the import would read`, by Lstat only). With `--project` it asks `Read the project files listed above for this import? [y/N]` first; a no answer reads and writes nothing. `--yes` skips that question too.
  - Refuses to overwrite an existing store unless `--force` (which replaces only files the store mentions).
  - On success it lists every file the import read (`Sources`). Before a file is replaced, its old bytes are copied to `<canon>/backups/import-<timestamp>/` and a notice lists each copy; a file with secret-shaped text stops the import (see `config-import.md`). Warnings are grouped (runs of more than three of one agent and kind); `--verbose` lists each one.
- `show [agent] [--verbose]`: the canonical store, or the resolved profile for one agent. Names, counts and sizes only. MCP servers show their scope (`user`, `project`, or `unknown (not trusted)`). Lists the warnings found while loading the store (grouped unless `--verbose`).
- `import --force` keeps untrusted entries: a fresh server that matches an unknown or project entry by name or definition does not upgrade it. The entry keeps its scope and source, and the preview says `<name>: kept as unknown (an existing untrusted entry; run bearcub config trust <name>)`, or for a project entry `<name>: kept as project (from <source>; a project server is never written to a global config unless allow_global = true is set on it in mcp.toml)`. A line whose fresh copy had a different definition ends with `(your home copy differs and was not imported)` (or `project copy`). A full forced import carries every unknown and project server over unchanged (see `config-import.md`).
- `trust <name>... [--yes]` and `trust --all [--yes]`: makes MCP servers of unknown scope (a store written before scopes were recorded) user-scoped. `--all` names every unknown-scope server. Every name is validated first: an unknown name fails the command and lists all the unknown names, and nothing is shown or written. Each is shown with its command, args, URL, env names (names only), source or origin, and the profiles that would receive it (`codex`, `vibe`, or none), then one `Trust ...? [y/N]` for the set, printed only after the whole list; without a terminal and without `--yes` it refuses. A project server is refused (its `allow_global` in `mcp.toml` is the opt-in). The source is kept and the trust note appended. Only `mcp.toml` is rewritten, after a backup (see `config-import.md`).
- `plan` and `apply` print `Not trusted yet: N MCP server(s) ...` with the names while the store has unknown servers. `apply` also prints the notes when nothing changes, so a missing profile says why nothing was written.
- `plan [agent...] [--full]`: diffs and notes for each agent. Writes nothing. Each diff is capped at 400 lines and says `bearcub config plan --full` shows them; `--full` prints every line. Files over 2000 lines are still not diffed (the LCS table would be too large), and `--full` does not lift that. The footer `N lines masked in this view; the written content is unmasked.` counts the lines the view hid by key name or token shape. Lines with secret-shaped text are refused at apply, so masked lines are written as they are.
- A read-only file (owner has no write bit) is refused by `plan` and `apply` with `<path> is read-only; make it writable or remove it from the profile`.
- `apply [agent...] [--yes]`: plan, then ask `Apply N changes to M files? [y/N]`. Refused without `--yes` when stdin is not a terminal. Prints the backup timestamp and `bearcub config restore <ts>`. If a file changed while the prompt was open, `configwrite.Apply` refuses the whole batch with `<path> changed since the plan; run plan again` and writes nothing; run `apply` again to plan from the current files.
- `restore --list` / `restore <timestamp> [--yes] [--force]`: list backups, or put one back (confirmed like apply). A file changed since the apply is refused and the error names it; `--force` reverses only the lines bearcub wrote, if they are still where bearcub put them (see `config-write.md`).
- `apply` and `restore` hold `<canon>/.apply.lock`. A second run waits up to 5 seconds, then fails with `another bearcub apply is running`. After a successful apply, only the newest 20 backup sets are kept.
- `drift [agent...]`: per agent, in sync or drift.
- `help`.

Apply prints the backup timestamp that `configwrite.Apply` returns.

Exit codes: 0 ok, 1 error (also "aborted" at a prompt and conflicts), 2 changes pending (`plan`) or drift (`drift`).

Environment (`Env`): `Home`, `ProjectDir` (for Claude's `.mcp.json`; read only by `import --project`), `CanonRoot` (normally `~/.config/bearcub`), `Stdin`/`Stdout`/`Stderr`, `IsTTY`, `Now`. `Now` is not used yet: `configwrite.Apply` stamps its own backup timestamp (and returns it).

Output rules:
- Diff context comes from the agent's own file, which may hold env values the importer dropped. `configwrite.Diff` masks these (`configwrite/redact.go`), so every caller is covered: lines that are assignments inside `env`/`headers` tables or inline tables, and lines whose key looks like a secret. Masking is by line content, so it over-masks rather than under-masks.
- `show` never lists file names inside skill directories (they could name something denylisted).
- Conflicts are listed by `plan`, and `apply` refuses while any exist.

Key files:
- `cmd/bearcub/main.go`: `dispatch` (config, help, else the TUI), `configMain` (fills `Env` from the real home, cwd, `XDG_CONFIG_HOME`, and whether stdin is a character device), `canonRoot`
- `cmd/bearcub/dispatch_test.go`: dispatch, help, `config help`, `config plan` on a fake home after import, canon root
- `internal/configcli/configcli.go`: `Run`, `Env`, usage, argument parsing (flags may follow positionals), agent validation, shared helpers
- `internal/configcli/commands.go`: the subcommands (`import` lists the candidates, then `canon.Build`, then `canon.ImportPreview`, then `SaveWithBackups` on confirmation)
- `internal/configcli/trust.go`, `trust_test.go`: `trust`, the peer repro end to end (old store, `apply codex vibe`, nothing written, then `trust evil --yes`, then written), the forced import that rewrites a stale `mcp.toml`, and the candidate list before the project question
- `internal/configcli/configcli_test.go`: fake-HOME tests, including the full cycle (import, edit, plan exit 2, apply, plan exit 0, drift, hand edit, drift exit 2, restore, byte-identical tree)
- `internal/configcli/hostile_repo_test.go`: the audit repro (a cloned repo's `.mcp.json` imported with `--project`, applied, and the fake `~/.codex` and `~/.vibe` unchanged), the FIFO, the 2 MiB file, the project symlink, the declined and confirmed staged import, and the per-server opt-in
- `internal/configcli/smoke_test.go`: `BEARCUB_CLI_SMOKE=1` runs import, plan and drift against the real home with the canonical store in a temp dir. It checks that the real instruction files are unchanged and logs summaries only.

Known gaps (backend, found while building this):
- Skills: import copies whole skill trees (see `config-write.md`), so identical skills adopt. Junk on the target side (hidden directories, `__pycache__`, `node_modules`) does not block adoption. Remaining conflicts on the real-home plan: 7 Claude skills whose files have denylisted names (`box`, `generated-artifact-debugging`, `github-auth`, `hermes-agent`, `hermes-messaging-gateway-setup`, `impeccable`, `terminal-multiplexing`). The copy is not identical to the target, so they stay as they are. Resolving them is a decision for you.
- First apply after import: when the canonical prompt is unedited, the existing text is moved into the managed block. If the prompt is edited first, apply appends and the text appears twice unless the original is removed. The import warning says so. It is printed for every instruction file with no bearcub block, since import cannot know whether the prompt will be edited.
- Denylist: `configwrite` checks file names only, not directory names (a fix made while building this). Hermes MCP is not written, and Hermes and Vibe skills are not written (see `config-write.md`). Vibe MCP is written.
- `plan` with no canonical store exits 1 and asks for `import` first. An empty store is treated as no store.
- Import warnings are printed by `import` and not saved, so `show` lists only load warnings. Use `import --verbose` to see every import warning.
- `show` prints no warnings section when there are none, so its output is unchanged for a clean store.
- `Env.Now` is unused (see above).
- Only the plan path was run against the real home (read-only smoke: `import` into a temp `XDG_CONFIG_HOME`, then `plan`). `apply` and `restore` are covered by fake-home tests only. The config manager pane was checked the same way in tmux (`config-manager.md`).
