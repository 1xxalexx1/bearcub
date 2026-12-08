package conductor

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/textdiff"
)

// maxAskAttempts bounds how often one question is re-asked on a bad answer,
// so a broken input stream cannot loop forever.
const maxAskAttempts = 3

// Wizard drives `bearcub conductor setup`: plain prompts on Out, answers
// read line by line from In. It works without the TUI. It never reads or
// writes a file itself: the caller passes the existing file's text and does
// the write after the user confirms.
type Wizard struct {
	In  *bufio.Reader
	Out io.Writer
	// Detected lists the harnesses the user may pick (installed agents), in
	// display order. Empty means no agent is installed and every role is
	// skipped.
	Detected []string
	// Existing is the current configuration, used as the default for the
	// values the wizard does not re-ask from scratch.
	Existing Config
}

// Run asks for every role (harness, model, thinking, fallbacks, the
// reviewer's panel, max_parallel, specs_dir), shows the resulting config,
// and asks before writing. write is called only when the user answers yes;
// a no leaves everything as it was. existing is the target file's current
// text ("" when it does not exist), shown as a diff before the question.
func (w Wizard) Run(target, existing string, write func(content []byte) error) error {
	cfg, err := w.askConfig()
	if err != nil {
		return err
	}
	text := cfg.TOML()
	fmt.Fprintf(w.Out, "\nThe new configuration:\n\n%s\n", text)
	if existing != "" {
		if existing == text {
			fmt.Fprintf(w.Out, "The configuration in %s is already exactly this. Nothing to write.\n", target)
			return nil
		}
		a, b := textdiff.Split(existing), textdiff.Split(text)
		fmt.Fprintf(w.Out, "Changes to %s:\n\n%s\n", target, textdiff.Render(textdiff.Hunks(a, b, 3)))
	}
	fmt.Fprintf(w.Out, "Write to %s? [y/N]: ", target)
	answer, err := w.readLine()
	if err != nil {
		return err
	}
	if !yes(answer) {
		fmt.Fprintln(w.Out, "Not written.")
		return nil
	}
	if err := write([]byte(text)); err != nil {
		return err
	}
	fmt.Fprintf(w.Out, "Written to %s.\n", target)
	return nil
}

