//go:build unix

package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/zalando/go-keyring"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/notify"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
	"github.com/1xxalexx1/bearcub/internal/ui"
)

// Group names, in the order Run emits them.
const (
	groupAgents    = "agents"
	groupTerminal  = "terminal"
	groupKeyring   = "keyring"
	groupConfig    = "config"
	groupConductor = "conductor"
	groupNotify    = "notify"
	groupWorkspace = "workspace"
)

// minCols and minRows are the smallest terminal bearcub lays out in.
const (
	minCols = 80
	minRows = 24
)

func check(group, name string, st Status, detail, hint string) Check {
	return Check{Group: group, Name: name, Status: st, Detail: detail, Hint: hint}
}

// agentChecks reports each registry agent: found, version, and whether its ACP
// and stream-json entrypoints are there. The version comes from the same
// detector the picker uses.
func agentChecks(ctx context.Context, env Env) []Check {
	g := groupAgents
	results := env.Detector.Detect(ctx)
	var out []Check
	entry := acpEntrypoints(env.Detector.Specs)
	for i, s := range env.Detector.Specs {
		if i >= len(results) {
			break
		}
		if !s.Custom && entry[s.Name] {
			// This agent is another's ACP entrypoint (vibe-acp for vibe): its
			// row is the "<agent> ACP entrypoint" line of that agent.
			continue
		}
		a := results[i]
		name := s.Name
		if s.Custom {
			name += " (custom)"
		}
		switch {
		case !a.Found:
			out = append(out, missingAgentCheck(g, name, s.Binary, a.Reason))
		case a.Err != "":
			out = append(out, check(g, name, Warn, "found at "+a.Path+", version check failed: "+sanitize.Short(a.Err, 120),
				"run "+s.Binary+" "+strings.Join(s.VersionArgs, " ")+" by hand to see what it prints"))
		case a.Version != "" && a.Version != "-":
			out = append(out, check(g, name, OK, sanitize.Short(a.Version, 120)+" ("+a.Path+")", ""))
		default:
			out = append(out, check(g, name, OK, "found at "+a.Path, ""))
		}

		if !s.Custom && a.Found {
			if c, ok := wordingCheck(g, s.Name, a); ok {
				out = append(out, c)
			}
		}

		if s.ACPBinary != "" {
			name := s.Name + " ACP entrypoint"
			switch {
			case !a.Found:
				out = append(out, check(g, name, Info, "skipped: "+s.Binary+" not found", ""))
			case a.ACPPath != "":
				out = append(out, check(g, name, OK, a.ACPPath, ""))
			default:
				out = append(out, check(g, name, Warn, s.ACPBinary+" not on PATH",
					"install "+s.ACPBinary+" to get the "+s.Name+" chat row"))
			}
		}
		if s.StreamJSON {
			name := s.Name + " stream-json"
			if a.Found {
				out = append(out, check(g, name, OK, s.Binary+" -p --input-format stream-json (same binary, not run)", ""))
			} else {
				out = append(out, check(g, name, Info, "skipped: "+s.Binary+" not found", ""))
			}
		}
	}
	if err := env.Detector.ConfigError(); err != nil {
		out = append(out, check(g, "[[agent]] entries", Warn, err.Error(),
			"fix the [[agent]] tables in config.toml; the valid entries are still listed"))
	}
	return out
}

// acpEntrypoints is the set of registry agents whose binary is another
// agent's ACP entrypoint (a spec whose Binary is some spec's ACPBinary). They
// are reported once, on the agent's ACP entrypoint line.
func acpEntrypoints(specs []agents.Spec) map[string]bool {
	bins := make(map[string]bool, len(specs))
	for _, s := range specs {
		if s.ACPBinary != "" {
			bins[s.ACPBinary] = true
		}
	}
	out := make(map[string]bool)
	for _, s := range specs {
		if !s.Custom && s.ACPBinary == "" && bins[s.Binary] {
			out[s.Name] = true
		}
	}
	return out
}

