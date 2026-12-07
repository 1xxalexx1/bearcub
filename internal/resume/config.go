// Package resume detects usage and rate limits in agent output and works out
// when an agent may be resumed. It is pure: no I/O except reading the config
// file in Load, and no clock (callers pass "now").
//
// Bearcub never works around a limit. It only types the configured message into
// the user's own, unmodified agent CLI, at most once per reset.
package resume

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	tomledit "github.com/npikall/toml-edit"
	"github.com/npikall/toml-edit/eval"

	"github.com/1xxalexx1/bearcub/internal/safefile"
)

// Defaults for the [resume] section.
const (
	DefaultMessage      = "continue"
	DefaultFallbackWait = 30 * time.Minute
	DefaultMaxAttempts  = 5
	DefaultJitter       = 60 * time.Second
	// MaxBackoff caps the fallback wait when no reset time is known.
	MaxBackoff = 6 * time.Hour
)

// Pattern is a user-supplied detector from [[resume.pattern]].
type Pattern struct {
	Agent string // agent name, or "*" for every agent
	Regex string
	re    *regexp.Regexp
}

// Config is the [resume] section of config.toml.
type Config struct {
	Enabled      bool
	Message      string
	FallbackWait time.Duration
	MaxAttempts  int
	Jitter       time.Duration
	Patterns     []Pattern
	// APIKeyPanes allows auto-resume on a pane launched with an API-key preset
	// (pay-per-use billing). False by default: such a pane never auto-resumes
	// unless [resume] api_key_panes = true.
	APIKeyPanes bool

	// messageSet is true when [resume] message was written in the config file.
	messageSet bool
}

// agentMessages are the resume messages an agent needs when [resume] message is
// not set. Hermes re-sends the failed turn with /retry; the others take
// "continue".
var agentMessages = map[string]string{
	"hermes": "/retry",
}

// MessageFor is the message typed into an agent to resume it. An explicit
// [resume] message (or one set in code to something other than the default)
// wins for every agent. Otherwise the agent's own default from agentMessages
// applies, and "continue" for the rest.
func (c Config) MessageFor(agent string) string {
	if c.messageSet || c.Message != DefaultMessage {
		return c.Message
	}
	if m, ok := agentMessages[agent]; ok {
		return m
	}
	return c.Message
}

// Defaults returns the built-in configuration (auto-resume off).
func Defaults() Config {
	return Config{
		Message:      DefaultMessage,
		FallbackWait: DefaultFallbackWait,
		MaxAttempts:  DefaultMaxAttempts,
		Jitter:       DefaultJitter,
	}
}

// DefaultPath is $XDG_CONFIG_HOME/bearcub/config.toml, or under ~/.config when
// XDG_CONFIG_HOME is unset or relative.
func DefaultPath() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("resume: cannot find home directory")
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "bearcub", "config.toml"), nil
}

// Load reads the [resume] section from file. A missing file gives Defaults.
func Load(file string) (Config, error) {
	data, err := safefile.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return Defaults(), nil
	}
	if err != nil {
		return Defaults(), err
	}
	return Parse(string(data))
}

// LoadDefault loads the config from DefaultPath.
func LoadDefault() (Config, error) {
	p, err := DefaultPath()
	if err != nil {
		return Defaults(), err
	}
	return Load(p)
}

var agentNameRe = regexp.MustCompile(`^(\*|[A-Za-z0-9][A-Za-z0-9._-]{0,63})$`)

