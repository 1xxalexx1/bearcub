//go:build unix

package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/1xxalexx1/bearcub/internal/agents"
	"github.com/1xxalexx1/bearcub/internal/presets"
	"github.com/1xxalexx1/bearcub/internal/pty"
	"github.com/1xxalexx1/bearcub/internal/secrets"
)

// pickyStore is an in-memory store whose reads fail for one preset, as a
// keyring that is down for that entry would.
type pickyStore struct {
	*secrets.Memory
	failName string
}

func (s pickyStore) Get(name string) (string, error) {
	if name == s.failName {
		return "", errors.New("no secret service")
	}
	return s.Memory.Get(name)
}

// feedPresets runs cmd and feeds the presets messages it produces back into
// the model. Batches are unpacked. Other messages (PTY and start results) are
// dropped, so no real child is ever driven from these tests.
func feedPresets(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	switch v := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range v {
			m = feedPresets(t, m, c)
		}
	case presetsStatusMsg, presetsReloadMsg, presetsActionMsg, presetsLoadedMsg:
		next, follow := m.Update(v)
		m = next.(Model)
		// The handler may ask for more presets work (a status read after a
		// set), so that is fed too.
		m = feedPresets(t, m, follow)
	}
	return m
}

// presetsPaneOf returns the presets pane state of the focused pane, failing
// the test when the focused pane is not one.
func presetsPaneOf(t *testing.T, m Model) *presetsState {
	t.Helper()
	_, p := m.focusedPane()
	if p == nil || p.kind != kindPresets || p.pres == nil {
		t.Fatalf("focused pane is not the presets pane")
	}
	return p.pres
}

// openPresetsPane opens the pane from the focused picker and settles the
// status reads.
func openPresetsPane(t *testing.T, m Model) Model {
	t.Helper()
	next, cmd := m.openPresets()
	m = feedPresets(t, next, cmd)
	return m
}

// typeText sends each rune of s as a key press.
func typeText(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return m
}

// noLeak fails when any of the given texts holds the canary key.
func noLeak(t *testing.T, where, text string) {
	t.Helper()
	if strings.Contains(text, canaryKey) || strings.Contains(text, "CANARY") {
		t.Fatalf("%s contains the test key:\n%s", where, text)
	}
}

// pickerFixture is a model with one found agent and three presets: a keyring
// preset with a stored key, a keyring preset with none, and an env preset whose
// env var is unset. Its env extras are named, and one value is marked so a
// test can see that values are not shown.
func pickerFixture(t *testing.T, store secrets.Store) Model {
	t.Helper()
	path := writeFakeAgent(t, "hermes")
	list := []agents.Agent{hermesAgent(path)}
	ps := []presets.Preset{
		{Name: "hermes-kr", Agent: "hermes", KeyEnv: "BEARCUB_TEST_KEY", Key: presets.KeyKeyring},
		{Name: "hermes-empty", Agent: "hermes", KeyEnv: "BEARCUB_TEST_EMPTY", Key: presets.KeyKeyring, Model: "vendor/model-x"},
		{Name: "hermes-env", Agent: "hermes", KeyEnv: "BEARCUB_FAKE_KEY", Key: "env:BEARCUB_FAKE_KEY",
			Env: map[string]string{"BEARCUB_FAKE_BASE": "https://example.invalid/v1"}},
		{Name: "vibe-kr", Agent: "vibe", KeyEnv: "VIBE_KEY", Key: presets.KeyKeyring},
	}
	m := presetModel(t, list, ps, store, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()})
	return sized(m, 100, 30)
}

