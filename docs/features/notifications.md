# Attention notifications
Status: working (fake-clock unit tests, injected notify-send and BEL writer; checked in tmux with a fake `hermes` in tab 2: the tab was flagged, `ctrl-a a` jumped there, the BEL reached the terminal, notify-send did not run; focus tracking checked in tmux by blurring the window: the BEL reached the window, and with `focus_tracking = false` it did not). Desktop notifications are unit-tested only; not seen on a real desktop. The macOS backend (osascript) is unverified: it was written from the osascript man page and never run on a Mac.

What it does: when an agent needs you, bearcub tells you, but only for a pane you are not looking at. "Looking at" means the focused pane of the active tab while the terminal window has focus. Every other pane is background for this purpose: a background tab, an unfocused split, or any pane while the terminal window is blurred (another window or app has focus). Terminal focus comes from focus reporting (DECSET 1004, `tea.WithReportFocus`); a terminal that never reports focus is treated as always focused, so it behaves as before.

Focus: when the window gains focus, the visible pane's attention is marked seen, as if you had visited it. Children get focus reports (CSI I in, CSI O out) only when they asked for them (DECSET 1004), and only while the terminal window has focus. When the window loses focus, the focused PTY child gets CSI O; when it regains focus, the focused child gets CSI I. When the focused pane changes inside bearcub (keys, mouse, tab switch, attention jump, closing a pane), the old child gets CSI O and the new one CSI I. While the window is blurred, pane changes send nothing.

Events (an attention kind changes into one of these):

| Event (config name) | When |
|---|---|
| `waiting` | a chat pane opens a permission box |
| `done` | a chat turn ends (`end_turn`); a PTY child exits 0; with `pty_idle_done`, a PTY agent goes idle after 20s of continuous work |
| `error` | a chat start, prompt or process fails; a PTY child exits non-zero |
| `limit` | a usage limit is hit |
| `resumed` | auto-resume sent its message (`sent "<message>"`), or relaunched an exited agent with its resume flag (`relaunched with …`, or `started fresh: … has no known resume flag`) (`features/auto-resume.md`) |
| `gave_up` | auto-resume stopped: `auto-resume gave up after N attempts` (max_attempts, or the agent kept printing), or `spend cap, not resumed` for a spend or credit cap |

`resumed` and `gave_up` are on by default, since auto-resume runs while you are away. Before this, auto-resume firing was a `limit` event; a config with `on` that has `limit` but not `resumed` no longer hears about a fired resume. A give-up at once (a spend cap, or max_attempts already reached) subsumes the same pass's change of the pane to limited only when the `gave_up` notice actually goes out: `gave_up` is in `on`, the pane is not quiet-limited for it, and the pane is not looked at. Then there is one notice. If the `gave_up` is not sent, the limited change is announced as a `limit`, so the user still hears about the limit. The pane is still marked limited (its attention state and jump behaviour are as for a `limit`). A `waiting` or `limit` pane that is not visible stays "needing attention" until it is resolved. A `done` or `error` pane stays needing attention until you visit it. `resumed` and `gave_up` do not set the unseen flag.

