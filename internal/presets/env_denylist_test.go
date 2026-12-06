package presets

import (
	"strings"
	"testing"
)

// Variables that pick a helper program, an editor, a shell or a config
// override are refused as env and as key_env, in any letter case for npm.
func TestLoaderEnvReviewDenylist(t *testing.T) {
	names := []string{
		"GIT_SSH_COMMAND", "GIT_SSH", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0",
		"GIT_CONFIG_VALUE_0", "GIT_CONFIG_PARAMETERS", "GIT_EXEC_PATH",
		"GIT_ASKPASS", "SSH_ASKPASS", "BROWSER", "EDITOR", "VISUAL", "SHELL",
		"NPM_CONFIG_SCRIPT_SHELL", "npm_config_script_shell", "Npm_Config_Shell",
		"BASH_FUNC_foo", "PROMPT_COMMAND", "PS4", "ZDOTDIR",
		"PAGER", "GIT_PAGER", "GIT_EDITOR", "LESSOPEN", "LESSCLOSE",
		"GIT_PROXY_COMMAND", "GIT_EXTERNAL_DIFF", "git_pager",
	}
	for _, n := range names {
		p := Preset{Name: "p", Agent: "opencode", KeyEnv: "OPENROUTER_API_KEY", Key: KeyKeyring, Env: map[string]string{n: "/tmp/x"}}
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("env %s: Validate = %v, want refusal", n, err)
		}
		p = Preset{Name: "p", Agent: "opencode", KeyEnv: n, Key: KeyKeyring}
		if err := p.Validate(); err == nil {
			t.Errorf("key_env %s: Validate = nil, want refusal", n)
		}
	}
}

// Proxy and base-URL settings stay accepted.
func TestProxyAndBaseURLStillAccepted(t *testing.T) {
	p := Preset{
		Name: "p", Agent: "claude", KeyEnv: "ANTHROPIC_API_KEY", Key: KeyKeyring,
		Env: map[string]string{
			"ANTHROPIC_BASE_URL": "https://openrouter.ai/api",
			"OPENAI_BASE_URL":    "https://example.invalid/v1",
			"HTTPS_PROXY":        "http://proxy.invalid:3128",
			"HTTP_PROXY":         "http://proxy.invalid:3128",
			"NO_PROXY":           "localhost,127.0.0.1",
		},
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate = %v, want nil", err)
	}
}
