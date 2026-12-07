# PTY pane
Status: working

What it does: Runs one detected agent (unmodified binary, the user's env and current directory) on a pseudo-terminal. The launch line is a plain start, or the agent's resume flag or a preset (`features/session-resume.md`, `features/api-key-presets.md`). A user-defined agent (`features/custom-agents.md`) starts with its configured `args`, and its resume row adds `resume_args`. Output goes into a terminal emulator (`tuios.dev/vt`) and is drawn inside its pane. Keys go to the focused session. The PTY and emulator are sized to the pane's inner area. When the child exits, the pane shows its exit code. This is the session half of split panes; layout and key commands are in `features/split-panes.md`.

How to use: Run `bearcub`. The first pane is an agent picker: found agents first, then a `not found` divider and the missing ones. `enter` starts the agent under the cursor in that pane; on a missing agent it only sets a notice (`features/agent-detection.md`). In a picker, `j`/`k` or the arrows move the cursor, `g`/`home` and `G`/`end` go to the first and last agent line, and `pgup`/`pgdn` move by the pane's height in agent lines. The divider is skipped. A click moves the cursor to a line; clicking the cursor's line again starts it (`features/mouse.md`). The cursor is kept by line identity: a rescan or a presets load that adds or removes lines above it does not move it to another agent (`features/agent-detection.md`). A picker pane with no visible agent line (too short for one) ignores `enter` and says so in the status line. Keys go to the agent, except the prefix `ctrl-a`:
- `ctrl-a |` and `ctrl-a -`: split the pane. Start another agent in the new picker.
- `ctrl-a h/j/k/l` or arrows: move focus between panes. Agents keep running in the background.
- `ctrl-a x`: close the pane. A running child asks `y` first; it is then stopped (SIGTERM, then SIGKILL after 2s).
- `ctrl-a r`: restart the focused pane's agent in place (asks `y` first when it is running; `features/split-panes.md`).
- `ctrl-a z`: zoom the focused pane.
- `ctrl-a q`: stop every child, save the tab and split layout for this directory, then quit bearcub. With live agents it asks `y` first. `bearcub --fresh` ignores and does not overwrite the saved layout (see `features/tabs.md`).
- `ctrl-a ctrl-a`: send a literal ctrl-a to the child.
- Any other key after `ctrl-a` is dropped.

After the child exits, its pane title shows `exited (code N)`, and its bottom border shows `enter: pick another agent`. `enter` returns the pane to the picker. `ctrl-c` inside a session goes to the child, not bearcub.

Key files:
- `internal/pty/session.go`: `Start`/`StartCmd` (creack/pty `StartWithSize`), reader goroutine, input writer goroutine, exit handling (`Stop`, `Close`, exit codes)
- `internal/pty/emulator.go`: `Emulator` interface (the swap point), `MouseEvent`, and its `tuios.dev/vt` implementation (`MouseMode`, `EncodeMouse`: SGR, X10 or the other encodings the child set)
- `internal/pty/mouse_test.go`: no mouse mode, SGR press, release and wheel, X10, motion needing 1002
- `internal/pty/session_test.go`: integration tests (`sh -c 'printf hello; exit 3'`, `cat` echo, Stop kills child); skipped if `/bin/sh` or `/bin/cat` is missing
- `internal/pty/emulator.go` `Text()`: the visible screen as plain text, used by auto-resume (`features/auto-resume.md`).
- `internal/pty/emulator_test.go`: emulator regressions: OSC title with a UTF-8 char whose continuation byte is 0x9C (hermes status bar), and DECCKM on/off across split writes
- `internal/ui/keys.go`: key to bytes mapping (`keyBytes`), xterm cursor keys (normal `ESC [ x`, or application `ESC O x` when DECCKM is on), alt as ESC prefix
- `internal/ui/pane.go`: `tea.Cmd`s that start, read (one re-armed read per session), resize and stop the child
- `internal/ui/flood_test.go`: flood harness and `TestFloodOnePane` / `TestFloodThreePanes` (see Performance)
- `internal/ui/bodycache_test.go`: the body cache is reused for an unchanged screen and dropped on output, resize, theme and focus change; output order through Update
- `internal/ui/model.go`: session launch, start/output/exit routing by pane and launch ID (across all tabs), key routing to the focused session
- `internal/ui/view.go`: session body (emulator screen, reverse-video cursor on the focused pane only)
- `internal/ui/keys_test.go`: key mapping

Design notes:
- Output: the reader goroutine sends chunks (up to 32 KiB per PTY read) on a channel. `Session.Next` joins the chunks already queued, up to 256 KiB, and a `tea.Cmd` turns the result into one `outputMsg` (with pane and launch IDs). `Update` writes it to that pane's emulator, bumps the pane's output generation, and re-arms the command. `Update` never blocks on the PTY. Order is kept; an exit event is never joined, it is returned after the output before it.
- Rendering: Bubble Tea v1 calls `View` after every `Update`, and its renderer flushes at most 60 times a second (`tea.WithFPS` default). So `View` must be cheap per message. Each session pane's rendered body is cached by `bodyCache` (keyed on output generation, launch ID, size, focus, running state and theme). A pane is re-rendered only when one of those changed.
- Badge tick: a 500ms tick runs only while some PTY pane is working (output in the last 1.5s). An idle child arms no timer.
- Auto-resume screen scan: runs once per output message, which is the only time a screen changes. It does not run otherwise.
- Input: `Update` queues bytes on a channel. A writer goroutine writes them to the PTY in order.
- Emulator replies (answers to terminal queries) are copied back to the child by a goroutine.
- Resize: each pane's emulator is resized in `Update` and its PTY by a command, whenever the pane's inner area changes (window resize, split, close, zoom).
- Cursor: Bubble Tea v1 cannot place the real terminal cursor, so the cursor cell is drawn in reverse video.
- Bracketed paste: Bubble Tea delivers paste as a `KeyMsg` with `Paste` set. It goes through the emulator's `Paste`, which wraps it only if the child enabled bracketed paste.
- `TERM` is set to `xterm-256color` only if it is missing from the environment.
- The child is a session leader (setsid). Signals go to its process group.
- Escapes: `Emulator.Render` and the styled scrollback rows keep SGR (`CSI ... m`) only. The library writes OSC 8 hyperlinks, and a child can send OSC, DCS, SOS, PM and APC strings; all of those are removed with their payload, and the visible text stays (`keepSGR` in `internal/pty/emulator.go`). Other CSI sequences and C1 control runes are dropped too, so a child cannot move the cursor or change modes inside the frame. Tests: `TestRenderDropsHyperlinksAndStringSequences`, `TestRenderKeepsOnlySGR`, `TestScrollbackRowStyledDropsHyperlinks`, and `TestHyperlinkFromChildDoesNotReachFrame` (a real child, through the frame).
- Teardown: `Stop` marks the session stopping first. The reader and the input queue then drop what they hold instead of blocking on a consumer that has gone, so a child that floods output (nobody calling `Next`) cannot hold `Stop`. After SIGTERM and the grace, SIGKILL is sent and `Stop` waits at most 3s for the reap. `run` gives the reader 500ms to reach EOF, closes the PTY, gives it another 500ms, and then marks the session stopping, so its wait is bounded. `Close` (which `Stop` always defers) closes the PTY and the emulator. Every pane teardown goes through `pane.release` (pane close, picker, restart, auto-resume relaunch, tab close, stale launch, quit), so the emulator is closed on each path. Tests: `TestStopReturnsWhenEventsFull` (a flooding `sh` child, nobody reads, goroutines back to the baseline, child reaped, emulator closed) and `TestClosingFloodingPaneReturns` / `TestQuitWithFloodingPanesCompletes` at the UI level.

Performance (measured 2026-11-29, Go 1.27, 8 cores with other load; `internal/ui/flood_test.go`):
- Flood: each child prints 200k lines of coloured text (8.6 MB per pane). Set `BEARCUB_FLOOD_LINES=200000` to run the harness at that size; the default is 5000 lines so `go test` stays quick. The harness runs a real `tea.Program` (io.Discard output, no input), so View runs as it does in the app. Numbers are medians of three alternating runs.
- Before (HEAD before this change), one pane: 3.0 to 3.3s wall, about 3.9 to 4.2s CPU, 2,260 output messages and as many View calls, 1.2 GB allocated.
- After, one pane: 0.54s wall, 0.8s CPU, about 195 output messages and View calls, 140 MB allocated.
- Before, three panes flooding together: 10.2 to 10.8s, 12.4 to 13.2s CPU, 6,780 messages, 3.6 GB allocated.
- After, three panes: 1.45 to 1.6s, 2.1 to 2.3s CPU, about 585 messages, 415 MB allocated.
- Real bearcub in tmux (`tmux -L perf`, fake `hermes` on a PATH with no real agents, 200k lines, then the child sleeps): CPU per 0.5s window. Before, about 128% for the whole flood (at least 3s), then 2 to 6% idle. After, 148% for about 0.5s, then 0 to 2% from about 1.5s.
- Idle with only the picker open and no child: about 1.4%. That is Bubble Tea's renderer ticker (60 fps), which runs for any Bubble Tea program. bearcub's own timers stop when nothing works.
- Frame cache (`frameLines` in `internal/ui/view.go`): the frame before the overlays is kept with its inputs: screen size, bounds, theme name, tab bar, sidebar column, status line and every pane's box (rect, title, footer, badge, focus, body lines). A View whose inputs equal the last ones returns the last lines; the inputs are compared exactly, not hashed, so a stale frame cannot come from a collision. Overlays are applied after the cache, to a copy.
- Frame cache, measured with a temporary benchmark (120x40, two agent panes, Go 1.27, i5-8350U): View with nothing changed 42 us; View that composes 422 us (of which composeFrame 369 us); the uncached path is the same work as before the cache plus the comparison. `TestFrameCacheInvalidates` checks that focus, tab, notice, badge, resize, theme, sidebar, pane output and copy-mode status each rebuild the frame and match a fresh render, and `TestFrameCacheOverlays` covers help and palette.
- Flood with the existing harness (`BEARCUB_FLOOD_LINES=50000`, wall time, one run each on the same machine): one pane 125 ms before, 127 ms after; three panes 391 ms before, 338 ms after; allocations 36 MB to 30 MB and 105 MB to 80 MB. The change is small under a flood because most of its Views have a new frame.
- Race detector: `go test -race -count=2 ./internal/pty ./internal/ui` passes.

Known gaps:
- Under a flood, View still runs about once per output message (about 200 per 8.6 MB pane). A flood changes the frame almost every time, so the frame cache (below) does not help there: the composition is still paid per View. Frame composition (composeFrame, lipgloss per run) is about 0.37 ms of a 0.42 ms View at 120x40 with two panes, measured below.
- The renderer's 60 fps ticker keeps about 1 to 2% CPU while bearcub is open. Lowering `tea.WithFPS` would cut it but adds up to one frame of typing latency; not changed.
- Focus events (DECSET 1004, only when the child turned it on, only while the terminal window has focus): the focused pane gets CSI I or CSI O when the window gains or loses focus. When the focused pane changes inside bearcub, the old child gets CSI O and the new one CSI I. The one place that does this is `reportPaneFocus` in `internal/ui/attention.go`, which compares the focused session before and after every message in `Update`. See `features/notifications.md`.
- Mouse events are forwarded only to the focused pane, and only while the child has turned mouse tracking on (DECSET 1000/1002/1003). See `features/mouse.md`. Text selection inside a pane is the terminal's only while mouse capture is off.
- Cursor keys follow the child's DECCKM mode (`CSI ?1h`): `ESC O A..D` and `ESC O H/F` when on, `ESC [ A..D` and `ESC [ H/F` when off. Keys like PgUp and F-keys always use their CSI/SS3 forms.
- Scrollback keeps the lines that leave the main screen (`scrollback` in config.toml, default 5000) and has a copy mode (`ctrl-a [`, wheel). Full-screen programs on the alternate screen keep no history. See `features/scrollback.md`.
- Wide characters, the insert/replace mode and colour edge cases are only checked against what the hermes and vibe tmux runs show.
- Only vibe and hermes were run in tmux. Claude Code and Codex were not run in a PTY.
- Emulator is `tuios.dev/vt` v0.3.3. Its `go.mod` says `go 1.26.0`, so the module needs Go 1.26 or newer; bearcub's own `go.mod` is `go 1.27.0`. `charmbracelet/x/vt` was replaced: it treats the byte 0x9C as the C1 string terminator even inside a UTF-8 character, so any OSC title containing U+2713 (`✓`, E2 9C 93) leaked onto the screen. Hermes sends such a title, which broke its status bar. Newer x/vt pseudo-versions (2026-08) and x/ansi v0.12.0 still have the bug. `bubbleterm` wraps x/vt, so it has the same dependency. See SPEC §8.
- If a grandchild keeps the PTY open after the child exits, the exit is reported after a 500ms grace period.
- Unexplained flake: under `go test -count=1 ./...` (all packages in parallel), an internal/ui test occasionally fails at launch with `fork/exec /bin/cat: operation not permitted` (seen 2 times in about 19 full runs). Isolated runs of the ui test binary (240 runs, 8 in parallel) never showed it, and `pids.max` is unlimited here. The cause is not found: strace and kernel tracing are not available in this environment. The code sets Setsid and Setctty with the tty at child fd 0, so the fd mapping looks right. Later check: a throwaway probe that starts `/bin/cat` through `StartCmd` 2000 times sequentially, 8 and 16 in parallel, with and without `-race`, gave 0 failures (6000 starts). The race-built ui test binary failed once in about 6 full runs (`TestTabBarFrameIsExact`, first pane start, same message). The errno is EPERM from `fork/exec`, which does not say which child step (setsid, TIOCSCTTY, execve) failed. Kernel reasoning makes setsid and TIOCSCTTY failures unlikely for a fresh pty, so the exec-side LSMs (TOMOYO, IPE) are the remaining suspects; their policy is not readable here. `pids.current` in this session's cgroup is well below its limit (`pids.max` is `max`; `ulimit -u` is 63048).
- Signals are not sent once the child is reaped (`cmd.Wait` returned), since its process group id may be reused. The guard is tested by setting the reaped flag by hand (`TestSignalSkipsReapedChild`). The real window is too short to observe on Linux, where the PTY hangs up when the session leader exits.