Channels, in the order they run:
1. BEL (`bell`, default on). One `\a` byte is written to the terminal. BEL moves no cursor and draws nothing, and it cannot sit inside a UTF-8 sequence, so Bubble Tea's frames are not corrupted. Some terminals beep, others flash the tab, others ignore it.
2. Desktop (`desktop`, default off). Runs one program with no shell. The notify-send body is markup for the notification server (a subset of HTML), so `&`, `<` and `>` in the agent name, tab name or detail are escaped (`&amp;`, `&lt;`, `&gt;`) in `notify.Args`; the summary is fixed event text (`bearcub: <event>`), so it is passed as it is. osascript shows its text as it is, so it gets no escaping. On macOS: `/usr/bin/osascript -e <constant script> "bearcub: <event>" "<agent> in <tab>[: <detail>]"`; the script is `on run argv` / `display notification (item 2 of argv) with title (item 1 of argv)`, so title and body are never put into the AppleScript source (UNVERIFIED: not run on macOS). Title and body are passed through `argSafe`: leading spaces are dropped and a leading `-` gets a U+2010 hyphen in front, so osascript cannot read them as an option. On macOS the program is osascript when `/usr/bin/osascript` exists, else notify-send if it is on PATH. When neither is found the status line names the expected one: `notify: no desktop notifier on PATH (osascript)` on macOS, `(notify-send)` elsewhere. On other Unix systems it is `notify-send -a bearcub "bearcub: <event>" "<agent> in <tab>[: <detail>]"`, if `notify-send` is on PATH. Times out after 5s. The title and body carry only the event kind, the agent name, the tab name and, for `resumed` and `gave_up`, a short detail (control and bidi format characters removed, line breaks turned into spaces, each part capped at 40 characters with "…" when cut; the detail at 120; see `internal/sanitize`). Before the cut, the agent name, the tab name and the detail are run through `sanitize.Redact`, so a token shape in a sent message shows as `••••` and is never cut to a partial token. The detail of `resumed` is the message sent, capped at 40 characters, so it is `<agent> in <tab>: sent "continue"`. The detail of `gave_up` is `auto-resume gave up after N attempts` or `spend cap, not resumed`. Never the transcript, prompts, environment or secrets.
3. Unseen flag (always on, not configurable). A `done` or `error` the user has not looked at underlines the tab label in the tab bar until the pane is visited. It does not depend on `on`, the channels or the quiet period.

Rate limit: at most one notification per pane and event kind every `quiet_seconds` (default 10). Across all panes, at most 5 notifications go out in any 10 seconds (`notify.BurstMax`, `notify.BurstWindow`), whatever `quiet_seconds` is. `gave_up` is exempt from that burst cap: it neither waits for a slot nor uses one, and its per-pane quiet period still applies. A spend cap arrives as `gave_up`, so it is exempt too (`TestLimiterGaveUpExemptFromBurst`). Those refused by the burst are counted, and the next notification that goes out ends its detail with `; N more held back` (or `N more held back` alone when it has no detail). The count is not sent by itself. Each kind has its own window, so only an earlier notification of the same kind for the same pane can hold a notification back: a `resumed` does not hold back a `waiting` of that pane, and a `waiting` 3 seconds after a `resumed` (with the default 10) is still notified. Two `waiting` notices of one pane within the window: the second is dropped. A notification refused by the limit is dropped, not queued. A closed pane's windows are dropped with it (`Limiter.Forget`); moving a pane to another tab keeps them. For a `done` or `error`, the unseen flag is still set when the notice is refused.

Visibility: `resumed` and `gave_up` follow the same rule as `waiting`: they notify only for a pane that is not looked at (a background tab, an unfocused split, or any pane while the terminal window is blurred). A focused pane in the window that you are looking at stays silent.

Config (`[notify]` in `$XDG_CONFIG_HOME/bearcub/config.toml`, or `~/.config/bearcub/config.toml`):

```toml
[notify]
bell = true               # BEL on each notification
desktop = false           # notify-send, when it is on PATH
on = ["waiting", "done", "error", "limit", "resumed", "gave_up"]   # which events notify (not the unseen flag)
pty_idle_done = false     # heuristic: a PTY agent that goes idle after 20s of work counts as done
focus_tracking = true     # report terminal focus; false: a visible pane still counts as seen while the window is blurred
quiet_seconds = 10        # per pane, 0 to 3600; across all panes at most 5 per 10 seconds
```

The file is read whole, up to 1 MiB, through `internal/safefile`. A FIFO, device, socket or directory, or a larger file, is refused (a symlink is followed) with `config: ...` and the defaults apply.

Unknown keys, wrong types or unknown event names (`resumed` and `gave_up` are the names; `gave up` with a space is not) are an error: the config is not used, the status line shows `config: ...`, and the defaults apply. Only this section is read. Nothing is written to the file.

Jump: `ctrl-a a`, or `jump to next attention` in the palette. It switches to the oldest pane that needs attention (by when it started needing it: a waiting pane, a limited pane, or a pane with an unseen done or error), and focuses it. The pane you are already looking at is skipped. With nothing to jump to the status line says `nothing needs attention`.

