//go:build unix

package ui

import (
	"errors"
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/lipgloss"
	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"

	"github.com/1xxalexx1/bearcub/internal/mdlite"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// Theme is every style bearcub draws its own chrome with: borders, tabs,
// badges, the picker, chat panes, the palette and the status line. Rendering
// reads the theme from the model; it holds no state of its own. Agent output
// in PTY panes keeps the colours the agent chose.
type Theme struct {
	Name string

	Border, BorderFocus, Label, LabelFocus lipgloss.Style
	// Badge is the dot colour per badge, indexed by badge value.
	Badge [badgeWaiting + 1]lipgloss.Style

	TabInactive, TabActive, TabFlag, TabLimit lipgloss.Style

	Head, Found, Missing, Err, Cursor, Status lipgloss.Style

	User, Dim, Tool, Done, AddDiff, DelDiff, Perm, PermBox lipgloss.Style

	PaletteBorder, PaletteSel lipgloss.Style

	// Input and InputBlur style the chat input area (focused and not).
	Input, InputBlur textarea.Style

	// Md styles the Markdown of agent messages in chat panes.
	Md mdlite.Styles
}

// Built-in theme names, as written in config.toml and the palette.
const (
	themeDefault = "default"
	themeLight   = "light"
	themeMono    = "mono"
)

// themeNames lists the built-in themes in palette order.
var themeNames = []string{themeDefault, themeLight, themeMono}

// DefaultTheme is the look bearcub has always had: 256-colour, for dark terminals.
func DefaultTheme() Theme {
	fg := func(c string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(c)) }
	bold := func(c string) lipgloss.Style { return fg(c).Bold(true) }
	focused, blurred := textarea.DefaultStyles()
	return Theme{
		Name:        themeDefault,
		Border:      fg("240"),
		BorderFocus: bold("62"),
		Label:       fg("245"),
		LabelFocus:  bold("62"),
		Badge: [badgeWaiting + 1]lipgloss.Style{
			badgeIdle:    fg("240"),
			badgeDone:    fg("42"),
			badgeWorking: fg("39"),
			badgeLimited: fg("220"),
			badgeError:   fg("203"),
			badgeWaiting: fg("214"),
		},
		TabInactive: fg("245"),
		TabActive:   lipgloss.NewStyle().Bold(true).Reverse(true),
		TabFlag:     bold("214"),
		TabLimit:    bold("220"),

		Head:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("245")),
		Found:   fg("42"),
		Missing: fg("240"),
		Err:     fg("203"),
		Cursor:  bold("62"),
		Status:  lipgloss.NewStyle().Reverse(true),

		User:    bold("39"),
		Dim:     fg("245"),
		Tool:    fg("221"),
		Done:    fg("42"),
		AddDiff: fg("42"),
		DelDiff: fg("203"),
		Perm:    bold("214"),
		PermBox: lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("214")).Padding(0, 1),

		PaletteBorder: fg("62"),
		PaletteSel:    lipgloss.NewStyle().Reverse(true),

		Input:     focused,
		InputBlur: blurred,

		Md: mdlite.Styles{
			H1:     bold("39"),
			H2:     bold("45"),
			H3:     bold("250"),
			Bold:   lipgloss.NewStyle().Bold(true),
			Italic: lipgloss.NewStyle().Italic(true),
			Code:   fg("180"),
			Block:  fg("252"),
			Lang:   fg("245"),
			Link:   fg("75").Underline(true),
			Bullet: fg("245"),
			Quote:  fg("245"),
			Gutter: fg("240"),
			Rule:   fg("240"),
		},
	}
}

