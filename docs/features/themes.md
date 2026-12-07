# Themes
Status: working (built-in `default`, `light`, `mono`; unit-tested with exact frames, colour-code checks, config and palette switch; checked in tmux at 120x35: `theme: light` from the palette changes the colour codes, and `NO_COLOR=1` gives none)

What it does: every colour and emphasis bearcub draws itself (borders, tab bar, badge dots, picker, chat transcript and input, permission box, palette, status line) comes from one `Theme`. Three are built in:
- `default`: the look bearcub has always had, for dark terminals.
- `light`: darker foregrounds for a light terminal background.
- `mono`: no colours at all; only bold, reverse and underline.

How to choose:
- In `~/.config/bearcub/config.toml`, a top-level key (not inside `[resume]`): `theme = "light"`. Unknown names give the default theme and the notice `config: unknown theme "x", using default`. A non-string value is a config error shown in the status line.
- `ctrl-a :` then `theme: default`, `theme: light` or `theme: mono`. This switches every open pane at once and is not saved; the config file is never written by it.
- `NO_COLOR` (any non-empty value, per no-color.org) forces `mono` at startup, whatever the config says. The palette cannot switch away from mono while it is set; it shows `NO_COLOR is set: staying mono`.

Rules that hold in the code:
- The theme is `Model.theme`. Rendering reads it and does no I/O. `applyTheme` (palette) and `New` (config) are the only writers.
- The default theme renders byte-for-byte what the code rendered before themes existed (checked with a forced TrueColor render before and after).
- Themes change styles only. The characters on screen are the same in all three themes; the tests compare them.
- The chat input's textarea styles are part of the theme (`Theme.Input`, `Theme.InputBlur`). They are set on the chat state when a theme is applied, not during View.

Known gaps:
- Agent output in PTY panes keeps the colours the agent sent, also in `mono` and `light`. Only bearcub's own chrome follows the theme.
- No custom theme files; the three names are fixed.
- `light` was checked only by reading the colour codes in tmux, not on a light terminal.

Key files:
- `internal/ui/theme.go`: `Theme`, `DefaultTheme`, `LightTheme`, `MonoTheme`, `resolveTheme`, `applyTheme`, `readThemeSettings` (NO_COLOR and the top-level `theme` key, read with toml-edit; the file path is `resume.DefaultPath`). `Theme.Md` holds the Markdown styles of agent messages (`features/markdown.md`).
- `internal/ui/theme_test.go`: exact 80x24 frame for every theme with a chat pane and a picker, same characters in every theme, colour codes present in default and light and absent in mono (palette open too), NO_COLOR forces mono, config key parsing, unknown name, palette switch without writing the file.
- `internal/ui/palette.go`: the three `theme:` commands (`themeCommand`).
