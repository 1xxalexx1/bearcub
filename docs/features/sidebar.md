# Session sidebar

Status: working with unit tests (toggle, config parsing, auto-hide, exact frames at 120x30, 70x20, 69x20, 70x3, 70x1, 30x10 and 16x2, row state and attention marks, Enter and click jumps, wheel, close with confirm, rename key, PTY sizes, mono theme without colour codes, content cache). Checked in tmux on a private socket with two fake `hermes` tabs: sidebar rows, the focus key, Enter jump (tab bar read back with escape codes), auto-hide at 69 columns with the notice, and 30x10. The `pty · resumes 37s` row (auto-resume countdown) was read back in the fake-claude tmux run in `features/auto-resume.md`. Not checked with real agents.

What it does: a column on the left of the screen lists the workspace, then each tab (`1 name`, with its badge dot), then the tab's directory in dim text (home shown as `~`; the directory bearcub started in for a tab without its own), then each pane under its tab as two lines: `● agent name` and `transport · state`. Transport is `pty`, `acp`, `stream-json`, `config` or `picker`. State is `running`, `exited N`, `limit · HH:MM` (or `limit` when the reset time is unknown; `resumes 4m12s` while an auto-resume waits, the time left, counted down once a second by the shared countdown tick, see `features/auto-resume.md`; `⟳ paused` for a fire held by the session pause), `waiting`, `error`, `done`, `idle`, `ended`, `starting` or `empty`. A pane that needs attention (an unseen done or error, a permission prompt, a limit) gets a ` *` after its name; a tab with an unseen done or error is underlined. Paths (the workspace line and each tab's directory) are shortened from the left so the end shows: home is `~`, and a path still too wide becomes `…/scratchpad/e2e` (a separator-led tail that keeps the last element whole, else `…` and the tail that fits). Names are cut with `…` on the right, and agent strings go through `sanitize.Chrome`.

Keys:
- `ctrl-a s`: show or hide the sidebar. The palette entry `toggle sidebar` does the same.
- `ctrl-a S`: show it if needed and focus it. The cursor starts on the focused pane.
- With the sidebar focused: `j`/`k` (or arrows) move over tabs and panes; `enter` jumps to that tab and pane and returns focus to the panes; `esc` returns focus without jumping; `x` closes the selected pane (a running pane asks first, `y` closes it, any other key cancels); `r` renames the tab of the selected row. `ctrl-a` still starts the prefix commands and leaves the sidebar.
- A close question is dropped when focus leaves the sidebar (`ctrl-a`, a click, an overlay), so a later `y` closes nothing. It is also dropped when the pane is no longer running (notice `close cancelled: the pane changed`).
- Mouse (mouse on): a left click on a row jumps to it; the wheel scrolls the sidebar.

Config, in `~/.config/bearcub/config.toml` (top level, read with `theme` and `mouse`):

```toml
sidebar = false        # default: hidden until ctrl-a s
sidebar_width = 24     # columns, border included; clamped to 16..40
```

Layout: the sidebar takes `sidebar_width` columns on the left, border included, from the first row down to the status line. The panes and the tab bar take the rest, and PTY children get the smaller size (the same resize path as a split or a window resize). The sidebar is hidden while the window is under 70 columns; the first time that happens with the sidebar on, the status line says so once. Hiding it, or a narrower window, does not change the saved settings. Visibility is not saved in the workspace file: only the config file sets the default, and the palette toggle is live for the run.

Key files:
- `internal/ui/workdir.go`: `homeShort` (the `~` form of a tab's directory).
- `internal/ui/sidebar.go`: config reading (`SidebarFromTOML`), `shortPath` (fits a path to the column from the left), `sideCols`, `sideRows` (state as rows), `sideContent` and `sideCache` (rendered lines, rebuilt only when rows, width or theme change), `sidebarFrame`, `sideKey`, `sideMouse`, `closeSidePane`, `closeStillAsked`.
- `internal/ui/model.go` `handleKey` clears `sideConfirm` on any key that comes without sidebar focus.
- `internal/ui/model.go`: sidebar fields, `bounds` (the pane area excludes the column), `handleKey` (the sidebar takes keys before the panes), prefix cases `s` and `S`.
- `internal/ui/view.go`: `renderView` puts the column beside the pane rows; `statusText` shows the sidebar hints.
- `internal/ui/mouse.go`: column clicks and wheel go to `sideMouse`; other events are shifted left by the column width.
- `internal/ui/sidebar_test.go`.

Known gaps:
- The full workspace path is shown on the second line, dimmed, not on hover: terminals send no hover without mouse motion, and bearcub does not track it.
- Pane names come from the agent name; a preset is not shown in the sidebar (the pane title shows it).
- `x` on a tab row does nothing but show `select a pane row to close it`; close a tab with `ctrl-a &`.
- Closing a pane from the sidebar makes its tab the active one (the close works on the focused pane of the tab).