// wordingCheck compares the installed version with the one the agent's
// auto-resume limit wording was checked against (resume.CheckedAgainst). It
// returns false when there is no table entry or the version is unknown: no
// comparison is made then. A newer install is a warn, because the wording may
// have changed; an older one is info. Neither changes the exit code.
func wordingCheck(g, name string, a agents.Agent) (Check, bool) {
	checked, ok := resume.CheckedAgainst[name]
	if !ok || a.Err != "" {
		return Check{}, false
	}
	installed := resume.VersionOf(name, a.Version)
	if installed == "" {
		return Check{}, false
	}
	cmp, ok := resume.CompareVersions(installed, checked)
	if !ok {
		return Check{}, false
	}
	n := name + " auto-resume"
	switch {
	case cmp == 0:
		return check(g, n, OK, "wording checked against "+checked, ""), true
	case cmp > 0:
		return check(g, n, Warn,
			name+" "+installed+" is newer than the version bearcub's limit wording was checked against ("+checked+"); auto-resume may miss a limit",
			"check a real limit screen with `bearcub limit-check --agent "+name+"`"), true
	default:
		return check(g, n, Info,
			"wording checked against "+checked+", installed "+installed+" is older",
			"the wording was checked against a newer "+name+" release; nothing to do unless a limit is missed"), true
	}
}

// missingAgentCheck is the warning for an agent whose binary was not usable.
// An absolute path gets the reason and the fix for that path; a name on PATH
// gets the install hint.
func missingAgentCheck(g, name, binary, reason string) Check {
	if !strings.HasPrefix(binary, "/") {
		return check(g, name, Warn, "not found on PATH", "install "+binary+" or put it on PATH")
	}
	switch reason {
	case agents.ReasonIsDirectory:
		return check(g, name, Warn, binary+" is a directory",
			"set the binary in config.toml to the agent's executable file, not its directory")
	case agents.ReasonNotExecutable:
		return check(g, name, Warn, binary+" is not executable", "chmod +x "+binary)
	}
	return check(g, name, Warn, binary+" not found", "check the binary path in config.toml")
}

// terminalChecks reads TERM, COLORTERM, NO_COLOR and, on a terminal, the size.
// These are the only environment values shown.
func terminalChecks(env Env) []Check {
	g := groupTerminal
	var out []Check

	term := env.Getenv("TERM")
	switch term {
	case "":
		out = append(out, check(g, "TERM", Warn, "not set", "set TERM, for example TERM=xterm-256color"))
	case "dumb":
		out = append(out, check(g, "TERM", Warn, "dumb: no cursor control", "use a terminal with a real TERM such as xterm-256color"))
	default:
		out = append(out, check(g, "TERM", OK, term, ""))
	}

	ct := env.Getenv("COLORTERM")
	switch ct {
	case "truecolor", "24bit":
		out = append(out, check(g, "COLORTERM", OK, ct, ""))
	case "":
		out = append(out, check(g, "COLORTERM", Info, "not set: 256 colours",
			"export COLORTERM=truecolor if the terminal supports it"))
	default:
		out = append(out, check(g, "COLORTERM", Info, ct+" (not truecolor)",
			"export COLORTERM=truecolor if the terminal supports it"))
	}

	if env.Getenv("NO_COLOR") != "" {
		out = append(out, check(g, "NO_COLOR", Info, "set: bearcub draws the mono theme", "unset NO_COLOR to get colours"))
	} else {
		out = append(out, check(g, "NO_COLOR", OK, "not set", ""))
	}

	switch {
	case !env.StdoutTTY:
		out = append(out, check(g, "terminal size", Info, "stdout is not a terminal: not checked",
			"run bearcub doctor in a terminal to check the size"))
	default:
		cols, rows, err := env.TermSize()
		switch {
		case err != nil:
			out = append(out, check(g, "terminal size", Warn, "cannot read: "+err.Error(), "resize the window and run again"))
		case cols < minCols || rows < minRows:
			out = append(out, check(g, "terminal size", Warn, fmt.Sprintf("%dx%d: below %dx%d", cols, rows, minCols, minRows),
				"enlarge the window; panes get cramped below that size"))
		default:
			out = append(out, check(g, "terminal size", OK, fmt.Sprintf("%dx%d", cols, rows), ""))
		}
	}
	return out
}

