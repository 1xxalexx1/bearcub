package conductor

import (
	"reflect"
	"strings"
	"testing"
)

func TestTOMLRoundTrip(t *testing.T) {
	src := exampleTOML + "\n[adapters.mycustom]\nmodel_args = [\"--m\", \"{model}\"]\noneshot_args = [\"run\", \"{prompt}\"]\nnote = \"custom\"\n"
	orig, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	out := orig.TOML()
	again, err := Parse(out)
	if err != nil {
		t.Fatalf("TOML() output does not parse: %v\n%s", err, out)
	}
	if again.SpecsDir != orig.SpecsDir || again.MaxParallel != orig.MaxParallel {
		t.Errorf("scalars changed: %q %d", again.SpecsDir, again.MaxParallel)
	}
	if !reflect.DeepEqual(again.Roles, orig.Roles) {
		t.Errorf("roles changed:\n%v\n%v", again.Roles, orig.Roles)
	}
	if !reflect.DeepEqual(again.Adapters, orig.Adapters) {
		t.Errorf("adapters changed:\n%+v\n%+v", again.Adapters["mycustom"], orig.Adapters["mycustom"])
	}
}

func TestTOMLShape(t *testing.T) {
	cfg, err := Parse(exampleTOML)
	if err != nil {
		t.Fatal(err)
	}
	out := cfg.TOML()
	for _, want := range []string{
		"specs_dir = \"specs\"",
		"max_parallel = 0",
		"[roles.primary]",
		"[roles.reviewer]",
		"[roles.subagent]",
		"{ harness = \"claude\", model = \"opus\", thinking = \"high\" },",
		"entries = [",
		"panel = [",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("TOML() missing %q:\n%s", want, out)
		}
	}
	// An empty config renders the defaults and nothing else.
	empty := Defaults().TOML()
	if strings.Contains(empty, "[roles.") {
		t.Errorf("empty config should render no roles:\n%s", empty)
	}
}

func TestTOMLEscaping(t *testing.T) {
	cfg, err := Parse("[roles.primary]\nentries = [{ harness = \"claude\", model = \"a \\\"quoted\\\" model\", thinking = \"x\" }]")
	if err != nil {
		t.Fatal(err)
	}
	out := cfg.TOML()
	if !strings.Contains(out, `"a \"quoted\" model"`) {
		t.Errorf("quotes should be escaped:\n%s", out)
	}
	again, err := Parse(out)
	if err != nil {
		t.Fatalf("escaped output does not parse: %v", err)
	}
	if again.Roles[RolePrimary].Entries[0].Model != `a "quoted" model` {
		t.Errorf("round trip changed the model: %q", again.Roles[RolePrimary].Entries[0].Model)
	}
}
