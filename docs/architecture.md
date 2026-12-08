# Architecture (current state)

What exists today (M0, M1, M2 split panes, tabs, status badges and saved layout, the M3 chat pane over ACP, the M7 stream-json chat pane for claude, built but not run against the real CLI, the M8 command palette, and the config manager pane for M5/M6). The target design is in `SPEC.md` §4.

Platforms: the packages that start child processes in their own process group or use a PTY (`internal/pty`, `internal/acp`, `internal/claudejson`, `internal/chat`, `internal/ui`, `internal/doctor`, and the `cmd/bearcub` entrypoint) carry `//go:build unix`. `internal/ui/attach_other.go` is `unix && !linux`. On Windows those packages are excluded and `cmd/bearcub/main_windows.go` only prints that Windows is unsupported and exits 1. The remaining packages (config, keyring, presets, notify, layout, and so on) still compile for Windows, so `GOOS=windows go build ./...` and `go vet ./...` pass.

## Layout

```
cmd/bearcub/main.go        entrypoint: --fresh, --layout, buildModel (picks and loads the workspace file), Bubble Tea program (alt screen, own signal handler off), dispatch for config, key, doctor, layout and limit-check
cmd/bearcub/layout.go      `bearcub layout list|show|delete` (layoutMain), startLayout and buildLayoutModel for --layout, usageError (exit 2)
cmd/bearcub/signals.go     forwardSignals: SIGINT as tea.InterruptMsg (as before); SIGTERM and SIGHUP as ui.TermMsg
cmd/bearcub/version.go    version string for `bearcub --version` and `bearcub version` (release version set at link time, else the module build info)
internal/agents/         agent registry, detection, and user-defined `[[agent]]` entries from config.toml (custom.go: pure parse, limits, ~/ rule; no UI imports; reads the resume config path)
  registry.go            Spec (name, binary, version args, ACP binary), Agent result, Registry
  detect.go              Detector: LookPath + runner injected, concurrent Detect; fills ACPPath
internal/pty/            one child process on a PTY, plus its terminal emulator (no UI imports)
  session.go             Start/StartCmd (creack/pty), reader + writer goroutines, Next (joins queued output up to 256 KiB, exit never joined), Stop, exit codes
  emulator.go            Emulator interface (the swap point; Text gives plain screen text; MouseMode and EncodeMouse report mouse to the child in the mode it set; ScrollbackLen, ScrollbackPushed, ScrollbackRow, SetScrollbackLimit and OnAltScreen expose the main screen's history) and the tuios.dev/vt implementation (its ring keeps the history; the alternate screen keeps none)
internal/copymode/       copy mode state for a PTY pane (no UI or I/O): cursor, view, selection, search, yank text; reads the pane through a Source (copymode.go)
internal/layout/         pane tree and geometry, pure functions (no UI or PTY imports)
  layout.go              Node tree, Split, Remove, Leaves, Rects (shared borders), Zoomed, Fits, Neighbor, Resize (moves one divider by 5%, MinSize respected), Equalize (ratios from leaf counts)
internal/agentconfig/    read-only import of instructions, skills, MCP per agent (used by canon.Import; the config manager pane and the CLI call it)
  importer.go            Snapshot types, Importer (injectable FS), ImportAll, 1 MiB caps
  skills.go, mcp.go      SKILL.md frontmatter; .mcp.json / TOML MCP tables (env names only, no values)
  denylist.go            refuses .env*, *auth*, *token*, *secret*, *session*, .claude.json, keys
internal/canon/          canonical store under $XDG_CONFIG_HOME/bearcub: Load, Save, DefaultRoot, profile resolution, FromSnapshots and Import (import), SetInProfile (profile toggles)
internal/configwrite/    writers: Plan → []Change, Diff, Apply (backup + atomic write + manifest), Restore, Drift; vibe_mcp.go writes Vibe MCP into a bearcub text region (toml-edit cannot edit arrays of tables); shared.go holds the helpers the CLI and the pane both use; diff.go builds Diff text on internal/textdiff
internal/textdiff/       pure line diff: Split, Hunks (LCS, context), Render (unified text), Redact (masks env and secret-looking lines; redact.go)
internal/mdlite/         pure Markdown-lite renderer: Render(text, width, Styles) → wrapped styled lines; inline.go holds the inline parser and word wrap; stream.go is Stream, the incremental renderer for growing agent text (Lines equals Render of the text so far)
                         owns only the bearcub:begin/end block, .bearcub-managed skill dirs, and owned codex MCP tables
internal/doctor/         `bearcub doctor`: read-only checks behind Env (PATH, runner, keyring, fs, terminal injected); Run, Report, Render, WriteJSON, DefaultEnv (imports agents, canon, conductor, presets, resume, workspace and the ui config readers); conductor.go holds the conductor group (config parse, unknown harness, missing binary, adapter caveats)
internal/notify/         attention notification config and rules (pure; reads [notify] from config.toml via toml-edit): Config, Parse, Limiter (per-pane quiet period), Message, desktop Select (osascript on macOS, else notify-send) and Args
internal/resume/         usage-limit detection and resume timing (pure; reads [resume] from config.toml via toml-edit)
  config.go              Config, Defaults, Load, Parse (missing file = defaults; unknown keys are errors)
  detect.go              built-in detectors, Detect, ParseReset (relative, clock, ISO, epoch), Schedule with backoff
  version.go             CheckedAgainst: the agent version each built-in detector's wording was checked against (doctor compares it)
internal/conductor/    `bearcub conductor`: role-based agent orchestration (config + adapters + planner + wizard pure; git.go and runner.go + cli.go unix-only)
  config.go            conductor.toml types, parse (strict, secret-shape refusal), per-key merge, paths (user under XDG, project under .bearcub), validation against known harnesses
  adapters.go          per-harness adapter templates ({model}, {thinking}, {prompt} as args or env), shipped defaults (claude/vibe/hermes verified via --help; codex/opencode unverified), Build/Caveats
  planner.go           spec resolution, prompts (primary/review/panel), Plan with exact argv per step, golden-rendered dry run
  toml.go              Config.TOML() serialization (show output, wizard write)
  wizard.go            the setup wizard over injected IO: roles, fallbacks, panel, max_parallel, specs_dir, diff + y/N
  git.go (unix)        the git subset: Root, Clean (untracked ignored), HeadSHA, BranchExists, worktree add/detach/remove
  runner.go (unix)    the run: dirty/binary/branch/max_parallel refusals, worktree, fallback chains (exit, start failure, resume limit detection), panel in throwaway worktrees, summary.md, state.json, ListRuns
  cli.go (unix)        the `bearcub conductor` command line (setup, show, plan, run, status), DetectHarnesses, resume wiring for limit detection, atomic config write
internal/limitscreen/   pure rules that read a limit from a screen: scan window, status area, ChoiceShown, Hits, Tail, ResumeFamily; the PTY pane (internal/ui/autoresume.go) and internal/limitcli call these, so they share one implementation
internal/limitcli/      `bearcub limit-check`: arguments, pty/message/error analysis, verdicts and --verbose output (Run; reads only the Env reader and writers)
internal/acp/            Agent Client Protocol client (stdlib only, used by the chat pane)
  conn.go                JSON-RPC 2.0 over newline-delimited stdio: Call, Start (response queued as an event), Notify, event queue
  events.go              session/update parsing, permission requests with Respond/Cancel
  client.go              Start (piped stdio, own process group), Close, typed helpers, Prompt and PromptBlocks
  content.go             ContentBlock: text, resource_link and resource blocks for session/prompt
  protocol.go            result types
internal/claudejson/     claude -p stream-json adapter: argv, child process on stdio, NDJSON decoder into events (not verified against the real CLI)
  process.go             Options, Start, SendUser, Events, Interrupt, Close, ExitErr, stderr tail
  decode.go              line decoder and text dedup; events.go holds the event types
internal/chat/           chat transcript state (pure: no Bubble Tea, no I/O)
  transcript.go          Transcript and items; Apply(acp.Event) merges session/update events; AppendText, StartTool, FinishTool helpers; AddStderr (stderr notices, kept out of exports)
  claude.go              ApplyClaude(claudejson.Event) maps stream-json events to items; ToolTitle summarises tool input
internal/presets/        API-key presets from presets.toml via toml-edit (the UI launches them: ui/presetlaunch.go)
internal/safefile/        ReadFile: the one read for bearcub's config-ish files (config.toml, presets.toml, workspace and layout files, the canonical store, doctor's reads). Follows a symlink (the user's configs are often links into dotfiles repos). Opens O_NONBLOCK and checks the descriptor with fstat: a FIFO, device, socket or directory, and a file over 1 MiB, are refused, with the file and the reason named; a refused file is never read
  presets.go, parse.go   Preset (no secret field), defaults, Load, Validate, inline-secret rejection
  resolve.go             Resolve (child env with the key, typed ErrKeyNotSet / ErrKeyStore), CheckKey (existence only), KeyLength (length of the key a launch would set), KeySource, LaunchArgs, Mask
internal/configcli/      `bearcub config` command line (Run; drives agentconfig, canon and configwrite, prints results, never denylisted contents or env values)
internal/keycli/         `bearcub key` command line (Run; list, set, delete, test for presets via presets and secrets; never prints a full key or echoes arguments; StoreKey and DeleteKey are shared with the presets pane)
internal/secrets/        Store interface, OS keyring impl (go-keyring, service "bearcub"), in-memory impl
internal/workspace/      saved layout per working directory under $XDG_CONFIG_HOME/bearcub/workspaces (toml-edit, atomic write; no output, prompts or secrets); EncodeLayout/DecodeLayout for named layouts (relative tab dirs, no path)
internal/layouts/        named layouts under $XDG_CONFIG_HOME/bearcub/layouts: name rules, Save/Load/List/Delete (atomic, 0600), FromTabs (relative or dropped dirs on save), Resolve (on open), Describe (the `layout show` tree); no UI
  workspace.go           Workspace/Tab/Node (Tab.Dir per tab), FileName (sha256 of the abs path, 16 hex), DefaultPath, Save, Load, Encode, Decode (limits)
internal/sanitize/       Short/Chrome: remove whole escape sequences (CSI, OSC, DCS/SOS/PM/APC, two-byte), then strip control, bidi and zero-width chars from agent-supplied strings shown in chrome; Text: clipboard text (keeps LF and tab, drops other control and format chars); Redact: mask key-shaped tokens (sk-, ghp_, xox-, AKIA, Bearer), values after secret-ish names and in URL keys, and bare 32-hex runs (assign.go); ShortPath: a file path for notices and help rows, $HOME as ~, middle cut that keeps the leaf
internal/ui/             Bubble Tea model and view (imports agents, layout, pty, workspace, resume, claudejson, chat); sidebar.go: the session sidebar column (rows from state, cached content, its keys and mouse)
  model.go               Model (tabs, active tab, prefix, quit state, presets and key store, mouse flag), pane/tab types, update (Update wrapper: attention.go), key handling, launch, routing across tabs, resize sync, picker rows (rowPTY with preset or resume, rowACP with optional session, rowStream with optional --continue)
  presetlaunch.go        presets.toml load command (readPresets), presetEnv (key resolved inside the start command), presetKeyErr, presetStartCmd, relaunchPreset on restore
  presetspane.go         API-key presets pane (kindPresets): cached key status, masked key entry (wiped on store or cancel), set, delete, test and reload as Cmds, launch through launchInSplit and presetStartCmd; its messages never carry a key
  resume.go              ACP session probe (session/list via a short-lived agent), chatResumeCmd (session/load), palette session entries
  backend.go             chatBackend interface; acpBackend and claudeBackend adapters (acpBackend.Next batches the events queued together, acpBatch; a turn's end is a TurnEnd on the same queue); claude start options and permission-mode cycle
  workdir.go             tab and pane working directories (tabDir, startDir), the directory prompt, resolveDir and Tab completion (completeDir), homeShort for the sidebar
  tabs.go                tab helpers: new/close tab, rename prompt, tab bar (scrolls to keep the active tab; tabWindow, tabAt for clicks, flag-coloured ‹ › markers), tab aggregate badge
  mouse.go               mouse: handleMouse (tab bar clicks, pane focus, wheel in chat and picker, wheel over a PTY pane enters copy mode, forwarding to a focused PTY child in mouse mode), toggleMouse, pane resize and equalise commands
  copy.go                copy mode for a PTY pane: paneSource (history and live rows as copymode reads them), enterCopy, copyKey, copyYank (OSC 52 to stdout), copyBody (the view), copyStatusText
  scrollback.go          the top-level scrollback key (ScrollbackFromTOML, 0 keeps none, clamped to 100000)
  badge.go               badge type and priority, PTY badge tick, paneBadge, chatBadge
  persist.go             WithWorkspace (restore), snapshot (save), relaunch after detection, quit wait and final save
  layouts.go             named layouts: save-name prompt, y/n prompts, palette open/delete lists, appendLayout (new tabs), WithLayout (--layout start)
  signal.go              TermMsg from SIGTERM/SIGHUP: quit without prompt, second signal exits, hard cap (termCap)
  confirm.go             y/n prompts before {prefix} q, {prefix} x, {prefix} & and {prefix} r on running agents (confirm_quit, confirm_close); the status-line question and cancel notices
  restart.go             {prefix} r: restart the focused pane's agent in place (same launch line, pane keeps its ID and layout)
  move.go                tab moves (< >), pane swap ({ }) and break-out to a new tab (!)
  pane.go                tea.Cmds that start, read, resize and stop a session; stop-all in parallel
  chat.go                chat pane state, chatClient interface, chat tea.Cmds (start, event pump, prompt, cancel, mode, permission reply, close), chat keys; handleChatEvent applies a batch in order (applyChatEvent)
  claudechat.go          stream-json pane: start and restart with --resume, claude events, turn end, process end, mode cycle, title
  chatview.go            chat rendering: transcript window (transcriptWindow walks from the bottom), per-item line cache mdCache (agent text through mdlite.Stream), tool calls, hunk diffs (40-line cap), permission box, title, footer, completion popup, file chips (no I/O)
  complete.go            chat input completion: slash commands from the agent, @file paths (popupFor, rankMatches, walkFiles: only paths attachAllowed accepts, fileListCmd)
  attach_linux.go        openProjectFile with openat2 (RESOLVE_BENEATH, NO_SYMLINKS); attach_other.go is the fallback off Linux (unix && !linux)
  attach.go              @file attachments for ACP prompts: buildPromptBlocks, resolveAttach (refusals), attachAllowed (name rules shared with the popup walk), size caps
  autoresume.go          auto-resume: limit episodes, PTY screen and chat text scans, the fire, relaunch with resume flags
  resumelog.go           auto-resume history: in-memory ring of events (last 200, never saved), logResume (every decision point calls it), the read-only overlay
  autopause.go           session-wide auto-resume pause (palette pause all / resume all): held fires, re-check of held panes 2s apart on resume
  permbox.go             permission box for a chat pane: replaces the input, shows what is approved (edit diffs as hunks via textdiff)
  windowtitle.go         outer terminal title: windowTitleText (tab, focused agent, child OSC title, "● " attention marker), syncWindowTitle (Cmd only on change), readWindowTitleSetting (window_title)
  attention.go           attention kinds per pane, Update wrapper (runs the attention pass after each message), announce (BEL, desktop notifier, unseen flag), jumpAttention (ctrl-a a), readNotifyConfig
  keys.go                tea.KeyMsg to bytes (keyBytes)
  prefix.go              prefix key (config `prefix`, default ctrl-a): parsePrefix, PrefixFromTOML, prefixSpec (name, key string, control byte), expandPrefix (the {prefix} tag in UI text); the only ui file that names ctrl-a
  frame.go               composes pane boxes into the screen: borders, junctions, title dots, clipped bodies
  view.go                lipgloss rendering: tab bar, picker list, session screen, pane titles, status line (reads Model, does no I/O); bodyCache keeps each session pane's rendered body until its output, size, focus, running state or theme changes; frameCache keeps the composed frame until any of its inputs changes (frameLines)
  flood_test.go          flood harness: real PTY children through Update and a real tea.Program; BEARCUB_FLOOD_LINES sets the size
  palette.go             command palette (M8): command registry (static, per found agent line, theme switches), enabled rules, fuzzy ranking, key handling while open, box overlay (pure)
  theme.go               Theme (every style bearcub draws with), default/light/mono built-ins, NO_COLOR, the top-level theme and mouse keys (M8, polish); applyTheme is the only live switch
  config.go              config manager pane (kindConfig, ctrl-a C): state, tree rows, keys, the I/O tea.Cmds (import, plan, apply, backups, restore, toggle, drift)
  help.go                help overlay (prefix ?): prefixBindings table, content from staticCommands, config read in a Cmd (readHelpConfig), scrolling, full-screen overlay, relayoutOverlays on resize (also sets the broadcast prompt width)
  broadcast.go           broadcast box (ctrl-a b): checklist of the tab's chat panes and running PTY agent panes (paneIdle, agentReady, bcastRowsFor), prompt textarea, sendBroadcast through startTurn (chat) or pty Submit (PTY), y/n question, overlay
  export.go              transcript export (palette): Markdown built in Update (transcriptMarkdown, pure), atomic 0600 write in a Cmd (writeTranscriptFile), XDG_DATA_HOME paths
  configview.go          config pane rendering (pure): tree, details and checkboxes, plan/import text, backups, notice row
```

