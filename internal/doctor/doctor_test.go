//go:build unix

package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/canon"
	"github.com/1xxalexx1/bearcub/internal/notify"
)

// fakeFile is one entry of fakeFS.
type fakeFile struct {
	data string
	dir  bool
	mode fs.FileMode
}

// fakeFS is an in-memory file system with Stat and ReadFile only, as the
// checks use them. A missing name is fs.ErrNotExist.
type fakeFS map[string]fakeFile

func (f fakeFS) Stat(name string) (fs.FileInfo, error) {
	ff, ok := f[name]
	if !ok {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	mode := ff.mode
	if mode == 0 {
		mode = 0o644
	}
	if ff.dir {
		mode |= fs.ModeDir
	}
	return fakeInfo{name: filepath.Base(name), mode: mode}, nil
}

func (f fakeFS) ReadFile(name string) ([]byte, error) {
	ff, ok := f[name]
	if !ok || ff.dir {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return []byte(ff.data), nil
}

type fakeInfo struct {
	name string
	mode fs.FileMode
}

func (i fakeInfo) Name() string       { return i.name }
func (i fakeInfo) Size() int64        { return 0 }
func (i fakeInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fakeInfo) Sys() any           { return nil }

const (
	cfgDir   = "/cfg/bearcub"
	cfgFile  = cfgDir + "/config.toml"
	presFile = cfgDir + "/presets.toml"
	canonDir = cfgDir + "/store"
	wsDir    = cfgDir + "/workspaces"
)

// fakeHost is a healthy machine: the registry agents found, a truecolor
// terminal, a reachable keyring (probe absent), a directory layout with no
// config files and a writable workspace directory. Tests change one piece.
type fakeHost struct {
	env      Env
	files    fakeFS
	probes   []string // service/user pairs asked of the keyring
	keyErr   error
	pathsOK  map[string]bool // binaries found on PATH
	runOut   string
	runErr   error
	canonErr error
}

func healthy(t *testing.T) *fakeHost {
	t.Helper()
	h := &fakeHost{
		files: fakeFS{
			"/cfg":   {dir: true},
			cfgDir:   {dir: true},
			canonDir: {dir: true},
			wsDir:    {dir: true, mode: 0o755},
		},
		pathsOK: map[string]bool{"claude": true, "vibe": true, "vibe-acp": true, "bare": true},
		runOut:  "1.2.3\n",
		keyErr:  keyring.ErrNotFound,
	}
	env := Env{
		Detector: agents.Detector{
			Specs: []agents.Spec{
				{Name: "claude", Binary: "claude", VersionArgs: []string{"--version"}, StreamJSON: true},
				{Name: "vibe", Binary: "vibe", VersionArgs: []string{"--version"}, ACPBinary: "vibe-acp"},
				{Name: "codex", Binary: "codex", VersionArgs: []string{"--version"}},
				{Name: "bare", Binary: "bare"},
			},
			Timeout: time.Second,
		},
		Getenv: fakeEnv(map[string]string{
			"TERM":               "xterm-256color",
			"COLORTERM":          "truecolor",
			"OPENROUTER_API_KEY": "sk-or-SECRETVALUE",
		}),
		TermSize: func() (int, int, error) { return 120, 40, nil },
		GOOS:     "linux",
		Paths: Paths{
			Config:     cfgFile,
			Presets:    presFile,
			CanonRoot:  canonDir,
			Workspaces: wsDir,
		},
	}
	env.LookPath = func(file string) (string, error) {
		if h.pathsOK[file] {
			if strings.HasPrefix(file, "/") {
				return file, nil
			}
			return "/usr/bin/" + file, nil
		}
		return "", exec.ErrNotFound
	}
	env.Detector.LookPath = env.LookPath
	env.Detector.Run = func(_ context.Context, path string, _ ...string) ([]byte, error) {
		if h.runErr != nil {
			return nil, h.runErr
		}
		return []byte(h.runOut), nil
	}
	env.KeyringGet = func(service, user string) (string, error) {
		h.probes = append(h.probes, service+"/"+user)
		return "", h.keyErr
	}
	env.LoadCanon = func(root string) (canon.Store, error) {
		if h.canonErr != nil {
			return canon.Store{}, h.canonErr
		}
		return canon.Store{Root: root, Prompts: map[string]string{"p": "x"}, MCP: map[string]canon.MCPServer{}}, nil
	}
	h.env = env
	return h
}

// fakeEnv returns a Getenv over a fixed map.
func fakeEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// bind wires the fake file system into the env. Call it after editing files.
func (h *fakeHost) bind() Env {
	e := h.env
	e.Stat = h.files.Stat
	e.ReadFile = h.files.ReadFile
	return e
}

func (h *fakeHost) run(t *testing.T) Report {
	t.Helper()
	return Run(context.Background(), h.bind())
}

// find returns the check with that name, failing the test when it is absent.
func find(t *testing.T, r Report, name string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no check named %q in %+v", name, r.Checks)
	return Check{}
}

func wantStatus(t *testing.T, r Report, name string, st Status) Check {
	t.Helper()
	c := find(t, r, name)
	if c.Status != st {
		t.Fatalf("%s: status %s, want %s (detail %q)", name, c.Status, st, c.Detail)
	}
	return c
}

func TestAgentChecksFoundVersionAndEntrypoints(t *testing.T) {
	h := healthy(t)
	r := h.run(t)
	c := wantStatus(t, r, "claude", OK)
	if !strings.Contains(c.Detail, "1.2.3") || !strings.Contains(c.Detail, "/usr/bin/claude") {
		t.Fatalf("claude detail %q lacks version and path", c.Detail)
	}
	wantStatus(t, r, "claude stream-json", OK)
	wantStatus(t, r, "vibe ACP entrypoint", OK)
	wantStatus(t, r, "bare", OK)
}

func TestAgentChecksMissingAndBroken(t *testing.T) {
	h := healthy(t)
	h.pathsOK = map[string]bool{"vibe": true} // no claude, no vibe-acp
	r := h.run(t)
	c := wantStatus(t, r, "claude", Warn)
	if c.Hint == "" {
		t.Fatal("missing agent has no fix hint")
	}
	wantStatus(t, r, "claude stream-json", Info)
	wantStatus(t, r, "vibe ACP entrypoint", Warn)
	wantStatus(t, r, "codex", Warn)

	h = healthy(t)
	h.runErr = errors.New("exit status 1")
	r = h.run(t)
	c = wantStatus(t, r, "claude", Warn)
	if !strings.Contains(c.Detail, "version check failed") {
		t.Fatalf("broken version detail %q", c.Detail)
	}
}

func TestAgentACPSkippedWhenAgentMissing(t *testing.T) {
	h := healthy(t)
	h.pathsOK = map[string]bool{"vibe-acp": true}
	r := h.run(t)
	wantStatus(t, r, "vibe ACP entrypoint", Info)
}

func TestTerminalChecks(t *testing.T) {
	cases := []struct {
		name  string
		env   map[string]string
		tty   bool
		size  func() (int, int, error)
		check string
		want  Status
	}{
		{"TERM unset", map[string]string{"COLORTERM": "truecolor"}, false, nil, "TERM", Warn},
		{"TERM dumb", map[string]string{"TERM": "dumb"}, false, nil, "TERM", Warn},
		{"TERM set", map[string]string{"TERM": "xterm"}, false, nil, "TERM", OK},
		{"COLORTERM truecolor", map[string]string{"COLORTERM": "truecolor"}, false, nil, "COLORTERM", OK},
		{"COLORTERM 24bit", map[string]string{"COLORTERM": "24bit"}, false, nil, "COLORTERM", OK},
		{"COLORTERM unset", map[string]string{}, false, nil, "COLORTERM", Info},
		{"COLORTERM other", map[string]string{"COLORTERM": "yes"}, false, nil, "COLORTERM", Info},
		{"NO_COLOR set", map[string]string{"NO_COLOR": "1"}, false, nil, "NO_COLOR", Info},
		{"NO_COLOR unset", map[string]string{}, false, nil, "NO_COLOR", OK},
		{"size not a tty", map[string]string{}, false, nil, "terminal size", Info},
		{"size ok", map[string]string{}, true, func() (int, int, error) { return 100, 30, nil }, "terminal size", OK},
		{"size small", map[string]string{}, true, func() (int, int, error) { return 60, 20, nil }, "terminal size", Warn},
		{"size error", map[string]string{}, true, func() (int, int, error) { return 0, 0, errors.New("ioctl") }, "terminal size", Warn},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := healthy(t)
			env := tc.env
			h.env.Getenv = fakeEnv(env)
			h.env.StdoutTTY = tc.tty
			h.env.TermSize = tc.size
			r := h.run(t)
			wantStatus(t, r, tc.check, tc.want)
		})
	}
}

