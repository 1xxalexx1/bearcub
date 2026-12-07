# Prefix key (configurable)
Status: working (unit tests: parsing of valid and rejected names, config reading and fallback, `ctrl-b |` splits, `ctrl-a` reaches the child as 0x01 and `ctrl-b ctrl-b` as 0x02 with prefix ctrl-b, status, help and palette text name ctrl-b, exact 100x30 frame, and a scan that the ui package names ctrl-a only in `prefix.go`; checked in tmux at 100x30 with a fake hermes and prefix ctrl-b: split, `001` and `002` reached the child, status, help and palette showed ctrl-b. The prompt answers (prefix, mouse, tab close) are unit-tested in `internal/ui/prompts_test.go`, and checked in tmux as listed under Confirmations)

What it does: The prefix arms a command: the next key is a pane or tab command (`features/split-panes.md`, `features/tabs.md`). The move commands are `{prefix} <` and `{prefix} >` (move the tab), `{prefix} {` and `{prefix} }` (swap the focused pane with its neighbour in layout order) and `{prefix} !` (break the focused pane out into a new tab). The default is `ctrl-a`. Set `prefix` at the top of `config.toml` to use another key. Pressed twice, the prefix sends its control byte to the focused agent. Every piece of UI text (status line, help overlay, palette hints, notices) shows the configured name.

How to use:

```toml
prefix = "ctrl-b"
```

Allowed: `ctrl-a` to `ctrl-z`, except `ctrl-c`, `ctrl-h`, `ctrl-i`, `ctrl-j`, `ctrl-m` and `ctrl-[`; also `ctrl-]` and `ctrl-\`. Case and spaces do not matter. The rejected letters collide with keys the app or the terminal needs: ctrl-c (interrupt), ctrl-h (backspace), ctrl-i (tab), ctrl-j (newline), ctrl-m (enter), ctrl-[ (escape).

`ctrl-space` is refused. A terminal sends NUL for it, the same byte as ctrl-@, and Bubble Tea v1 reports both as `ctrl+@`, so the two cannot be told apart.

An invalid value is not fatal: the app uses `ctrl-a` and the status line shows `config: prefix "..." ...; using ctrl-a` until the next key. A non-string value, or invalid TOML, is handled the same way.

Key files:
- `internal/ui/confirm.go`: `ConfirmFromTOML` (`confirm_quit`, `confirm_close`; loader `loadConfirmSetting`, stubbed in tests), `askQuit`, `askCloseFocused`, `askCloseTab`, `askKey` (the prompt answer, paste and prefix included), `activeQuestion` (the status-line question, drawn from state), `cancelPrompt` (mouse), `closeRef` and `tabAskRef` (what a prompt asked about), and the live, working and running predicates. Tests in `internal/ui/confirm_test.go` and `internal/ui/prompts_test.go`.
- `internal/ui/prefix.go`: `parsePrefix` (name to `prefixSpec`: name as shown, key as `tea.KeyMsg.String` reports it, control byte), `PrefixFromTOML`, `readPrefixSetting` (loader var `loadPrefixSetting`, stubbed in tests), `expandPrefix` and the `{prefix}` tag. The only UI file with the literal `ctrl-a` (`defaultPrefixName`).
- `internal/ui/restart.go`: `{prefix} r` (`restartFocused`), the restart of a pane in place (`restartPane`) and the launch line it repeats (`restartRow`). The launch line is `pane.launch`, set by `launchRow`.
- `internal/ui/model.go`: `handleKey` arms the prefix on `m.prefixCfg().key`; `prefixKey` handles the key after it and its literal case.
- Text: UI text and tables use the `{prefix}` tag (help `prefixBindings`, palette `hint`, the status hints, chat and auto-resume notices) and are expanded with `m.prefixName()`.

Known gaps:
- `ctrl-p` (the palette shortcut in a picker, chat, config or presets pane) and `ctrl-o` (expand tool calls in a chat pane) are accepted. While either is the prefix, that shortcut is unavailable: help, the chat footer and the palette hint leave it out (the palette still runs the command). Copy mode's `ctrl-u`/`ctrl-d` are unavailable the same way when one of them is the prefix; the status line then shows `pgup/pgdn page`.
- Confirmations (`confirm_quit`, `confirm_close`, both `true` by default). `{prefix} r` on a live agent pane (the same test as a close) asks `restart NAME? the running agent is stopped. y/n`, and `y` restarts it (`features/split-panes.md`). A live chat asks `... and the chat resumes. y/n` or `... and the chat starts over. y/n`, depending on whether it resumes its session. `{prefix} q` with live agents (a running PTY child, or a chat with a turn running or a backend process) asks `quit bearcub and stop N agents (M working)? y/n`. `{prefix} x` on a running pane (the same test the sidebar `x` uses) asks `close the running pane NAME? y closes it, any other key cancels`. `{prefix} &` on a tab with a running pane asks `close tab NAME and stop N agents? y/n`. The question is drawn from the prompt state on the status line, so a notice set during the prompt does not hide it. While a prompt is open:
  - `y` does the action.
  - Any other key cancels it with `quit cancelled`, `close cancelled` or `restart cancelled`, and a paste cancels it too. The answering key is never sent to a pane.
  - The prefix key cancels it and arms the prefix, so `ctrl-a x` then `ctrl-a q` ends in the quit prompt.
- The broadcast box asks `send to N agent panes? y/n` before a prompt goes to checked terminal agent panes (`features/broadcast.md`). `y` sends; any other key cancels the question and keeps the box open.
  - A mouse event cancels it and goes nowhere (`features/mouse.md`).
  - A close whose pane was relaunched in the meantime (auto-resume keeps the pane ID but starts a new launch) is cancelled with `close cancelled: the pane changed`. A tab close whose tab moved is cancelled with `close cancelled: the tab changed`.

  With no live agents `{prefix} q` quits at once, and idle or exited panes and tabs close at once. `false` in the config restores the immediate behaviour for that command. SIGTERM and SIGHUP never prompt: they run the quit path (`features/tabs.md`). Checked in tmux at 80x24 with a fake hermes: `ctrl-a q` shows the prompt, `n` leaves it running, `ctrl-a q` `y` exits; with `confirm_quit = false` it exits at once; `ctrl-a x` asks, `n` cancels, `y` closes; `ctrl-a &` on a tab with a running hermes asks `close tab hermes and stop 1 agent? y/n`, `n` keeps the tab; a click during the quit prompt prints `quit cancelled` and hermes keeps running; `y` then exits.
- The status line (the bottom row). Its leading parts show `zoom` while the tab is zoomed (and `auto-resume paused` when paused). The split keys read `{prefix} then: | side · - stacked` (`|` splits side by side, `-` stacks below). When a notice shares the row with the hints and does not fit, the notice is cut from the middle and `{prefix} ? help` keeps the right edge (`ctrl-a ? help`, or `ctrl-a ?` on a very narrow screen).
- A paste while the prefix is armed disarms it. The paste goes to the focused pane as text, the status line drops the armed hint, and the next typed key is an ordinary key, not a prefix command.
- Only the config file sets the prefix. There is no palette command for it.
