# Split panes
Status: working (splits, focus, zoom, close, resize, equalise and restart; tabs, badges and saved layout are in `features/tabs.md`)

What it does: The screen is a tree of panes. A pane is either a picker (the agent list) or a session (one agent on a PTY, from `internal/pty`). Splits go side by side or stacked. Each split has one shared border cell. Detection runs once and is shared by all pickers. Sessions keep running while another pane has focus. Zoom makes the focused pane fill the screen.

How to use: Keys after the prefix (`ctrl-a` by default; config `prefix`, see `features/keys.md`):
- `|`: split the focused pane side by side. The new pane is a picker and takes focus.
- `-`: split the focused pane stacked. Same as above.
- `h` `j` `k` `l` or the arrow keys: move focus to the neighbor in that direction.
- `x`: close the focused pane. A running pane asks first: `y` closes it, any other key cancels (config `confirm_close`, see `features/keys.md`). Its child gets SIGTERM, then SIGKILL after 2s. Focus goes to the pane before it in tree order. Closing the last pane turns it into a picker.
- `r`: restart the focused pane's agent in place. An exited pane restarts at once. A running one asks `restart NAME? the running agent is stopped. y/n` first (any key other than `y` cancels; not asked when `confirm_close` is off). The pane keeps its ID, focus and zoom.
- A chat pane (ACP or claude stream-json) resumes its current session when it has one and the agent can resume it: ACP needs `session/load` (the agent's `loadSession` capability), claude resumes with `--resume <session_id>`. Its question then says `the chat resumes`, and the notice `restarted NAME: resumed the chat`. Otherwise the chat starts over, the question says `the chat starts over`, and the notice says `restarted NAME: started a new chat`. The picker line's session is not used for a chat's restart.
- A preset pane restarted before presets.toml has been read says `restart NAME: presets are still loading, try again`; one whose presets.toml did not parse says `restart NAME: presets.toml has an error: ...`.
- `H` `J` `K` `L`: grow the focused pane left, down, up or right. The divider on that edge of the pane moves by 5% of the size of the split it belongs to (at least one cell). Nothing moves when the pane is already at the screen edge, when the move would leave a pane below `layout.MinSize` (3x3), or while the pane is zoomed (the status line says `unzoom to resize`).
- `=`: equalise. Every split in the tab gets ratios that give each pane an equal share of the splits that contain it.
- `z`: zoom toggle. The focused pane fills the screen. Other panes keep their size. While the tab is zoomed the status line starts with `zoom`.
- `{` / `}`: swap the focused pane with the previous / next pane in layout order (tree order, the order `Leaves` gives). Focus stays on the moved pane and zoom stays on it. The shape of the split tree and every ratio stay as they are, so the two panes trade places and sizes. Nothing happens at the first or last pane (no wrap).
- `!`: break the focused pane out into a new tab (see `features/tabs.md`). The child keeps running and is resized to the new tab. A tab with one pane refuses.
- `q`: quit bearcub. Every running child is stopped first. With live agents it asks `y` first (config `confirm_quit`, see `features/keys.md`).
- The prefix key pressed twice: send its control byte (ctrl-a is 0x01) to the focused session.
- `:` (or `ctrl-p` in a picker, chat, config or presets pane): open the command palette, which lists these commands and others (`features/command-palette.md`).

In a picker: `j`/`k` or up/down moves the cursor over found agents, `enter` starts the agent in that pane, `r` rescans. `q` and ctrl-c do nothing in a picker; only the prefix then `q` quits. In a session, every key except the prefix goes to the agent.

Pane titles fit the border (`titleFit` in `internal/ui/autoresume.go`, used by `paneTitle` and `chatTitle` with the budget of the box width less 6). When the border is too short, the status word (` · running`, ` · exited (code N)`) goes first. The auto-resume part (` · ⟳ …`) keeps priority: it is kept whole whenever it fits, and otherwise shrinks to the form that fits (`resumeSuffixFit`, down to the resume time or the bare mark), so the resume time stays visible at a narrow width. The agent name is cut last.

When a session exits, its title shows `exited (code N)` and its bottom border shows `enter: pick another agent`. `enter` turns the pane back into a picker. A failed start shows the error in the picker.

The top row is the tab bar (see `features/tabs.md`). The bottom row is one status line with the key hints for the focused pane. Splits live in the active tab; each tab has its own tree, focus and zoom. The status line gives `no room to split` when a split would leave a pane smaller than 3x3 cells.

Key files:
- `internal/layout/layout.go`: pane tree (`Node`), `Split`, `Remove`, `Leaves`, `Rects` (shared borders), `Zoomed`, `Fits`, `Neighbor`, `Resize`, `Equalize`, `Swap` (exchanges two panes' leaves). Pure functions, no UI imports. The layout code is unchanged by tabs: the UI gives it the area below the tab bar.
- `internal/layout/layout_test.go`: splits, removes, rects cover the bounds, neighbors (including ties), zoom, minimum size.
- `internal/layout/resize_test.go`: grow in each direction, the nearest divider on that axis, edge and wrong-side no-ops, stop at MinSize, a split too small to move, equalise with chains and with MinSize.
- `internal/ui/mouse.go`: the resize and equalise commands (`resize`, `equalise`).
- `internal/ui/restart.go`: `restartFocused` (`r`), `restartPane` and `restartRow` (the launch line it repeats). The y/n question is in `internal/ui/confirm.go`.
- `internal/ui/move.go`: `moveTab` (`<` `>`), `swapPane` (`{` `}`) and `breakPane` (`!`).
- `internal/ui/move_test.go`: tab order and numbering, swap in a three-pane layout (leaf order, focus, ratios, zoom), break keeps the same session and the child's size (a `/bin/sh` child printing `stty size`), refusal for one pane, exact 100x30 frames after a swap, save and restore after moves. `internal/layout/swap_test.go` covers `Swap`.
- `internal/ui/model.go`: `Model` state (tabs, active tab, prefix), `Update`, key handling for every prefix command, picker keys, launch, start/exit/output routing across all tabs (`locate`, `sessionPane`), resize sync. Per-tab state (tree, panes, focus, zoom) is in `tab`.
- `internal/ui/pane.go`: `tea.Cmd`s: start, per-session read, PTY resize, stop, stop-all in parallel (quit and close tab).
- `internal/ui/frame.go`: composes pane boxes into the screen. Shared edges get the union of box-drawing arms, so junctions are right. Titles sit on the top border, footers on the bottom border.
- `internal/ui/view.go`: pane bodies (picker list with scrolling, emulator screen with cursor), the titles, the status line. Each body is clipped and padded to its inner area.
- `internal/ui/model_test.go`, `internal/ui/pane_test.go`, `internal/ui/view_test.go`: prefix commands, closing, zoom, launch and start errors, message routing, key routing, and an exact-size check (`View()` is H lines of W cells) across several layouts. `internal/ui/sizes_test.go` checks exact frames at sizes below `layout.MinSize` (10x5, 3x3, 2x2, 1x1 and others).

Design notes:
- Area: panes tile the screen minus the status line and, from two rows up, the tab bar. `bounds()` is that area; `innerOf` and `syncSizes` use it for every tab, so background tabs keep their sizes too.
- Message routing: `startedMsg`, `outputMsg` and `exitMsg` carry the pane ID and the launch ID (`sess`). Pane IDs are never reused and each launch gets a new number, so a late message from an old launch is dropped and its child is stopped.
- Sizes: each pane's emulator and PTY are sized to its inner area (rect minus border). `syncSizes` runs after every window resize, split, close, zoom and focus move, and resizes only panes whose size changed. Emulators resize in `Update`; PTY ioctls run in a command.
- A hidden pane (zoomed away) keeps its tiled size, so unzooming restores it.

Known gaps:
- Panes smaller than `layout.MinSize` are drawn as far as they fit, and the frame stays exact at every size. A pane below 2 cells is not drawn at all. Nothing is hidden or refused on shrink.
- A launch still starting at `ctrl-a q` is waited for up to 3s and then stopped when it reports (see `features/tabs.md`).
- Closing a pane whose child ignores SIGTERM takes up to 2s.
- Focus highlight is a bold colour-62 border. The colour was checked through the escape codes in a tmux capture, not visually in a terminal with colour.
- Resize moves one divider at a time; there is no drag. Mouse clicks focus panes (see `features/mouse.md`).
- Wide characters in titles are assumed to be one cell.
- Resize was checked in tmux (private socket, two picker panes at 80x24): `ctrl-a |`, `ctrl-a h`, `ctrl-a L` twice moved the divider 8 cells, and the picker lists were redrawn at the new width. Agents were not launched in this check.
- Verified in tmux with hermes in three panes (split, focus, zoom, close, resize to 110x30, quit). Claude, Vibe and Codex were not launched in this check.
