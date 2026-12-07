# API-key provider presets
Status: working for PTY launches from the picker and palette, and the presets pane (palette `API-key presets`) works (M4). The pane lists each preset with its key status, and sets, deletes, tests, launches and reloads from there. `env` extras (non-secret child env vars) are implemented and unit-tested; no preset with extras has been run against a real provider, so provider compatibility is UNVERIFIED. Unit-tested with an in-memory store and a fake agent on PATH; checked in tmux with a hermes preset and the key unset (the missing-key error shows, nothing is spawned; the pane shows `env BEARCUB_FAKE_KEY unset`). Not run with a real key and a real agent: no quota was spent.
What it does: Loads named presets from `presets.toml`, stores each preset's API key in the OS keyring (or reads it from an env var the user already exports), and launches an agent on a PTY with that key in the child's environment only. bearcub never calls a model API.
How to use: The picker shows one row per preset whose agent binary was found: `<agent> · preset <name>`. The palette has `launch <agent> with preset <name>` (in a new split or in this pane). Set the key first with `bearcub key set <name>` (see `docs/features/key-cli.md`), or in the presets pane.

Presets pane (palette `API-key presets`, `kindPresets`): one block per preset with its name, agent (`found` or `not found`), key source (`keyring` or `env:VAR`), key status, model and env extra names (never values). Status words: `set`, `missing`, `keyring unavailable`, `env VAR unset`. Keys: `j`/`k` move; `s` sets the key of a keyring preset. If the status is `set`, it first asks `replace the stored key for <name>? y/n`; only `y` goes on, any other key cancels. The masked input shows a fixed `••••••••` and the words `typing hidden`, so the length is not visible; `enter` stores it, `esc` cancels, backspace edits; the typed text is wiped on store or cancel; `d` deletes the stored key after `y`; `t` reports `ok: KEY_ENV would be set (N chars)`, the length only, using the same resolve a launch uses; `l` launches the preset in a new pane (the same launch as the picker row, so the key is resolved inside the start command); `r` reloads presets.toml; `esc` returns to the picker. Status is an existence check: it reads the key and drops it, and the view never reads the store. Env presets refuse `s` and `d` with a note to export or unset the variable in the shell. A paste is taken only while a key is being typed. Ctrl-p does not open the palette while a key is being typed. Presets file: `$XDG_CONFIG_HOME/bearcub/presets.toml` (default `~/.config/bearcub/presets.toml`), read when bearcub starts. If the file does not exist, three built-in presets are used (`opencode-zen`, `opencode-go`, `openrouter`, all with `key = "keyring"` and no model). Their agent is opencode, which is not installed on the dev machine, so they have no picker rows there.
```toml
[[preset]]
name = "openrouter"
agent = "opencode"
model = "openrouter/anthropic/claude-sonnet-5.5"   # optional
key_env = "OPENROUTER_API_KEY"
key = "keyring"            # or "env:OPENROUTER_API_KEY"
custom = false             # optional; true: agent names a custom [[agent]] only
args = []                  # optional, extra agent CLI args
env = { NAME = "value" }   # optional, non-secret extra env vars for the child
```

Example: Claude Code with an API key and a base URL (UNVERIFIED: which endpoints work with Claude Code):
```toml
[[preset]]
name = "claude-openrouter"
agent = "claude"
model = "anthropic/claude-sonnet-5.5"       # becomes claude --model
key_env = "ANTHROPIC_AUTH_TOKEN"
key = "keyring"
env = { ANTHROPIC_BASE_URL = "https://openrouter.ai/api" }
```