func TestPresetsPaneListsEachStatus(t *testing.T) {
	store := pickyStore{Memory: secrets.NewMemory(), failName: "vibe-kr"}
	if err := store.Set("hermes-kr", canaryKey); err != nil {
		t.Fatal(err)
	}
	m := openPresetsPane(t, pickerFixture(t, store))

	view := m.View()
	noLeak(t, "frame", view)
	for _, want := range []string{
		"API-key presets",
		"> hermes-kr  agent hermes (found)",
		"key keyring · set",
		"hermes-empty  agent hermes (found)",
		"key keyring · missing",
		"model vendor/model-x",
		"key env:BEARCUB_FAKE_KEY · env BEARCUB_FAKE_KEY unset",
		"env BEARCUB_FAKE_BASE",
		"vibe-kr  agent vibe (not found)",
		"key keyring · keyring unavailable",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("frame lacks %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "https://example.invalid") {
		t.Fatalf("env value shown:\n%s", view)
	}
}

func TestPresetsPaneStatusFromStoreIsExistenceOnly(t *testing.T) {
	store := secrets.NewMemory()
	if err := store.Set("hermes-kr", canaryKey); err != nil {
		t.Fatal(err)
	}
	m := openPresetsPane(t, pickerFixture(t, store))
	s := presetsPaneOf(t, m)
	if s.status["hermes-kr"] != "set" || s.status["hermes-empty"] != "missing" {
		t.Fatalf("statuses %v", s.status)
	}
	// A status read keeps nothing: the state has no field holding the key.
	noLeak(t, "status map", strings.Join(mapValues(s.status), "\n"))
}

func mapValues(m map[string]string) []string {
	var out []string
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}

func TestPresetsSetTypesMaskedAndWipesTheBuffer(t *testing.T) {
	store := secrets.NewMemory()
	m := openPresetsPane(t, pickerFixture(t, store))

	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if presetsPaneOf(t, m).mode != presetsTyping {
		t.Fatal("s did not open the masked input")
	}
	// Type the key one rune at a time, and check the frame after each step.
	for i, r := range canaryKey {
		m = typeText(t, m, string(r))
		view := m.View()
		noLeak(t, "frame while typing", view)
		if !strings.Contains(view, "Key for hermes-kr: "+presetsMask) {
			t.Fatalf("after %d runes the input does not show the fixed mask:\n%s", i+1, view)
		}
	}
	s := presetsPaneOf(t, m)
	if n := len(s.input); n != len(canaryKey) {
		t.Fatalf("buffer holds %d runes, want %d", n, len(canaryKey))
	}

	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter did not start the store")
	}
	// The buffer is empty as soon as enter is handled, before the store runs.
	s = presetsPaneOf(t, m)
	if len(s.input) != 0 || s.input != nil || s.mode != presetsList {
		t.Fatalf("buffer not wiped after enter: %d runes, mode %d", len(s.input), s.mode)
	}
	m = feedPresets(t, m, cmd)

	if got, err := store.Get("hermes-kr"); err != nil || got != canaryKey {
		t.Fatalf("store does not hold the typed key: %v", err)
	}
	s = presetsPaneOf(t, m)
	if s.status["hermes-kr"] != "set" {
		t.Fatalf("status after set = %q", s.status["hermes-kr"])
	}
	noLeak(t, "notice", s.notice)
	noLeak(t, "frame after set", m.View())
	if !strings.Contains(s.notice, "stored the key for hermes-kr") {
		t.Fatalf("notice %q", s.notice)
	}
}

func TestPresetsSetEscCancelsAndStoresNothing(t *testing.T) {
	store := secrets.NewMemory()
	m := openPresetsPane(t, pickerFixture(t, store))
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m = typeText(t, m, canaryKey[:12])
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})

	s := presetsPaneOf(t, m)
	if len(s.input) != 0 || s.mode != presetsList {
		t.Fatalf("esc did not clear the input (%d runes, mode %d)", len(s.input), s.mode)
	}
	if _, err := store.Get("hermes-kr"); !errors.Is(err, secrets.ErrNotFound) {
		t.Fatalf("esc stored something: %v", err)
	}
	noLeak(t, "frame after esc", m.View())
}

func TestPresetsSetBackspaceAndPasteStayMasked(t *testing.T) {
	store := secrets.NewMemory()
	m := openPresetsPane(t, pickerFixture(t, store))
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(canaryKey), Paste: true})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	if len(presetsPaneOf(t, m).input) != len(canaryKey)-1 {
		t.Fatalf("paste and backspace left %d runes", len(presetsPaneOf(t, m).input))
	}
	noLeak(t, "frame after paste", m.View())
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
}

