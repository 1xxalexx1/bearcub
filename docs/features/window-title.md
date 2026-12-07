# Window title
Status: working (unit tests with fake agents; checked in tmux with a fake hermes: the pane title read `bearcub · tab 1`, then `bearcub · hermes · hermes: fake task` after launch, `bearcub · tab 2` on a new tab, the agent's own OSC 2 title shown for the focused pane, and the cleared title after quit. The attention marker was not checked in tmux: it is covered by unit tests only)

What it does: bearcub sets the outer terminal's window title (`tea.SetWindowTitle`, OSC 2) to
`bearcub · <tab> · <focused agent>`. A `● ` in front means some pane needs you: a done or error you have not seen, a permission prompt (waiting), or a usage limit. When the focused pane is a running PTY agent whose child set its own window title (OSC 0 or 2), the agent part reads `<agent>: <child title>`, the child title token-masked (`sanitize.Redact`, so a key in the title shows as `••••`) and cut to 60 characters. A picker pane has no agent part. The title is read every message, so only the first 240 runes of the child's title are read (`firstRunes`, `childTitleScan`); a longer title costs the same. The title is recomputed after every message, and a command is sent only when the text changes.

How to use: nothing to do. Config, top level of `config.toml`:

```toml
window_title = true    # false: bearcub never touches the window title
```

Quit clears the title to an empty string, so the terminal falls back to its own default. That is `ctrl-a q`, and also SIGTERM (`kill`) and SIGHUP (the terminal went away): a signal runs the same quit path, without the prompt (docs/features/tabs.md).

Key files:
- `internal/ui/windowtitle.go`: `windowTitleText` (the string), `paneTitlePart`, `anyNeedsAttention`, `syncWindowTitle` (the change check that issues the Cmd), `WindowTitleFromTOML`.
- `internal/ui/attention.go`: `Update` calls `syncWindowTitle` after the attention pass.
- `internal/ui/persist.go`: `finish` clears the title on quit.
- `internal/ui/signal.go`: the signal quit clears it too (`exitCmd`, after the layout is saved).
- `internal/pty/emulator.go`: `Emulator.Title` reads the child's title from the emulator (the vt library keeps OSC 0 and 2 already; it was not exposed before).
- `internal/ui/windowtitle_test.go`.

Safety: every agent-supplied part (tab name, agent name, child title) goes through `sanitize.Chrome` or `sanitize.Short`, which strip escapes, control and bidi characters, so nothing can write an escape sequence into the OSC. The child title is run through `sanitize.Redact` before it is cut, so a token shape in it is masked whole, not cut to a partial.

Known gaps:
- The title is one string for the whole window; it does not show the count of panes that need attention. Terminals that ignore OSC 2 show nothing new.
- SIGINT (`kill -INT`) with no term quit in progress does not clear the title. It ends the program with `ErrInterrupted` before any quit runs, as it did before; the title stays as the last one set. ctrl-c in raw mode is a key, not a signal, so this does not touch it. SIGTERM and SIGHUP do clear the title (see above). A SIGINT that comes after a SIGTERM or SIGHUP quit has begun is a second term signal: it exits at once, status 130, and the title is cleared as for any signal quit.
