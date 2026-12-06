package sanitize

import (
	"strings"
	"testing"
)

const probe = "evil\x1b]52;c;ZXZpbA==\x07\nrow"

func TestShortStripsEscapesAndLineBreaks(t *testing.T) {
	got := Chrome(probe)
	if strings.ContainsAny(got, "\x1b\x07\n\r\t") {
		t.Fatalf("controls survived: %q", got)
	}
	if got != "evil row" {
		t.Fatalf("got %q", got)
	}
}

func TestShortDropsFormatAndBidi(t *testing.T) {
	in := "a\u202Eb\u2066c\u200Bd\uFEFFe\x7fz"
	got := Chrome(in)
	if got != "abcdez" {
		t.Fatalf("got %q, want %q", got, "abcdez")
	}
}

func TestShortCapsRunes(t *testing.T) {
	long := strings.Repeat("é", 200)
	got := Chrome(long)
	if n := len([]rune(got)); n != MaxShort {
		t.Fatalf("runes = %d, want %d", n, MaxShort)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("no ellipsis: %q", got)
	}
	if Short("abcdef", 4) != "abc…" {
		t.Fatalf("Short(abcdef,4) = %q", Short("abcdef", 4))
	}
	if Short("abc", 4) != "abc" {
		t.Fatal("short string changed")
	}
	if Short("abc", 0) != "" {
		t.Fatal("max 0 must give empty")
	}
}

func TestShortCollapsesSpaces(t *testing.T) {
	if got := Short("  a \t\n b  ", 40); got != "a b" {
		t.Fatalf("got %q", got)
	}
}

func TestTextKeepsLinesAndDropsControls(t *testing.T) {
	if got := Text("a\r\nb\x1b\x07\tc\rd"); got != "a\nb\tc\nd" {
		t.Fatalf("Text = %q", got)
	}
	if got := Text("ok\u200bzw\x9b"); got != "okzw" {
		t.Fatalf("format and C1 characters survived: %q", got)
	}
}