func TestPresetsSetIsRefusedForEnvPresets(t *testing.T) {
	store := secrets.NewMemory()
	m := openPresetsPane(t, pickerFixture(t, store))
	m = selectRow(t, m, "hermes-env")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	s := presetsPaneOf(t, m)
	if s.mode != presetsList {
		t.Fatal("s opened the input for an env preset")
	}
	if !strings.Contains(s.notice, "export BEARCUB_FAKE_KEY") {
		t.Fatalf("notice %q", s.notice)
	}
}

// selectRow moves the presets pane cursor to the named preset.
func selectRow(t *testing.T, m Model, name string) Model {
	t.Helper()
	for i, p := range m.presets {
		if p.Name == name {
			presetsPaneOf(t, m).cursor = i
			return m
		}
	}
	t.Fatalf("no preset %q", name)
	return m
}

func TestPresetsDeleteNeedsYes(t *testing.T) {
	store := secrets.NewMemory()
	if err := store.Set("hermes-kr", canaryKey); err != nil {
		t.Fatal(err)
	}
	m := openPresetsPane(t, pickerFixture(t, store))

	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if presetsPaneOf(t, m).mode != presetsConfirmDelete {
		t.Fatal("d did not ask for confirmation")
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if _, err := store.Get("hermes-kr"); err != nil {
		t.Fatalf("n deleted the key: %v", err)
	}

	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	m = feedPresets(t, m, cmd)
	if _, err := store.Get("hermes-kr"); !errors.Is(err, secrets.ErrNotFound) {
		t.Fatalf("y did not delete: %v", err)
	}
	s := presetsPaneOf(t, m)
	if s.status["hermes-kr"] != "missing" || !strings.Contains(s.notice, "deleted the stored key for hermes-kr") {
		t.Fatalf("after delete: status %q, notice %q", s.status["hermes-kr"], s.notice)
	}
	noLeak(t, "frame after delete", m.View())
}

func TestPresetsTestReportsLengthOnly(t *testing.T) {
	store := secrets.NewMemory()
	if err := store.Set("hermes-kr", canaryKey); err != nil {
		t.Fatal(err)
	}
	m := openPresetsPane(t, pickerFixture(t, store))
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	m = feedPresets(t, m, cmd)

	want := "ok: BEARCUB_TEST_KEY would be set (" + strconv.Itoa(len(canaryKey)) + " chars)"
	s := presetsPaneOf(t, m)
	if s.notice != want {
		t.Fatalf("notice %q, want %q", s.notice, want)
	}
	noLeak(t, "frame after test", m.View())
}

func TestPresetsTestNamesTheMissingKey(t *testing.T) {
	m := openPresetsPane(t, pickerFixture(t, secrets.NewMemory()))
	m = selectRow(t, m, "hermes-env")
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	m = feedPresets(t, m, cmd)
	s := presetsPaneOf(t, m)
	if s.notice != "preset hermes-env: key not set — export BEARCUB_FAKE_KEY" {
		t.Fatalf("notice %q", s.notice)
	}
}

func TestPresetsLaunchReusesPresetLaunch(t *testing.T) {
	store := secrets.NewMemory()
	if err := store.Set("hermes-kr", canaryKey); err != nil {
		t.Fatal(err)
	}
	m := openPresetsPane(t, pickerFixture(t, store))
	m.presets[0].Args = []string{"--yolo"}

	var gotEnv, gotArgs []string
	m.startPTY = func(p, dir string, args []string, env []string, cols, rows int) (*pty.Session, error) {
		gotEnv, gotArgs = env, args
		return nil, errors.New("fake start: no child in tests")
	}
	m = selectRow(t, m, "hermes-kr")
	before := len(m.cur().panes)
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if len(m.cur().panes) != before+1 {
		t.Fatalf("l did not open a new pane (%d panes)", len(m.cur().panes))
	}
	_, p := m.focusedPane()
	if p.kind != kindSession || p.preset != "hermes-kr" {
		t.Fatalf("new pane kind %d preset %q", p.kind, p.preset)
	}
	// Run the launch: the start command resolves the key itself.
	runLaunch(t, cmd)
	if !envHas(gotEnv, "BEARCUB_TEST_KEY="+canaryKey) {
		t.Fatal("launch did not pass the stored key to the child environment")
	}
	if strings.Join(gotArgs, " ") != "--yolo" {
		t.Fatalf("args %v", gotArgs)
	}
	noLeak(t, "frame after launch", m.View())
}

// runLaunch runs the start command of a launch, including batched ones.
func runLaunch(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("launch returned no command")
	}
	switch v := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range v {
			if c != nil {
				_ = c()
			}
		}
	}
}

