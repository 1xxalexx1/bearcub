# Custom agents (`[[agent]]` in config.toml)
Status: working (unit tests with fake binaries for parsing, picker rows, exact argv, shell-literal args, preset launch, restore, doctor; checked in tmux with a fake script that prints its argv: picker row, launch, resume row, restore after the entry was removed, doctor). No real third-party agent was run.

What it does: lets the user add a CLI to the picker that bearcub does not know, such as aider. The binary is run directly as a PTY agent, like a built-in one: found or missing on PATH, split, tabbed, restarted, saved in layouts and autosaved, usable in presets and in `[[resume.pattern]]`, and shown by `bearcub doctor`. No ACP or stream-json mode: custom agents are PTY rows only.

Config (`~/.config/bearcub/config.toml`, or under `XDG_CONFIG_HOME`):
```toml
[[agent]]
name = "aider"                 # [a-z0-9][a-z0-9._-]{0,31}; must not clash with a built-in name
binary = "aider"               # a name looked up on PATH, or an absolute path; a leading ~/ is $HOME
args = ["--no-auto-commits"]   # optional: literal argv on every launch, up to 32 items of at most 1024 bytes, no NUL
resume_args = ["--restore-chat-history"]  # optional: adds the picker row "aider · resume last"
version_args = ["--version"]   # optional: run for the VERSION column; absent means no probe, the row shows "found"
family = "claude"              # optional: the built-in agent whose auto-resume limit rules this one is read by
```

Rules:
- Each binary runs directly (exec, the same way as a built-in). There is no shell: `$(...)`, `;`, backticks and globs in `args` reach the agent as plain text. `~` is expanded only as a leading `~/`; nothing else in the path is interpreted.
- No `env` field. Keys belong in presets (`presets.toml`, `docs/features/api-key-presets.md`). An `env`, `api_key` or `key` field is ignored with a notice and the entry still loads without it. Other unknown fields are ignored the same way.
- At most 16 `[[agent]]` tables are read; later ones are skipped with a notice.
- `family` names the built-in agent whose auto-resume limit rules this agent is read by (`docs/features/auto-resume.md`, guard 5). It must be one of the built-in names listed below; any other value skips the entry with a notice that lists them. Resolution, in order:
  - no `family`, and the binary's basename is a built-in name: that name (a custom `claude-work` with `binary = "claude"` gets claude's rules);
  - no `family`, otherwise: no family, so the generic rules only. This is the case for a wrapper script such as `binary = "/opt/x/claude-wrap.sh"`. Set `family = "claude"` on it to get claude's rules; without it, a wrapper gets the generic rules, not claude's.
  - `family` set: that family, whatever the binary is.
  `family` changes only which limit detectors read the pane. It does not change how the agent launches.
- An invalid entry is skipped: bad name, a name already used by another `[[agent]]` or by a built-in agent, missing or relative `binary` (a path with a `/` must be absolute), a `family` that is not a built-in name, an `args`, `resume_args` or `version_args` that is not an array of strings or is over the limits. The skipped entries and the reasons are shown as one combined notice in the status bar (`config: ...`) and in `bearcub doctor`. The valid entries still load.
- A `name`, `args`, `resume_args` or `version_args` entry that looks like a secret is refused, with the same rules as a preset (`presets.ArgLooksSecret`, `presets.NameLooksSecret`): a credential flag such as `--api-key=…` or `--token`, a bare token shape, or an unbroken run of 32 or more characters with lower case, upper case and digits. A run of 32 or more letters, digits, `_` or `-` with at least two of lower case, upper case and digit is a secret. The one exemption is a canonical UUID (8-4-4-4-12 hex) as an argument value, bare or after `--flag=` (for example `--session-id=`), and only in `args`, `resume_args` and `version_args`; a credential flag, an env value or a preset arg gets no exemption. A name is not exempt: names are 1 to 32 characters, so keep a name under 32 characters (a 32-character lower-case-and-digit name is refused). The entry is skipped and the notice says keys go in `presets.toml` (`key_env`). The value is never echoed.
- `config.toml` is read whole, up to 1 MiB; a larger file gives `config: config.toml is larger than 1 MiB` and no `[[agent]]` entries.
- Built-in names are `claude`, `codex`, `vibe`, `vibe-acp`, `opencode`, `hermes`, `agy` and `gemini`.

Launch argv: a PTY launch runs `binary args...`. A resume row runs `binary args... resume_args...`. A preset row runs the preset's own args first, then the agent's `args`. Auto-resume relaunches use the same rules, with the resume args. Restore and restart use the same launch as the picker row the pane came from.