// askConfig runs every prompt and returns the new configuration.
func (w Wizard) askConfig() (Config, error) {
	cfg := w.Existing.Effective()
	fmt.Fprint(w.Out, "bearcub conductor setup\n\n")
	if len(w.Detected) == 0 {
		fmt.Fprint(w.Out, "No agent is detected on PATH, so no role can be filled.\n")
		fmt.Fprint(w.Out, "The general settings can still be configured.\n\n")
	} else {
		fmt.Fprintf(w.Out, "Detected agents: %s\n\n", strings.Join(w.Detected, ", "))
	}
	fmt.Fprint(w.Out, "Roles: primary implements the spec, reviewer reads the diff,\n"+
		"subagent is configured for the primary's own use (the runner records\n"+
		"it; it does not launch it).\n\n")
	for _, role := range Roles {
		entries, err := w.askEntries(role, cfg.Roles[role].Entries)
		if err != nil {
			return cfg, err
		}
		roleCfg := Role{Entries: entries}
		if role == RoleReviewer && len(entries) > 0 {
			panel, err := w.askPanel(cfg.Roles[role].Panel)
			if err != nil {
				return cfg, err
			}
			roleCfg.Panel = panel
		}
		if len(cfg.Roles) == 0 {
			cfg.Roles = map[string]Role{}
		}
		cfg.Roles[role] = roleCfg
	}
	var err error
	if cfg.MaxParallel, err = w.askMaxParallel(cfg.MaxParallel); err != nil {
		return cfg, err
	}
	if cfg.SpecsDir, err = w.askSpecsDir(cfg.SpecsDir); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// askEntries asks one role's fallback chain. A blank harness skips the role
// (its existing entries are dropped). Further entries are added until the
// user declines or MaxEntries is reached.
func (w Wizard) askEntries(role string, existing []Entry) ([]Entry, error) {
	fmt.Fprintf(w.Out, "\n%s:\n", role)
	var entries []Entry
	first := true
	for len(entries) < MaxEntries {
		what := "harness"
		if !first {
			what = "fallback harness"
		}
		e, err := w.askEntry(what, first)
		if err != nil {
			return nil, err
		}
		if e == nil {
			if first {
				fmt.Fprintf(w.Out, "  %s is disabled.\n", role)
				return nil, nil
			}
			return entries, nil
		}
		entries = append(entries, *e)
		first = false
		if len(entries) >= MaxEntries {
			fmt.Fprintf(w.Out, "  at most %d entries per role are read; stopping.\n", MaxEntries)
			return entries, nil
		}
		more, err := w.askYes(fmt.Sprintf("Add a fallback entry for %s", role))
		if err != nil {
			return nil, err
		}
		if !more {
			return entries, nil
		}
	}
	return entries, nil
}

// askPanel asks the reviewer's panel entries. Each entry runs on the same
// prompt in its own throwaway worktree and its opinion is collected beside
// the others.
func (w Wizard) askPanel(existing []Entry) ([]Entry, error) {
	more, err := w.askYes("Add a panel entry for the reviewer")
	if err != nil {
		return nil, err
	}
	if !more {
		return nil, nil
	}
	fmt.Fprint(w.Out, "Panel entries run on the same prompt, each in its own\nthrowaway worktree; each opinion lands in the run's opinions/ directory.\n")
	var panel []Entry
	for len(panel) < MaxEntries {
		e, err := w.askEntry("panel harness", false)
		if err != nil {
			return nil, err
		}
		if e == nil {
			return panel, nil
		}
		panel = append(panel, *e)
		more, err := w.askYes("Add another panel entry")
		if err != nil {
			return nil, err
		}
		if !more {
			return panel, nil
		}
	}
	return panel, nil
}

// askEntry asks one harness/model/thinking triple. A blank harness (for the
// panel: a blank answer at any point) ends the list; the return is nil then.
func (w Wizard) askEntry(what string, blankSkips bool) (*Entry, error) {
	harness, err := w.askHarness(what, blankSkips)
	if err != nil {
		return nil, err
	}
	if harness == "" {
		return nil, nil
	}
	e := &Entry{Harness: harness}
	if e.Model, err = w.askFreeText("model [blank = the harness's default]"); err != nil {
		return nil, err
	}
	if e.Thinking, err = w.askFreeText("thinking [blank = none]"); err != nil {
		return nil, err
	}
	return e, nil
}

// askHarness asks for one of the detected agents: a number or a name.
func (w Wizard) askHarness(what string, blankSkips bool) (string, error) {
	if len(w.Detected) == 0 {
		return "", nil
	}
	hint := "number or name"
	if blankSkips {
		hint += ", blank = skip this role"
	}
	for attempt := 0; attempt < maxAskAttempts; attempt++ {
		fmt.Fprintf(w.Out, "  %s (%s): ", what, hint)
		answer, err := w.readLine()
		if err != nil {
			return "", err
		}
		answer = strings.TrimSpace(answer)
		if answer == "" {
			if blankSkips {
				return "", nil
			}
			return "", nil
		}
		if n, err := strconv.Atoi(answer); err == nil {
			if n >= 1 && n <= len(w.Detected) {
				return w.Detected[n-1], nil
			}
		}
		for _, name := range w.Detected {
			if strings.EqualFold(name, answer) {
				return name, nil
			}
		}
		fmt.Fprintf(w.Out, "  %q is not one of the detected agents (%s).\n", answer, strings.Join(w.Detected, ", "))
	}
	return "", errors.New("conductor: no usable harness answer")
}

// askFreeText asks for a model or thinking value: plain text, no credentials.
func (w Wizard) askFreeText(what string) (string, error) {
	for attempt := 0; attempt < maxAskAttempts; attempt++ {
		fmt.Fprintf(w.Out, "  %s: ", what)
		answer, err := w.readLine()
		if err != nil {
			return "", err
		}
		answer = strings.TrimSpace(answer)
		if answer == "" {
			return "", nil
		}
		if err := checkFreeText(answer, strings.Split(what, " ")[0]); err != nil {
			fmt.Fprintf(w.Out, "  %s\n", err)
			continue
		}
		return answer, nil
	}
	return "", errors.New("conductor: no usable answer")
}

// askMaxParallel asks for the concurrency cap, keeping the current value on
// a blank answer.
func (w Wizard) askMaxParallel(current int) (int, error) {
	for attempt := 0; attempt < maxAskAttempts; attempt++ {
		fmt.Fprintf(w.Out, "\nmax_parallel, the cap on concurrently running spec runs\n(0 = unlimited) [blank keeps %d]: ", current)
		answer, err := w.readLine()
		if err != nil {
			return 0, err
		}
		answer = strings.TrimSpace(answer)
		if answer == "" {
			return current, nil
		}
		n, err := strconv.Atoi(answer)
		if err != nil || n < 0 || n > 1000 {
			fmt.Fprint(w.Out, "  max_parallel must be a whole number from 0 to 1000.\n")
			continue
		}
		return n, nil
	}
	return 0, errors.New("conductor: no usable max_parallel answer")
}

// askSpecsDir asks where specs live, keeping the current value on a blank
// answer.
func (w Wizard) askSpecsDir(current string) (string, error) {
	for attempt := 0; attempt < maxAskAttempts; attempt++ {
		fmt.Fprintf(w.Out, "specs_dir, where specs live (relative to the project root)\n[blank keeps %q]: ", current)
		answer, err := w.readLine()
		if err != nil {
			return "", err
		}
		answer = strings.TrimSpace(answer)
		if answer == "" {
			return current, nil
		}
		if err := checkDirName(answer); err != nil {
			fmt.Fprintf(w.Out, "  specs_dir %s\n", err)
			continue
		}
		return answer, nil
	}
	return "", errors.New("conductor: no usable specs_dir answer")
}

// askYes asks a yes/no question; the default is no.
func (w Wizard) askYes(what string) (bool, error) {
	fmt.Fprintf(w.Out, "  %s? [y/N]: ", what)
	answer, err := w.readLine()
	if err != nil {
		return false, err
	}
	return yes(answer), nil
}

// readLine reads one answer. An EOF on an empty input is the user leaving:
// the wizard stops with nothing written.
func (w Wizard) readLine() (string, error) {
	line, err := w.In.ReadString('\n')
	if err != nil && line == "" {
		if err == io.EOF {
			return "", errors.New("conductor: setup interrupted (end of input); nothing written")
		}
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// yes reads a y/N answer: y, yes (any case) mean yes, anything else no.
func yes(answer string) bool {
	a := strings.ToLower(strings.TrimSpace(answer))
	return a == "y" || a == "yes"
}

// wizardDetected lists the harnesses the wizard offers: the known names that
// are not missing, in a stable order (alphabetical, so a detected set always
// reads the same).
func wizardDetected(known, missing map[string]bool) []string {
	var out []string
	for name, ok := range known {
		if ok && !missing[name] {
			out = append(out, name)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	// A secret-shaped agent name never reaches the picker.
	filtered := out[:0]
	for _, name := range out {
		if !presets.NameLooksSecret(name) {
			filtered = append(filtered, name)
		}
	}
	return filtered
}