func TestPresetsLaunchNeedsTheAgent(t *testing.T) {
	m := openPresetsPane(t, pickerFixture(t, secrets.NewMemory()))
	m = selectRow(t, m, "vibe-kr")
	before := len(m.cur().panes)
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if len(m.cur().panes) != before {
		t.Fatal("launched without the agent")
	}
	if s := presetsPaneOf(t, m); !strings.Contains(s.notice, "agent vibe not found") {
		t.Fatalf("notice %q", s.notice)
	}
}

func TestPresetsReloadReadsTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "presets.toml")
	toml := "[[preset]]\nname = \"fresh\"\nagent = \"hermes\"\nkey_env = \"BEARCUB_TEST_KEY\"\nkey = \"keyring\"\n"
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	m := openPresetsPane(t, pickerFixture(t, secrets.NewMemory()))
	m.presetPath = path
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	m = feedPresets(t, m, cmd)
	if len(m.presets) != 1 || m.presets[0].Name != "fresh" {
		t.Fatalf("presets after reload: %+v", m.presets)
	}
	if view := m.View(); !strings.Contains(view, "> fresh  agent hermes (found)") {
		t.Fatalf("reloaded row missing:\n%s", view)
	}
}

func TestPresetsPaletteEntryOpensThePane(t *testing.T) {
	m := pickerFixture(t, secrets.NewMemory())
	var found bool
	for _, c := range paletteItems(m) {
		if c.name == "API-key presets" {
			found = true
			next, cmd := c.run(m)
			m = feedPresets(t, next, cmd)
		}
	}
	if !found {
		t.Fatal("palette has no API-key presets entry")
	}
	if _, p := m.focusedPane(); p.kind != kindPresets {
		t.Fatalf("focused pane kind %d", p.kind)
	}
}

func TestPresetsPaneNoticesNeverHoldTheKey(t *testing.T) {
	// Walk the flows that touch the key and check every notice and frame.
	store := secrets.NewMemory()
	m := openPresetsPane(t, pickerFixture(t, store))
	steps := []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune{'s'}},
		{Type: tea.KeyRunes, Runes: []rune(canaryKey), Paste: true},
		{Type: tea.KeyEnter},
	}
	for _, k := range steps {
		var cmd tea.Cmd
		m, cmd = press(t, m, k)
		m = feedPresets(t, m, cmd)
		noLeak(t, "frame", m.View())
		noLeak(t, "notice", m.notice)
		noLeak(t, "pane notice", presetsPaneOf(t, m).notice)
	}
	if got, err := store.Get("hermes-kr"); err != nil || got != canaryKey {
		t.Fatalf("paste then enter did not store the key: %v", err)
	}
}

func TestPresetsFramesAt100x30And60x15(t *testing.T) {
	store := secrets.NewMemory()
	if err := store.Set("hermes-kr", canaryKey); err != nil {
		t.Fatal(err)
	}
	for _, size := range []struct{ w, h int }{{100, 30}, {60, 15}} {
		m := openPresetsPane(t, sized(pickerFixture(t, store), size.w, size.h))
		frame := m.View()
		lines := strings.Split(frame, "\n")
		if len(lines) != size.h {
			t.Fatalf("%dx%d: %d lines", size.w, size.h, len(lines))
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w != size.w {
				t.Fatalf("%dx%d: line %d is %d cells wide", size.w, size.h, i, w)
			}
		}
		noLeak(t, "frame", frame)
		if !strings.Contains(frame, "API-key presets") || !strings.Contains(frame, "> hermes-kr") {
			t.Fatalf("%dx%d: pane or cursor row missing:\n%s", size.w, size.h, frame)
		}
		if size.h == 15 && !strings.Contains(frame, "key keyring · set") {
			t.Fatalf("60x15: the first row's status is cut:\n%s", frame)
		}
	}
}