Example: Vibe with an env extra (UNVERIFIED: vibe may not read it, see `docs/agents/vibe.md`):
```toml
[[preset]]
name = "vibe-env"
agent = "vibe"
key_env = "VIBE_PROVIDER_KEY"
key = "env:VIBE_PROVIDER_KEY"
env = { VIBE_PROVIDER_BASE_URL = "https://example.invalid/v1" }
```
Rules enforced at load time:
- `name` is required, unique, and uses letters, digits, `.`, `_`, `-`. A name that is all digits (16 or more), holds a run of 32 hex digits, or is a run of 32 or more letters, digits, `_` or `-` with two of lower case, upper case and digit is refused as a secret. So keep names under 32 characters: a 32-character lower-case-and-digit name is refused.
- `agent` and `key_env` are required. `key_env` must look like an env var name: a valid name of at most 64 characters that does not look like a secret (the same check as a value).
- `custom` is an optional bool (`true` or `false`, anything else is an error). Without it, `agent` names the built-in agent of that name, and a custom `[[agent]]` of that name only when there is no built-in. With `custom = true`, the preset runs only the custom `[[agent]]` of that name: it gets no picker row under the built-in, and when no such custom entry exists the pane shows `custom agent not found`. A saved preset pane keeps the same identity on restore, restart and auto-resume (`docs/features/custom-agents.md`): if the preset now resolves to a different agent (for example `custom` was changed), the pane is not relaunched and says so.
- `key` is `keyring` or `env:VARNAME`. Any other value is rejected. The name after `env:` gets the `key_env` checks: a valid name of at most 64 characters, the loader denylist below, and the secret-value check, so `env:ghp_…` or `env:AKIA…` is refused and the error does not repeat the name.
- `env` is an optional inline table of `NAME = "value"` pairs for the child's environment. It holds only non-secret settings:
  - Names must be valid env var names, and must not look like secrets (containing `KEY`, `TOKEN`, `SECRET`, `PASSWORD`, `AUTH` or `CREDENTIAL`, any case).
  - `key_env` must not appear in `env` (the key is passed only through `key_env`).
  - Loader and interpreter variables are refused in `env`, and also as `key_env`: `PATH`, `ENV`, `BASH_ENV`, `SHELLOPTS`, `BASHOPTS`, `IFS`, `CDPATH`, `PROMPT_COMMAND`, `GCONV_PATH`, `LOCPATH`, `GLIBC_TUNABLES`, `NODE_OPTIONS`, `NODE_PATH`, `PYTHONPATH`, `PYTHONSTARTUP` and the other `PYTHON*`, `PERL5*` and `RUBY*` interpreter names, `CLASSPATH` and the `JAVA` tool-option names, `PAGER`, `GIT_PAGER`, `GIT_EDITOR`, `LESSOPEN`, `LESSCLOSE`, `GIT_PROXY_COMMAND`, `GIT_EXTERNAL_DIFF`, `MANPAGER`, `SYSTEMD_PAGER`, `GIT_SEQUENCE_EDITOR`, `HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `GIT_DIR`, `GIT_WORK_TREE`, `GIT_TEMPLATE_DIR`, `GIT_CONFIG_NOSYSTEM`, `GIT_SSH_COMMAND`, `GIT_SSH`, `GIT_CONFIG_COUNT`, `GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM`, `GIT_EXEC_PATH`, `GIT_ASKPASS`, `SSH_ASKPASS`, `BROWSER`, `EDITOR`, `VISUAL`, `SHELL`, `PS4`, `ZDOTDIR`, `NPM_CONFIG_*SHELL*` (the full list is `loaderEnvNames` in `presets.go`), and any name that starts with `LD_`, `DYLD_`, `MALLOC_`, `GIT_CONFIG_KEY_`, `GIT_CONFIG_VALUE_` or `BASH_FUNC_`. The match ignores case. The error names the variable; for a prefix family whose name looks like a secret, it names only the prefix.
  - Values must not be empty, must be strings, and must not match a token shape (the `sanitize.Redact` patterns, for example `sk-…`, a value after `api_key`, `*_API_KEY`, `secret` or `password`, or a bare 32-hex run) or contain a run of 32 or more letters, digits, `_`, `-` or the base64 marks `+`, `/`, `=` that is a key shape. A run with `+` or `=` needs two of lower case, upper case and digit; a run with `/` needs upper case as well. So a lower-case model id or path such as `anthropic/claude-sonnet-4-5-20250929` passes, and a base64 secret such as `wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY` is refused. A run without a base64 mark needs two of the three classes, as before. A hyphen does not end a run, so a hyphen-segmented key is refused too. A mixed-case path of 32 or more characters with digits and no spaces is refused as well (a known false positive; use a shorter path or a value without digits). A canonical UUID is refused here (no exemption in presets or env values). Lower-case text and runs under 32 characters are not secret.
  - `name` and `agent` get the same secret check as the values (a name such as `sk-…` is refused). Errors name the field only.
  - No value may carry a password in a URL (`scheme://user:pass@host`).
  - The values are also checked together, as one string in name order, so a key split across several entries is refused.
- `model` and each `args` entry get the same secret checks as an env value (a token shape or a long mixed run). An arg that is a credential flag (`--api-key`, `--token`, `--key`, `--secret`, `--password`, `--auth-token`, with or without `=value`, any case) is refused: the key goes only through `key_env`.
  - Errors name an entry by its position in name order, never by its name or value.
