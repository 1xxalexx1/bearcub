// Package limitcli is the `bearcub limit-check` command line. It reads captured
// agent text (a screen capture or a message) and reports what bearcub's limit
// detection would do with it. It launches nothing and types nothing. The rules
// are the shared ones: internal/limitscreen for the screen, internal/resume for
// the text. Run is pure apart from the reader and writers in Env.
package limitcli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/limitscreen"
	"github.com/1xxalexx1/bearcub/internal/resume"
	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// MaxInput is the largest input accepted, in bytes (1 MiB).
const MaxInput = 1 << 20

// Exit codes. 0 is a successful analysis that found no resumable limit (or
// any limit without --exit-code). 1 is a read error, 2 a usage error.
const (
	exitOK    = 0
	exitRead  = 1
	exitUsage = 2
	// exitLimit and exitSpend are returned only with --exit-code.
	exitLimit = 3
	exitSpend = 4
)

const usage = `usage: bearcub limit-check --agent NAME [--mode pty|message|error] [--now RFC3339]
                         [--tz NAME] [--turn FILE] [--verbose] [--exit-code] [FILE]

Reads captured agent text (FILE, or stdin when FILE is omitted or "-") and
reports what bearcub's limit detection would do with it. Nothing is launched.

  --agent NAME   built-in agent (claude, codex, vibe, hermes, ...) or a custom
                 [[agent]] name from config.toml (its family applies)
  --mode MODE    pty (default): a screen capture, e.g. tmux capture-pane -p
                 message: the final chat message of a turn (hermes only)
                 error: a chat or ACP error text
  --width N      pty mode: the pane width the capture was drawn at, in cells.
                 A row exactly N cells wide is read as wrapped into the next
                 row, so a limit phrase the pane cut in two keeps its reset
                 time. Without it no row is joined. A capture taken with
                 tmux capture-pane -J (which joins wrapped rows) needs no width.
  --now TIME     reference time, RFC3339 (default: the current time)
  --tz NAME      zone the clock-only resets ("resets 3pm") are read in, an
                 IANA name such as Europe/Bratislava (default: local time)
  --turn FILE    message or error mode: the rest of the chat turn's agent text,
                 so a spend line earlier in the turn is seen as the UI sees it
  --verbose      list every line considered and why it was rejected
  --exit-code    exit 3 when a resumable limit is found, 4 for a spend cap,
                 0 when none is found (default: 0 on any successful analysis)
`

// Env is what Run reads from and writes to, and the loaded configuration.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Config is the [resume] section; ConfigErr is why it was not loaded (the
	// built-in defaults are used then, as the UI does, and the error is warned).
	Config    resume.Config
	ConfigErr error
	// Custom is the [[agent]] list from config.toml; CustomErr is a problem with it.
	Custom    []agents.Spec
	CustomErr error
	Now       func() time.Time
}

// Run executes `bearcub limit-check args...` and returns the exit code.
func Run(args []string, env Env) int {
	w := &writer{out: env.Stdout, err: env.Stderr}
	opts, code := parseArgs(args, w)
	if code != exitOK || opts == nil {
		return code
	}
	if env.ConfigErr != nil {
		w.errln("bearcub limit-check: config.toml [resume] not used, built-in rules apply: " + sanitize.Chrome(env.ConfigErr.Error()))
	}
	if env.CustomErr != nil {
		w.errln("bearcub limit-check: [[agent]] entries: " + sanitize.Chrome(env.CustomErr.Error()))
	}
	family, ok := resolveAgent(opts.agent, env.Custom)
	if !ok {
		w.errln("bearcub limit-check: unknown agent " + sanitize.Redact(sanitize.Chrome(opts.agent)) + " (a built-in name or a [[agent]] name)")
		w.usageHint()
		return exitUsage
	}
	// The reference time is read in opts.loc (local time, or --tz), the zone
	// the UI reads a clock-only reset in.
	ref := env.Now()
	if opts.now != nil {
		ref = *opts.now
	}
	ref = ref.In(opts.loc)
	data, err := readInput(opts.file, env.Stdin)
	if err != nil {
		w.errln("bearcub limit-check: " + err.Error())
		return exitRead
	}
	text := sanitize.Text(overwriteCR(string(data)))
	var turn string
	if opts.turn != "" {
		td, err := readInput(opts.turn, nil)
		if err != nil {
			w.errln("bearcub limit-check: --turn: " + err.Error())
			return exitRead
		}
		turn = sanitize.Text(overwriteCR(string(td)))
	}
	res := analyze(opts.mode, env.Config, family, opts.agent, turn, text, opts.width, ref, opts.verbose)
	if opts.mode != "pty" && opts.turn == "" {
		res.notes = append(res.notes, "spend earlier in the turn is not checked (use --turn)")
	}
	res.print(w, opts.verbose)
	if w.failed != nil {
		return exitRead
	}
	if opts.exitCode {
		return res.exitCode()
	}
	return exitOK
}

type options struct {
	agent    string
	mode     string
	width    int
	now      *time.Time
	loc      *time.Location
	turn     string
	verbose  bool
	exitCode bool
	file     string
}

