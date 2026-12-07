// Package keycli is the `bearcub key` command line. It lists, stores, deletes
// and checks the API-key presets from SPEC §4.4 through the presets and
// secrets packages. It never calls a model API, never prints a full key, and
// never prints an agent's output or environment. Error messages never echo
// the arguments, because a user may paste a key where a name belongs.
//
// The entrypoint is Run; cmd/bearcub dispatches `bearcub key ...` to it.
package keycli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/secrets"
)

const (
	exitOK    = 0
	exitError = 1

	defaultTimeout = 10 * time.Second
	maxKeyBytes    = 8192
	envPrefix      = "env:"
)

const usageText = `usage: bearcub key <command> [args]

  list
        Show each preset, where its key comes from, and whether it is set.
        Keys are shown masked, for example sk-or-…a1b2.
  set <preset>
        Store the key for a preset whose key = "keyring". At a terminal it asks
        "Key for <preset>: " and reads the key with no echo. Otherwise it reads
        one line from stdin, so pipe or redirect it, for example:
            bearcub key set openrouter < keyfile
        Presets with key = "env:VAR" are not stored; export VAR in your shell.
  delete <preset> [--yes]
        Remove the stored key. Asks first unless --yes is given.
  test <preset>
        Check that the agent CLI starts with the preset's key in its
        environment: runs "<agent> --version" with a 10 second limit. The key
        is not sent to any API, and the agent's output is not shown.
  help
        Show this text.

Presets are read from $XDG_CONFIG_HOME/bearcub/presets.toml (default
~/.config/bearcub/presets.toml). With no file, the built-in presets are used.
`

// Env is everything the command touches from the outside. Tests fill it with
// temp files, an in-memory store and a fake PATH; the real caller fills it
// from the environment and the OS keyring.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// PresetsPath is the presets.toml file. A missing file means the defaults.
	PresetsPath string
	// Store holds the keyring secrets. The real caller passes secrets.Keyring{}.
	Store secrets.Store
	// Environ is the environment the agent would inherit (KEY=value entries).
	// PATH for `test` is read from it.
	Environ []string
	// IsTTY reports whether Stdin is a terminal. At a terminal `set` reads
	// with ReadHidden, and `delete` asks for confirmation.
	IsTTY bool
	// ReadHidden reads one line from the terminal without echo. It is used
	// only when IsTTY is true. Nil means no hidden reader, and `set` refuses.
	// The real caller uses ReadHidden(fd); tests pass a fake.
	ReadHidden func() ([]byte, error)
	// Timeout limits `test`. Zero means 10 seconds.
	Timeout time.Duration
}

var agentNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// Run executes one `bearcub key` command. args are the words after `bearcub key`.
// It returns the process exit code.
func Run(ctx context.Context, args []string, env Env) int {
	env = normalize(env)
	if len(args) == 0 {
		fmt.Fprint(env.Stderr, usageText)
		return exitError
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "help", "-h", "-help", "--help":
		fmt.Fprint(env.Stdout, usageText)
		return exitOK
	case "list":
		return cmdList(rest, env)
	case "set":
		return cmdSet(rest, env)
	case "delete":
		return cmdDelete(rest, env)
	case "test":
		return cmdTest(ctx, rest, env)
	}
	// The word is not echoed: it may be a pasted key.
	fmt.Fprintf(env.Stderr, "bearcub key: unknown command (run \"bearcub key help\")\n")
	return exitError
}

func normalize(env Env) Env {
	if env.Stdin == nil {
		env.Stdin = strings.NewReader("")
	}
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}
	if env.Stderr == nil {
		env.Stderr = io.Discard
	}
	if env.Store == nil {
		env.Store = secrets.NewMemory()
	}
	if env.Timeout <= 0 {
		env.Timeout = defaultTimeout
	}
	return env
}

func cmdList(args []string, env Env) int {
	if len(args) != 0 {
		return usageError(env, "list takes no arguments")
	}
	list, err := presets.Load(env.PresetsPath)
	if err != nil {
		return fail(env, err)
	}
	if len(list) == 0 {
		fmt.Fprintf(env.Stdout, "no presets defined in %s\n", env.PresetsPath)
		return exitOK
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PRESET\tAGENT\tKEY SOURCE\tSTATUS")
	for _, p := range list {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Name, p.Agent, keySource(p), status(env, p))
	}
	if err := tw.Flush(); err != nil {
		return fail(env, err)
	}
	for _, p := range list {
		// Names only: env values are not secret, but they are not shown here.
		if names := presets.EnvNames(p); len(names) > 0 {
			fmt.Fprintf(env.Stdout, "env for %s: %s\n", p.Name, strings.Join(names, ", "))
		}
	}
	return exitOK
}