- The same argument rule applies to a `[[agent]]`'s `args`, `resume_args` and `version_args` (`docs/features/custom-agents.md`), and to a `[[agent]]` name, with one exemption: a canonical UUID (8-4-4-4-12 hex) as an argument value, bare or after `--flag=`, is allowed in a `[[agent]]`'s `args`, `resume_args` and `version_args` only. A preset's `args` do not get it, nor do env values or names.
- The file is read whole, up to 1 MiB. A larger file is refused (`presets: <path> is larger than 1 MiB: refused`), not parsed in part. A symlink is followed (dotfiles links work); a FIFO, device, socket or directory is refused (`internal/safefile`).
- Fields `api_key`, `apikey`, `secret`, `token`, `password` are rejected, and so are unknown fields. Secrets never go in this file. Error messages do not echo any value from the file. An unknown field is reported by position only (`unknown field at preset #N (line L)`), never by its key text, since a pasted secret can be written as a bare key.
- A file with no `[[preset]]` tables defines zero presets (it does not fall back to the defaults).

Go requirement: `github.com/npikall/toml-edit` v0.1.0 declares `go 1.27.0`, so `go.mod` is `go 1.27.0` (was 1.26.0). A Go 1.26 toolchain cannot build this module. Go 1.27.0 is in the local toolchain cache.

Key storage: keyring service `bearcub`, keyring user = preset name, via `github.com/zalando/go-keyring`. Secret Service on Linux, Keychain on macOS, Credential Manager on Windows.

Launch path (`internal/ui/presetlaunch.go`):
- The picker or palette starts a `presetStartCmd`. Inside that command, `presets.Resolve` reads the key (keyring store, or the env var named by `key = "env:VAR"`) and builds the child environment: the user's environment with `KEY_ENV` set, replacing any old entry. The environment goes straight to the PTY start. It is not kept in the model, the pane, a notice, the workspace file or a log.
- Args: `presets.LaunchArgs` (`--model` for opencode when `model` is set) and then the preset's own `args`.
- Errors name the preset and the fix, never the key: `preset <name>: key not set — run `bearcub key set <name>`` (keyring), `preset <name>: key not set — export VAR` (env), `preset <name>: keyring unavailable, the key was not read` (no keyring, for example no Secret Service). Both key-not-set cases are `presets.ErrKeyNotSet`; the keyring failure is `presets.ErrKeyStore`.
- The pane returns to the picker with the error, as any failed start does.
- Restart (`ctrl-a r`, `features/split-panes.md`) of a preset pane reads presets.toml and the key store again, so a changed key takes effect at the restart. The key is never kept on the pane.
- Workspace: a preset pane is saved as `kind = "pty"`, `agent`, `preset = "<name>"` (never the key). Restore waits for presets.toml and detection, then resolves the key again. A preset that is gone, or an agent that is not found, leaves a picker with `could not restart preset <name>: ...`.
- Auto-resume on a preset pane is off unless `[resume] api_key_panes = true` (default false). A preset is pay-per-use billing, so a usage limit on it is not resumed by default: the pane starts with auto-resume off, `ctrl-a R` says why and how to enable it, and a flag restored from the workspace is still not sent. With the switch on, a preset pane relaunches with the preset again (key resolved again). See `auto-resume.md`, "API-key panes".

