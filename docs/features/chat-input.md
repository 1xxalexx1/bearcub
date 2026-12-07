# Chat input: slash commands and @file

Status: working with unit tests and the fake ACP agent. Not run against a real agent: vibe and hermes have not yet taken a prompt in bearcub, so the attachment blocks and the commands list are UNVERIFIED on the wire of a real agent (the shapes follow the ACP spec).

What it does, in an ACP chat pane (`features/acp-chat.md`):
- **Slash commands.** When the input starts with `/` and has no space yet, a popup above the input lists the commands the agent advertised in its latest `available_commands_update`. Rows show `/name`, the description and the input hint. Matches starting with the typed text come first, then matches where the letters appear in order.
- **A lone `/` with no commands.** When the agent advertised no slash commands, a `/` typed alone (the input is exactly `/`) shows the one-line note `this agent advertised no / commands` above the input. The `/` stays in the input as text: typing on (for example `/tmp`) removes the note and sends the path as typed.
- **@file.** An `@` starts a path. The popup lists project files under the working directory (prefix matches first, then in-order letters). On send, each `@path` becomes an attachment (below) and the file shows as a chip (`@path`) under the user's message.

Keys (chat pane, while a popup is open):
- `up` / `down`: move the highlight (the popup scrolls to keep it in view, at most 8 rows).
- `tab`: replace the token with `/name ` or `@path `.
- `esc`: close the popup. It does not cancel a running turn. Typing again brings the popup back.
- `enter`: sends the input as normal text, popup or not. ACP agents read `/name args` from the prompt text themselves.

Without a popup, the keys are as before (`features/acp-chat.md`).

Input size: the input is one row while it is empty, grows by one row per line of text (wrapped at the input width) and stops at 3 rows. Its empty-state placeholder is `enter sends · alt+enter newline`, shortened to `enter send · alt+enter nl` on a pane too narrow for the long form (and to `enter send` below that).

## Slash commands: how they reach the agent

The ACP spec has no method for running a command. The client sends the command as ordinary text in `session/prompt` (for example `/help args`) and the agent recognises the prefix. bearcub does exactly that. The spec's `available_commands_update` (`sessionUpdate`, `availableCommands[]` with `name`, `description`, optional `input.hint`) is parsed in `internal/acp/events.go` and sanitized at ingestion (`sanitize.Chrome`).

Claude panes (stream-json) get no slash popup: the `system/init` event decoded by `internal/claudejson` has no slash-command list, so there is nothing to show. The text is sent as typed.

## @file attachments

Built in `internal/ui/attach.go` when the message is sent (ACP panes only):

- Each distinct `@token` (whitespace-separated, `@` plus a non-empty path) is resolved against the working directory. The message text is sent unchanged as the first block.
- Refused with a notice, the token is sent as text only: absolute paths, any `..` element, any hidden element (a name starting with `.`) except the top-level `.github`, `.gitignore`, `.editorconfig` and `.golangci.yml`, names the credential denylist refuses (`internal/agentconfig`: `Denied` on each element and on the base name, `DeniedPath` for `.aws`, `.ssh`, `.gnupg`, `.docker`, `.kube`, `.git` and `.config/gh`), paths that do not exist, anything that is not a regular file, and **symlinks**: any element of the path that is a symlink is refused with `symlinks are not attached`, whether it is the file itself or a directory on the way. A link inside the project is not attachable at all.
- `resolveAttach` checks every element with `Lstat` (names first, then the links). It returns the path, but the read does not trust that check: `readAttached(cwd, rel, cap)` opens the file again from the working directory.
- On Linux the open is `openat2` on a directory fd for the working directory, with `RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS|RESOLVE_NO_MAGICLINKS` and `O_RDONLY|O_NONBLOCK|O_CLOEXEC|O_NOFOLLOW`. A directory swapped for a symlink after `resolveAttach` is refused by the kernel at read time. If `openat2` returns `ENOSYS` (old kernel) or `EPERM` (seccomp), each element is opened in turn with `Openat(..., O_NOFOLLOW)` (directories with `O_DIRECTORY`), so a symlink at any element still fails. The fd is then checked with `fstat` to be a regular file, and the read goes through that fd, so a FIFO never blocks.
- Off Linux (`attach_other.go`) the open is `O_NOFOLLOW|O_NONBLOCK` on the final element only. An intermediate directory swapped for a link between the check and the open is not caught there; the Lstat walk is the only guard on the directories. This is a known gap on macOS and other systems.
- If the agent's `promptCapabilities.embeddedContext` is true, each attached file is an embedded resource: `{"type":"resource","resource":{"uri":"file:///abs/path","mimeType":"...","text":"..."}}`. Limits: 256 KB per file (larger: notice, not attached), 1 MB of file text per prompt (the file that would exceed it: notice), and the file must be UTF-8 text with no NUL byte.
- If `embeddedContext` is false, each file is a `resource_link`: `{"type":"resource_link","uri":"file:///abs/path","name":"file.go","mimeType":"..."}`. No content is sent.
- Notices appear in the transcript as info lines after the user's message.

