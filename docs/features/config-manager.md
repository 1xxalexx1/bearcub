# Config manager (TUI pane)
Status: working (unit tests with fake HOME and XDG dirs; checked in tmux at 140x40 on the real home with a temporary canonical store: import, browse, plan for claude. Apply and restore were NOT run against the real home)

What it does: a pane (`kindConfig`) that shows the canonical store as a tree and drives the same backend the `bearcub config` CLI uses: import, plan, apply, backups and restore, drift. Left column: Agents (claude, codex, vibe, hermes, with a drift badge), then Prompts, Skills and MCP with counts. Right column: details for the selected row, and per-agent checkboxes for a prompt, skill or MCP server.

How to open: `ctrl-a C` or the palette command `config manager`. If the focused pane is a picker it becomes the config pane. Any other pane is split first, so a running agent is never replaced. If there is no room, the notice says so.

Keys (tree; `tab` switches between the tree and the details column):

| Key | Action |
|---|---|
| `j` / `k` | move the cursor (tree), or the checkbox cursor (details) |
| `enter` / `space` | expand or collapse a group or an agent; `enter` on an item moves to the details column |
| `tab` | switch column |
| `x` | details column, on a prompt/skill/MCP row: toggle the checkbox of the agent under the checkbox cursor (writes `profiles/<agent>.toml`) |
| `i` | import from the installed agents into the canonical store (only when there is no store). It first shows a preview: the files read, each MCP server with its source file and warnings, and the profiles line. `y` saves; `n` (or `esc`) writes nothing |
| `t` | on an MCP server of unknown scope: shows its command, args, URL and env names, and asks `Trust <name>? [y/N]`. `y` makes it user-scoped (`mcp.toml` is rewritten after a backup); `n` or `esc` writes nothing. On a server of another scope it says so |
| `P` | project import (only when there is no store): lists the project's `.mcp.json` and `CLAUDE.md` by path (a stat only) and asks `Read these project files? [y/N]`. Only `y` reads them; they then show the same preview as `i`, which needs its own `y` to save. Project servers stay project-scoped |
| `p` | plan: the cursor on an agent plans that agent, otherwise all agents. Shows the diffs in a scrollable view |
| `a` | apply: plans as `p` does, then asks `Apply N changes to M files? backups go to … [y/N]`. Only `y` writes. Anything else writes nothing |
| `u` | backups list; `enter` asks to restore the one under the cursor (`y` to restore) |
| `r` | refresh drift (and reload the store from disk) |
| `v` | in the import report: toggle grouped warnings (runs of more than three of one agent and kind) and the full list |
| `esc` | in the tree: close the pane to a picker. In a text view or the backups list: back to the tree. In a question: cancel |

In a text view `j`/`k`, `pgup`/`pgdown`, `g`/`G` and `home`/`end` scroll (home is g, end is G). Work keys (`p`, `a`, `u`, `r`, `i`, `P`, `x`) leave the view and run.

A question asked over a text view (the import preview, the project files list, the trust review, the apply plan) is confirmed only after `y` has paged through every wrapped row of the text. Each `y` shows the next page of rows not yet marked (one page at a time) and marks it; once every row is marked, the next `y` confirms. The notice reads `N rows left to page through · y shows the next page` while rows remain, and `every row paged through · y confirms, n cancels` after that. A page is marked when the pane builds it for a frame, and the terminal can drop a frame when keys come fast: holding or auto-repeating `y` pages quickly, so read each page before the next press. `n` or `esc` cancel at any time. The marks are reset when the wrap width or the text changes (for example a resize), so the rows are paged through again at the new width. Rows are wrapped by display cells (wide CJK runes and emoji count two), and a token longer than the pane is split by cells. If the pane is too small for the question and at least one text row, its top line reads `pane too small to review — enlarge it · n cancels`, the question's end follows if there is room, and `y` is refused. In a frame too short to draw the pane body, the app's status row reads `pane too small` instead. While a help or palette overlay is open, keys go to the overlay: `y` does not page or confirm, and pages drawn under the overlay are not marked.

Without a store the pane says `No canonical store yet — press i to import from your agents`. After an import the view shows the counts per agent and the warnings the import collected. Dangling symlinks (for example a Hermes skills folder copied from another machine) are grouped into one line per agent; `v` lists each one.

