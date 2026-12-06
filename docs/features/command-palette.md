# Command palette
Status: working (unit tests for filtering, enabled rules, command-vs-key equivalence, ctrl-p routing, exact frames, preset and resume entries; checked in tmux at 120x35: filter "split", run it, launch hermes in the focused picker, quit)

What it does: A filter over a list of commands. Type part of a name, pick the command, and it runs the same handler its key runs. The list shows only commands that apply to the current state, each with its key hint on the right.

How to open:
- `ctrl-a :` from any pane (picker, PTY, chat).
- `ctrl-p` when the focused pane is a picker, a chat, the config manager or the API-key presets pane. In a PTY pane `ctrl-p` goes to the agent, so there it does not open the palette. In a chat pane `ctrl-p` is taken by the palette (the chat input does not get it). In the presets pane it does not open the palette while a key is being typed (`paletteAllowed`, `internal/ui/palette.go`).

How to use while open (every other key is ignored):
- type: edits the filter. `backspace` deletes.
- `up` / `ctrl-p` and `down` / `ctrl-n`: move the selection (no wrap).
- `enter`: close the palette and run the selected command. With no matches, enter does nothing: the list shows `no matching commands · esc closes` and the palette stays open.
- `esc`: close without running anything.
- `ctrl-a` and `q` do nothing while it is open; `q` is typed into the filter.

Filtering: case-insensitive subsequence match. Every typed letter must appear in the name, in order. Matches are ranked: a name that starts with the filter, then one whose first matched letter starts a word, then any other subsequence. Within a rank, the tighter match (shorter span) comes first, then the shorter name. An empty filter keeps the registry order.

Commands (registry in `internal/ui/palette.go`):

| Command | Hint | Shown when |
|---|---|---|
| split vertical / split horizontal | `ctrl-a \|` / `ctrl-a -` | a pane is focused (always) |
| close pane | `ctrl-a x` | a pane is focused |
| zoom | `ctrl-a z` | a pane is focused |
| focus left / right / up / down | `ctrl-a h` / `l` / `k` / `j` | a pane is focused (no-op with no neighbor) |
| resize: grow left / down / up / right | `ctrl-a H` / `J` / `K` / `L` | a pane is focused (no-op at an edge, or while zoomed) |
| resize: equalise splits | `ctrl-a =` | always |
| toggle mouse | `not saved` | always (see `features/mouse.md`) |
| scrollback / copy mode | `ctrl-a [` | a PTY pane is focused (see `features/scrollback.md`) |
| save layout as… | not shown (name prompt) | always (see `features/layouts.md`) |
| open layout… | not shown (lists saved layouts) | always |
| delete layout… | not shown (lists saved layouts; y/n) | always |
| new tab, next tab, previous tab | `ctrl-a c` / `n` / `p` | always |
| rename tab, close tab | `ctrl-a ,` / `ctrl-a &` | always |
| move tab left / move tab right | `ctrl-a <` / `ctrl-a >` | more than one tab (see `features/tabs.md`) |
| new tab in directory…, set tab directory… | not bound (palette only) | always: a path prompt with Tab completion (see `features/tabs.md`) |
| swap pane with previous / swap pane with next | `ctrl-a {` / `ctrl-a }` | more than one pane in the tab (see `features/split-panes.md`) |
| break pane out to new tab | `ctrl-a !` | more than one pane in the tab (see `features/split-panes.md`) |
| jump to next attention | `ctrl-a a` | always |
| toggle sidebar, focus sidebar | `ctrl-a s` / `ctrl-a S` | always (see `features/sidebar.md`) |
| toggle auto-resume | `ctrl-a R` | the focused pane is an agent pane (not a picker) |
| restart agent in this pane | `ctrl-a r` | the focused pane is an agent pane (not a picker) |
| auto-resume history | not bound (palette only) | always: a read-only overlay of this session's auto-resume events, newest first (see `features/auto-resume.md`) |
| auto-resume: pause all / auto-resume: resume all | not bound (palette only) | always: one entry whose name flips with the session pause. Pausing holds every resume in every pane; resuming re-checks the held ones, 2s apart (see `features/auto-resume.md`) |
| config manager | `ctrl-a C` | always (see `features/config-manager.md`) |
| broadcast prompt to agent panes… | `ctrl-a b` | the current tab has a chat pane or a running agent pane (see `features/broadcast.md`) |
| help: key bindings | `ctrl-a ?` | always (see `features/help-overlay.md`) |
| export chat transcript | none | the focused pane is a chat (see `features/transcript-export.md`) |
| copy last agent reply | none | the focused pane is a chat with an agent message; otherwise listed with the reason as its hint (see `features/scrollback.md`, Copying) |
| copy last code block | none | as above, and some agent message has a fenced code block; the reason is `no code block in the agent replies` |
| rescan agents | `r in a picker` | always |
| quit | `ctrl-a q` | always |
| cycle mode | `shift+tab` | the focused pane is a chat that is running (not exited) |
| cancel turn | `esc` | the focused chat has a turn running |
| expand/collapse tool calls | `ctrl-o` | the focused pane is a running chat |
| API-key presets | none | always: opens the presets pane (see `features/api-key-presets.md`) |
| theme: default / theme: light / theme: mono | `not saved` | always (see `features/themes.md`) |
| launch `<agent>` (`pty`, `chat acp` or `chat stream-json`) in new split | none | a found picker line, and detection has finished |
| launch `<agent>` (...) in this pane | none | a found picker line, and the focused pane is a picker |
| launch `<agent>` with preset `<name>` in new split / in this pane | none | a found agent that has a preset in presets.toml |
| resume `<agent>` last session in new split / in this pane | none | a found agent with resume flags (PTY) |
| resume claude chat (last session) in new split / in this pane | none | claude found with stream-json |
| resume `<agent>` chat… | none | an agent with an ACP binary; it lists the agent's sessions (see below) |
| resume `<agent>` chat: `<title>` | update time | only while the palette is listing sessions; enter opens that session in a new split |