func TestRedactShapes(t *testing.T) {
	cases := map[string]string{
		"key sk-abcdefghijklmnop1234 here":               "key •••• here",
		"gh ghp_0123456789abcdefghijKL":                  "gh ••••",
		"github_pat_11ABCDEFG0123456789_xyz":             "••••",
		"slack xoxb-1234567890-abcdefghij":               "slack ••••",
		"aws AKIAABCDEFGHIJKLMNOP end":                   "aws •••• end",
		"Authorization: Bearer abc.def-123":              "Authorization: ••••",
		"Authorization: Bearer abcdef0123456789ABCDEF.x": "Authorization: ••••",
		"plain text, no secrets":                         "plain text, no secrets",
	}
	for in, want := range cases {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

// reviewerExamples is the before and after table for the shapes a review
// flagged. want is what Redact must give; shaped is what SecretShaped must
// give. Redact is aggressive, so placeholders and prose after Bearer are masked
// too; SecretShaped is precise and passes them.
var reviewerExamples = []struct {
	name, in, want string
	shaped         bool
}{
	{"key-sk-proj prefix", "key-sk-proj-0123456789abcdefSECRET", "key-••••", true},
	{"token-ghp prefix", "token-ghp_0123456789abcdefghijKL", "token-••••", true},
	{"OPENAI_KEY_ sk", "OPENAI_KEY_sk-0123456789abcdefSECRET", "OPENAI_KEY_••••", true},
	{"slack-xoxb", "slack-xoxb-1234567890-abcdefghij", "slack-••••", true},
	{"x-AKIA", "x-AKIAABCDEFGHIJKLMNOP", "x-••••", true},
	{"sk-proj example word", "sk-proj-0123456789abcdef-example-body", "••••", true},
	{"sk short body no digit", "sk-abcdefghijklmnopqrstuvwx", "••••", false},
	{"Bearer short", "Bearer abcdefgh", "••••", false},
	{"Bearer mixed value", "Bearer AbCdEf1234%5678XyZ", "••••", true},
	{"Bearer lowercase", "authorization: bearer AbCdEf1234%5678XyZ", "authorization: ••••", true},
	{"Google AIza", "AIzaSyA-0123456789abcdefghijklmnopqrstu", "••••", true},
	{"bare JWT", "eyJhbGciOiJI.eyJzdWJqwe12.sigSIGsigSIG_12", "••••", true},
	{"aws_secret_access_key=", "aws_secret_access_key=wJalrXUtnFEMI/K7MDENG", "aws_secret_access_key=••••", true},
	{"sk_live stripe", "sk_live_0123456789abcdefgh", "••••", true},
	{"rk_test stripe", "rk_test_0123456789abcdefgh", "••••", true},
	{"sk-ant", "sk-ant-api03-0123456789abcdefSECRET", "••••", true},
	{"github_pat", "github_pat_11ABCDEFG0123456789_xyz", "••••", true},
	{"task-execution", "task-execution", "task-execution", false},
	{"Bearer token auth", "Bearer token auth", "•••• auth", false},
	{"GITHUB_TOKEN= empty", "GITHUB_TOKEN=", "GITHUB_TOKEN=", false},
	{"API_KEY=<your key>", "API_KEY=<your key>", "API_KEY=<your key>", false},
	{"ghp_ placeholder", "ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx", "••••", false},
	{"Bearer placeholder", "Authorization: Bearer your_token_value_123456", "Authorization: ••••", false},
}

func TestReviewerExamples(t *testing.T) {
	for _, c := range reviewerExamples {
		t.Run(c.name, func(t *testing.T) {
			if got := Redact(c.in); got != c.want {
				t.Errorf("Redact(%q) = %q, want %q", c.in, got, c.want)
			}
			if got := SecretShaped(c.in); got != c.shaped {
				t.Errorf("SecretShaped(%q) = %v, want %v", c.in, got, c.shaped)
			}
		})
	}
}

// TestRedactMasksWhatTheOldRuleMissed: the shapes added after the loosening
// are masked, and a value in a longer alnum run on the left is not.
func TestRedactAddedShapes(t *testing.T) {
	cases := map[string]string{
		"AIzaSyA-0123456789abcdefghijklmnopqrstu end": "•••• end",
		"sk_live_0123456789abcdefgh":                  "••••",
		"xsk_live_0123456789abcdefgh":                 "xsk_live_0123456789abcdefgh",
		"xghp_0123456789abcdefghijKL":                 "xghp_0123456789abcdefghijKL",
		"Authorization: BEARER abc123":                "Authorization: ••••",
	}
	for in, want := range cases {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestRedactKeepsTaskWords: word-internal prefixes are not tokens.
func TestRedactIgnoresWordInternalPrefixes(t *testing.T) {
	same := []string{
		"task-execution-plan-for-2026 and risk-assessment-framework",
		"the task-concise-summary-of-the-task",
	}
	for _, in := range same {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q, want unchanged", in, got)
		}
		if SecretShaped(in) {
			t.Errorf("SecretShaped(%q) = true", in)
		}
	}
}

// TestSecretShapedProse: prose and placeholders are not secret-shaped.
func TestSecretShapedProse(t *testing.T) {
	same := []string{
		"Bearer token auth is used by the API",
		"Authorization: Bearer $TOKEN",
		"Authorization: Bearer ${API_TOKEN}",
		"Authorization: Bearer <your_token_here_123>",
		"Authorization: Bearer your_token_value_123456",
		"export GITHUB_TOKEN=",
		"API_KEY=<your key>",
		"ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
		"sk-abcdefghijklmnopqrstu",
		"the example uses sk-example-placeholder-key",
		`AWS_SECRET_ACCESS_KEY="{STOLE...KEY}"`,
		`"Bearer eyJhbG...NiJ9...";`,
		`"Bearer {hardcoded_jwt}";`,
	}
	for _, in := range same {
		if SecretShaped(in) {
			t.Errorf("SecretShaped(%q) = true, want false", in)
		}
	}
}

// TestSecretShapedRealShapes: real-shaped keys are found at the start of text,
// after punctuation and after a word joined by "-" or "_".
func TestSecretShapedRealShapes(t *testing.T) {
	yes := []string{
		"sk-proj-0123456789abcdefSECRET",
		"key=sk-proj-0123456789abcdefSECRET.",
		`"token":"sk-or-v1-CANARY-0123456789abcdef"`,
		"key-sk-proj-0123456789abcdefSECRET",
		"ghp_0123456789abcdefghijKL, then",
		"Authorization: Bearer AbCdEf1234%5678XyZ",
		"eyJhbGciOiJI.eyJzdWJqwe12.sigSIGsigSIG_12",
	}
	for _, in := range yes {
		if !SecretShaped(in) {
			t.Errorf("SecretShaped(%q) = false, want true", in)
		}
	}
}

// Fake keys only. Mistral-shape is a bare 32-hex value.
const (
	fakeAnt     = "sk-ant-api03-FAKEFAKEFAKEFAKEFAKE1234"
	fakeProj    = "sk-proj-FAKEFAKEFAKEFAKEFAKE1234"
	fakeMistral = "9f8e7d6c5b4a39281706f5e4d3c2b1a0"
	fakeGH      = "ghp_FAKEFAKEFAKEFAKEFAKE1234567890"
)

// TestRedactAssignmentAndHexShapes is the table for the generic assignment
// rule, the URL query rule and the standalone 32-hex rule.
func TestRedactAssignmentAndHexShapes(t *testing.T) {
	mask := map[string]string{
		"bare mistral":                fakeMistral,
		"json api_key":                `{"api_key":"` + fakeMistral + `"}`,
		"env MISTRAL_API_KEY=":        "MISTRAL_API_KEY=" + fakeMistral,
		"env quoted":                  `MISTRAL_API_KEY="` + fakeMistral + `"`,
		"yaml api_key:":               "api_key: " + fakeMistral,
		"cli --api-key VALUE":         "--api-key " + fakeMistral,
		"url ?key=":                   "https://example.invalid/v1/models?key=" + fakeMistral,
		"url &token=":                 "https://example.invalid/x?a=1&token=abcdefghijklmnop1234",
		"auth_token=":                 "auth_token=abcdefghijklmnop1234",
		"password short ok at 8":      "password=hunter2hunter",
		"sk-ant fake":                 fakeAnt,
		"sk-proj fake":                fakeProj,
		"ghp fake":                    fakeGH,
		"sk-ant in JSON":              `{"token":"` + fakeAnt + `"}`,
		"32 hex mixed letters digits": "id 0123456789abcdef0123456789abcdEF end",
	}
	want := map[string]string{
		"bare mistral":                "••••",
		"json api_key":                `{"api_key":"••••"}`,
		"env MISTRAL_API_KEY=":        "MISTRAL_API_KEY=••••",
		"env quoted":                  `MISTRAL_API_KEY="••••"`,
		"yaml api_key:":               "api_key: ••••",
		"cli --api-key VALUE":         "--api-key ••••",
		"url ?key=":                   "https://example.invalid/v1/models?key=••••",
		"url &token=":                 "https://example.invalid/x?a=1&token=••••",
		"auth_token=":                 "auth_token=••••",
		"password short ok at 8":      "password=••••",
		"sk-ant fake":                 "••••",
		"sk-proj fake":                "••••",
		"ghp fake":                    "••••",
		"sk-ant in JSON":              `{"token":"••••"}`,
		"32 hex mixed letters digits": "id •••• end",
	}
	for name, in := range mask {
		if got := Redact(in); got != want[name] {
			t.Errorf("%s: Redact(%q) = %q, want %q", name, in, got, want[name])
		}
	}
}

// TestRedactLeavesCommonHexAndProse: git SHAs, sha256 digests, dashed UUIDs,
// short hex and ordinary prose are not masked.
func TestRedactLeavesCommonHexAndProse(t *testing.T) {
	same := []string{
		"commit 3f786850e387550fdab836ed7e6dc881de23001b landed",                  // git SHA-1, 40 hex
		"sha256 e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", // 64 hex
		"id 123e4567-e89b-12d3-a456-426614174000",                                 // dashed UUID
		"color ff00aa and 9f8e7d6c5b4a39281706f5e4d3c2b1a",                        // short hex, 31 chars
		"digits 12345678901234567890123456789012 only",                            // 32 digits, no letter
		"letters abcdefabcdefabcdefabcdefabcdefab only",                           // 32 hex letters, no digit
		"password: hunter2", // short password
		"the key = value pairs",
		"secret management strategies and token authentication",
		"api key rotation policy",
		"GITHUB_TOKEN=",
		"API_KEY=<your key>",
		"task-execution-plan",
	}
	for _, in := range same {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q, want unchanged", in, got)
		}
	}
}