How it works:
- MCP rows carry their scope: a project server shows `project`, an unknown one `unknown (not trusted)`, in the tree and in the details (`scope: ...`). Opening the pane on a store with unknown servers shows one notice that names how many there are.
- A checkbox is ticked only when the agent's profile lists the item. A missing profile ticks nothing.
- Every read, import, plan, apply, restore and profile toggle is a `tea.Cmd` that calls the backend (`canon.Import`, `canon.SetInProfile`, `canon.Load`, `configwrite.PlanAgents`, `configwrite.Apply`, `configwrite.Restore`, `configwrite.Drift`). `Update` only changes state.
- One operation at a time: while one runs the pane shows `working: …` and new work keys say `busy`. Results carry the pane ID, so a result for a closed pane is dropped.
- Apply plans again when the user says `y`, and writes only if the fingerprint of what would be written (`configwrite.Fingerprint`) matches what the question was asked for. If the disk changed in between, nothing is written and the notice asks for `a` again.
- Rendering is pure (`configview.go`). The body is exactly the pane's inner size; the whole frame is W x H.
- Env values are never shown: MCP rows list env NAMES, and the plan uses `configwrite.Diff`, which masks env values.
- Paths come from `realConfigEnv()` for the real program (home, working directory, `canon.DefaultRoot`). Tests set `Model.cfgEnv` to temp dirs.

Key files:
- `internal/ui/config.go`: state (`configState`, which keeps the last import so the report can be rebuilt for `v`), tree rows, key handling, messages, the I/O commands, plan text
- `internal/ui/configview.go`: pane body rendering (tree, details, checkboxes, text, backups, notice row)
- `internal/ui/config_warnings_test.go`: grouped import report, `v` toggle, and the pinned 100x30 frame of a grouped report
- `internal/ui/config_test.go`: the flow on a fake home: open without store, import counts, toggle a skill (profile file), plan diff (no writes), apply needs `y` (`n` writes nothing), restore returns original bytes, drift after a hand edit, frame size 100x30 and 40x12
- `internal/ui/model.go` (`kindConfig`, `cfgEnv`, `openConfig` routing), `palette.go` (`config manager` command), `view.go` (title, footer, body, status line)
- `internal/canon/import.go` (`Import`), `internal/canon/profile.go` (`SetInProfile`), `internal/configwrite/shared.go` (shared helpers used by `configcli` and the pane)

Known gaps:
- `x` writes the canonical profile (`profiles/<agent>.toml`) without a diff or a backup. It is bearcub's own store, not an agent's file; toggling again undoes it. This is a deliberate deviation from the writer rule in AGENTS.md, to be decided.
- Import from a project `.mcp.json` leads to a conflict on the first apply for claude only when the file entry differs from the store (a different arg, extra key, ...): bearcub did not write it, so apply refuses (`configwrite` ownership rule). An identical entry is adopted on apply instead, with no edit to the file. Drop the server from claude's profile (`x` on its MCP row) to apply a differing one. Seven denylisted-name Claude skills conflict too (see `config-cli.md`).
- Drift is true for an agent whose native file is not yet in bearcub's shape (before the first apply), by design: it compares with the store.
- Apply and restore are covered by fake-home tests only, not run against the real home.
- A server with redacted args (see `config-import.md`) shows a skip note in the plan and is not written. Edit that server in the agent's own config.
- Text views (plan, import report, import preview, trust review) wrap long lines to the pane width and scroll by wrapped rows. A wrapped diff line repeats its `+`/`-` in dim on each continuation row. Tests: `TestConfigImportLongPathMCPSectionReachable` (230-character project path, 80 wide, heights 20 and 30), `TestConfigImportShowsMoreBelowAndYScrollsFirst`, and in `config_gate_test.go`: 30 servers at 120x40, 80x20 and 60x20 (every server paged through before the save), a resize narrower between presses, a 230-rune CJK and emoji path at 60x20, 80x24 and 120x40, tiny panes (40x5, 40x4, 40x3 refuse `y` and say so), an overlay open over the question (`y` does nothing, no page marked), and home/end.
- Esc in the tree closes the pane to a picker; the store is not touched.
- Hermes MCP, and Hermes and Vibe skills, are not written (backend gap); their plans show notes. Vibe MCP is written (see `config-write.md`).
- The store cannot be imported over an existing one from the pane. Use `bearcub config import --force` in a terminal.