Other places:
- Presets: `agent = "aider"` in `presets.toml` names the custom agent. Presets do not check that the agent exists; a preset whose agent is missing has no picker row, as for built-ins. `custom = true` on the preset means the custom entry only, even if a built-in has that name; without the flag the built-in wins, as above. A preset pane's identity comes from its preset, and a saved pane whose identity no longer matches its preset (the flag changed) is not relaunched.
- Auto-resume patterns: `[[resume.pattern]] agent = "aider"` adds a detector for that agent. It matches the agent's own name or its family (`family`, above), so a custom agent without a family is named by its own name. The built-in detectors still apply to it, as to every agent, read by its family.
- Layouts and workspace: a saved pane records the agent's name and whether it was a custom entry (`custom = true` in the saved node; written only when true). Identity rule:
  - A pane saved as custom matches only the custom entry of that name. The pane becomes a picker with a reason, and the built-in is never launched in its place:
    - a built-in of that name exists (the entry was skipped): `could not restart aider: the custom agent is gone (a built-in now uses that name?)`;
    - no built-in of that name, and no entry in config.toml: `could not restart aider: no custom agent with that name in config.toml`;
    - a saved chat pane (kind chat, `custom = true`; a hand-edited file, since custom agents have no chat row): `could not restart aider: custom agents run in PTY panes only`.
  - A pane saved without the flag matches the built-in of that name first, and falls back to a custom entry of that name. This is how files saved before the flag existed load.
  - Restart (`ctrl-a r`) and auto-resume relaunch use the identity recorded when the pane was launched, not a fresh name lookup, so a pane that runs a custom binary keeps it even if a built-in of the same name is detected later.
  - `bearcub layout show` marks such a pane `agent aider (custom)`.
  - A `[[agent]]` entry named like a built-in is skipped with a notice that says to rename it.
- Help overlay (`ctrl-a ?`): the config section lists `agent` when the file has `[[agent]]` tables.

How to use: add the tables above, then `bearcub doctor` to see found/not found, then `bearcub` and pick the row.

Key files:
- `internal/agents/custom.go`: `ParseCustom` (pure), `LoadCustom`, `LoadCustomDefault`, limits and the `~/` rule.
- `internal/agents/detect.go`: `NewDetector` appends the custom specs after `Registry`; `ConfigError` returns the combined notice.
- `internal/agents/registry.go`: `Spec.Args` and `Spec.Custom`; `Agent.Args`, `Agent.ResumeArgs` and `Agent.Custom` carry them to the UI.
- `internal/ui/model.go`: `pickerRowsWith` (resume row from `Agent.ResumeArgs`), `launchRow` (argv: args, then resume args for the resume row); `New` shows `ConfigError` as a notice.
- `internal/ui/autoresume.go`: `relaunchResume` uses the same argv rule.
- `internal/doctor/checks.go`: `(custom)` agent rows and the `[[agent]] entries` warning.
- Tests: `internal/agents/custom_test.go`, `internal/ui/custom_agents_test.go`, `internal/ui/custom_identity_test.go` (restore, restart and autosave by identity), `internal/doctor/custom_agents_test.go`, `internal/presets/custom_agent_test.go`, `internal/resume/custom_agent_test.go`.

Known gaps:
- Only PTY launches. No ACP, no stream-json, no session list.
- No config writer or importer writes `[[agent]]` tables (`internal/configwrite`, `internal/agentconfig`, `internal/canon` do not), so none of them carries `family`. The field is read only.
- `resume_args` are a flag list the user supplies. Bearcub does not know whether the agent resumes with them; auto-resume types the configured message as for any agent.
- Validation problems are listed in the notice and in `bearcub doctor` up to 20 of them; the rest are counted as `… and N more`.
- `internal/resume` (`[resume]` in config.toml) and `bearcub doctor` read `config.toml` through `internal/safefile`, the same 1 MiB cap and refusals as the other readers.
- Version output is the first line of what `version_args` prints, as for built-ins: read from the first 64 KiB only, cut to 120 runes and sanitized (no escape sequences or control characters reach the picker or doctor).
- An absolute `binary` that exists but cannot run is reported as such: `not executable` (no execute bit) or `is a directory`, in the picker (the VERSION column) and in `bearcub doctor` (`<path> is not executable`, with `chmod +x <path>` as the fix). A missing absolute path is `not found`. A name on PATH is always `not found`.
- A custom binary path is checked once at startup (and on `r` rescan), like the built-ins. The config file is read only at startup, so a new `[[agent]]` needs a restart of bearcub.
