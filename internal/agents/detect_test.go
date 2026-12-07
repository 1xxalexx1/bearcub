package agents

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fakeLookPath(present map[string]string) func(string) (string, error) {
	return func(file string) (string, error) {
		if p, ok := present[file]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}
}

func byName(t *testing.T, list []Agent, name string) Agent {
	t.Helper()
	for _, a := range list {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("agent %q missing from result", name)
	return Agent{}
}

func TestDetectFound(t *testing.T) {
	d := Detector{
		Specs:    []Spec{{Name: "claude", Binary: "claude", VersionArgs: []string{"--version"}}},
		Timeout:  time.Second,
		LookPath: fakeLookPath(map[string]string{"claude": "/fake/bin/claude"}),
		Run: func(ctx context.Context, path string, args ...string) ([]byte, error) {
			if path != "/fake/bin/claude" || len(args) != 1 || args[0] != "--version" {
				t.Errorf("unexpected call %s %v", path, args)
			}
			return []byte("2.1.332 (Claude Code)\n"), nil
		},
	}
	a := byName(t, d.Detect(context.Background()), "claude")
	want := Agent{Name: "claude", Binary: "claude", Path: "/fake/bin/claude", Version: "2.1.332 (Claude Code)", Found: true}
	if !reflect.DeepEqual(a, want) {
		t.Fatalf("got %+v, want %+v", a, want)
	}
}

func TestDetectMissingSkipsVersionCall(t *testing.T) {
	called := false
	d := Detector{
		Specs:    []Spec{{Name: "codex", Binary: "codex", VersionArgs: []string{"--version"}}},
		Timeout:  time.Second,
		LookPath: fakeLookPath(nil),
		Run: func(ctx context.Context, path string, args ...string) ([]byte, error) {
			called = true
			return nil, nil
		},
	}
	a := byName(t, d.Detect(context.Background()), "codex")
	if a.Found || a.Path != "" || a.Version != "" || a.Err != "" {
		t.Fatalf("missing agent should be empty apart from name/binary, got %+v", a)
	}
	if called {
		t.Fatal("version command must not run for a missing binary")
	}
}

func TestDetectVersionError(t *testing.T) {
	d := Detector{
		Specs:    []Spec{{Name: "hermes", Binary: "hermes", VersionArgs: []string{"--version"}}},
		Timeout:  time.Second,
		LookPath: fakeLookPath(map[string]string{"hermes": "/fake/bin/hermes"}),
		Run: func(ctx context.Context, path string, args ...string) ([]byte, error) {
			return []byte("boom\n"), errors.New("exit status 2")
		},
	}
	a := byName(t, d.Detect(context.Background()), "hermes")
	if !a.Found {
		t.Fatal("binary exists, so Found must be true even when version fails")
	}
	if a.Version != "" || !strings.Contains(a.Err, "exit status 2") {
		t.Fatalf("expected version error, got version=%q err=%q", a.Version, a.Err)
	}
}

func TestDetectVersionTimeout(t *testing.T) {
	d := Detector{
		Specs:    []Spec{{Name: "gemini", Binary: "gemini", VersionArgs: []string{"--version"}}},
		Timeout:  50 * time.Millisecond,
		LookPath: fakeLookPath(map[string]string{"gemini": "/fake/bin/gemini"}),
		Run: func(ctx context.Context, path string, args ...string) ([]byte, error) {
			<-ctx.Done() // hang until the detector gives up
			return nil, ctx.Err()
		},
	}
	start := time.Now()
	a := byName(t, d.Detect(context.Background()), "gemini")
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout not enforced, took %s", elapsed)
	}
	if !a.Found || !strings.Contains(a.Err, "timed out") {
		t.Fatalf("expected timeout error with Found=true, got %+v", a)
	}
}

func TestDetectFirstLineTrimming(t *testing.T) {
	d := Detector{
		Specs:    []Spec{{Name: "opencode", Binary: "opencode", VersionArgs: []string{"--version"}}},
		Timeout:  time.Second,
		LookPath: fakeLookPath(map[string]string{"opencode": "/fake/bin/opencode"}),
		Run: func(ctx context.Context, path string, args ...string) ([]byte, error) {
			return []byte("\n\n   1.4.2   \nsecond line\n"), nil
		},
	}
	a := byName(t, d.Detect(context.Background()), "opencode")
	if a.Version != "1.4.2" {
		t.Fatalf("version = %q, want %q", a.Version, "1.4.2")
	}
}

func TestDetectEmptyOutput(t *testing.T) {
	d := Detector{
		Specs:    []Spec{{Name: "agy", Binary: "agy", VersionArgs: []string{"--version"}}},
		Timeout:  time.Second,
		LookPath: fakeLookPath(map[string]string{"agy": "/fake/bin/agy"}),
		Run: func(ctx context.Context, path string, args ...string) ([]byte, error) {
			return []byte(" \n\t\n"), nil
		},
	}
	a := byName(t, d.Detect(context.Background()), "agy")
	if a.Version != "" || a.Err == "" {
		t.Fatalf("empty output should set Err, got %+v", a)
	}
}