Key files:
- `internal/ui/presetspane.go`: the pane (state, `presetsKey`, typing, Cmds for status, set, delete, test and reload, `presetsLines`, status line). Its messages carry a preset name and a safe text or error, never a key.
- `internal/ui/presetspane_test.go`: status words for every case, masked input frame by frame, buffer wiped after store and cancel, delete confirm, test length only, launch through `presetStartCmd` (stub PTY start, env checked, nothing spawned), reload, palette entry, no key in any frame or notice, exact frames at 100x30 and 60x15.
- `internal/presets/resolve.go`: also `CheckKey` (existence only, value dropped) and `KeyLength` (length of the key a launch would set)
- `internal/keycli/keycli.go`: `StoreKey` and `DeleteKey`, used by both the CLI and the pane
- `internal/presets/presets.go`: `Preset` type (holds no secret), defaults, `DefaultPath` (XDG), `ReadCapped` (a thin wrapper over `safefile.ReadFile`: a symlink is followed; a FIFO, device, socket or directory, or a file over 1 MiB, is refused before it can block or be read), `Load`, field validation (`Validate` also checks `model` and `args`), `loaderEnv` and `checkLoaderName` (the loader denylist), `ArgLooksSecret` and `NameLooksSecret` (shared with `[[agent]]`), `validateEnv` (env extras, URL userinfo, joined values), `EnvNames`
- `internal/presets/parse.go`: TOML decode via `github.com/npikall/toml-edit` (`Parse`), unknown-field and secret-field rejection (`presetKeyLine` finds the line from the source; the key is never printed)
- `internal/presets/resolve.go`: `Resolve` (child env: environ, then `env` extras, then `KEY_ENV=secret` last; an entry with the same name in environ is replaced), `ErrKeyNotSet`, `ErrKeyStore`, `KeySource`, `LaunchArgs`, `Mask`
- `internal/ui/presetlaunch.go`: presets load command, `presetEnv`, `presetStartCmd`, restore (`relaunchPreset`)
- `internal/ui/preset_test.go`: rows only for found agents, child env has the key and args, no-leak (View, notice, model dump, workspace file), missing key, keyring unavailable, env key missing and set, restore re-resolves, palette entry
- `internal/secrets/secrets.go`: `Store` interface, `Keyring` (go-keyring), `Memory` (tests), `ErrNotFound`
- `internal/keycli/keycli.go`: the `bearcub key` commands (list, set, delete, test); status uses `presets.Mask` and never prints a full key
- `internal/presets/presets_test.go`, `internal/secrets/secrets_test.go`: parsing, defaults, validation, inline-secret rejection, Resolve, Mask, no-leak. Tests use the in-memory store and go-keyring's mock, so the real keyring and `~/.config/bearcub` are never touched.

Known gaps:
- Set asks before it replaces a key that is `set` (y/n). Delete asks (y). A key that is `missing` is entered without a question.
- Paste: one trailing `\n` or `\r\n` is dropped, since a key copied with its line end is still that key. A paste that holds any other line break, a control character (C0, C1, DEL, escape sequences) or a Unicode format character (bidi overrides, zero-width characters) is refused whole. The buffer is wiped and the notice reads `key not changed: paste contained a line break or control characters`; nothing is stored and the notice does not show the text.
- The typed key sits in one buffer allocated at the keycli limit (8192 runes) when typing starts. Append never reallocates it, so no older copy is left behind; wipe zeroes the whole array, not only the typed part. Input past the cap is refused with a notice.
- The key typed into the pane is a Go string copy inside the input and the store call. Go cannot zero every copy (the runtime and the keyring call keep their own), so "wiped" means the pane's buffer is cleared, not that no copy remains in memory. The masked input shows a fixed eight bullets whatever the length, so the frame does not reveal the key length. The typed text itself is never drawn.
- The pane's test checks that the key resolves and how long it is. It does not start the agent (that is `bearcub key test`) and does not call the provider.
- `bearcub key set` at a terminal uses a hidden typed entry (`golang.org/x/term`); piped stdin is the other path. See `docs/features/key-cli.md`.
- `bearcub key test` checks that the agent CLI starts with the key in its environment. It does not call the API. Its output is discarded.
- `Mask` rule: under 16 characters fully hidden; 16 to 31 characters show first 3 and last 4 (at 16 that is 7 of 16 characters, above a third); 32 or more show first 6 and last 4 (at most about a third).
- `LaunchArgs` uses `--model` for opencode (flag UNVERIFIED: opencode is not installed on the dev machine; see `docs/agents/opencode.md`) and for claude (listed in `claude --help`). Vibe gets no `--model`, because its flag is for headless mode only.
- `env` extras are checked for shape only. Nothing checks that a provider accepts them, and the value is not tested against any API.
- Keyring behaviour is only tested through go-keyring's mock. It has not been checked against a real Secret Service session.
- Presets are not checked for an agent id in the registry. A typo in `agent` gives no picker row (the agent is never found). With `custom = true` the check is against the `[[agent]]` entries only, so a built-in of that name does not count.
- Presets are read at start and again on `r` in the presets pane or a pane restart (`ctrl-a r`). Editing the file while bearcub runs takes effect only after one of those.
- The key sits in the child's environment, so anything the agent prints or dumps can show it. Nothing bearcub prints does.
- Per-preset `key = "env:VAR"` checks the variable name (above). The variable's value is read at launch and is not validated as a key.

A preset's `agent` may also name a user-defined agent from config.toml `[[agent]]` (`docs/features/custom-agents.md`), with `custom = true` to pick the custom one even when a built-in has the same name. The preset passes the agent's `args` after its own args.
