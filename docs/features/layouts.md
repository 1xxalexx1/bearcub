# Named layouts
Status: working (unit tests for name rules, file content and permissions, the relative and dropped directories, save, open, overwrite and delete prompts, missing agents, the `--layout` start, the file and session limits, control characters from files, the exclusive save and the case rule; CLI `list`, `show`, `delete` and usage errors; checked in tmux with two fake hermes panes: save `pair`, quit, `bearcub --layout pair` in another directory gives two hermes panes; no real agents)

What it does: saves the current tabs, splits and agents under a name, independent of the per-directory saved layout (`features/tabs.md`). A named layout can be opened later from any directory: its tabs are added after the current ones and its agents are started, as a restore starts them.

## Palette
- `save layout as…`: a status-line prompt asks for the name (enter saves, esc cancels). A name that is not valid keeps the prompt open with the reason. A name that exists asks `overwrite layout NAME? y/n`, with the name as it is on disk.
- `open layout…`: lists the saved names; type to filter, enter opens the layout as new tabs (the first of them becomes active). Agents are relaunched after detection, as on restore. A pane whose agent is not found becomes a picker with `could not restart <name>: not found` (for a custom pane whose entry is gone: `no custom agent with that name in config.toml`, or `the custom agent is gone` when a built-in now has the name; a custom chat pane says `custom agents run in PTY panes only`; see `features/custom-agents.md`). An open that would take the session past 32 tabs or 64 panes is refused: `layout NAME would make N tabs / M panes; the limit is 32 / 64`, and nothing is opened. `bearcub --layout` checks the same limits at start.
- `delete layout…`: lists the saved names; enter asks `delete layout NAME? y/n`.
- With no saved layouts, `open layout…` and `delete layout…` say so in the status line.

## CLI
```
bearcub --layout NAME          # start the TUI with the layout instead of this directory's saved one
bearcub layout list           # one name per line
bearcub layout show NAME      # the tree: tabs, their directories, splits, agents
bearcub layout delete NAME    # removes the file
```
`--layout` cannot be used with `--fresh` (exit 2). An unknown or invalid name exits 2 with a message. `--layout` does not load this directory's saved layout, but that file is still written on quit as usual, so the directory keeps the layout it had when you quit. If the directory's file belongs to another directory, it is not written.

## Files
- `$XDG_CONFIG_HOME/bearcub/layouts/<name>.toml` (or `~/.config/bearcub/layouts/`). The directory is 0700, the files 0600, both written atomically (`canon.WriteFileAtomic`).
- Names: 1 to 64 characters from letters, digits, `.`, `_` and `-`, not starting with `.`.
- Limits when a file is read: at most 16 tabs and 32 panes (leaves) in all tabs of one layout file. A file over that is refused with an error that names the limit. A file over 1 MiB is refused with an error that names the file and says it is larger than 1 MiB; a non-regular file (FIFO, device, socket, directory) is refused the same way, and a symlink is followed (`internal/safefile`). A tab name over 32 characters is cut to 32 when read.
- Saving: a save under a new name creates the file only if no file of that name exists at the moment of creation (a temp file is hard-linked to the name, which fails if it exists). A layout that appears after the y/n check is therefore never replaced without a new y/n: the prompt asks again.
- Case: on macOS (where the default volume ignores case) a name matches a saved layout whatever its case, so `pair` finds `Pair` and asks `overwrite layout Pair? y/n`; the list shows one entry for two names that differ only in case. On Linux names are case-sensitive.
- Text from a file is shown with control characters and escape sequences removed (`internal/sanitize`), in `layout show`, in tab names and in error messages. Error messages quote the file's values.
- Same schema as a workspace file (`tabs.<n>.name`, `dir`, `root`, `nodes`), but with no `path` and no `active`. A layout is not bound to a directory.
- Tab directories: a tab directory inside the directory the layout was saved from is stored relative to it (`.` for that directory itself). A directory outside it is dropped, and the save notice says how many tabs lost theirs. Opening resolves a relative directory against the directory bearcub was started in. A directory that no longer exists falls back to that directory, with a notice, as on restore.
- Panes: the agent name, whether it is a custom `[[agent]]` entry (`custom = true`, shown as `(custom)` by `layout show`), its auto-resume flag, the chat transport and the API-key preset's name (`features/api-key-presets.md`). Never a key, an environment value or agent output. Test `internal/layouts` checks the file for key material and for keys outside the schema.

## Key files
- `internal/layouts/layouts.go`: names (`ValidName`), `Dir`, `Path`, `Exists`, `Existing` (the name on disk), `Save` (with `overwrite`), `createNew` (exclusive create), `Load`, `Delete`, `List`, `SessionFits` (session limits), `FromTabs` (save side: relative or dropped dirs), `Resolve` (open side), `Describe` (the `show` tree).
- `internal/layouts/hardening_test.go`: file caps, exclusive save, case folding (injected flag), size limit, `Describe` sanitizing.
- `internal/workspace/workspace.go`: `EncodeLayout` and `DecodeLayout` share the tab encoder and decoder with workspace files (`encodeTabs`, `decodeTabs`); layout directories are relative and must stay inside the layout's directory; `DecodeLayout` applies the 16-tab and 32-pane caps; `ReadLimited` is the 1 MiB read.
- `internal/ui/layouts.go`: the save-name prompt, the y/n prompt (`layoutAsk`), the palette list actions, `appendLayout` (new tabs and relaunch), `WithLayout` (start).
- `cmd/bearcub/layout.go`: `bearcub layout` (`layoutMain`), `startLayout` (the `--layout` checks), `buildLayoutModel`.

## Known gaps
- A layout is not versioned; saving under an existing name overwrites it after the y/n.
- The case rule is for darwin only (`runtime.GOOS`); the folding helper is tested with the flag set, not on a real macOS volume. Windows is not supported by bearcub yet.
- Opening a layout adds tabs; it does not replace the current ones. Close the tabs you do not want first.
- Layouts are per user, not per project: a layout is only as portable as the agent names it uses.