## Data flow

```
start
  └─ ui.New(agents.NewDetector())
       └─ one picker pane (id 1), root = layout.Leaf(1)
       └─ Init → tea.Cmd: Detector.Detect(ctx)          (I/O happens here)
            └─ for each Spec, in parallel:
                 exec.LookPath → if found, run `<binary> --version`
                 (3s timeout, first non-empty line)
            └─ returns []agents.Agent
       └─ detectedMsg{scan, agents} → Update stores it once, shared by all pickers (stale scans dropped)

chat (enter on a "· chat (acp)" or "· chat (stream-json)" picker row)
  └─ pane becomes kindChat, launch ID n → chatStartCmd: os.Getwd, acp.Start(vibe-acp), initialize, session/new
       └─ chatStartedMsg → handleChatStarted: stores client, session, modes; arms the event pump
       └─ pump: chatNextCmd reads client.Events() → chatEventMsg → Transcript.Apply (and permission queue), re-armed
          closed stream → chatEndedMsg: pane exited, error + stderr tail in the transcript
       └─ prompt / cancel / set_mode / permission reply: each a tea.Cmd; results come back as chat*Msg
       └─ render: chatLines/chatTitle read the chat state only (renderTranscript, textarea View)
       └─ release (enter on an ended pane, ctrl-a x, ctrl-a q): cancel a running turn, client.Close in a Cmd

keys
  palette open (ctrl-a : or ctrl-p over a picker/chat) → paletteKey takes every key; enter runs the command's run func (prefix commands call prefixKey with their key, chat commands call chatKey)
  prefix key (config `prefix`, default ctrl-a) → next key is a pane command: | - split, hjkl/arrows move (layout.Neighbor),
                    x close, z zoom, q quit, prefix pressed twice = literal byte
  r, j/k, enter in a picker → rescan / move that picker's cursor / launch
  every other key → the focused session (keyBytes → session.Input; writer goroutine writes the PTY)

launch (enter in a picker)
  └─ pane becomes a session, launch ID n → startCmd (pty.Start, I/O in a Cmd)
       └─ startedMsg{pane, sess} → Update stores the session if it is still that launch
            (otherwise its child is stopped) and arms the read Cmd
       └─ read Cmd: session.Next() → outputMsg{pane, sess} (Update writes it to that pane's
            emulator, bumps the pane's output generation, re-arms) or exitMsg{pane, sess}
            (pane is marked exited). Next joins output already queued, so one message can carry
            up to 256 KiB; order is kept.
       └─ on error: pane goes back to a picker with the error

resize (WindowSizeMsg, split, close, zoom, focus move)
  └─ syncSizes: for each pane whose inner area changed: emulator.Resize in Update,
       PTY ioctl in a Cmd. Zoom gives the focused pane the whole screen.

close (ctrl-a x)
  └─ removes the pane from the tree (sibling takes its place), stops its child in a Cmd
       (SIGTERM, SIGKILL after 2s). Closing the last pane turns it into a picker.

tab (ctrl-a c n p 1-9 , &)
  └─ each tab has its own tree, panes, focus, zoom; Model.active picks the drawn one
  └─ panes keep their IDs across tabs (Model.nextPane only grows), so messages route by ID (locate)
  └─ close tab: stops its children in a Cmd; the last tab is replaced by an empty picker tab

badges
  └─ PTY: outputMsg sets working and the time; exitMsg sets done (0) or error; a 500ms ptyTickMsg
       (armed only while a PTY pane is working, i.e. output came in the last 1.5s) sets idle
       after 1.5s without output. An idle child arms no timer.
  └─ chat: derived from chat state (failed, perms, busy, done), see badge.go

stream-json chat (enter on "claude · chat (stream-json)")
  └─ claudeStartCmd → defaultClaudeStart: claudejson.Start with PermissionPrompts "none" (no --permission-mode)
       └─ chatStartedMsg → same pump as ACP (Next → chatEventMsg{be, ev}); claudejson events → claudeEvent
       └─ prompt: SendUser (returns at once; the turn ends with a Result event → claudeTurnEnd)
       └─ process ended: claudeEnded (not an exit of the pane); next prompt or limit fire → claudeRestartCmd with --resume <session_id>
       └─ shift+tab: claudeRestartCmd with --resume and the next of acceptEdits / plan / manual
       └─ esc / ctrl-c during a turn: Interrupt (SIGINT to the group)

config manager (ctrl-a C, or palette "config manager")
  └─ openConfig: a picker becomes kindConfig; any other pane is split first → configLoadCmd (readConfigState: canon.Load, Drift per agent)
       └─ cfgStoreMsg → handleConfigStore: store, counts, drift badges (Update only)
       └─ keys in configKey / configTreeKey: x, i, p, a, u, r start one Cmd at a time (busy guard)
            p → cfgPlanMsg (purpose plan) → text view      a → cfgPlanMsg (purpose apply) → confirm "[y/N]"
            y → cfgApplyCmd: plan again, Fingerprint must match, configwrite.Apply → cfgApplyMsg → reload
            u → cfgBackupsMsg → enter → confirm → cfgRestoreCmd → cfgRestoreMsg → reload
            x → cfgToggleCmd: canon.SetInProfile, then readConfigState → cfgStoreMsg
       └─ results for a pane that is gone or not a config pane are dropped (cfgPane)

restore (startup, --fresh skips it)
  └─ main: workspace.Load(file for cwd) → ui.WithWorkspace: tabs and splits rebuilt, panes get a want (agent name)
  └─ detectedMsg (first accepted scan) → relaunchPending: launch each want, or a picker with "could not restart"

quit (ctrl-a q)
  └─ keys ignored; release() of every pane collected; pending launches (starting) counted
  └─ no pending → finish(); else a 3s quitCapMsg. Late startedMsg/chatStartedMsg join the stops (retire)
  └─ finishCmd: stops every child in parallel, workspace.Save (unless --fresh or no file), quitDoneMsg
  └─ quitDoneMsg → tea.Quit; main prints a save error after the program exits

View (renderView)
  └─ tab bar (row 0, when H ≥ 2) → layout rects of the active tab (zoom-aware) → box per pane (title with badge dot, footer, body clipped)
  └─ frameLines: returns the last frame when its inputs (screen, theme, tab bar, sidebar, status line, boxes) are unchanged; otherwise composeFrame: border cells from box-drawing arms, shared edges OR'd, bodies spliced in; overlays are applied to a copy after it
  └─ status line (rename prompt, prefix hints, or the focused pane's hints): H lines of exactly W cells in total
```

Rules that hold in the code:
- `View` never does I/O. Detection, spawning and PTY resizes run only in a `tea.Cmd`.
- A session pane's body is rendered only when its screen changed (output generation), or its size, focus, running state, theme or launch changed. Otherwise View reuses the cached lines. Bubble Tea calls View after every Update, so this matters under output floods.
- `Update` only changes state and returns commands. Emulator writes and resizes happen there (in memory only).
- Every message from a session carries its pane ID and launch ID. Messages for a pane that was closed, or for an older launch of the same pane, are dropped. Pane IDs are unique across tabs, so a background tab's messages find their pane.
- Layout functions never change their input tree; they return new nodes.
- The agents, pty and layout packages never read agent config or auth files.
- Chat panes hold a `chatBackend`: an ACP client, or a claude stream-json process. Both spawn the agent with the user's environment; bearcub never reads or writes its login state.