func TestKeyringProbeNeverUsesARealSecret(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want Status
	}{
		{"not found means reachable", keyring.ErrNotFound, OK},
		{"no error means reachable", nil, OK},
		{"other error means unavailable", errors.New("no session bus"), Warn},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := healthy(t)
			h.keyErr = tc.err
			r := h.run(t)
			c := wantStatus(t, r, "OS keyring", tc.want)
			if len(h.probes) != 1 || h.probes[0] != ProbeService+"/"+ProbeUser {
				t.Fatalf("keyring asked for %v, want only the probe item", h.probes)
			}
			if tc.want == Warn && c.Hint != `install/start gnome-keyring or KWallet, or use key = "env:VAR" presets` {
				t.Fatalf("keyring hint %q", c.Hint)
			}
		})
	}
}

func TestConfigTOMLChecks(t *testing.T) {
	cases := []struct {
		name  string
		src   string
		want  Status
		notif bool
	}{
		{"valid", "theme = \"light\"\nmouse = true\n[notify]\ndesktop = false\n", OK, false},
		{"invalid TOML", "theme = \n", Fail, false},
		{"unknown resume key", "[resume]\nbogus = 1\n", Fail, false},
		{"bad notify value", "[notify]\nquiet_seconds = -4\n", Fail, false},
		{"bad theme type", "theme = 5\n", Fail, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := healthy(t)
			h.files[cfgFile] = fakeFile{data: tc.src}
			r := h.run(t)
			wantStatus(t, r, "config.toml", tc.want)
		})
	}

	h := healthy(t)
	r := h.run(t)
	wantStatus(t, r, "config.toml", Info)

	h = healthy(t)
	h.env.Paths.Config = ""
	r = h.run(t)
	wantStatus(t, r, "config.toml", Warn)
}