func cmdSet(args []string, env Env) int {
	var err error
	name, code := onePositional(args, env, "set")
	if code != exitOK {
		return code
	}
	p, code := findPreset(name, env)
	if code != exitOK {
		return code
	}
	if isEnvSource(p) {
		fmt.Fprintf(env.Stderr, "bearcub key: preset %q reads its key from %s, so nothing is stored. Export %s in your shell instead.\n",
			p.Name, p.Key, envVarName(p))
		return exitError
	}
	var key string
	if env.IsTTY {
		key, err = readKeyHidden(p.Name, env)
	} else {
		key, err = readKeyLine(env.Stdin)
	}
	if err != nil {
		return fail(env, err)
	}
	mask, err := StoreKey(env.Store, p.Name, key)
	if err != nil {
		return fail(env, err)
	}
	fmt.Fprintf(env.Stdout, "stored (%s)\n", mask)
	return exitOK
}

// StoreKey checks raw (trims surrounding space, refuses empty or spaced-out
// text) and stores it for preset in store. It returns the masked form for
// display. Errors never contain raw. The CLI and the presets pane both store
// through it.
func StoreKey(store secrets.Store, preset, raw string) (string, error) {
	key, err := checkKey(raw, "the input")
	if err != nil {
		return "", err
	}
	if err := store.Set(preset, key); err != nil {
		return "", err
	}
	return presets.Mask(key), nil
}

// DeleteKey removes the stored key for preset. It reports false, with no
// error, when nothing was stored. Errors never contain a key.
func DeleteKey(store secrets.Store, preset string) (bool, error) {
	err := store.Delete(preset)
	if errors.Is(err, secrets.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func cmdDelete(args []string, env Env) int {
	var yes bool
	var pos []string
	for _, a := range args {
		switch {
		case a == "--yes" || a == "-y":
			yes = true
		case strings.HasPrefix(a, "-"):
			return usageError(env, "unknown flag for delete")
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) != 1 {
		return usageError(env, "delete needs exactly one preset name")
	}
	p, code := findPreset(pos[0], env)
	if code != exitOK {
		return code
	}
	if isEnvSource(p) {
		fmt.Fprintf(env.Stderr, "bearcub key: preset %q reads its key from %s, so there is no stored key to delete. Unset %s in your shell to change it.\n",
			p.Name, p.Key, envVarName(p))
		return exitError
	}
	if !yes {
		if !env.IsTTY {
			fmt.Fprintf(env.Stderr, "bearcub key: deleting %q needs confirmation; run again with --yes\n", p.Name)
			return exitError
		}
		fmt.Fprintf(env.Stdout, "Delete the stored key for %q? [y/N] ", p.Name)
		line, _ := bufio.NewReader(io.LimitReader(env.Stdin, maxKeyBytes)).ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes":
		default:
			fmt.Fprintln(env.Stdout, "kept.")
			return exitOK
		}
	}
	removed, err := DeleteKey(env.Store, p.Name)
	if err != nil {
		return fail(env, err)
	}
	if !removed {
		fmt.Fprintf(env.Stdout, "no key stored for %q; nothing to delete\n", p.Name)
		return exitOK
	}
	fmt.Fprintf(env.Stdout, "deleted the stored key for %q\n", p.Name)
	return exitOK
}

func cmdTest(ctx context.Context, args []string, env Env) int {
	name, code := onePositional(args, env, "test")
	if code != exitOK {
		return code
	}
	p, code := findPreset(name, env)
	if code != exitOK {
		return code
	}
	if !agentNameRe.MatchString(p.Agent) {
		fmt.Fprintf(env.Stderr, "bearcub key: preset %q: agent must be a plain command name\n", p.Name)
		return exitError
	}
	childEnv, err := presets.Resolve(p, env.Store, env.Environ)
	if err != nil {
		return fail(env, err)
	}
	bin, err := lookPath(p.Agent, env.Environ)
	if err != nil {
		fmt.Fprintf(env.Stderr, "bearcub key: agent %q is not on PATH for preset %q; install it first\n", p.Agent, p.Name)
		return exitError
	}

	runCtx, cancel := context.WithTimeout(ctx, env.Timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "--version")
	cmd.Env = childEnv
	cmd.Stdout = io.Discard // the output is not shown: an agent could echo its environment
	cmd.Stderr = io.Discard
	runErr := cmd.Run()

	switch {
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		fmt.Fprintf(env.Stderr, "failed: %s --version did not exit within %s\n", p.Agent, env.Timeout)
		return exitError
	case runErr == nil:
		fmt.Fprintf(env.Stdout, "ok: %s --version exited 0 with the key for %q in its environment (output not shown)\n", p.Agent, p.Name)
		return exitOK
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		fmt.Fprintf(env.Stderr, "failed: %s --version exited with status %d\n", p.Agent, exitErr.ExitCode())
	} else {
		fmt.Fprintf(env.Stderr, "failed: could not start %s\n", p.Agent)
	}
	return exitError
}

// onePositional requires exactly one argument: the preset name.
func onePositional(args []string, env Env, cmd string) (string, int) {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return "", usageError(env, cmd+" needs exactly one preset name")
	}
	return args[0], exitOK
}

// findPreset looks name up among the configured presets. The name is echoed
// only when it matches a real preset, so a mistyped or pasted key is not
// printed back.
func findPreset(name string, env Env) (presets.Preset, int) {
	list, err := presets.Load(env.PresetsPath)
	if err != nil {
		fmt.Fprintf(env.Stderr, "bearcub key: %v\n", err)
		return presets.Preset{}, exitError
	}
	for _, p := range list {
		if p.Name == name {
			return p, exitOK
		}
	}
	fmt.Fprintln(env.Stderr, "bearcub key: no preset has that name (run \"bearcub key list\")")
	return presets.Preset{}, exitError
}

// readKeyLine reads the first line from r and validates it as a key.
func readKeyLine(r io.Reader) (string, error) {
	br := bufio.NewReader(io.LimitReader(r, maxKeyBytes+1))
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("could not read the key from stdin")
	}
	if len(line) > maxKeyBytes {
		return "", errors.New("input is too long to be a key")
	}
	return checkKey(line, "stdin")
}