// keyringCheck asks the keyring for the probe item. ErrNotFound means the
// keyring answered; nothing is created. Any other error means it is unavailable.
func keyringCheck(env Env) Check {
	g := groupKeyring
	_, err := env.KeyringGet(ProbeService, ProbeUser)
	switch {
	case err == nil:
		return check(g, "OS keyring", OK, "reachable", "")
	case errors.Is(err, keyring.ErrNotFound):
		return check(g, "OS keyring", OK, "reachable; probe item absent, nothing read or written", "")
	default:
		return check(g, "OS keyring", Warn, "unavailable: "+err.Error(),
			`install/start gnome-keyring or KWallet, or use key = "env:VAR" presets`)
	}
}

// readOptional returns the file's bytes and whether it exists. A missing file
// is not an error. An empty path is reported as an error.
func readOptional(env Env, path string) (data []byte, present bool, err error) {
	if path == "" {
		return nil, false, errors.New("location unknown (no home directory)")
	}
	if _, err := env.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	data, err = env.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// configChecks reads config.toml, presets.toml and the canonical store. It
// returns the notify settings in force, so the notify check can use them.
// They are the defaults when config.toml is absent or invalid.
func configChecks(env Env) ([]Check, notify.Config) {
	g := groupConfig
	var out []Check
	nc := notify.Defaults()

	data, present, err := readOptional(env, env.Paths.Config)
	switch {
	case err != nil:
		out = append(out, check(g, "config.toml", Warn, "cannot read: "+err.Error(), "check the file permissions"))
	case !present:
		out = append(out, check(g, "config.toml", Info, "not present: defaults in use",
			"optional; see the Config section of README.md"))
	default:
		src := string(data)
		_, rerr := resume.Parse(src)
		cfg, nerr := notify.Parse(src)
		_, _, terr := themeAndMouse(src)
		switch {
		case rerr != nil:
			out = append(out, check(g, "config.toml", Fail, rerr.Error(), "fix the [resume] section of config.toml"))
		case nerr != nil:
			out = append(out, check(g, "config.toml", Fail, nerr.Error(), "fix the [notify] section of config.toml"))
		case terr != nil:
			out = append(out, check(g, "config.toml", Fail, terr.Error(), "fix the theme or mouse key in config.toml"))
		default:
			nc = cfg
			out = append(out, check(g, "config.toml", OK, "parses ([notify], [resume], theme, mouse)", ""))
		}
	}

	data, present, err = readOptional(env, env.Paths.Presets)
	switch {
	case err != nil:
		out = append(out, check(g, "presets.toml", Warn, "cannot read: "+err.Error(), "check the file permissions"))
	case !present:
		out = append(out, check(g, "presets.toml", Info,
			fmt.Sprintf("not present: %d built-in defaults in use", len(presets.Defaults())),
			"optional; see docs/features/api-key-presets.md"))
	default:
		list, perr := presets.Parse(string(data))
		if perr != nil {
			out = append(out, check(g, "presets.toml", Fail, perr.Error(),
				`fix presets.toml; keys never go in it, use key = "keyring" or key = "env:VAR"`))
		} else {
			out = append(out, check(g, "presets.toml", OK, fmt.Sprintf("parses: %d presets", len(list)), ""))
			for _, p := range list {
				if names := presets.EnvNames(p); len(names) > 0 {
					out = append(out, check(g, "presets.toml", Info,
						fmt.Sprintf("preset %s sets env: %s (names only)", p.Name, strings.Join(names, ", ")), ""))
				}
			}
		}
	}

	out = append(out, canonCheck(env))
	return out, nc
}

// themeAndMouse runs the app's own top-level key readers on config.toml.
func themeAndMouse(src string) (string, bool, error) {
	name, err := ui.ThemeNameFromTOML(src)
	if err != nil {
		return "", false, err
	}
	mouse, err := ui.MouseFromTOML(src)
	if err != nil {
		return "", false, err
	}
	return name, mouse, nil
}

// canonCheck loads the canonical store, which includes mcp.toml, and reports
// its counts. canon.Load errors are the loader's own, and they name a file,
// not a value.
func canonCheck(env Env) Check {
	g := groupConfig
	root := env.Paths.CanonRoot
	if root == "" {
		return check(g, "canonical store", Warn, "location unknown (no home directory)", "set HOME or XDG_CONFIG_HOME")
	}
	if _, err := env.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return check(g, "canonical store", Info, "not present yet", "run bearcub config import to create it")
	} else if err != nil {
		return check(g, "canonical store", Warn, "cannot stat: "+err.Error(), "check the directory permissions")
	}
	store, err := env.LoadCanon(root)
	if err != nil {
		return check(g, "canonical store", Fail, err.Error(), "fix the file named above in "+root)
	}
	mcp := "no mcp.toml"
	if _, err := env.Stat(filepath.Join(root, canon.FileMCP)); err == nil {
		mcp = "mcp.toml present"
	}
	return check(g, "canonical store", OK,
		fmt.Sprintf("%d prompts, %d skills, %d MCP servers, %d profiles; %s",
			len(store.Prompts), len(store.Skills), len(store.MCP), len(store.Profiles), mcp), "")
}

