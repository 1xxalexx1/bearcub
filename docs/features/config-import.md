# Config import (M5, read-only)
Status: working

What it does: reads instructions, skills and MCP server definitions from installed agents' own config files, into `agentconfig.Snapshot` values. Nothing is written to the agents' files. Used by `canon.Build` (which reads and builds the store, writing nothing) and `canon.Store.SaveWithBackups` (the save, after confirmation). Both the `bearcub config import` command and the config manager's `i`/`P` keys (see `config-manager.md`) go through these two steps.

## Home-only by default, project files on opt-in

The import reads the home directory only. Project files come from a cloned repository, so they are untrusted: a repo's `.mcp.json` can name a shell command or a relative `./run.sh`, and `CLAUDE.md` is text that goes into every session. Project files are read only when asked for:
- CLI: `bearcub config import --project`. The project is the working directory.
- Config manager pane: `P` lists the project files it would read (`.mcp.json`, `CLAUDE.md`, by path, with a stat only) and asks y/n before any of them is opened.

Without the opt-in, nothing under the project directory is opened, so a project symlink or a FIFO there cannot matter.

The CLI lists the candidate paths first (`agentconfig.Candidates`: each path that exists, with its type and size, by `Lstat` only). With `--project` it then asks `Read the project files listed above for this import? [y/N]`; `--yes` skips the question. A declined answer reads and writes nothing.

## Staged: read, show, save on confirmation

1. List, then read and build. The candidate paths are listed first, without opening anything. Then the read and build: nothing is written, and every file read is listed once under `Files read` / `Sources`.
2. Show what would be saved (`canon.ImportPreview`): every MCP server with its source file. A project server is marked `(project)` and gets a warning line, and so does a shell command (`runs a shell`) or a relative command (`is a relative path; refused for global targets`). The profiles line says which agents got an empty profile.
3. Save only on confirmation. CLI: `y` at the prompt, or `--yes`. Without a terminal and without `--yes` the import refuses before it reads anything. Pane: `y` on the preview. A declined import (`n`, or Enter at the default `[y/N]`) writes nothing and the store is not created.

The success report repeats every source path read, so the user can check what left the machine's config files.

## Provenance on MCP servers

Each imported server records `Source` (the file it came from) and `Scope`: `user` for home files, `project` for files in the project directory. Both are saved to `mcp.toml`: `source = "..."`, and `scope = "project"` for a project server. A user server writes no scope, because user is the default in a format-2 store (see the next section).

`allow_global = true` in a server's `mcp.toml` table is the only opt-in for a project server to reach a global config (see `config-write.md`). Nothing in the CLI sets it: edit `mcp.toml` on purpose.

When two imports find the same server with the same definition (transport, command, args, URL and env names; where it was read from does not count), the store keeps one entry: the user-scoped copy wins over the project copy. A different definition keeps the `<agent>-<name>` rename, and the project copy stays project-scoped.

## Store format and unknown scope

`mcp.toml` starts with `format = 2`. The import always writes it, even when it finds no servers, so a forced import cannot leave an old file in place.

- In a format-2 store a server with no `scope` key is `user`. Hand-written means trusted.
- A store with no `format` key was written before scopes existed (format 1). A server there with no `scope` key is `unknown`: nothing says where it came from. With no recorded source, the import preview and the trust review say `origin unknown (pre-format-2 store)`, never `by hand`. An unknown server is never written to a global config or a project file, whatever the profile says, until the user trusts it.
- A store with a format above 2 is refused. The error says to upgrade bearcub.
- A save writes `scope = "unknown"` for every unknown server, so saving the file never turns one into a user server.

Trust: `bearcub config trust <name>...`, `bearcub config trust --all` (every unknown-scope server), or `t` on an MCP row in the config pane. Every name is checked before anything is shown or written: an unknown name fails the command and lists all the unknown names. Each server is shown with its command, args, URL and env names (names only, never values), and the user answers y/N once for the set (`--yes` skips the question; without a terminal and without `--yes` it refuses). Trusting sets `scope` to user, which drops the scope key. The original `source` is kept and the note is appended: `source = "<original source>; trusted by user <date>"` (just `trusted by user <date>` when none was recorded). Only `mcp.toml` is rewritten, and its old bytes are copied to `backups/import-<timestamp>/mcp.toml` first. A project server cannot be trusted this way: its `allow_global` switch is the opt-in.