The two copy commands are the only entries that stay listed when they cannot run: their `blocked` func returns the reason, the reason replaces the hint, and running the entry sets the notice to `<name>: <reason>` and does nothing else. Copy payloads use the same OSC 52 path as copy mode.

Launch entries are built from the detected agents and presets when the palette is drawn, so they follow the picker lines. The help overlay's command group is built from the same static registry, so a hint changed here shows there too.

`resume <agent> chat…` is the one entry that does I/O: it starts the agent's ACP binary, initializes it and asks for its sessions in this folder (`session/list`), then stops it again. No prompt is sent. The palette then shows the sessions instead of commands (the filter still applies; esc closes). Enter on a session opens it in a new split with `session/load`. A notice shows while it runs, and says why nothing is listed when the agent lacks `session/list` or `session/load`. See `features/session-resume.md`.

Preset launches go through the same handler as the picker row. The key is read when the entry runs, inside the start command, and never shown. See `features/api-key-presets.md`. "in new split" splits side by side first; if the split does not fit, the notice `no room to split` shows and nothing starts.

Layout: a centred box, at most 70 columns by 16 rows. On a smaller screen it is clipped to the screen. Below 4 columns or 3 rows the frame is drawn without the box. The whole frame is still exactly W x H cells. The status line shows the palette keys while it is open.

Design notes:
- Palette state is `Model.pal` (open, filter runes, cursor). `paletteKey` handles keys while it is open, before any pane sees them.
- Commands reuse the existing handlers. Prefix commands call `prefixKey` with their key (so `split vertical` is the same code as `ctrl-a |`). Chat commands call `chatKey` with the key message. The rescan key path is `rescan()`, shared by the picker key and the command.
- Rendering is pure: `overlayPalette` splices the box into the finished frame lines in `renderView`. It does no I/O.

Key files:
- `internal/ui/resumelog.go`: the `auto-resume history` overlay (`resumeLogKey`, `overlayResumeLog`); the command itself is in `staticCommands`.
- `internal/ui/autopause.go`: the `auto-resume: pause all` / `resume all` entry (`toggleAutoResumePause`); `allCommands` flips its name (`pauseAllTitle`, `resumeAllTitle`).
- `internal/ui/palette.go`: `command`, `palette` (includes the session listing state), `staticCommands`, `launchCommands`, `rowCommands`, `paletteLabel`, `paletteItems`, `match`, `rankCommands`, `paletteKey`, `overlayPalette`, `paletteBox`.
- `internal/ui/resume.go`: the session probe (`sessionsListCmd`) and the session entries (`sessionCommands`).
- `internal/ui/model.go`: `pal` field; `handleKey` (palette first, ctrl-p); `prefixKey` (`:`); `rescan`.
- `internal/ui/view.go`: `renderView` (overlay), `statusText` (palette hint).
- `internal/ui/copy_chat_test.go`: copy payloads (base64 of the plain text, no escape sequences), the 64 KiB cap, the cut notice, code-block choice, disabled reasons, listing.
- `internal/ui/palette_test.go`: ranking order, case, empty filter, enabled rules (PTY vs chat), ctrl-p to the PTY child (checked by the `^P` echo), ctrl-p opens over picker and chat, command result equals the key's result, launch entries, keys do not reach panes, esc, exact frames at 80x24, 20x8 and 3x2, empty result.

Known gaps:
- No recent-command list yet. The auto-resume history is its own overlay (`auto-resume history`).
- The filter is a subsequence match only; there is no fuzzy scoring beyond the three ranks.
- No mouse in the palette: clicks and the wheel do nothing while it is open.
- Launch entries have no key hint.
- The session list is a snapshot taken when the entry runs; it does not refresh.
