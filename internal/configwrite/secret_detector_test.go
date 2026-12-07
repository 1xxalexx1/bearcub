package configwrite

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// secretCases are texts with their expected verdict. Every block case uses a
// fake token: the body is FAKE or 1234 and no real key appears.
var secretCases = []struct {
	name  string
	text  string
	block bool
}{
	// Placeholders and documentation must pass.
	{"placeholder assignment", "api_key = YOUR_KEY_HERE_PLEASE\n", false},
	{"all X key", "sk-XXXXXXXXXXXXXXXXXXXXXXXXXXXX\n", false},
	{"elided key", "sk-...\n", false},
	{"angle bracket key", "Set OPENAI_API_KEY to sk-<your-key-here>.\n", false},
	{"shell reference", "export ANTHROPIC_API_KEY=${ANTHROPIC_API_KEY}\n", false},
	{"bearer prose", "Send a Bearer token in the Authorization header.\n", false},
	{"bearer template", "Authorization: Bearer <token>\n", false},
	{"service account docs", "A service account file has \"type\": \"service_account\" and a \"private_key\": field.\n", false},
	{"private_key docs", "Set \"private_key\": \"<your PEM here>\" in the file.\n", false},
	{"PEM header with note", "-----BEGIN RSA PRIVATE KEY-----\n<paste your key here>\n-----END RSA PRIVATE KEY-----\n", false},
	{"PEM all X body", "-----BEGIN PRIVATE KEY-----\nXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX\n-----END PRIVATE KEY-----\n", false},
	{"hex without digit", "deadbeefdeadbeefdeadbeefdeadbeef\n", false},
	{"ordinary prose", "Review the diff and report back in plain words.\n", false},

	// Real key shapes, with fake bodies, must block.
	{"sk-proj key", "sk-proj-FAKEFAKEFAKEFAKEFAKE1234\n", true},
	{"sk-ant key", "Use sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234 for the API.\n", true},
	{"github token", "ghp_FAKEFAKEFAKEFAKEFAKEFAKEFAKE1234ABCD\n", true},
	{"aws access key", "AKIAFAKEFAKEFAKE1234\n", true},
	{"google api key", "AIza" + strings.Repeat("FAKE", 8) + "1234\n", true},
	{"slack token", "xoxb-1234567890-FAKEFAKEFAKE\n", true},
	{"stripe key", "sk_live_FAKEFAKEFAKEFAKE1234\n", true},
	{"jwt", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.FAKEFAKEsig1234\n", true},
	{"bearer credential", "Authorization: Bearer FAKEFAKEFAKE1234FAKE\n", true},
	{"aws secret assignment", "aws_secret_access_key = FAKEFAKEFAKEFAKE1234FAKEFAKE\n", true},
	{"env credential", "export OPENAI_API_KEY=FAKEfake1234fakeKEY\n", true},
	{"PEM private key", "-----BEGIN RSA PRIVATE KEY-----\nMIIEFAKEFAKEFAKEFAKEFAKEFAKE1234FAKEFAKE\nFAKEFAKEFAKE1234FAKEFAKEFAKEFAKE==\n-----END RSA PRIVATE KEY-----\n", true},
	{"service account key", "{\n  \"type\": \"service_account\",\n  \"private_key\": \"-----BEGIN PRIVATE KEY-----\\nMIIEFAKEFAKE\\n-----END PRIVATE KEY-----\\n\"\n}\n", true},
	{"32 hex mixed", "build 0123456789abcdef0123456789abcdef\n", true},
}

// TestSecretDetectorPlanAndApplyAgree runs every case through the Plan path (a
// store prompt that Plan writes into the instruction block) and through the
// Apply path (a hand-made change with the same bytes). Both must give the
// case's verdict, and a text that Plan accepts must be accepted by Apply.
func TestSecretDetectorPlanAndApplyAgree(t *testing.T) {
	for _, c := range secretCases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			store := canon.Store{Root: f.root, Prompts: map[string]string{"base": c.text}, Profiles: map[string]canon.Profile{"claude": {Prompts: []string{"base"}, Skills: []string{}, MCP: []string{}}}}
			cs, planErr := Plan("claude", store, f.home, f.project)
			if (planErr != nil) != c.block {
				t.Fatalf("Plan blocked=%v, want %v: %v", planErr != nil, c.block, planErr)
			}
			if planErr != nil {
				if strings.Contains(planErr.Error(), "FAKE") || strings.Contains(planErr.Error(), "sk-") {
					t.Fatalf("Plan error repeats the text: %v", planErr)
				}
			} else if _, err := Apply(cs, f.backup); err != nil {
				t.Fatalf("Plan passed but Apply refused: %v", err)
			}

			g := newFixture(t)
			direct := Change{Agent: "claude", Path: filepath.Join(g.home, ".claude", "CLAUDE.md"),
				Kind: KindCreate, New: []byte(c.text), Owned: "instructions",
				BackupRel: "_canon/x", Root: filepath.Join(g.home, ".claude")}
			_, applyErr := Apply([]Change{direct}, g.backup)
			if (applyErr != nil) != c.block {
				t.Fatalf("Apply blocked=%v, want %v: %v", applyErr != nil, c.block, applyErr)
			}
		})
	}
}