// parseArgs reads the flags and the optional FILE. Flags may come before or
// after FILE. It returns nil options with a code when the run must stop.
func parseArgs(args []string, w *writer) (*options, int) {
	fs := flag.NewFlagSet("bearcub limit-check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	agent := fs.String("agent", "", "agent name")
	mode := fs.String("mode", "pty", "pty, message or error")
	nowFlag := fs.String("now", "", "reference time, RFC3339")
	tzFlag := fs.String("tz", "", "IANA zone for clock-only resets")
	turnFlag := fs.String("turn", "", "file with the rest of the chat turn's agent text")
	widthFlag := fs.Int("width", 0, "pty mode: pane width in cells; a row exactly this wide is read as wrapped")
	verbose := fs.Bool("verbose", false, "list every line considered")
	exitCode := fs.Bool("exit-code", false, "exit 3 for a resumable limit, 4 for a spend cap")
	var positional []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(w.out, usage)
				return nil, exitOK
			}
			w.errln("bearcub limit-check: " + err.Error())
			w.usageHint()
			return nil, exitUsage
		}
		if fs.NArg() == 0 {
			break
		}
		positional = append(positional, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(positional) > 1 {
		w.errln("bearcub limit-check: at most one FILE")
		w.usageHint()
		return nil, exitUsage
	}
	if *agent == "" {
		w.errln("bearcub limit-check: --agent is required")
		w.usageHint()
		return nil, exitUsage
	}
	switch *mode {
	case "pty", "message", "error":
	default:
		w.errln("bearcub limit-check: --mode must be pty, message or error")
		w.usageHint()
		return nil, exitUsage
	}
	if *widthFlag < 0 || (*widthFlag > 0 && *mode != "pty") {
		w.errln("bearcub limit-check: --width must be 0 or more, and applies to --mode pty")
		w.usageHint()
		return nil, exitUsage
	}
	opts := &options{agent: *agent, mode: *mode, width: *widthFlag, verbose: *verbose, exitCode: *exitCode, loc: time.Local}
	if *nowFlag != "" {
		t, err := time.Parse(time.RFC3339, *nowFlag)
		if err != nil {
			w.errln("bearcub limit-check: --now must be RFC3339, such as 2026-11-30T17:00:00Z")
			w.usageHint()
			return nil, exitUsage
		}
		opts.now = &t
	}
	if *tzFlag != "" {
		loc, err := time.LoadLocation(*tzFlag)
		if err != nil {
			w.errln("bearcub limit-check: --tz must be an IANA zone name, such as Europe/Bratislava")
			w.usageHint()
			return nil, exitUsage
		}
		opts.loc = loc
	}
	if *turnFlag != "" {
		if *turnFlag == "-" {
			w.errln("bearcub limit-check: --turn needs a file, not stdin")
			w.usageHint()
			return nil, exitUsage
		}
		if *mode == "pty" {
			w.errln("bearcub limit-check: --turn applies to --mode message or error")
			w.usageHint()
			return nil, exitUsage
		}
		opts.turn = *turnFlag
	}
	if len(positional) == 1 {
		opts.file = positional[0]
	}
	return opts, exitOK
}

// resolveAgent returns the family the limit rules are read by for agent name.
// A built-in name is its own family. Otherwise the [[agent]] entry of that name
// is used, read the way the UI reads a custom pane (agents.Agent with Custom
// set, limitscreen.ResumeFamily). Nothing is detected or run.
func resolveAgent(name string, custom []agents.Spec) (string, bool) {
	if agents.IsBuiltin(name) {
		return name, true
	}
	for _, s := range custom {
		if s.Name == name {
			a := agents.Agent{Name: s.Name, Binary: s.Binary, Family: s.Family, Custom: true}
			return limitscreen.ResumeFamily(a), true
		}
	}
	return "", false
}

// readInput reads FILE (or stdin for "" and "-") up to MaxInput bytes. More
// than that is an error, not a truncated read.
func readInput(file string, stdin io.Reader) ([]byte, error) {
	var r io.Reader = stdin
	if file != "" && file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return nil, errors.New("cannot open the input file")
		}
		defer f.Close()
		r = f
	}
	if r == nil {
		return nil, errors.New("no input")
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxInput+1))
	if err != nil {
		return nil, errors.New("cannot read the input")
	}
	if len(data) > MaxInput {
		return nil, fmt.Errorf("input is larger than %d bytes (1 MiB)", MaxInput)
	}
	return data, nil
}

// writer keeps the first write error, so the output code stays linear.
type writer struct {
	out, err io.Writer
	failed   error
}

func (w *writer) println(s string) {
	if w.failed != nil {
		return
	}
	if _, err := fmt.Fprintln(w.out, s); err != nil {
		w.failed = err
	}
}

func (w *writer) errln(s string) {
	if w.err == nil {
		return
	}
	_, _ = fmt.Fprintln(w.err, s)
}

func (w *writer) usageHint() {
	w.errln(`run "bearcub limit-check --help" for usage`)
}

// overwriteCR reads a raw capture the way a terminal shows it. A bare CR
// returns the cursor to column 0 and the text after it overwrites the characters
// already on the line in place, so "Loooong\rshort" is "shortng" (a spinner that
// redraws its frame stays one line). A CR before a line feed ("\r\n", or the
// "\r\r\n" of a Codex cell) is only the line end: it erases nothing. Used on the
// input only; the shared text rules (sanitize.Text) turn a bare CR into a line
// feed.
func overwriteCR(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = overwriteLine(strings.TrimSuffix(l, "\r"))
	}
	return strings.Join(lines, "\n")
}

// overwriteLine applies the CRs of one line (without its line end) to it: each
// rune is written at the cursor, which a CR sends back to column 0.
func overwriteLine(l string) string {
	var out []rune
	pos := 0
	for _, r := range l {
		if r == '\r' {
			pos = 0
			continue
		}
		if pos < len(out) {
			out[pos] = r
		} else {
			out = append(out, r)
		}
		pos++
	}
	return string(out)
}