Key files:
- `internal/notify/notify.go`: `Event`, `Config`, `Defaults`, `Parse` (toml-edit, `[notify]` only), `Limiter` (per-pane quiet period and the all-pane burst cap, from the caller's clock; `TakeSuppressed`, `WithSuppressed`), `Message`, `MessageDetail`, `SentDetail`, `GaveUpDetail`, `SpendDetail`, `Args` (escapes the body for notify-send).
- `internal/notify/desktop.go`: `Select(goos, lookPath)` picks the desktop `Program` (osascript or notify-send); `BackendName(goos)` names it for the notice; `Program.Args`, `OSAScriptArgs`, `argSafe`.
- `internal/notify/notify_test.go`: config parsing and rejects, rate limit, notify-send args, control-character stripping.
- `internal/notify/desktop_test.go`: backend selection per GOOS, exact osascript argv, a title that tries to inject AppleScript stays one argv element, leading-dash values never reach osascript as an option.
- `internal/ui/attention_test.go`: the no-notifier notice names osascript on darwin and notify-send elsewhere.
- `internal/ui/attention.go`: attention kinds, `Update` wrapper (runs the attention pass after every message), `attend`, `announce`, `bellCmd`, `runNotifySend`, `jumpAttention`, `readNotifyConfig`.
- `internal/ui/focus_test.go`: a blurred visible pane notifies, focus clears its unseen flag, rate limit holds while blurred, CSI O/I reach a child that enabled mode 1004 and not one that did not.
- `cmd/bearcub/main_test.go`: `programOptions` sets `WithReportFocus` only when `focus_tracking` is on.
- `internal/ui/attention_test.go`: background and visible panes, `on` filter, quiet period with a fake clock (per kind: resumed then waiting both notify, two waitings do not), a queued resumed and a same-pass error both announced (note first, unseen set), a queued gave_up subsuming the same-pass limited change (and not when gave_up is off in `on` or quiet-limited: the limit is announced then), desktop args with no transcript text, PTY idle-done, limit as attention, oldest-first jump, unseen flag cleared on visit, underline, exact tab bar frame, config file reading.
- `internal/ui/model.go`, `badge.go`, `autoresume.go`: pane fields (`attn`, `attnAt`, `unseen`, `note`, `noteBody`, `workSince`) and the hooks (PTY idle, auto-resume fire and give-up). `notifyPane` queues `resumed` or `gave_up` for the attention pass; it is announced before the badge change of the same pass; each goes through `announce` on its own. A queued `gave_up` subsumes a same-pass change to limited only when its own announce went out (`announce` returns whether it was sent); a queued `resumed` subsumes nothing.
- `internal/ui/autoresume_test.go`: a fired resume notifies `resumed` with the message, a focused pane does not, max_attempts and a spend cap notify `gave_up` once, and `on` without `gave_up` sends nothing.

Tests never run the real notify-send or write BEL to test output: `TestMain` replaces the lookup, the runner and the BEL writer, and the runner panics if called without a test setting it.

Known gaps:
- `pty_idle_done` is a heuristic. A TUI that redraws on a timer (hermes shows an elapsed clock) never goes idle, so it never counts as done.
- A notification refused by `quiet_seconds` is dropped. A burst of one kind in one pane is reported once per window.
- The burst limit (5 per 10 seconds across panes) has no summary of its own: a count of held-back notices shows only on the next notice that goes out. If no notice follows, the count is never shown. `gave_up` is exempt from the burst limit, so it is never held back by it.
- Desktop notifications were not seen on a real desktop; the notifier runs with a 5s timeout and its exit status is ignored.
- The osascript backend (macOS) is unverified on a Mac. Its argv form follows the osascript man page; `display notification` may be silenced by Focus or notification settings, which bearcub cannot see.
- The BEL is written to stdout directly from a command, not through the renderer. The argument that it is harmless rests on the BEL being a control character; it was checked in tmux (the BEL reached the pane output), not against every terminal.
