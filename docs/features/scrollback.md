# Scrollback and copy mode
Status: working with unit tests (pty: capture order, cap, alternate screen, zero limit, styled and plain rows; copymode: navigation bounds, search and wrap, selection, yank, cap at a line boundary, view stable under output; ui: entry keys, the wheel rule, yank payload, exact frames at 80x24 and 20x5, body cache, config). Checked in tmux on a private server with a fake hermes that prints 300 numbered lines: copy mode entered, PageUp, `/150` search (view on line 150, `[copy +132]`, cursor line reversed). The OSC 52 copy is not seen in a real terminal.

What it does: every PTY pane keeps the lines that scroll off the top of its main screen, up to `scrollback` lines (default 5000; `0` keeps none). `ctrl-a [` (or `scrollback / copy mode` in the palette) enters copy mode on the focused agent pane. So does a mouse wheel notch over a pane whose child has not asked for mouse reports and is not on the alternate screen. In copy mode you move a cursor over history and the live screen, search, select lines and copy them. Keys never reach the agent while copy mode is on.

## Alternate screen

Full-screen TUIs (claude, hermes and most editors) switch to the alternate screen, which keeps no history. Their output does not enter the scrollback, so copy mode and the wheel cannot scroll inside them. `ctrl-a [` on an alternate-screen pane says so and does nothing; the wheel does nothing. The history of the main screen is what was there before the program started and is still kept, but it is not shown while the program is on the alternate screen. Agents that run on the main screen (plain output) keep full history.

## Keys (copy mode)

| Key | Does |
|---|---|
| `k` / `j`, up / down | cursor one line; the view follows |
| `ctrl-u` / `ctrl-d` | half a page up / down |
| `pgup` / `pgdn` | a page up / down |
| `g` / `G` | oldest kept line / live screen |
| wheel | view three lines (cursor stays on screen) |
| `/` | search prompt; typing edits, `enter` finds, `esc` cancels |
| `n` / `N` | next / previous match; wraps and says `search wrapped` |
| `v` | start or end a line selection at the cursor |
| `y` | yank the selection, or the cursor line, to the clipboard; ends the selection |
| `q` / `esc` | leave copy mode |
| `ctrl-a …` | prefix commands still work |

A key message that carries several characters at once (keys that arrive together, or a fast typist) is handled as one key per character, in order: `kk` moves up twice, `/abc` opens the search and types `abc`. If one of them leaves copy mode (`q` or `esc`), the rest of the chunk is dropped, not sent to the agent.

Search is case-insensitive over every kept line and the live screen. Matches are taken when the search is entered; a match on a line is shown as plain text with the matches reversed (the one place colour is dropped in copy mode).

The status line shows `[copy +N]`, the number of lines the view is above the live screen. When output arrives while the view is above the live screen, the view does not move (its lines keep their numbers), `N` grows, and `↓ new output` shows until the view is back on the live screen.

## Copying

`y` writes an OSC 52 sequence (`ESC ] 52 ; c ; <base64> BEL`) to stdout between frames, which is how Bubble Tea v1 has no clipboard command of its own. The payload is the plain text of the lines, joined by LF, with control characters dropped (see `sanitize.Text`); no colours or escape sequences go out. Copy mode's `y` shows `copied N lines (OSC 52: the terminal may ignore it)`, or `the line is empty: nothing copied`. Copy mode payloads are capped at 64 KiB of text, cut at a line boundary. A yank that is cut says so: `copied the first 64 KiB: N lines (OSC 52: ...)`. The cap is enforced twice: `copymode.MaxYankBytes` (where the lines are gathered) and `clipboardCap` in `internal/ui/copy.go` (applied to the result).

The palette's copy commands (`copy last agent reply`, `copy last code block`, see `features/command-palette.md`) use the same path: `clipboardCmd` in `internal/ui/copy.go` writes the sequence, so copy mode and the palette share one OSC 52 helper. Palette copies take their text from `clipboardText`, which strips whole escape sequences (`ansi.Strip`) before `sanitize.Text`, and cap at 64 KiB cut at a line boundary; a single line longer than the cap is cut at a character boundary. The notice says `copied N lines (your terminal must allow OSC 52)`, with `; cut to 64 KiB` added when the cap applied.

OSC 52 is a request, not a guarantee: the terminal may ignore it, refuse it (for example over its size limit), or have it switched off. bearcub cannot tell whether the clipboard changed. Whether it works depends on the terminal and on multiplexers in between (tmux needs its own clipboard option enabled); check your terminal's OSC 52 setting if `y` seems to do nothing.

## Output while scrolled

Lines pushed into history keep their number, so the view does not change under you. A line that the cap drops from the top of history is gone; the view keeps the same lines on screen.

## Config

```toml
scrollback = 5000   # lines per agent pane; 0 keeps none; clamped to 100000
```

Memory: the history is the emulator's own ring of encoded lines (tuios.dev/vt, `internal/pty/emulator.go`). A plain line costs about its text length, not its width times a cell size, so 5000 lines of a log are small; a pane of mostly styled output costs more. The cap is in lines, per pane.

## Key files

- `internal/pty/emulator.go`: `ScrollbackLen`, `ScrollbackPushed` (a count that survives the cap: history line i is `Pushed-Len+i`, live row r is `Pushed+r`), `ScrollbackRow` (styled and plain text), `SetScrollbackLimit` (0 discards), `OnAltScreen`. The history itself is the library's; `NewEmulator` counts dropped lines with its trim callback.
- `internal/copymode/copymode.go`: the pure state (`Enter`, `Move`, `Scroll`, `Edge`, `Output`, `Find`, `Step`, `Yank`, `Clipboard`). It reads the pane through `Source`, so it has no UI or I/O.
- `internal/ui/copy.go`: `paneSource`, the keys (`copyKey`), the wheel rule (`sessionWheel`), `copyYank`, `copyBody`, the status text.
- `internal/ui/scrollback.go`: the `scrollback` key (`ScrollbackFromTOML`).
- `internal/ui/view.go`: `sessionBody` keys the body cache on the copy state.
- `internal/sanitize/sanitize.go`: `Text`, the clipboard text rules.
- `internal/ui/copy.go`: `clipboardCmd` (the shared OSC 52 write), `clipboardText` (palette payload and cap), `copyLastReply`, `copyLastCode`.
- Tests: `internal/pty/scrollback_test.go`, `internal/copymode/copymode_test.go`, `internal/ui/copy_test.go`, `internal/ui/copy_chat_test.go` (palette copy payload, cap, code blocks, disabled reasons), `internal/sanitize/sanitize_test.go`.

## Known gaps

- The wheel enters copy mode only over the pane under the pointer, and focuses it. Leaving copy mode is explicit (`q`); scrolling back to the bottom does not leave it.
- When the pane's agent exits while copy mode is on, copy mode ends with it (the exit handler clears it), so no copy-mode hints stay on an exited pane.
- Search matches are taken when the search is entered. Output that arrives later is not searched until the next `/`.
- Copy mode does not select inside a line: selection is by whole lines.
- Resizing the pane while in copy mode keeps the view's line numbers and clamps the view to the lines that exist.
- No clipboard command reaches the real terminal in a unit test; the sequence is checked byte for byte, not by a terminal.
- The alternate screen has no history (see above). There is no way to scroll a full-screen agent's own output from bearcub.