// readKeyHidden prompts on stderr and reads the key with no echo. The prompt
// names the preset, which is safe because findPreset has already matched it.
// The same validation as readKeyLine applies, so an empty line is refused.
func readKeyHidden(preset string, env Env) (string, error) {
	if env.ReadHidden == nil {
		return "", fmt.Errorf("typed entry needs a hidden reader; pipe or redirect the key instead: bearcub key set %s < keyfile", preset)
	}
	fmt.Fprintf(env.Stderr, "Key for %s: ", preset)
	secret, err := env.ReadHidden()
	fmt.Fprintln(env.Stderr)
	if err != nil {
		return "", errors.New("could not read the key from the terminal")
	}
	if len(secret) > maxKeyBytes {
		return "", errors.New("input is too long to be a key")
	}
	return checkKey(string(secret), "the terminal")
}

// checkKey trims surrounding whitespace from line and refuses an empty value,
// a value with internal whitespace, or one with a control or format character
// (an escape sequence or a bidi override hidden in a pasted key). source names
// where the input came from. Errors never include the input.
func checkKey(line, source string) (string, error) {
	key := strings.TrimSpace(line)
	if key == "" {
		return "", fmt.Errorf("no key from %s; the key was empty", source)
	}
	if !utf8.ValidString(key) {
		return "", fmt.Errorf("the key from %s is not valid UTF-8; check what you entered", source)
	}
	for _, r := range key {
		if unicode.IsSpace(r) {
			return "", fmt.Errorf("the key from %s contains spaces; check what you entered", source)
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", fmt.Errorf("the key from %s contains control or invisible characters; check what you entered", source)
		}
	}
	return key, nil
}

// status describes whether a preset's key is available, without the key.
func status(env Env, p presets.Preset) string {
	if isEnvSource(p) {
		v, ok := envValue(env.Environ, envVarName(p))
		if !ok || v == "" {
			return "env var missing"
		}
		return "set (" + presets.Mask(v) + ")"
	}
	v, err := env.Store.Get(p.Name)
	switch {
	case errors.Is(err, secrets.ErrNotFound):
		return "not set"
	case err != nil:
		return "keyring unavailable"
	case v == "":
		return "not set"
	}
	return "set (" + presets.Mask(v) + ")"
}

func keySource(p presets.Preset) string {
	if isEnvSource(p) {
		return p.Key
	}
	return presets.KeyKeyring
}

func isEnvSource(p presets.Preset) bool {
	return strings.HasPrefix(p.Key, envPrefix)
}

func envVarName(p presets.Preset) string {
	return strings.TrimPrefix(p.Key, envPrefix)
}

// envValue returns the last entry for name in environ, matching os/exec.
func envValue(environ []string, name string) (string, bool) {
	prefix := name + "="
	val, found := "", false
	for _, kv := range environ {
		if strings.HasPrefix(kv, prefix) {
			val, found = kv[len(prefix):], true
		}
	}
	return val, found
}

// lookPath finds name in the PATH from environ. Empty PATH entries are
// skipped, so the current directory is never searched.
func lookPath(name string, environ []string) (string, error) {
	path, _ := envValue(environ, "PATH")
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		full := filepath.Join(dir, name)
		info, err := os.Stat(full)
		if err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return full, nil
		}
	}
	return "", exec.ErrNotFound
}

func usageError(env Env, msg string) int {
	fmt.Fprintf(env.Stderr, "bearcub key: %s\n\n%s", msg, usageText)
	return exitError
}

// fail prints err. Errors from presets, secrets and keycli carry no secret
// values, so they are safe to print as they are.
func fail(env Env, err error) int {
	fmt.Fprintf(env.Stderr, "bearcub key: %v\n", err)
	return exitError
}