Home agent configs (`~/.codex/config.toml`, `~/.vibe/config.toml`) are never a trust anchor, for import as well as for plan. A server that exactly matches an entry there is still unknown: the match does not trust it, and only `bearcub config trust` does. Trust shows, for each server, the agent profiles that would receive it once trusted (only codex and vibe take user-scope servers).

Within one `--project` build, a home copy of a server whose definition matches a project copy makes the project copy user-scoped (the user copy wins). This adds no exposure beyond the home import itself: the home entry already imports as user with or without the project copy, so the residual risk is the one described in the warning below.

Warning: home configs written by bearcub before format 2 may contain MCP servers that were leaked from cloned repositories. The import treats a home entry as user-authored when the store has no record of it (there is no way to tell it apart), so an import can make such a server user-scoped. Before you import, check `~/.codex/config.toml` and `~/.vibe/config.toml` for MCP servers you do not recognise, and remove them from those files first if they are not yours. An entry the store already holds as unknown or project scope is not affected: it stays that way (see Forced import).

A store that already holds a leaked server as user scope (format 2, no `scope` key) cannot be told apart from a hand-written one, so it is not repaired. Such an entry can only come from a build between ead5d17 and 2260ed7 that ran a forced import over a leaked home config. If you ran `bearcub config import --force` with a build from before 3d57fb4, check mcp.toml in the bearcub store for MCP servers you don't recognise; set scope = "unknown" on them (then `bearcub config trust` only the ones you want) or remove them.

Notice: while a store has unknown servers, `plan` and `apply` print `Not trusted yet: ...` with the names, and the config pane shows the same once, when it opens.

## Empty profiles for agents not imported

A missing profile, or a missing `prompts`, `skills` or `mcp` key in one, means nothing of that kind (`canon.Resolve`). It used to mean everything, which let one agent's servers reach another agent that had no profile of its own. `configwrite.Plan` for an agent with no profile file plans nothing at all, not even removals, and prints `profile for codex is missing: nothing is written; add profiles/codex.toml`. A missing key gives nothing of that kind without a note; bearcub's own writes always spell out all three keys.

An import writes an explicit empty profile for every known agent it did not import (`canon.KnownAgents`), so `bearcub config import --agents claude` leaves codex with nothing and the missing-profile note does not appear for it.

A profile with no `mcp` key at all is not an empty list: bearcub's own entries for that agent are kept in place with a note, and only `mcp = []` removes them (see `config-write.md`, keep in place).

### Forced import

`--force` overwrites an existing store. How much it replaces depends on the agents named:

- `--force --agents codex` (a subset) re-imports only those agents. Every existing server, prompt and skill is kept, and the profiles of agents not imported are kept. A re-imported server whose name is taken by a different definition is saved as `<agent>-<name>` with a warning, so nothing existing is overwritten. Nothing is removed.
- A full forced import (every known agent, the default) replaces the store. Before the save, the preview lists the user-scoped servers it will drop: `MCP servers will be removed: a, b (the current mcp.toml is backed up first)`. The question still comes first. `--yes` saves without asking, but the list is still printed. Unknown and project servers are never dropped by it: they are carried over unchanged, and listed as kept (below).

Untrusted entries are never upgraded. An entry on disk with unknown or project scope keeps its scope and source through every forced import, subset or full. The config pane never forces an import: it refuses to import over an existing store, so only `bearcub config import --force` reaches this path. A fresh server (from a home file, or from the project directory on opt-in) whose name matches such an entry, or whose definition matches it under another name, is dropped: the entry stays where it is, and the preview says `evil: kept as unknown (an existing untrusted entry; run bearcub config trust evil)`. When the fresh copy's definition differs from the entry, the line ends with `(your home copy differs and was not imported)` (`your project copy` when the fresh copy came from the project directory), so the dropped copy is not silent. A kept project entry says `kept as project (from <source>; a project server is never written to a global config unless allow_global = true is set on it in mcp.toml)` instead, because trust refuses project servers. The profiles that named the fresh server point at the kept entry. Only `bearcub config trust <name>` (or `t` in the config pane) makes such a server user-scoped; a project server is never trusted that way, only its `allow_global` switch in `mcp.toml` lets it reach a global config. A full forced import carries every unknown and project server over this way, so it never deletes or upgrades one silently. A genuinely new home server (no entry in the store) imports as user, and a user entry re-imported from the same file stays user.