// LightTheme uses darker foregrounds for a light terminal background.
func LightTheme() Theme {
	fg := func(c string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(c)) }
	bold := func(c string) lipgloss.Style { return fg(c).Bold(true) }
	return Theme{
		Name:        themeLight,
		Border:      fg("247"),
		BorderFocus: bold("27"),
		Label:       fg("238"),
		LabelFocus:  bold("27"),
		Badge: [badgeWaiting + 1]lipgloss.Style{
			badgeIdle:    fg("247"),
			badgeDone:    fg("28"),
			badgeWorking: fg("27"),
			badgeLimited: fg("136"),
			badgeError:   fg("160"),
			badgeWaiting: fg("166"),
		},
		TabInactive: fg("238"),
		TabActive:   lipgloss.NewStyle().Bold(true).Reverse(true),
		TabFlag:     bold("166"),
		TabLimit:    bold("136"),

		Head:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("238")),
		Found:   fg("28"),
		Missing: fg("247"),
		Err:     fg("160"),
		Cursor:  bold("27"),
		Status:  lipgloss.NewStyle().Reverse(true),

		User:    bold("27"),
		Dim:     fg("242"),
		Tool:    fg("130"),
		Done:    fg("28"),
		AddDiff: fg("28"),
		DelDiff: fg("160"),
		Perm:    bold("130"),
		PermBox: lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("130")).Padding(0, 1),

		PaletteBorder: fg("27"),
		PaletteSel:    lipgloss.NewStyle().Reverse(true),

		Input:     lightInput(fg("27"), fg("238")),
		InputBlur: lightInput(fg("247"), fg("242")),

		Md: mdlite.Styles{
			H1:     bold("27"),
			H2:     bold("25"),
			H3:     bold("238"),
			Bold:   lipgloss.NewStyle().Bold(true),
			Italic: lipgloss.NewStyle().Italic(true),
			Code:   fg("130"),
			Block:  fg("238"),
			Lang:   fg("242"),
			Link:   fg("27").Underline(true),
			Bullet: fg("242"),
			Quote:  fg("242"),
			Gutter: fg("247"),
			Rule:   fg("247"),
		},
	}
}

// lightInput is a textarea style with no background: the prompt and placeholder
// use promptFg, the text textFg.
func lightInput(promptFg, textFg lipgloss.Style) textarea.Style {
	plain := lipgloss.NewStyle()
	return textarea.Style{
		Base:             plain,
		CursorLine:       plain,
		CursorLineNumber: promptFg,
		EndOfBuffer:      plain,
		LineNumber:       promptFg,
		Placeholder:      promptFg,
		Prompt:           promptFg,
		Text:             textFg,
	}
}

// MonoTheme has no colours: emphasis is bold, reverse or underline only. It is
// also used when NO_COLOR is set.
func MonoTheme() Theme {
	plain := lipgloss.NewStyle()
	bold := plain.Bold(true)
	return Theme{
		Name:        themeMono,
		Border:      plain,
		BorderFocus: bold,
		Label:       plain,
		LabelFocus:  bold,
		Badge: [badgeWaiting + 1]lipgloss.Style{
			badgeIdle:    plain,
			badgeDone:    plain,
			badgeWorking: bold,
			badgeLimited: plain.Underline(true),
			badgeError:   bold.Reverse(true),
			badgeWaiting: plain.Reverse(true),
		},
		TabInactive: plain,
		TabActive:   bold.Reverse(true),
		TabFlag:     bold,
		TabLimit:    plain.Underline(true),

		Head:    bold,
		Found:   plain,
		Missing: plain,
		Err:     bold,
		Cursor:  bold,
		Status:  plain.Reverse(true),

		User:    bold,
		Dim:     plain,
		Tool:    plain,
		Done:    plain,
		AddDiff: plain,
		DelDiff: plain,
		Perm:    bold,
		PermBox: plain.Border(lipgloss.RoundedBorder()).Padding(0, 1),

		PaletteBorder: plain,
		PaletteSel:    plain.Reverse(true),

		Input:     plainInput(),
		InputBlur: plainInput(),

		// Mono has no italic in its set: emphasis is bold, underline or reverse.
		Md: mdlite.Styles{
			H1:     bold.Underline(true),
			H2:     bold,
			H3:     plain.Underline(true),
			Bold:   bold,
			Italic: plain.Underline(true),
			Code:   plain.Reverse(true),
			Block:  plain,
			Lang:   plain.Underline(true),
			Link:   plain.Underline(true),
			Bullet: plain,
			Quote:  plain,
			Gutter: plain,
			Rule:   plain,
		},
	}
}

