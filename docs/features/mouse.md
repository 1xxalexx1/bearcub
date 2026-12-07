# Mouse
Status: working (unit tests for every rule below; the forwarding path is tested against a `cat -v` child on a PTY; not checked with the mouse in a real terminal or with a real agent)

What it does: bearcub turns on mouse cell motion, so the terminal reports clicks, the wheel and drags to bearcub. Most of it is bearcub's own: click a pane to focus it, click a tab label to switch tab, click an agent line in a picker to move its cursor there (and click it again to start it), and use the wheel to scroll a chat transcript or move a picker's cursor. Inside the focused PTY pane, the events go to the agent instead, but only when the agent has asked for mouse input (DECSET 1000, 1002 or 1003). Otherwise a click there does nothing special.

Turning capture on takes the terminal's own text selection away. Hold shift while dragging to select text in the terminal as before.

How to use:
- Config: `mouse = true` (default) or `mouse = false` at the top of `~/.config/bearcub/config.toml`, next to `theme`. With `false` the program starts without mouse capture. A value that is not a boolean is reported in the status line and mouse stays on.
- Palette: `toggle mouse` (`ctrl-a :`, then type `mouse`). This changes the setting for the current run only; it is not written to config.toml. Turning it off hands the mouse back to the terminal at once.

Rules, in order:
1. Mouse capture off: every mouse event is ignored.
2. Tab bar (top row, when there is one): a left press on a visible tab label switches to that tab. Markers and empty space do nothing.
3. Pane area: the pane under the pointer is found from its border-inclusive rect. The status line ignores the mouse.
4. Focused PTY pane whose child has mouse mode on, and the pointer inside the pane's content (not on its border): the event is sent to the child. Its coordinates are the child's own cells (0-based inside the pane's content; the encoding adds 1). Press, release, wheel, and motion (only with 1002 or 1003) are forwarded. The encoding is the one the child asked for: SGR (1006) when set, otherwise X10, or the other encodings the terminal library knows (1005, 1015). Focus does not change.
5. Anything else:
   - A left press on an unfocused pane (border included) focuses it. That press is not forwarded to the child, and neither are the drag and the release that belong to it: they are swallowed until the release, so the newly focused child never sees a release for a press it did not get. A new press always starts afresh, so a lost release does not swallow the next press.
   - A left press on any pane (border included) focuses it.
   - The wheel over a chat pane scrolls its transcript 3 lines per notch. Wheel down past the bottom stops at the bottom, where new output follows again.
   - A left press on an agent line of a picker moves the picker's cursor to that line. A press on the line the cursor already rests on, in a picker that already had focus, starts it, as Enter does; on a missing agent that sets the notice. A press on an unfocused picker's line only focuses the pane and moves the cursor; the second click starts it. The divider, the header, the hint lines and the border do nothing beyond focusing the pane. The line under the pointer is found with the picker's own scrolling (the hint, header and notice lines count, and so does a scrolled-down list).
   - The wheel over a picker moves its cursor one found line per notch. The focus does not change.
   - The wheel over a PTY pane whose child has no mouse mode, and that is not on the alternate screen, enters copy mode on it (focusing it) and scrolls its history three lines per notch. Otherwise it does nothing. See `features/scrollback.md`.
   - A click on a focused PTY pane with mouse mode off does nothing.
6. While the palette or the rename prompt is open, or while quitting, mouse events are ignored.
6a. While a quit or close prompt (`{prefix} q`, `{prefix} x`, `{prefix} &`, or the sidebar `x`) is open, any mouse event cancels the prompt (`quit cancelled` or `close cancelled`) and goes nowhere: no focus change, no forwarding to the child. See `features/keys.md`.
7. Zoom shows one pane, so only that pane takes events.

Key files:
- `internal/ui/mouse.go`: `handleMouse`, `childMouse` (Bubble Tea event to the child's event), `paneAt`, `pickerPress` and `pickerRowAt` (picker line under a click), `toggleMouse`, `MouseOn`.
- `internal/ui/view.go`: `pickerList` (the picker's lines, and which of them are agent lines), `pickerWindow` (the scroll offset). Drawing and mouse mapping both use them.
- `internal/ui/model.go`: the `tab.swallow` flag (set by a focusing press, cleared by its release or the next press).
- `internal/ui/model.go`: `mouse` field, the `tea.MouseMsg` case in `Update`, the `mouse` key read in `New`.
- `internal/ui/theme.go`: `readMouseSetting`, `MouseFromTOML` (the top-level `mouse` key, read with `theme`; `topLevel` is shared).
- `internal/ui/tabs.go`: `tabAt` (tab under a column, the same windowing as the drawn bar).
- `internal/pty/emulator.go`: `MouseMode`, `EncodeMouse` (the library encodes for the child's current modes; motion is dropped unless 1002 or 1003 is on).
- `cmd/bearcub/main.go`: `tea.WithMouseCellMotion()` is passed to the program when `MouseOn()`.
- Tests: `internal/ui/polish_test.go` (click focus, tab click, wheel in chat and picker, mouse off, SGR forwarding to a raw `cat -v` child, no forwarding without mouse mode, click on an unfocused pane focuses instead of forwarding, toggle, config parsing), `internal/ui/picker_mouse_test.go` (picker line clicks with and without the hint, the scroll offset, divider and header clicks, select then launch, missing line notice, focus change, picker keys skipping the divider), `internal/ui/mouse_release_test.go` (the release and drag of a focusing press are not forwarded; a lost release does not swallow the next press), `internal/pty/mouse_test.go` (encodings).

Known gaps:
- Bearcub does not select text, drag, or do anything with motion events on its own. Motion is only used for a child, and the motion of a focusing press is dropped.
- A click on a picker line in a pane that is not focused does not launch it; the second click does.
- The palette and the rename prompt ignore the mouse.
- The `toggle mouse` setting is not saved; `mouse = ...` in config.toml is the saved one.
- SGR-pixel (1016) reports are not given real pixel positions: bearcub passes cells only, so the library estimates the pixel from its cell size.
- Verified through unit tests and in tmux with SGR clicks sent by `send-keys -l` to a picker with a fake agent. Not checked with the mouse in a real terminal, and not with a real agent in a PTY.