func TestPresetsChecks(t *testing.T) {
	h := healthy(t)
	r := h.run(t)
	c := wantStatus(t, r, "presets.toml", Info)
	if !strings.Contains(c.Detail, "3 built-in defaults") {
		t.Fatalf("missing presets detail %q", c.Detail)
	}

	h = healthy(t)
	h.files[presFile] = fakeFile{data: "[[preset]]\nname = \"ok\"\nagent = \"vibe\"\nkey_env = \"OR_KEY\"\nkey = \"env:OR_KEY\"\n"}
	r = h.run(t)
	wantStatus(t, r, "presets.toml", OK)

	// A pasted secret must fail the check without being echoed.
	h = healthy(t)
	h.files[presFile] = fakeFile{data: "[[preset]]\nname = \"x\"\nagent = \"vibe\"\nkey_env = \"OR_KEY\"\nkey = \"sk-SECRET123\"\n"}
	r = h.run(t)
	c = wantStatus(t, r, "presets.toml", Fail)
	if strings.Contains(c.Detail, "SECRET123") || strings.Contains(c.Hint, "SECRET123") {
		t.Fatalf("presets failure echoed a secret: %+v", c)
	}
}

func TestPresetEnvNamesShownNotValues(t *testing.T) {
	const extraValue = "https://openrouter.ai/api"
	h := healthy(t)
	h.files[presFile] = fakeFile{data: "[[preset]]\nname = \"cr\"\nagent = \"claude\"\nkey_env = \"ANTHROPIC_AUTH_TOKEN\"\nkey = \"keyring\"\nenv = { ANTHROPIC_BASE_URL = \"" + extraValue + "\" }\n"}
	r := h.run(t)
	found := false
	for _, c := range r.Checks {
		if c.Name != "presets.toml" || !strings.Contains(c.Detail, "env") {
			continue
		}
		found = true
		if !strings.Contains(c.Detail, "ANTHROPIC_BASE_URL") || strings.Contains(c.Detail, extraValue) {
			t.Fatalf("env detail should name the variable and not its value: %+v", c)
		}
	}
	if !found {
		t.Fatalf("no env line for presets.toml in %+v", r.Checks)
	}
}

func TestCanonicalStoreChecks(t *testing.T) {
	h := healthy(t)
	delete(h.files, canonDir)
	wantStatus(t, h.run(t), "canonical store", Info)

	h = healthy(t)
	h.canonErr = errors.New("canon: mcp.toml: malformed TOML")
	c := wantStatus(t, h.run(t), "canonical store", Fail)
	if c.Detail != "canon: mcp.toml: malformed TOML" {
		t.Fatalf("canon detail %q", c.Detail)
	}

	h = healthy(t)
	h.files[canonDir+"/mcp.toml"] = fakeFile{data: ""}
	c = wantStatus(t, h.run(t), "canonical store", OK)
	if !strings.Contains(c.Detail, "1 prompts") || !strings.Contains(c.Detail, "mcp.toml present") {
		t.Fatalf("canon detail %q", c.Detail)
	}

	h = healthy(t)
	h.env.Paths.CanonRoot = ""
	wantStatus(t, h.run(t), "canonical store", Warn)
}