// notifyCheck looks for the desktop notification program only when desktop
// notifications are on: /usr/bin/osascript or notify-send on macOS, notify-send
// elsewhere. The choice is the one notify.Select makes at run time.
func notifyCheck(env Env, nc notify.Config) Check {
	g := groupNotify
	if !nc.Desktop {
		return check(g, "desktop notifier", Info, "not needed: desktop notifications are off",
			"set desktop = true in the [notify] section to use the desktop notifier")
	}
	prog, ok := notify.Select(env.GOOS, env.LookPath)
	if !ok {
		if env.GOOS == "darwin" {
			return check(g, "desktop notifier", Warn, "neither /usr/bin/osascript nor notify-send on PATH",
				"macOS: /usr/bin/osascript should exist; or set desktop = false")
		}
		return check(g, "desktop notifier", Warn, "no notify-send on PATH", "install libnotify (notify-send), or set desktop = false")
	}
	name := "notify-send"
	if prog.Backend == notify.BackendOSAScript {
		name = "osascript"
	}
	return check(g, "desktop notifier", OK, name+" at "+prog.Path, "")
}

// workspaceCheck looks at the saved-layout directory with stat only. Its mode
// says whether the owner can write, but nothing is written to test it.
func workspaceCheck(env Env) Check {
	g := groupWorkspace
	dir := env.Paths.Workspaces
	if dir == "" {
		return check(g, "saved layouts", Warn, "location unknown (no home directory)", "set HOME or XDG_CONFIG_HOME")
	}
	fi, err := env.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return check(g, "saved layouts", Info, dir+": not created yet",
			"bearcub creates it when it saves a layout on quit")
	case err != nil:
		return check(g, "saved layouts", Warn, "cannot stat "+dir+": "+err.Error(), "check the directory permissions")
	case !fi.IsDir():
		return check(g, "saved layouts", Fail, dir+" is not a directory",
			"move it aside; saved layouts cannot be written there")
	case fi.Mode().Perm()&0o200 == 0:
		return check(g, "saved layouts", Warn, dir+": owner write bit not set",
			"chmod u+w "+dir+" (stat check only; nothing was written)")
	}
	return check(g, "saved layouts", OK, dir+": owner write bit set (stat check only; nothing written)", "")
}