Subset imports need a readable existing store; if it cannot be read the import stops rather than guessing.

## File safety

Every read goes through one checked path (`readChecked`). The check is on the open file, not on its name (`agentconfig.ReadFileSafe`, unix build):

- A project file is opened with `O_NOFOLLOW`. A symlink at that name is refused (`symlink in the project directory`): a repo's `.mcp.json` that links to `~/.claude.json` must not turn the user's servers into project servers.
- A home file that is a symlink is resolved, and its target is opened (the dotfiles case: `~/.codex/AGENTS.md` -> a file in a dotfiles repo). A symlink to a FIFO or a directory is refused.
- The file is opened with `O_NONBLOCK`, so a FIFO cannot hang the open, and `fstat` on the open descriptor must say regular file. A FIFO, device, socket or directory is refused (`not a regular file`) and is never read. Before this, an `Lstat` and then an open left a window in which a name could be swapped for a FIFO.
- Every file is bounded to 1 MiB (`maxFileBytes`): the read takes at most that plus one byte, and a larger file is refused with `too large (over 1 MiB)`. This also applies to instructions, which were truncated before; a cut prompt is a different prompt, so an oversize one is now refused.
- The non-unix build (`readsafe_other.go`) keeps the older `Lstat`-then-read check. The window between the check and the open stays there.

How to use (Go, no UI yet):
```go
imp, _ := agentconfig.New()           // real home dir; ProjectDir empty (home only)
snaps := imp.ImportAll(ctx, []string{"claude", "codex", "vibe", "hermes"})

// Or the whole staged build, writing nothing:
store, _ := canon.Build(ctx, home, "" /* or the project, on opt-in */, []string{"claude"})
```
Smoke test on the real home (logs counts only): `BEARCUB_IMPORT_SMOKE=1 go test -count=1 -run TestSmokeRealHome -v ./internal/agentconfig/`


Key files:
- `internal/agentconfig/importer.go`: types, `Importer`, `ImportAll`, per-agent paths, `readChecked` (the checked read), `ReadFileBounded` (the 1 MiB cap)
- `internal/agentconfig/readsafe_unix.go`, `readsafe_other.go`: `ReadFileSafe` (O_NOFOLLOW, O_NONBLOCK, fstat on the descriptor; the non-unix stub keeps the Lstat check)
- `internal/agentconfig/candidates.go`: `Candidates`, the paths an import reads, listed by Lstat (type and size). `candidates_test.go` checks the list covers what the import reads
- `internal/canon/import.go`: `Build` (read and build, no write), `Import` (Build then save; used by tests), `KnownAgents`
- `internal/canon/store.go`: `FormatVersion`, `ScopeUnknown`, `Untrusted`, `Resolve` (a missing profile or key means nothing)
- `internal/canon/load.go`: the format key, and the unknown scope for a format-1 server with no scope
- `internal/canon/trust.go`: `TrustMCP`, the only way a server leaves the unknown scope
- `internal/canon/fromimport.go`: `addMCP` and `sameDefinition` (one entry for the same server in two scopes)
- `internal/canon/preview.go`: `ImportPreview`, the confirmation text shared by the CLI and the pane
- `internal/agentconfig/warnings.go`: `Warning` (kind, variant, subject, message), the kind codes, `Summarize` (grouping and order for display)
- `internal/agentconfig/skills.go`: skill directory walk (whole tree, size caps, skip rules) and frontmatter line parser
- `internal/agentconfig/mcp.go`: JSON (`.mcp.json`) and TOML (Codex, Vibe) MCP parsers, sanitization
- `internal/agentconfig/jsonscan.go`: `JSONDuplicateKey` (duplicate object keys at any depth, shared with configwrite)
- `internal/agentconfig/secret.go`: `SecretLine` (the 1-based line of secret-shaped text) and `secretText`, the one secret detector. The importer (skills and instructions), canon save (every store file, new or old) and configwrite (Plan and Apply) all call it
- `internal/agentconfig/hermes.go`: Hermes YAML MCP parser (`go.yaml.in/yaml/v3`, read-only, node walk)
- `internal/agentconfig/denylist.go`: credential file-name denylist (enforced in `readFile`), and the skill-tree hard and soft tiers (`skillNameTier`)