func TestDesktopNotifierOnlyWhenDesktopOn(t *testing.T) {
	h := healthy(t)
	wantStatus(t, h.run(t), "desktop notifier", Info)

	h = healthy(t)
	h.files[cfgFile] = fakeFile{data: "[notify]\ndesktop = true\n"}
	wantStatus(t, h.run(t), "desktop notifier", Warn)

	h = healthy(t)
	h.files[cfgFile] = fakeFile{data: "[notify]\ndesktop = true\n"}
	h.pathsOK["notify-send"] = true
	c := wantStatus(t, h.run(t), "desktop notifier", OK)
	if !strings.Contains(c.Detail, "notify-send at /usr/bin/notify-send") {
		t.Fatalf("notifier detail %q", c.Detail)
	}
}

func TestDesktopNotifierHintPerGOOS(t *testing.T) {
	const cfg = "[notify]\ndesktop = true\n"

	// macOS with nothing on PATH: the osascript hint, not the libnotify one.
	h := healthy(t)
	h.env.GOOS = "darwin"
	h.files[cfgFile] = fakeFile{data: cfg}
	c := wantStatus(t, h.run(t), "desktop notifier", Warn)
	if c.Hint != "macOS: /usr/bin/osascript should exist; or set desktop = false" {
		t.Fatalf("darwin hint %q", c.Hint)
	}

	// macOS with osascript present: ok, named as osascript.
	h = healthy(t)
	h.env.GOOS = "darwin"
	h.files[cfgFile] = fakeFile{data: cfg}
	h.pathsOK[notify.OSAScriptPath] = true
	c = wantStatus(t, h.run(t), "desktop notifier", OK)
	if c.Detail != "osascript at "+notify.OSAScriptPath {
		t.Fatalf("darwin detail %q", c.Detail)
	}

	// Linux keeps the libnotify hint and never looks for osascript.
	h = healthy(t)
	h.files[cfgFile] = fakeFile{data: cfg}
	h.pathsOK[notify.OSAScriptPath] = true
	c = wantStatus(t, h.run(t), "desktop notifier", Warn)
	if c.Hint != "install libnotify (notify-send), or set desktop = false" {
		t.Fatalf("linux hint %q", c.Hint)
	}
}

func TestWorkspaceChecksStatOnly(t *testing.T) {
	h := healthy(t)
	wantStatus(t, h.run(t), "saved layouts", OK)

	h = healthy(t)
	delete(h.files, wsDir)
	wantStatus(t, h.run(t), "saved layouts", Info)

	h = healthy(t)
	h.files[wsDir] = fakeFile{dir: true, mode: 0o555}
	wantStatus(t, h.run(t), "saved layouts", Warn)

	h = healthy(t)
	h.files[wsDir] = fakeFile{data: "x"}
	wantStatus(t, h.run(t), "saved layouts", Fail)

	h = healthy(t)
	h.env.Paths.Workspaces = ""
	wantStatus(t, h.run(t), "saved layouts", Warn)
}

func TestExitCodeFailsOnlyOnFail(t *testing.T) {
	h := healthy(t)
	h.pathsOK = map[string]bool{} // warnings only
	r := h.run(t)
	if r.Failed() || r.ExitCode() != 0 {
		t.Fatalf("warnings alone gave exit %d", r.ExitCode())
	}

	h = healthy(t)
	h.files[presFile] = fakeFile{data: "not = [valid"}
	r = h.run(t)
	if !r.Failed() || r.ExitCode() != 1 {
		t.Fatalf("a failed check gave exit %d", r.ExitCode())
	}
}

func TestRenderAndJSON(t *testing.T) {
	h := healthy(t)
	h.pathsOK = map[string]bool{"claude": true}
	h.files[presFile] = fakeFile{data: "[[preset]]\nname = \"p\"\nagent = \"vibe\"\nkey_env = \"OR_KEY\"\nkey = \"sk-SECRET123\"\n"}
	r := h.run(t)

	var text bytes.Buffer
	if err := r.Render(&text); err != nil {
		t.Fatal(err)
	}
	out := text.String()
	for _, want := range []string{"bearcub doctor", "[ok", "[fail", "fix: ", "ok, ", "fail, "} {
		if !strings.Contains(out, want) {
			t.Fatalf("text output lacks %q:\n%s", want, out)
		}
	}
	for _, secret := range []string{"sk-SECRET123", "sk-or-SECRETVALUE"} {
		if strings.Contains(out, secret) {
			t.Fatalf("output leaks %q", secret)
		}
	}

	var js bytes.Buffer
	if err := r.WriteJSON(&js); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(js.String(), "SECRET") {
		t.Fatal("json output leaks a secret")
	}
	var got struct {
		OK     bool           `json:"ok"`
		Counts map[string]int `json:"counts"`
		Checks []Check        `json:"checks"`
	}
	if err := json.Unmarshal(js.Bytes(), &got); err != nil {
		t.Fatalf("json does not parse: %v", err)
	}
	if got.OK || len(got.Checks) != len(r.Checks) || got.Counts["fail"] == 0 {
		t.Fatalf("json shape wrong: ok=%v counts=%v checks=%d", got.OK, got.Counts, len(got.Checks))
	}
}