- Reading and resolving run in a `tea.Cmd` (`attachCmd`); the result comes back as `attachReadyMsg`, and the turn starts then. While the files are read the pane shows `still reading attachments` on a second Enter. A pane closed meanwhile sends nothing. An agent that exited meanwhile is the same: `turnBlocked` leaves the notice `not sent: the agent has exited` and the pane is not left busy (`startTurnBlocks` checks it too).
- If the agent's `promptCapabilities.embeddedContext` is true, each attached file is an embedded resource: `{"type":"resource","resource":{"uri":"file:///abs/path","mimeType":"...","text":"..."}}`. Limits: 256 KB per file (larger: notice, not attached), 1 MB of file text per prompt (the file that would exceed it: notice), and the file must be UTF-8 text with no NUL byte.
- If `embeddedContext` is false, each file is a `resource_link`: `{"type":"resource_link","uri":"file:///abs/path","name":"file.go","mimeType":"..."}`. No content is sent.
- Notices appear in the transcript as info lines after the user's message.

Claude panes do not attach anything: the text goes as typed and Claude Code resolves `@` mentions itself.

## File list

The walk runs in a `tea.Cmd` (`fileListCmd`), never in View. Every file and directory it lists or enters must pass `attachAllowed`, the same name predicate `resolveAttach` uses, so a listed file is never refused at attach time. That rules out hidden names other than the top-level `.github/`, `.gitignore`, `.editorconfig` and `.golangci.yml`, credential-denylisted names and directories (`.aws`, `.ssh`, `.config/gh`, and so on). It also skips `node_modules`, symlinks, and paths with spaces or control characters. It stops after 5000 files (the popup then says so in the status line). The list is kept per pane and rescanned on the next `@` once it is older than 30 seconds. Scanning happens only while a path is being typed.

## Key files

- `internal/ui/complete.go`: `activeToken`, `rankMatches` (prefix then subsequence), `slashItems`, `popupFor` (what the popup shows), `completeToken` (Tab), `walkFiles`, `fileListCmd`.
- `internal/ui/attach.go`: `attachAllowed` (the shared name predicate, over `checkNames`), `resolveAttach`, `buildPromptBlocks`.
- `internal/ui/attach.go`: `buildPromptBlocks`, `attachCmd` and `handleAttachReady`, `resolveAttach` (Lstat walk, symlink refusal) and `checkNames` (name refusals), `readAttached` (reads through `openProjectFile`), `mimeFor`.
- `internal/ui/attach_linux.go`: `openProjectFile` (openat2 with the no-symlink resolve flags), `walkOpen` (per-element fallback on ENOSYS or EPERM), `openError`. `openat2` is a package variable so tests can force the fallback.
- `internal/ui/attach_other.go`: `openProjectFile` off Linux (final-element O_NOFOLLOW only).
- `internal/ui/attach_linux_test.go`: every test in it runs on the openat2 path and on both fallback triggers (ENOSYS, EPERM): nested reads, a directory swapped for a symlink after resolve (refused at read time, also through `buildPromptBlocks`), a symlinked intermediate at open, and the flags passed to openat2.
- `internal/ui/attach_test.go`: hidden and credential probes (`.config/gh`, `.docker`, `.git`, `.aws`, symlinks into them), allowed hidden files, symlink refusal (final element, intermediate directory, every element), FIFO does not hang, the async result message.
- `internal/ui/chat.go`: popup keys in `chatKey`, `sendPrompt` (builds blocks for ACP only), `scanFiles`, `handleFileList`, `chatPromptBlocksCmd`, the `commands` and `caps` capture in `handleChatEvent` and `handleChatStarted`.
- `internal/ui/chatview.go`: `popupLines` (the popup above the input), the file chips in `itemLines`.
- `internal/ui/backend.go`: `blockPrompter` and `acpBackend.PromptBlocks`.
- `internal/ui/autoresume.go`: `startTurnBlocks` (chips and block prompt; `startTurn` is the text-only case).
- `internal/acp/content.go`: `ContentBlock` (text, resource_link, resource) and its wire shapes. `internal/acp/client.go`: `Client.PromptBlocks`; `Prompt` sends one text block.
- `internal/chat/transcript.go`: `UserMessage.Files`, `AddUserFiles`.

## Tests

- `internal/ui/complete_test.go`: token parsing, ranking, popup states (slash on/off, claude, esc, no match), Tab completion, the file scan rate limit, the walk (junk, denylist, symlinks, spaces, cap), refusals (`..`, absolute, denylisted, symlink out, symlink in (now refused too), missing), block shapes with and without `embeddedContext`, size caps (256 KB per file, 1 MB total), binary files, dedupe, the popup's rows and window, the frame size with the popup open at heights 4 to 20, claude text left alone, chips. Integration through the fake ACP agent (`chat_test.go`): slash popup from agent commands, up/down/tab, esc closes the popup but not the turn, file popup and tab, embedded and resource_link prompt blocks on the wire, a refused credential file.
- `internal/acp/prompt_test.go`: wire shapes of each block type on `session/prompt`, the text convenience, unknown block type.

## Known gaps

- Nothing verified against a real agent's handling of embedded resources or resource links, nor of slash commands.
- The popup completes a single token at the end of the input. Cursor position is not used: the token is the last whitespace-separated word.
- Paths with spaces cannot be attached or completed (the walk skips them).
- Symlinks inside the project cannot be attached any more (by design: the no-symlink open is simpler and safer than following them).
- Off Linux the directory elements are checked only by the Lstat walk, not at open time (see above).
- Files are read when the message is sent, not when the popup lists them. A file that changes between send and read is sent as read.
- Attachments are not shown in the exported transcript beyond the user message text (the chips are not written to the Markdown export).
