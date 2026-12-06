# Broadcast prompt
Status: working. Unit tests with fake claude backends and PTY children: checklist of the tab's chat panes and running PTY agent panes, default checks, disabled reasons (working, waiting, limited, asking a question, multi-line needs bracketed paste), bracketed and plain paste bytes exact, ESC[201~ removed from the text, the send-time re-check, the y/n question and its cancel, a numbered reply left ready (`TestBroadcastNumberedReplyIsReady`) and the choice-shape table (`TestChoiceShownTable`, with boxed and ASCII-boxed prompts), busy chat panes skipped and counted, empty prompt and nothing checked refused, esc closes without sending, exact frames. Checked in tmux with two fake PTY agents (`opencode`, `gemini` stand-ins on a private PATH) that enable bracketed paste and log their stdin with `od -c`: one broadcast of `hello` reached both with the paste markers and `\r`. No prompt was sent to a real agent.

What it does: `ctrl-a b`, or `broadcast prompt to agent panes…` in the palette, opens a box with a prompt input and a checklist of the agent panes in the current tab: chat panes and running PTY agent panes. `enter` sends the prompt to each checked pane that can take it now, and shows `sent to N panes`.

Checklist:
- Every chat pane and every running PTY agent pane of the current tab is listed, with its name and state.
- Idle chat panes start checked. PTY agent panes start unchecked: a terminal agent gets a prompt only when you check it for that send.
- A pane that cannot take the prompt is listed but disabled, with the reason: `working`, `waiting` (a permission request is open), `limited` (a usage limit is pending), `asking a question` (the bottom of the screen shows a y/n or choice prompt, the same check as auto-resume: see `docs/features/auto-resume.md`; a prompt drawn in a box counts, the box characters are removed first; an agent's numbered reply is not a question), `multi-line needs bracketed paste` (the prompt has a newline and the child did not enable bracketed paste). Chat panes use their own states (`idle`, `working`, `waiting`, `limited`, `starting`, `ended`).
- A PTY pane's state is its badge, as the tab shows it. A PTY pane that exits while the box is open is skipped at send time.

Keys while the box is open (it takes every key):
- In the prompt: type, `enter` sends, `alt+enter` newline, `tab` moves to the checklist, `esc` closes without sending.
- In the checklist: `up`/`down` (or `k`/`j`) move, `space` checks or unchecks a ready pane, `a` checks every idle chat pane (or unchecks them when all are checked; PTY panes are not touched by `a`), `tab` returns to the prompt, `enter` sends.

How a prompt is sent:
- Chat panes: each checked ready pane gets `startTurn`, the same path a typed prompt takes. Permissions, auto-resume and usage limits behave as they do for a typed prompt. A claude pane whose process has ended is started again with `--resume`, as usual.
- PTY agent panes: the text is typed into the child with `pty.Session.Submit`. If the child enabled bracketed paste (mode 2004), the text is wrapped in `ESC[200~` … `ESC[201~`; otherwise it goes as plain bytes, and a multi-line prompt is refused for that pane. Then one `\r` presses Enter. The whole write is queued as one piece, so the Enter follows the text. The text is cleaned the way a paste is (`vt.SanitizePaste`), and CR is removed too, so the text cannot end the paste or press Enter by itself.
- Confirmation: when at least one checked PTY pane is ready at `enter`, the status line asks `send to N agent panes? y/n`. `y` sends (the readiness is checked again, see below); any other key, and a paste, cancels with `send cancelled` and leaves the box open with its checks and text. With no PTY pane checked, `enter` sends at once, as before.
- Send-time re-check: every checked pane is checked again when the send happens. A pane that became busy since the box opened (or since the question was asked) is skipped.
- The text is trimmed, as a typed prompt is. The box closes after a send; it stays open with a notice when the prompt is empty or no ready pane is checked.
- Notices: `sent to N panes`, with `, skipped M busy` for busy chat panes and `, skipped M (NAME: REASON, ...)` for PTY panes, e.g. `sent to 2 panes, skipped 1 (hermes: working)`.

Key files:
- `internal/ui/broadcast.go`: `broadcastState` (with `ask`, the pending y/n question), `paneIdle` (chat), `agentReady` (PTY), `bcastRowsFor`, `openBroadcast`, `bcastKey`, `bcastEnter`, `sendQuestion`, `sendBroadcast`, `skipNotice`, `overlayBroadcast`.
- `internal/ui/confirm.go`: the question in `activeQuestion`, `askKey` (y or cancel), `cancelPrompt` (mouse). `internal/ui/model.go` routes keys to `askKey` while the question is open.
- `internal/pty/emulator.go`: `PromptBytes` (the pure byte builder), `Emulator.BracketedPaste`. `internal/pty/session.go`: `Submit`.
- `internal/ui/broadcast_test.go` (chat rows and behaviour) and `internal/ui/broadcast_pty_test.go` (PTY rows, bytes, questions, re-check) with `internal/pty/emulator_test.go` (`TestPromptBytes`).
- `internal/ui/model.go`: `bcast` field, `handleKey` (before the palette), `prefixKey` case `b`.

Known gaps:
- The checklist lists the agent panes of the tab that is active when the box opens; switching tabs is not possible while it is open.
- Checks are kept per pane ID for this box only; closing the box forgets them.
- A pane that becomes ready after the box opens is not checked for you.
- A limited PTY pane is disabled too, not only one that is working, waiting or asking a question: text typed into it cancels its pending auto-resume.
- The question's count is the checked PTY panes that are ready at `enter`; a pane that becomes unready after that is skipped at send time and counted in the notice.
- The prompt's wrap width follows a resize at once (`relayoutOverlays`, tested in `TestBroadcastInputRewrapsOnResize`).