func TestEmptyReportJSONHasChecksArray(t *testing.T) {
	var js bytes.Buffer
	if err := (Report{}).WriteJSON(&js); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(js.String(), `"checks": []`) {
		t.Fatalf("empty checks should be an array:\n%s", js.String())
	}
}

func TestRenderHeaderShowsVersion(t *testing.T) {
	h := healthy(t)
	r := h.run(t)
	if r.Version != "" {
		t.Fatalf("no env version, report version %q", r.Version)
	}
	var plain bytes.Buffer
	if err := r.Render(&plain); err != nil || !strings.HasPrefix(plain.String(), "bearcub doctor\n") {
		t.Fatalf("header without version: %q, %v", plain.String(), err)
	}
	b := h.bind()
	b.Version = "v9.8.7 (abc123def456 2026-11-29T10:00:00Z)"
	r = Run(context.Background(), b)
	var text bytes.Buffer
	if err := r.Render(&text); err != nil {
		t.Fatal(err)
	}
	if want := "bearcub v9.8.7 (abc123def456 2026-11-29T10:00:00Z)\n"; !strings.HasPrefix(text.String(), want) {
		t.Fatalf("header = %q, want prefix %q", text.String(), want)
	}
}

// An absolute binary that is a directory or is not executable gets its own
// detail and fix; a missing one says so, and never "not found on PATH".
func TestAbsoluteBinaryHints(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain-agent")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "dir-agent")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(dir, "gone-agent")
	h := healthy(t)
	h.env.Detector.Specs = []agents.Spec{
		{Name: "plain", Binary: plain},
		{Name: "dir", Binary: sub},
		{Name: "gone", Binary: gone},
	}
	h.env.Detector.LookPath = exec.LookPath
	r := h.run(t)

	c := wantStatus(t, r, "plain", Warn)
	if c.Detail != plain+" is not executable" || c.Hint != "chmod +x "+plain {
		t.Fatalf("not executable: detail %q hint %q", c.Detail, c.Hint)
	}
	c = wantStatus(t, r, "dir", Warn)
	if c.Detail != sub+" is a directory" {
		t.Fatalf("directory: detail %q", c.Detail)
	}
	c = wantStatus(t, r, "gone", Warn)
	if c.Detail != gone+" not found" || strings.Contains(c.Detail, "PATH") {
		t.Fatalf("missing absolute: detail %q", c.Detail)
	}
}

// A version that carries an OSC 52 sequence reaches the doctor output as plain
// text only: no ESC, BEL or C1 control in the check or the rendered report.
func TestAgentVersionTextIsSanitizedInDoctor(t *testing.T) {
	h := healthy(t)
	h.runOut = "\x1b]52;c;ZXZpbA==\a 1.2.3\n"
	r := h.run(t)
	c := wantStatus(t, r, "claude", OK)
	if !strings.Contains(c.Detail, "1.2.3") {
		t.Fatalf("claude detail %q lost its version", c.Detail)
	}
	var text bytes.Buffer
	if err := r.Render(&text); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{c.Detail, text.String()} {
		for _, r := range s {
			if r == 0x1b || r == 0x07 || (r >= 0x80 && r <= 0x9f) {
				t.Fatalf("control rune %U in doctor output %q", r, s)
			}
		}
	}
}

// vibe-acp is vibe's ACP entrypoint: one row, on the "vibe ACP entrypoint" line.
func TestVibeACPEntrypointHasOneRow(t *testing.T) {
	h := healthy(t)
	h.env.Detector.Specs = append(h.env.Detector.Specs, agents.Spec{Name: "vibe-acp", Binary: "vibe-acp"})
	r := h.run(t)
	var acp, bare int
	for _, c := range r.Checks {
		switch c.Name {
		case "vibe ACP entrypoint":
			acp++
		case "vibe-acp":
			bare++
		}
	}
	if acp != 1 || bare != 0 {
		t.Fatalf("vibe ACP entrypoint rows %d, vibe-acp rows %d; want 1 and 0", acp, bare)
	}
}
