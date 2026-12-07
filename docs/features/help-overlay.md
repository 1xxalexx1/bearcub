# Help overlay
Status: working (unit tests for the prefix table against the palette registry and against the keys `prefixKey` handles (`TestPrefixKeysHaveHelpRows`, both directions), the open and close keys, scrolling and clamping, the config summary read from a temp XDG_CONFIG_HOME, and exact W x H frames at 80x24, 40x10, 100x60, 12x4 and 3x2; a resize keeps the scroll in range and re-wraps at once (`TestHelpRelayoutsOnResize`); the presets row says whether presets come from presets.toml or are the built-in defaults (`TestHelpPresetsWording`); checked in tmux at 120x36: open, scroll to the end, close)

What it does: the prefix then `?` (`ctrl-a ?` by default) (or `help: key bindings` in the palette) opens a full-screen overlay with every key binding, grouped, and the config in use. It takes every key while open. `esc` or `q` closes it. `j`/`k`, `pgup`/`pgdn`, `g`/`G` scroll it. The page keys also take `space` and `ctrl+f` (down) and `ctrl+b` (up); `home` and `end` are `g` and `G`. Nothing else runs while it is open: `ctrl-a q` does not quit, `ctrl-a x` does not close a pane.

Groups, top to bottom:
- **Config**: the config file path (`$XDG_CONFIG_HOME/bearcub/config.toml`, or `~/.config/bearcub/config.toml`), whether it was found, which of `prefix`, `theme`, `mouse`, `window_title`, `sidebar`, `sidebar_width`, `scrollback`, `confirm_quit`, `confirm_close`, `[notify]`, `[resume]`, `[[agent]]` (custom agents, `custom-agents.md`) it sets, and the effective values the running app uses (prefix key, theme, mouse, sidebar, scrollback lines, confirm quit and close, notify, resume, presets: `N from presets.toml`, or `N built-in defaults (no presets.toml)` when the file is absent, or a note when it is invalid). The file is read once when the overlay opens (in a Cmd); a missing file means defaults, invalid TOML means defaults and says so without echoing the file.
- **Prefix keys**: every key after the prefix, titled with the configured prefix name (`docs/features/keys.md`); `{prefix} r` (restart the pane's agent, `docs/features/split-panes.md`) is one of its rows. Tags `{prefix}` in the tables are replaced at render time. The rows for moving tabs (`<`, `>`), swapping panes (`{`, `}`) and breaking a pane out (`!`) are in this group.
- **Copy mode** (ctrl-a [: its keys and the wheel), **Picker**, **API-key presets pane** (its keys: set, delete, test, launch, reload), **Sidebar** (ctrl-a S: its keys and mouse), **Chat pane**, **Command palette** (its keys and the `{prefix} :` / ctrl-p note), **Broadcast** (ctrl-a b), **Mouse**, then **Palette commands** and **Help**.
- **Palette commands**: every command in the palette registry, with its hint. Generated from `staticCommands()`, so a hint changed there shows here. `auto-resume history` is one of them, with `no key`; it opens its own overlay (`features/auto-resume.md`).
- **Help**: the keys of this overlay.

Columns: each group's key column is as wide as its longest label, but at most 40% of the screen width. The description wraps in the space that is left. A label longer than the column (on a very narrow screen) wraps inside the column instead of being cut, so no key label is ever truncated with "…" at 80 columns or wider.

Layout: the frame is exactly W x H cells. Row 0 is the title, the last row is the status line (scroll position as `n/total`), the rest is the body.

Key files:
- `internal/ui/help.go`: `prefixBindings` (the ctrl-a table), `helpState`, `openHelp`, `readHelpConfig`, `helpContent`, `helpKey`, `overlayHelp`.
- `internal/ui/help_test.go`: the table against the registry, groups and hints, keys while open, frames, scrolling, config states.
- `internal/ui/model.go`: `help` field, `handleKey` (the overlay takes keys before the palette), `prefixKey` case `?`.
- `internal/ui/view.go`: `renderView` draws the overlay, `statusText` for its hint.

Known gaps:
- `prefixBindings` is a hand-written table. Two tests check it: every palette hint `ctrl-a X` has a row (`TestPrefixBindingsCoverPaletteHints`), and every case `prefixKey` handles has a row and every row is handled (`TestPrefixKeysHaveHelpRows`, which reads the case labels from `model.go`). Arrow keys are aliases of the h/j/k/l rows. Editing the switch or the table without the other fails the test.
- Mouse is ignored while the overlay is open; the wheel does not scroll it.
- The key column is sized per group, not across the whole overlay, so the descriptions of one group do not line up with another group's.
- Group titles longer than the screen are cut at the screen width, not wrapped.
- The overlay reads the config once when it opens; editing the file while it is open does not update it.
