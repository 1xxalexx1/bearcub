# Limit check (`bearcub limit-check`)

Status: working (unit and CLI table tests, a built-binary run on a sample screen). It reads text only. Nothing is launched and nothing is typed, so it is safe to run on a real agent's captured output. The limit wording it checks is the wording auto-resume checks, with the same UNVERIFIED status (see `auto-resume.md`).

What it does: it runs bearcub's limit detection on text you give it and says what auto-resume would do with it. Use it to test a real limit screen, or the text of a message or error, before trusting a resume.

## Usage

```
bearcub limit-check --agent NAME [--mode pty|message|error] [--width N] [--now RFC3339] [--tz NAME] [--turn FILE] [--verbose] [--exit-code] [FILE]
```

- `--agent NAME`: a built-in agent (`claude`, `codex`, `vibe`, `hermes`, ...) or a custom `[[agent]]` name from `config.toml`. A custom agent is read by its family, as the UI reads it (`family = "..."`, or the built-in name its binary is called). Required. An unknown name is a usage error (exit 2).
- `--mode`: `pty` (default), `message` or `error` (see below).
- `--now`: the reference time in RFC3339, such as `2026-11-30T14:00:00Z`. Default: the current time. Relative resets ("in 1h 30m", "resets 3pm") are read against it. The time is converted to local time first, so a clock-only reset ("resets 3pm") is read in the local zone, as the UI reads it.
- `--tz NAME`: the zone a clock-only reset is read in, as an IANA name (`Europe/Bratislava`). Default: the local zone. An unknown name is a usage error (exit 2). The verdict time is printed in that zone with its offset (`2026-12-01T15:01:00+01:00`).
- `--turn FILE`: message and error modes only. The rest of the chat turn's agent text, as the UI joins it (`turnText`). A spend line in it makes a usage limit a spend cap, as in the UI. `-` (stdin) is not allowed here, because stdin is the input. Without `--turn`, the output carries the note `spend earlier in the turn is not checked (use --turn)`.
- `--width N`: pty mode only. The pane width the capture was drawn at, in cells. A row exactly N cells wide is read as wrapped into the next row, so a limit phrase that the pane cut in two keeps its reset time (`limitscreen.Scan`, the same join the pane makes from its emulator's wrap flag). Without it no row is joined. A row is joined only when it is full width, the next row has text, and the row does not begin or end with a box character (as the pane, `limitscreen.Join`/`Scan`). Trailing spaces do not count toward N, because `capture-pane` trims them: a row cut at a space is not seen as full. `tmux capture-pane -p -J` joins wrapped rows itself and needs no `--width`. A width is not inferred from the capture (the longest line of a capture is not the pane width). Negative values, and `--width` with another mode, are usage errors (exit 2).
- `--exit-code`: exit 3 when a resumable limit is found (including one held by a choice prompt), 4 for a spend cap, 0 when none is found. Without it the exit code is 0 on any successful analysis.
- `FILE`: the text to read. Omitted or `-`: stdin. Flags may come before or after `FILE`.

A bare carriage return in the input returns to the start of its line, and the text after it overwrites the characters already there, as a terminal shows it (`Loooong\rshort` reads as `shortng`; a spinner that redraws its frame is one line). A CR before a line feed (`\r\n`, or the `\r\r\n` of a Codex cell) is only the line end and erases nothing.

Typical use with a live claude pane:

```
tmux capture-pane -p -t <pane> | bearcub limit-check --agent claude
```

A clock-only reset is read in the local zone, or in `--tz`. Here the screen says "resets 3pm" and `--now` is 13:00 UTC, which is 14:00 in Bratislava, so the reset is 15:00 there and the resume is a minute later:

```
bearcub limit-check --agent claude --now 2026-11-30T13:00:00Z --tz Europe/Bratislava screen.txt
limit: would resume at 2026-11-30T15:01:00+01:00 (reset time from the text, plus 1m jitter)
```

A chat message is checked against the rest of its turn with `--turn`:

```
bearcub limit-check --agent hermes --mode message --turn turn.txt message.txt
```

Config: the `[resume]` section and the `[[resume.pattern]]` entries of `$XDG_CONFIG_HOME/bearcub/config.toml` (or `~/.config/bearcub/config.toml`) apply, as they do in the UI. A config that does not parse is warned on stderr and the built-in rules are used, as the UI does. `enabled` is not needed: detection runs either way.

## Modes

- **pty**: the input is a screen capture. Escape sequences are removed (`internal/sanitize`). The scan window is the last 15 non-empty lines. The status area is the last 8 counted lines of that window (border-only lines are not counted). A limit only counts in the status area, as in the UI. A spend line anywhere on the screen makes a limit a spend cap, read over the joined lines: with `--width` a spend line that the width cut in two is seen whole (the same rule as the pane), and a spend hit in the status area does too. A choice prompt (y/n, a numbered list with a cursor, or a plain numbered question) at the bottom of the screen blocks the resume.
- **message**: the final chat message of a turn, read with `DetectMessage`. Only hermes carries a limit in its final message, so for other agents the verdict is `no limit detected` with a note. Only the last 12 lines are read, and fenced code blocks are skipped.
- **error**: a chat or ACP error text, read with `Detect` on the whole text, as the chat error path does.

## Verdicts

The first output line is one of these, and it is stable:

```
limit: would resume at <RFC3339 time> (reset time from the text, plus <jitter> jitter)
limit: would resume after fallback wait <duration>
spend cap: would not resume
limit, but a choice prompt is showing: would not resume yet
no limit detected
```

For a limit, these lines follow it:

```
rule: <pattern> (builtin|config)
matched: "<phrase>"
line: <n>                      (1-based input line the limit was read on)
status area: lines <a>-<b>     (pty only: the status area, 1-based)
```

A note line (`note: ...`) can follow. A `note` never changes the verdict.

`--verbose` adds a `considered:` block, one line per line of the scan window (pty) or of the message window (message), or per line of the text (error). Each entry is `accepted`, `no limit text`, or `rejected:` with the reasons:

- `prefix rule`: the phrase does not start its line after the status glyph and label (indented, quoted, mid-sentence or in a list).
- `outside status area`: a limit line above the status area. It is printed output and does not arm.
- `no limit text (outside status area)`: a line above the status area with no limit text at all. It is output, not a rejected limit.
- `table`: the line is a table row (it has a pipe).
- `retry`: a retry line (`retry`, `retrying`), which the agent handles by itself.
- `fast`: a fast-mode limit, which is not a trigger.
- `informational`: a percentage or alert readout follows the phrase.
- `clock line`: a `Limit resets at` line not on its own line.
- `code fence` and `outside the message window` (message mode).

Each rejection names its built-in pattern. Lines are echoed one line each, cut, control characters removed, and token-shaped strings redacted (`sanitize.Redact`). The secret rule applies to every echoed value.

## Exit codes

- `0`: the analysis ran. Without `--exit-code` this is the code for every verdict.
- `1`: the input could not be read, or is larger than 1 MiB (the cap is an error, not a truncated read).
- `2`: usage error (missing or unknown `--agent`, a bad `--mode`, `--now`, `--tz` or `--width`, `--turn` with pty mode or `-`, two files, an unknown flag).
- With `--exit-code`: `3` resumable limit (a resume time, a fallback wait, or a choice prompt), `4` spend cap.

## Shared rules

The status area, the scan window, the choice-prompt check and the per-line limit reads are in `internal/limitscreen`. The PTY pane (`internal/ui/autoresume.go`) and this command call the same functions, so a screen this command reports as a limit is the screen the pane acts on. `internal/ui/limitscreen_share_test.go` checks the pane's read against the shared read on the same screen, and checks that both call sites go through `limitscreen`. The line rules (gates and built-in patterns) are in `internal/resume/detect.go`, which `Rejections` and `FenceMask` also expose for `--verbose`.

The verdict order follows `resumePTY`: the spend wall first, then the choice prompt, then the resume. The limit read is the first in screen order (the copy that arms the pane). The choice check uses the last limit line of the window, as the fire path does.

## Key files

- `cmd/bearcub/main.go`: dispatch (`limit-check`), the real config and `[[agent]]` entries; `cmd/bearcub/limitcheck_test.go`.
- `internal/limitcli/limitcli.go`: arguments, family resolution, input cap, output writer. `analyze.go`: the three modes, verdicts and `--verbose`. Table tests in `limitcli_test.go`, fixtures in `testdata/`.
- `internal/limitscreen/limitscreen.go`: scan window (`Scan`, which joins soft-wrapped rows), status area, `ChoiceShown`, `Hits`, `TailFrom`, `ResumeFamily`. Tests in `limitscreen_test.go`.
- `internal/resume/detect.go`: `Hit.FromConfig`, `Rejections`, `FenceMask`, `MessageWindow`.

## Known gaps

- It reads one capture. It does not know the pane's history: the attempt count, the cooldown after a resume, a pending pause, or a limit already typed past. The verdict is what a fresh arm would do.
- `tmux capture-pane -p` gives the visible screen. Text in scrollback is read only if you capture it (`-S`), and then it may be above the status area.
- In pty mode without `--width` (or `-J`), a limit phrase that a narrow pane wrapped is read as two lines: the reset time may be lost, and the verdict is the fallback wait. A spend line that it wrapped is not seen as a spend line either, so the verdict can read as a resumable limit. A row that is full width but really ends at a line break is joined when `--width` matches it.
- In error mode, `--verbose` checks each line alone. A phrase that wraps can read differently from the whole-text check the verdict uses. The note says so.
- For a spend cap, `matched` and `line` still name the limit line (the copy that armed), not the spend line. The spend line is found with `resume.HasSpend` and is not printed.
- Without `--turn`, a spend line earlier in the chat turn is not checked. The UI reads the whole turn (`chatLimit`), so a message or error that gets `spend cap` from the UI can read as a resumable limit here. The note says so.
- Claude's limit wording is not yet seen in a live limit (see `auto-resume.md`). A `no limit detected` on a real claude screen may mean the wording has changed, not that there was no limit.
