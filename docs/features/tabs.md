# Tabs, status badges and saved layout
Status: working (tabs, badges, per-directory layout save/restore and per-tab working directories built and tested; the working directory was checked in tmux with a fake hermes that prints `pwd`; the tab bar scrolls to keep the active tab in view; unseen underline and `ctrl-a a` checked in tmux with a fake hermes that exits 0; checked in tmux with two hermes tabs and with 12 picker tabs at 60 columns; not checked with a chat agent)

What it does: Each tab is its own screen of panes (its own split tree, focus and zoom). Only the active tab is drawn; the other tabs' agents keep running and their output keeps going into their emulators and chat transcripts. Every pane shows a coloured badge dot for what its agent is doing, and each tab shows the highest badge among its panes. On `ctrl-a q` the tab names, split trees and what each pane runs are saved for the working directory. The next start in that directory restores them and relaunches the agents.

How to use (after the `ctrl-a` prefix):
- `c`: new tab with one picker.
- `n` / `p`: next / previous tab (wraps around).
- `1`..`9`: jump to that tab.
- The outer window title shows the active tab and its focused agent, with `● ` while any pane needs you (docs/features/window-title.md).
- `,`: rename the tab. An inline prompt appears in the status line, pre-filled with the current name. `enter` sets it (an empty name means the default), `esc` cancels. Up to 32 characters.
- `&`: close the tab. A tab with a running agent asks first when `confirm_close` is on: `close tab NAME and stop N agents? y/n` (`y` closes, any other key cancels; see `features/keys.md`). Its agents are stopped. Closing the last tab leaves one empty picker tab.
- `<` / `>`: move the tab one place left / right. Tabs do not wrap: at either end nothing moves. The moved tab stays active, and tab numbers (and unnamed `tab N` names) follow the new positions.
- `!` (on a pane, see `features/split-panes.md`): break the focused pane out into a new tab placed right after this one, which becomes active. The session is moved, not restarted. The new tab starts with this tab's directory and takes the agent's name, as a launch names an unnamed tab (`,` renames it). A tab with one pane refuses (`nothing to break out`).
- Palette only (no key): `new tab in directory…` opens a path prompt in the status line; `set tab directory…` opens it for the active tab, pre-filled with its directory. In the prompt `tab` completes a directory name (relative to the tab's directory; `~` expands), `enter` applies it and `esc` cancels. The path must exist and be a directory; otherwise the prompt stays open with the reason.
- `a`: jump to the oldest pane that needs attention (switches tab, focuses the pane). See `features/notifications.md`.
- `q`: quit. Saves the layout, then stops every agent. With live agents it asks `y` first (config `confirm_quit`, see `features/keys.md`).

Working directory: each tab has a directory, where its new panes start. A tab with no directory of its own uses the directory bearcub started in. The child's cwd, the ACP `session/new` and `session/list` root, claude's cwd and the root of `@file` attachments all use the directory of the pane's launch. A pane keeps the directory it was launched in: changing the tab's directory (`set tab directory…`) affects new panes only, and the notice says so. The directory is passed only as the child's working directory, never through a shell.

Tab bar: the top row, one entry per tab: `1:name ●`. The active tab is reversed and bold. A tab with no name is `tab N`, or the base name of its own directory when it has one. An unnamed tab takes the name of the first agent launched in it. That name sticks, even after the agent's pane is closed. A background tab with a pane waiting for a permission answer is bold orange. With fewer than two rows the tab bar is not drawn.

When the tabs do not fit the width, the bar shows a run of them that always includes the active tab. The run grows from the active tab, alternately right and left, as far as it fits. A `‹` on the left (or `›` on the right) stands for hidden tabs on that side. The marker takes the flag colour of the hidden tabs: bold orange when one of them waits for a permission answer, bold yellow when one is limited. The run is worked out from the active tab each time, so `n`, `p` and `1`..`9` always bring the new active tab into view. An active tab wider than the bar is cut to the bar width, with no markers. A click on a visible tab label switches to that tab (`features/mouse.md`).

Status badges (dot colour in the pane title, and the tab's aggregate):

| Badge | Colour | PTY pane | Chat pane |
|---|---|---|---|
| limited | yellow | a usage limit was hit (auto-resume pending, or off with a notice); see `features/auto-resume.md` | same |
| waiting | orange | never | a permission box is open |
| error | red | child exited non-zero | start failed, prompt failed, or the process died with an error |
| working | blue | output arrived in the last 1.5s | a prompt is running |
| done | green | child exited 0 | the last turn ended with `end_turn` (until you type) |
| idle | grey | none of the above | none of the above (a cancelled turn, a fresh pane) |

A tab whose background pane finished (done) or errored and that you have not visited yet has its label underlined. Visiting the pane clears it (`features/notifications.md`).

Priority for the tab aggregate: waiting > error > limited > working > done > idle. A background tab with a limited pane is bold yellow in the tab bar. A PTY pane's working state is re-checked every 500ms, and that tick runs only while a PTY child is alive.

Saved layout (named layouts that you open from any directory are in `features/layouts.md`):
- File: `$XDG_CONFIG_HOME/bearcub/workspaces/<first 16 hex digits of sha256(absolute working directory)>.toml` (or `~/.config/bearcub/workspaces/...`). The file has a `path` field; a file that names another directory is ignored and never overwritten.
- Limits on read: a file over 1 MiB is refused (`<path> is larger than 1 MiB: refused`), and so is a FIFO, device, socket or directory (`internal/safefile`; a symlink is followed); a tab name is cut to 32 characters; at most 32 tabs and 128 nodes per tab. Names are sanitized wherever they are drawn.
- Contents: `path`, `active` (index of the tab shown at start), and per tab its `name`, its `dir` (absolute; written only for a tab with its own directory, otherwise the start directory applies) and its split tree (`split`, `ratio`, child node indexes) with per-leaf `kind` (`picker`, `pty` or `chat`), `agent` name, `custom = true` for a custom `[[agent]]` entry (omitted otherwise; a file without it loads as built-in), `auto_resume`, `transport` and `preset` name where they apply. Nothing else: no output, prompts, environment or secrets.
- Written by `internal/workspace` through `toml-edit`, atomically (temp file, then rename), mode 0600.
- On start, a saved layout rebuilds the tabs and splits at once. Agents are relaunched only after detection has run. An agent that is no longer found leaves its pane as a picker with `could not restart <name>: not found`. A pane saved as custom that no longer has its custom entry (a built-in now uses the name) leaves a picker with `could not restart <name>: the custom agent is gone (a built-in now uses that name?)`; the built-in is not started. See `features/custom-agents.md`.
- Panes whose agent had exited are saved as pickers, so nothing is relaunched that was not running.
- A saved tab directory that no longer exists is not used: the tab starts in the start directory and a notice names the first missing one.
- `bearcub --fresh`: starts with one picker tab and ignores the saved file. It also does not save on quit, so the saved file is left as it was.
- A malformed file starts fresh with a warning on stderr; the next quit replaces it.

Quit (`ctrl-a q`): keys are ignored, the layout is saved, then running children are stopped in parallel (SIGTERM, then SIGKILL after 2s). A launch that is still starting is waited for, up to 3s; it is stopped as soon as it reports. After the wait bearcub stays up for up to 2s more for a launch that reports late. Its child is stopped as soon as it reports, and bearcub exits once that stop has run.

SIGTERM (`kill`) and SIGHUP (the terminal went away) take the same quit path without the prompt. The layout is saved and the children are stopped, the window title is cleared, then bearcub exits with status 143 (SIGTERM) or 129 (SIGHUP). A second signal exits at once, after writing the layout if it was not written yet. The status is the one of the signal that ended the program, so a SIGINT that comes second exits 130. SIGINT with no term quit in progress is still Bubble Tea's interrupt: exit 1 with `program was interrupted`, nothing saved. SIGHUP is only caught when the parent did not ignore it when bearcub started (`nohup`, `trap "" HUP`): bearcub does not un-ignore it, so a hangup leaves it running. SIGTERM is always caught. A hard cap of 5s from the first signal ends the program even when a child or the save hangs; a layout that was not saved then makes the exit status 1 with `could not save the layout`. A save failure (also with status 1) takes precedence over the signal status. Saving happens before the children are stopped, so a child that hangs does not keep the layout from being written. Checked by `cmd/bearcub` tests (a pty run with a fake agent: SIGTERM, SIGHUP, SIGTERM then SIGINT (exit 130, layout saved), SIGINT alone (exit 1), and a SIGHUP under `trap "" HUP` (still running until SIGTERM)) and in tmux with `kill -TERM` (exit 143, title cleared, agent gone, layout saved).

Key files:
- `internal/workspace/workspace.go`: `Workspace`/`Tab`/`Node` types, `DefaultPath`, `FileName`, `Save`, `Load`, `Encode`, `Decode` (limits: 32 tabs, 128 nodes, depth 64, agent names, tab names cut to 32 characters, files over 1 MiB refused).
- `internal/workspace/workspace_test.go`: round trip, path and file name rules, rejected files, another directory's file, atomic replace, no output or env in the file.
- `internal/ui/tabs.go`: `tab` helpers, new/close tab, rename prompt, tab bar (`tabWindow`, `tabBarLayout`, `tabAt`), tab aggregate. `askCloseTab` (in `confirm.go`) asks before `&` closes a tab with running agents.
- `internal/ui/workdir.go`: tab and pane directories (`tabDir`, `startDir`), the directory prompt (`dirKey`, `dirSubmit`), path resolution (`resolveDir`) and Tab completion (`completeDir`), `homeShort` for the sidebar.
- `internal/ui/workdir_test.go`: launch in the tab directory (a child that prints its cwd), ACP `session/new` cwd, attachment root kept after the tab moves, prompt validation and completion, set-directory affects new panes only, round trip and the missing-directory fallback, tab label and sidebar line.
- `internal/ui/badge.go`: the `badge` type and priority, PTY badge tick (`armTick`, `handlePTYTick`), `paneBadge`, `chatBadge`.
- `internal/ui/persist.go`: `WithWorkspace` (restore), `snapshot` (save), relaunch after detection, quit wait (`quit`, `retire`, `maybeFinish`, `finish`).
- `internal/ui/model.go`: `Model` holds `tabs` and `active`; routing across tabs (`locate`, `sessionPane`); `innerOf` and `syncSizes` per tab.
- `internal/ui/chat.go`: chat messages find their pane in any tab; `done` and `failed` flags behind the chat badge.
- `internal/ui/frame.go`: the title dot is a cell with its own colour.
- `cmd/bearcub/main.go`: `--fresh`, `buildModel` (chooses the file, loads it, and handles mismatch and malformed files).
- Tests: `internal/ui/tabs_test.go` (create, switch, close, rename, background routing and streaming, tab bar), `internal/ui/badge_test.go` (PTY and chat transitions with an injected clock, aggregate priority, background flag), `internal/ui/persist_test.go` (round trip, relaunch after detection, missing agent notice, quit save, quit waiting for launches, cap, late chat), `internal/ui/sizes_test.go` (tiny sizes with tabs, splits, zoom, chat), `cmd/bearcub/main_test.go` (`--fresh`, restore, malformed file, another directory).

Checked in tmux (140x40, a throwaway directory): hermes in tab 1, a second tab with hermes renamed to `review`, switching tabs, the active and background tab styles, `ctrl-a q`, restore of both tabs and a split (hermes beside a picker), `--fresh`, and no hermes children left behind. The saved file was deleted after the run. The badge check in tmux was limited to working: hermes redraws its status bar every second, so its panes stayed blue and the decay to idle was covered by the fake-clock tests only.

Known gaps:
- A PTY pane counts as working while output arrives. A TUI that redraws on a timer (hermes shows an elapsed clock) reads as working all the time. There is no per-agent signal.
- The `waiting` badge is only reached for chat panes. PTY agents cannot signal a permission prompt through bearcub.
- `done` and `error` for a PTY exit were checked in tmux with a fake hermes that exits 0 (done). The non-zero exit (error) is unit-tested only.
- Tab names are not unique. Tab order is changed only with `<` and `>`; there is no drag.
- Moving tabs and breaking a pane out are unit-tested (order, numbering, the same session object, PTY size after the break, save and restore). They were checked in tmux with two fake hermes panes at 100x30: swap, break to a new tab, move the tab left and right, quit, and the saved order.
- A tab's directory that is deleted while bearcub runs is not checked again: the next launch in it fails with a `could not start` notice.
- A launch that never reports (a chat stuck in initialize) is abandoned after the 3s quit wait and 2s more; bearcub exits without stopping it. A child that reports after the final stops is stopped by its own command, and bearcub waits for that stop.
- The layout is keyed by the absolute path. Moving or renaming a directory starts a new, empty layout.
- The tab bar has no mouse wheel or drag; the `‹` and `›` markers are not clickable.