// Parse decodes the [resume] section. Unknown keys are errors, so a typo is
// reported instead of ignored. Other sections are not read.
func Parse(src string) (Config, error) {
	cfg := Defaults()
	doc, err := tomledit.Parse(src)
	if err != nil {
		return Defaults(), fmt.Errorf("resume: invalid TOML: %s", parseErrText(err))
	}
	rootAny, _ := doc.Get()
	root, ok := rootAny.(*eval.Table)
	if !ok {
		return Defaults(), errors.New("resume: document root is not a table")
	}
	sec, ok := root.Get("resume")
	if !ok {
		return cfg, nil
	}
	tbl, ok := sec.(*eval.Table)
	if !ok {
		return Defaults(), errors.New("resume: [resume] must be a table")
	}
	for _, k := range tbl.Keys() {
		switch k {
		case "enabled", "message", "fallback_wait", "max_attempts", "jitter", "pattern", "api_key_panes":
		default:
			return Defaults(), fmt.Errorf("resume: unknown key %q in [resume]", k)
		}
	}
	if v, ok := tbl.Get("enabled"); ok {
		b, ok := v.(bool)
		if !ok {
			return Defaults(), errors.New("resume: enabled must be true or false")
		}
		cfg.Enabled = b
	}
	if v, ok := tbl.Get("api_key_panes"); ok {
		b, ok := v.(bool)
		if !ok {
			return Defaults(), errors.New("resume: api_key_panes must be true or false")
		}
		cfg.APIKeyPanes = b
	}
	if v, ok := tbl.Get("message"); ok {
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" || strings.ContainsAny(s, "\r\n\x1b") {
			return Defaults(), errors.New("resume: message must be one non-empty line of text")
		}
		cfg.Message = s
		cfg.messageSet = true
	}
	if d, ok, err := durField(tbl, "fallback_wait"); err != nil {
		return Defaults(), err
	} else if ok {
		if d <= 0 {
			return Defaults(), errors.New("resume: fallback_wait must be positive")
		}
		cfg.FallbackWait = d
	}
	if d, ok, err := durField(tbl, "jitter"); err != nil {
		return Defaults(), err
	} else if ok {
		cfg.Jitter = d
	}
	if v, ok := tbl.Get("max_attempts"); ok {
		n, ok := v.(int64)
		if !ok || n < 1 || n > 100 {
			return Defaults(), errors.New("resume: max_attempts must be a whole number from 1 to 100")
		}
		cfg.MaxAttempts = int(n)
	}
	if v, ok := tbl.Get("pattern"); ok {
		list, ok := v.([]any)
		if !ok {
			return Defaults(), errors.New("resume: pattern must be written as [[resume.pattern]] tables")
		}
		for i, item := range list {
			pt, ok := item.(*eval.Table)
			if !ok {
				return Defaults(), fmt.Errorf("resume: pattern #%d is not a table", i+1)
			}
			p, err := decodePattern(pt, i+1)
			if err != nil {
				return Defaults(), err
			}
			cfg.Patterns = append(cfg.Patterns, p)
		}
	}
	return cfg, nil
}

func durField(tbl *eval.Table, name string) (time.Duration, bool, error) {
	v, ok := tbl.Get(name)
	if !ok {
		return 0, false, nil
	}
	s, ok := v.(string)
	if !ok {
		return 0, true, fmt.Errorf("resume: %s must be a duration string such as \"30m\"", name)
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 || d > MaxBackoff*4 {
		return 0, true, fmt.Errorf("resume: %s %q is not a valid duration", name, s)
	}
	return d, true, nil
}

func decodePattern(tbl *eval.Table, n int) (Pattern, error) {
	label := fmt.Sprintf("pattern #%d", n)
	for _, k := range tbl.Keys() {
		if k != "agent" && k != "regex" {
			return Pattern{}, fmt.Errorf("resume: %s: unknown key %q", label, k)
		}
	}
	var p Pattern
	a, ok := tbl.Get("agent")
	if !ok {
		return Pattern{}, fmt.Errorf("resume: %s: agent is required", label)
	}
	if p.Agent, ok = a.(string); !ok || !agentNameRe.MatchString(p.Agent) {
		return Pattern{}, fmt.Errorf("resume: %s: agent must be \"*\" or an agent name", label)
	}
	r, ok := tbl.Get("regex")
	if !ok {
		return Pattern{}, fmt.Errorf("resume: %s: regex is required", label)
	}
	if p.Regex, ok = r.(string); !ok || p.Regex == "" {
		return Pattern{}, fmt.Errorf("resume: %s: regex must be a non-empty string", label)
	}
	re, err := regexp.Compile("(?i)" + p.Regex)
	if err != nil {
		return Pattern{}, fmt.Errorf("resume: %s: invalid regex: %v", label, err)
	}
	p.re = re
	return p, nil
}

// parseErrText hides the quoted source of a TOML error, which may echo config values.
func parseErrText(err error) string { _ = err; return "syntax error" }