// plainInput is a textarea style with no colour; the cursor is reversed by the textarea itself.
func plainInput() textarea.Style {
	plain := lipgloss.NewStyle()
	return textarea.Style{Base: plain, CursorLine: plain, CursorLineNumber: plain, EndOfBuffer: plain,
		LineNumber: plain, Placeholder: plain, Prompt: plain, Text: plain}
}

// themeByName returns the built-in theme with that name.
func themeByName(name string) (Theme, bool) {
	switch name {
	case themeDefault:
		return DefaultTheme(), true
	case themeLight:
		return LightTheme(), true
	case themeMono:
		return MonoTheme(), true
	}
	return Theme{}, false
}

// resolveTheme picks the theme for a config name. NO_COLOR wins over any
// name. An unknown name gives the default theme and a notice for the status line.
func resolveTheme(name string, noColor bool) (Theme, string) {
	if noColor {
		return MonoTheme(), ""
	}
	if name == "" {
		return DefaultTheme(), ""
	}
	if th, ok := themeByName(name); ok {
		return th, ""
	}
	return DefaultTheme(), "config: unknown theme \"" + name + "\", using default"
}

// applyTheme switches the model to the named theme. NO_COLOR keeps mono and
// says so in the status line.
func (m Model) applyTheme(name string) Model {
	th, notice := resolveTheme(name, m.noColor)
	if m.noColor && name != themeMono {
		notice = "NO_COLOR is set: staying mono"
	}
	m.theme = th
	m.notice = notice
	for _, t := range m.tabs {
		for i := range t.panes {
			if c := t.panes[i].chat; c != nil {
				c.setStyles(th)
			}
		}
	}
	return m
}

// loadThemeSettings reads the theme settings of the user's config. Tests
// replace it so they never read the real file or NO_COLOR.
var loadThemeSettings = readThemeSettings

// readThemeSettings returns the theme name from config.toml ("" when unset)
// and whether NO_COLOR is set (any non-empty value, per no-color.org). A
// missing config file is not an error.
func readThemeSettings() (name string, noColor bool, err error) {
	noColor = os.Getenv("NO_COLOR") != ""
	path, err := resume.DefaultPath()
	if err != nil {
		return "", noColor, err
	}
	data, err := safefile.ReadFile(path)
	if os.IsNotExist(err) {
		return "", noColor, nil
	}
	if err != nil {
		return "", noColor, err
	}
	name, err = ThemeNameFromTOML(string(data))
	return name, noColor, err
}

// ThemeNameFromTOML reads the top-level `theme` key. Absent means "". The
// syntax error text does not echo the file, as in the resume loader.
func ThemeNameFromTOML(src string) (string, error) {
	v, ok, err := topLevel(src, "theme")
	if err != nil || !ok {
		return "", err
	}
	s, ok := v.(string)
	if !ok {
		return "", errors.New("config: theme must be a string")
	}
	return strings.TrimSpace(s), nil
}

// loadMouseSetting reads the top-level `mouse` key. Tests replace it so they
// never read the real file.
var loadMouseSetting = readMouseSetting

// readMouseSetting returns the mouse key from config.toml: true when unset.
// A missing config file is not an error.
func readMouseSetting() (bool, error) {
	path, err := resume.DefaultPath()
	if err != nil {
		return true, err
	}
	data, err := safefile.ReadFile(path)
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	return MouseFromTOML(string(data))
}

// MouseFromTOML reads the top-level `mouse` key (true or false). Absent means
// true, the default: mouse capture is on.
func MouseFromTOML(src string) (bool, error) {
	v, ok, err := topLevel(src, "mouse")
	if err != nil || !ok {
		return true, err
	}
	b, ok := v.(bool)
	if !ok {
		return true, errors.New("config: mouse must be true or false")
	}
	return b, nil
}

// topLevel returns the top-level value of key in a TOML document, and whether
// it is set. The syntax error text does not echo the file.
func topLevel(src, key string) (any, bool, error) {
	doc, err := tomledit.Parse(src)
	if err != nil {
		return nil, false, errors.New("config: invalid TOML")
	}
	rootAny, _ := doc.Get()
	root, ok := rootAny.(*eval.Table)
	if !ok {
		return nil, false, nil
	}
	v, ok := root.Get(key)
	return v, ok, nil
}
