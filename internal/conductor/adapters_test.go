package conductor

import (
	"reflect"
	"strings"
	"testing"
)

func TestDefaultAdaptersBuild(t *testing.T) {
	cases := []struct {
		name    string
		harness string
		entry   Entry
		prompt  string
		argv    []string
		notes   int // minimum notes
	}{
		{
			name:    "claude with model and thinking",
			harness: "claude",
			entry:   Entry{Model: "opus", Thinking: "high"},
			prompt:  "do it",
			argv:    []string{"--model", "opus", "--effort", "high", "-p", "do it"},
			notes:   1, // the --effort mapping note
		},
		{
			name:    "vibe without thinking",
			harness: "vibe",
			entry:   Entry{Model: "mistral-large"},
			prompt:  "do it",
			argv:    []string{"--model", "mistral-large", "-p", "do it"},
		},
		{
			name:    "hermes one-shot",
			harness: "hermes",
			entry:   Entry{Model: "anthropic/claude-sonnet-4.6", Thinking: "xhigh"},
			prompt:  "do it",
			argv:    []string{"-m", "anthropic/claude-sonnet-4.6", "--reasoning", "xhigh", "-z", "do it"},
		},
		{
			name:    "codex documented flags",
			harness: "codex",
			entry:   Entry{Model: "gpt-5", Thinking: "medium"},
			prompt:  "do it",
			argv:    []string{"--model", "gpt-5", "-c", "model_reasoning_effort=medium", "exec", "do it"},
			notes:   1, // the UNVERIFIED note
		},
		{
			name:    "no model means harness default",
			harness: "claude",
			prompt:  "do it",
			argv:    []string{"-p", "do it"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l, err := Build(nil, c.harness, c.entry, c.prompt)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(l.Argv, c.argv) {
				t.Errorf("Argv = %q, want %q", l.Argv, c.argv)
			}
			if len(l.Notes) < c.notes {
				t.Errorf("Notes = %q, want at least %d", l.Notes, c.notes)
			}
		})
	}
}

func TestBuildThinkingIgnored(t *testing.T) {
	// opencode has no thinking template in the shipped defaults: the thinking
	// value becomes a note, and no flag is invented.
	l, err := Build(nil, "opencode", Entry{Model: "gpt-5", Thinking: "high"}, "go")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--model", "gpt-5", "run", "go"}
	if !reflect.DeepEqual(l.Argv, want) {
		t.Errorf("Argv = %q, want %q", l.Argv, want)
	}
	found := false
	for _, n := range l.Notes {
		if strings.Contains(n, `thinking "high" ignored`) {
			found = true
		}
	}
	if !found {
		t.Errorf("Notes = %q, want one saying thinking is ignored", l.Notes)
	}
}

func TestBuildNoAdapter(t *testing.T) {
	_, err := Build(nil, "nothing-known", Entry{}, "go")
	if err == nil || !strings.Contains(err.Error(), "no one-shot mode known") {
		t.Errorf("Build error = %v, want no one-shot mode known", err)
	}
}

func TestBuildOneShotWithoutPromptPlaceholder(t *testing.T) {
	overrides := map[string]Adapter{"mycustom": {OneShotArgs: []string{"run"}}}
	_, err := Build(overrides, "mycustom", Entry{}, "go")
	if err == nil || !strings.Contains(err.Error(), PlaceholderPrompt) {
		t.Errorf("Build error = %v, want a missing {prompt} error", err)
	}
}

func TestBuildCustomAdapterWithEnv(t *testing.T) {
	overrides := map[string]Adapter{"mycustom": {
		ModelArgs:   []string{"--m", PlaceholderModel},
		OneShotArgs: []string{"run", PlaceholderPrompt},
		Env:         []string{"MYCUST_MODEL=" + PlaceholderModel, "MYCUST_THINK=" + PlaceholderThinking},
	}}
	l, err := Build(overrides, "mycustom", Entry{Model: "m-1", Thinking: "low"}, "go")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--m", "m-1", "run", "go"}
	if !reflect.DeepEqual(l.Argv, want) {
		t.Errorf("Argv = %q, want %q", l.Argv, want)
	}
	wantEnv := []string{"MYCUST_MODEL=m-1", "MYCUST_THINK=low"}
	if !reflect.DeepEqual(l.Env, wantEnv) {
		t.Errorf("Env = %q, want %q", l.Env, wantEnv)
	}
}

func TestResolveOverridesPerKey(t *testing.T) {
	// Only thinking_args is overridden: the claude defaults for model and
	// one-shot stay.
	cfg, err := Parse("[adapters.claude]\nthinking_args = [\"--effort\", \"{thinking}\", \"--extra\"]")
	if err != nil {
		t.Fatal(err)
	}
	a := Resolve(cfg.Adapters, "claude")
	if !reflect.DeepEqual(a.ModelArgs, []string{"--model", PlaceholderModel}) {
		t.Errorf("ModelArgs = %q, want the claude default", a.ModelArgs)
	}
	if !reflect.DeepEqual(a.ThinkingArgs, []string{"--effort", "{thinking}", "--extra"}) {
		t.Errorf("ThinkingArgs = %q, want the override", a.ThinkingArgs)
	}
	if !reflect.DeepEqual(a.OneShotArgs, []string{"-p", PlaceholderPrompt}) {
		t.Errorf("OneShotArgs = %q, want the claude default", a.OneShotArgs)
	}
}

func TestResolveUnknownHarness(t *testing.T) {
	a := Resolve(nil, "mycustom")
	if len(a.ModelArgs) != 0 || len(a.OneShotArgs) != 0 {
		t.Errorf("Resolve(unknown) = %+v, want the zero adapter", a)
	}
}

func TestCaveats(t *testing.T) {
	notes := Caveats(nil, "claude", Entry{Model: "opus", Thinking: "high"})
	if len(notes) == 0 || !strings.Contains(notes[0], "--effort") {
		t.Errorf("Caveats(claude) = %q, want the effort mapping note", notes)
	}
	notes = Caveats(nil, "opencode", Entry{Thinking: "high"})
	found := false
	for _, n := range notes {
		if strings.Contains(n, "thinking") && strings.Contains(n, "ignored") {
			found = true
		}
	}
	if !found {
		t.Errorf("Caveats(opencode) = %q, want thinking ignored", notes)
	}
	// A model passed through env is not a caveat.
	notes = Caveats(map[string]Adapter{"x": {Env: []string{"X_MODEL=" + PlaceholderModel}}}, "x", Entry{Model: "m"})
	if len(notes) != 0 {
		t.Errorf("Caveats = %q, want none (env passes the model)", notes)
	}
}

func TestKnownAdaptersCoverShippedHarnesses(t *testing.T) {
	for _, h := range KnownAdapters() {
		if _, ok := defaultAdapters[h]; !ok {
			t.Errorf("KnownAdapters lists %q without a default", h)
		}
	}
	if _, err := Build(nil, "claude", Entry{}, "p"); err != nil {
		t.Errorf("claude default adapter does not build: %v", err)
	}
}