func TestPresetsOverwriteAsksFirst(t *testing.T) {
	store := secrets.NewMemory()
	if err := store.Set("hermes-kr", canaryKey); err != nil {
		t.Fatal(err)
	}
	const replacement = "sk-replacement-FAKE-0002"
	m := openPresetsPane(t, pickerFixture(t, store))

	// s on a set key asks first; n keeps the key and opens no entry.
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if presetsPaneOf(t, m).mode != presetsConfirmOverwrite {
		t.Fatal("s on a set key did not ask to replace it")
	}
	if !strings.Contains(presetsPaneOf(t, m).notice, "replace the stored key for hermes-kr? y/n") {
		t.Fatalf("question %q", presetsPaneOf(t, m).notice)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if presetsPaneOf(t, m).mode != presetsList {
		t.Fatal("n did not cancel the overwrite")
	}
	if got, _ := store.Get("hermes-kr"); got != canaryKey {
		t.Fatal("n changed the stored key")
	}

	// Any key other than y cancels, here x.
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if presetsPaneOf(t, m).mode != presetsList || presetsPaneOf(t, m).input != nil {
		t.Fatal("a key other than y did not cancel")
	}

	// y opens masked entry, and enter replaces the stored key.
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if presetsPaneOf(t, m).mode != presetsTyping {
		t.Fatal("y did not open the masked entry")
	}
	m = typeText(t, m, replacement)
	noLeak(t, "frame while replacing", m.View())
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m = feedPresets(t, m, cmd)
	if got, _ := store.Get("hermes-kr"); got != replacement {
		t.Fatalf("stored key after overwrite is not the replacement")
	}
	noLeak(t, "frame after overwrite", m.View())
}

func TestPresetsTypingFramesDoNotShowLength(t *testing.T) {
	// Two entries, one with 3 runes and one with 40, must draw the same frame.
	frame := func(n int) string {
		m := openPresetsPane(t, pickerFixture(t, secrets.NewMemory()))
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
		m = typeText(t, m, strings.Repeat("a", n))
		return m.View()
	}
	short, long := frame(3), frame(40)
	if short != long {
		t.Fatalf("frames differ between 3 and 40 runes:\n%s\n---\n%s", short, long)
	}
	if !strings.Contains(short, presetsMask) {
		t.Fatalf("typing frame lacks the fixed mask:\n%s", short)
	}
}

func TestPresetsBackspaceStillEditsAfterMasking(t *testing.T) {
	m := openPresetsPane(t, pickerFixture(t, secrets.NewMemory()))
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m = typeText(t, m, "abc")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	if n := len(presetsPaneOf(t, m).input); n != 2 {
		t.Fatalf("backspace left %d runes, want 2", n)
	}
}

// A paste with a line break, an escape sequence or a bidi override is refused
// whole: nothing is kept, and the notice names no text.
func TestPresetsUnsafePasteRefused(t *testing.T) {
	store := secrets.NewMemory()
	m := openPresetsPane(t, pickerFixture(t, store))
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	bad := []string{
		"first\n" + canaryKey,
		"first\r\n" + canaryKey,
		"\x1b]52;c;" + canaryKey + "\x07",
		"a‮" + canaryKey,
		"a​" + canaryKey,
	}
	for _, in := range bad {
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(in), Paste: true})
		s := presetsPaneOf(t, m)
		if len(s.input) != 0 {
			t.Fatalf("unsafe paste kept %d runes", len(s.input))
		}
		if s.notice != "key not changed: paste contained a line break or control characters" {
			t.Errorf("notice = %q", s.notice)
		}
		noLeak(t, "frame after unsafe paste", m.View())
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(canaryKey), Paste: true})
	if len(presetsPaneOf(t, m).input) != len(canaryKey) {
		t.Fatalf("clean paste after refusal kept %d runes", len(presetsPaneOf(t, m).input))
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
}