func TestDetectVibeACPNoVersionCall(t *testing.T) {
	called := false
	d := Detector{
		Specs:    []Spec{{Name: "vibe-acp", Binary: "vibe-acp"}},
		Timeout:  time.Second,
		LookPath: fakeLookPath(map[string]string{"vibe-acp": "/fake/bin/vibe-acp"}),
		Run: func(ctx context.Context, path string, args ...string) ([]byte, error) {
			called = true
			return nil, nil
		},
	}
	a := byName(t, d.Detect(context.Background()), "vibe-acp")
	if !a.Found || a.Version != "-" || a.Err != "" {
		t.Fatalf("vibe-acp should be found with version \"-\", got %+v", a)
	}
	if called {
		t.Fatal("vibe-acp must not get a version call")
	}
}

func TestDetectKeepsSpecOrder(t *testing.T) {
	specs := []Spec{
		{Name: "a", Binary: "a"},
		{Name: "b", Binary: "b"},
		{Name: "c", Binary: "c"},
	}
	d := Detector{Specs: specs, LookPath: fakeLookPath(nil)}
	got := d.Detect(context.Background())
	for i, s := range specs {
		if got[i].Name != s.Name {
			t.Fatalf("position %d = %q, want %q", i, got[i].Name, s.Name)
		}
	}
}

// writeScript writes an executable shell script in a new temp dir and returns
// its path.
func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-agent")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A binary that writes without end must not fill memory: runCommand keeps at
// most 64 KiB, drops the rest, and returns when the timeout stops the child.
func TestRunCommandCapsCapturedOutput(t *testing.T) {
	const wantCap = 64 << 10
	script := writeScript(t, "exec yes")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	out, _ := runCommand(ctx, script, "--version")
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("runCommand returned after %s; the child was not stopped", elapsed)
	}
	if len(out) > wantCap {
		t.Fatalf("captured %d bytes, want at most %d", len(out), wantCap)
	}
	if len(out) != wantCap {
		t.Fatalf("captured %d bytes, want the cap filled (%d)", len(out), wantCap)
	}
}

// The version of a binary that prints a line and then floods is still that line.
func TestDetectFloodingBinaryStillGetsVersion(t *testing.T) {
	script := writeScript(t, "echo 2.5.0; yes | head -c 8000000")
	d := Detector{
		Specs:    []Spec{{Name: "flood", Binary: "flood", VersionArgs: []string{"--version"}}},
		Timeout:  5 * time.Second,
		LookPath: fakeLookPath(map[string]string{"flood": script}),
		Run:      runCommand,
	}
	a := byName(t, d.Detect(context.Background()), "flood")
	if a.Version != "2.5.0" || a.Err != "" {
		t.Fatalf("got version %q err %q, want 2.5.0", a.Version, a.Err)
	}
}

// OSC 52 from a version command must not reach Version: no ESC, BEL or C1.
func TestVersionIsSanitized(t *testing.T) {
	script := writeScript(t, `printf '\033]52;c;ZXZpbA==\007 1.2.3\n'`)
	d := Detector{
		Specs:    []Spec{{Name: "evil", Binary: "evil", VersionArgs: []string{"--version"}}},
		Timeout:  time.Second,
		LookPath: fakeLookPath(map[string]string{"evil": script}),
		Run:      runCommand,
	}
	a := byName(t, d.Detect(context.Background()), "evil")
	if !strings.Contains(a.Version, "1.2.3") {
		t.Fatalf("version %q lost its text", a.Version)
	}
	for _, r := range a.Version {
		if r == 0x1b || r == 0x07 || (r >= 0x80 && r <= 0x9f) {
			t.Fatalf("version %q holds control rune %U", a.Version, r)
		}
	}
}

// An absolute path that exists but cannot be run, or is a directory, gets its
// own reason; a missing one and a name on PATH are "not found".
func TestAbsoluteBinaryReasons(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	d := Detector{
		Specs: []Spec{
			{Name: "plain", Binary: plain},
			{Name: "dir", Binary: sub},
			{Name: "gone", Binary: filepath.Join(dir, "nope")},
			{Name: "onpath", Binary: "no-such-bearcub-agent-binary"},
		},
		Timeout:  time.Second,
		LookPath: exec.LookPath,
	}
	list := d.Detect(context.Background())
	want := map[string]string{
		"plain":  ReasonNotExecutable,
		"dir":    ReasonIsDirectory,
		"gone":   ReasonNotFound,
		"onpath": ReasonNotFound,
	}
	for name, reason := range want {
		if a := byName(t, list, name); a.Found || a.Reason != reason {
			t.Errorf("%s: Found=%v Reason=%q, want Found=false Reason=%q", name, a.Found, a.Reason, reason)
		}
	}
}
