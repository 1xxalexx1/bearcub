# OpenCode (`opencode`)
No limit detector exists for opencode, so there is no `resume.CheckedAgainst` entry and doctor makes no wording comparison.
Status: unverified. The binary is not installed on the dev machine, so nothing below was run.

Binary: `opencode`. Not detected on the dev machine (2026-11-29). Version: unknown.

Provider ids and key env vars (from SPEC §4.4, taken from the current docs and not yet checked against a running CLI):
| Preset | Provider id / model prefix | Key env var | Notes |
|---|---|---|---|
| `opencode-zen` | `opencode` (`opencode/<model>`) | `OPENCODE_API_KEY` | Pay-per-use. Key from opencode.ai. |
| `opencode-go` | `opencode-go` (`opencode-go/<model>`) | `OPENCODE_API_KEY` | Fixed subscription, billed separately. A Zen-only key may not grant Go. |
| `openrouter` | `openrouter` (`openrouter/<vendor>/<model>`) | `OPENROUTER_API_KEY` | Key for OpenRouter. |

Launch flags used by bearcub (unverified):
- Model selection: `--model <provider/model>` (from `LaunchArgs` in `internal/presets/resolve.go`). The flag name is not confirmed. Check `opencode --help` once it is installed.
- Key injection: `KEY_ENV=<secret>` in the child environment, set by `presets.Resolve`. No config file is written.

Transports tested: none. Not launched.
Quirks observed: none, because it was not run.
`bearcub key test <preset>` runs `opencode --version` with the preset's key in its environment (unverified until opencode is installed; the flag is assumed to exist).
To verify: install opencode, record `opencode --version`, check the `--model` flag and the provider ids, and check that the key env var is read when the TUI starts.
