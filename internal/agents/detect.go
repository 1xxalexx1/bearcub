package agents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// DefaultTimeout bounds each agent's version command.
const DefaultTimeout = 3 * time.Second

// versionOutputMax caps the stdout and stderr a version command keeps, in
// bytes. Output past it is read and dropped, so the child never blocks on a
// full pipe, and a binary that floods its output costs at most this much.
const versionOutputMax = 64 << 10

// versionTextMax is the rune cap for the version text (sanitize.Short).
const versionTextMax = 120

// Reason values for Agent.Reason: why a binary could not be used.
const (
	ReasonNotFound      = "not found"
	ReasonNotExecutable = "not executable"
	ReasonIsDirectory   = "is a directory"
)

// Detector finds agents. LookPath and Run are injectable so tests can run
// without real binaries.
type Detector struct {
	Specs    []Spec
	Timeout  time.Duration
	LookPath func(file string) (string, error)
	// Run executes path with args and returns combined stdout+stderr.
	Run func(ctx context.Context, path string, args ...string) ([]byte, error)

	configErr error
}

// NewDetector returns a Detector wired to the real PATH and process runner.
// Its Specs are the built-in Registry followed by the [[agent]] entries of
// config.toml. A config problem is kept for ConfigError, and the entries that
// loaded are still detected.
func NewDetector() Detector {
	custom, err := LoadCustomDefault()
	specs := make([]Spec, 0, len(Registry)+len(custom))
	specs = append(specs, Registry...)
	specs = append(specs, custom...)
	return Detector{
		Specs:     specs,
		Timeout:   DefaultTimeout,
		LookPath:  exec.LookPath,
		Run:       runCommand,
		configErr: err,
	}
}

// ConfigError is the problem found in the [[agent]] entries when NewDetector
// loaded them, or nil. Entries that were skipped are named in it.
func (d Detector) ConfigError() error { return d.configErr }

// cappedWriter keeps the first max bytes written to it and discards the rest.
// Every write reports success, so the copy keeps draining the child's output.
type cappedWriter struct {
	buf []byte
	max int
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	if room := w.max - len(w.buf); room > 0 {
		w.buf = append(w.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// runCommand runs path and returns its stdout and stderr, at most
// versionOutputMax bytes of them. Both streams share one writer, so the
// child's output is read through a single pipe.
func runCommand(ctx context.Context, path string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	out := &cappedWriter{max: versionOutputMax}
	cmd.Stdout = out
	cmd.Stderr = out
	// The child gets its own process group, so a timeout kills what it started
	// too. WaitDelay ends the output copy even if a grandchild still holds the pipe.
	setProcessGroup(cmd)
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	return out.buf, err
}

// missingReason says why a binary that LookPath did not resolve cannot be
// used. A name on PATH is always "not found". An absolute path is checked on
// disk, so a directory or a file without an execute bit gets its own reason.
func missingReason(binary string) string {
	if !filepath.IsAbs(binary) {
		return ReasonNotFound
	}
	fi, err := os.Stat(binary)
	switch {
	case err != nil:
		return ReasonNotFound
	case fi.IsDir():
		return ReasonIsDirectory
	default:
		return ReasonNotExecutable
	}
}

// Detect resolves every spec concurrently. The result keeps Specs order.
func (d Detector) Detect(ctx context.Context) []Agent {
	results := make([]Agent, len(d.Specs))
	var wg sync.WaitGroup
	for i, spec := range d.Specs {
		wg.Add(1)
		go func(i int, spec Spec) {
			defer wg.Done()
			results[i] = d.detectOne(ctx, spec)
		}(i, spec)
	}
	wg.Wait()
	return results
}

func (d Detector) detectOne(ctx context.Context, spec Spec) Agent {
	a := Agent{Name: spec.Name, Binary: spec.Binary, ResumeArgs: spec.ResumeArgs, Args: spec.Args, Custom: spec.Custom, Family: spec.Family}
	if spec.ACPBinary != "" {
		if acpPath, err := d.LookPath(spec.ACPBinary); err == nil {
			a.ACPPath = acpPath
		}
	}
	path, err := d.LookPath(spec.Binary)
	if err != nil {
		a.Reason = missingReason(spec.Binary)
		return a
	}
	a.Path = path
	a.Found = true
	a.StreamJSON = spec.StreamJSON

	if spec.VersionArgs == nil {
		a.Version = "-"
		return a
	}

	version, err := d.version(ctx, path, spec.VersionArgs)
	if err != nil {
		a.Err = err.Error()
		return a
	}
	a.Version = version
	return a
}

var errNoOutput = errors.New("no version output")

func (d Detector) version(ctx context.Context, path string, args []string) (string, error) {
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type result struct {
		out []byte
		err error
	}
	// Buffered so the goroutine can finish even after we stop waiting.
	ch := make(chan result, 1)
	go func() {
		out, err := d.Run(ctx, path, args...)
		ch <- result{out, err}
	}()

	var r result
	select {
	case r = <-ch:
	case <-ctx.Done():
		return "", fmt.Errorf("version check timed out after %s", timeout)
	}

	if r.err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("version check timed out after %s", timeout)
		}
		return "", fmt.Errorf("version check failed: %v", r.err)
	}
	line := firstLine(r.out)
	if line == "" {
		return "", errNoOutput
	}
	return line, nil
}

// firstLine returns the first line of out that has visible text, cleaned by
// sanitize.Short. Only the bytes it is given are scanned; the caller passes
// at most versionOutputMax of them.
func firstLine(out []byte) string {
	for len(out) > 0 {
		line := out
		if i := bytes.IndexByte(out, '\n'); i >= 0 {
			line, out = out[:i], out[i+1:]
		} else {
			out = nil
		}
		if s := sanitize.Short(string(line), versionTextMax); s != "" {
			return s
		}
	}
	return ""
}
