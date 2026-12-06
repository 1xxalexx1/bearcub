package sanitize

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Unicode spaces that unicode.IsSpace accepts but RE2's \s does not.
var uniSpaces = []string{" ", "\u0085", " ", " ", "　", " "}

// TestBearerUnicodeSpaceNoPanic: a Bearer separator made of Unicode spaces must
// not panic the strict check (strings.Fields used to return one field).
func TestBearerUnicodeSpaceNoPanic(t *testing.T) {
	inputs := []string{"Bearer  ", "Bearer   ", "Authorization: Bearer   x"}
	for _, sp := range uniSpaces {
		inputs = append(inputs, "Bearer "+sp, "Bearer "+sp+sp, "bearer"+sp+sp+"tok", "Bearer "+sp+"AbCdEf1234%5678XyZ")
	}
	for _, in := range inputs {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("SecretShaped(%q) panicked: %v", in, r)
				}
			}()
			_ = SecretShaped(in)
			_ = Redact(in)
		}()
	}
	if SecretShaped("Bearer   ") {
		t.Errorf("SecretShaped(bare Bearer with spaces) = true, want false")
	}
	// A real value after a Unicode-space separator is still a secret.
	if !SecretShaped("Authorization: Bearer AbCdEf1234%5678XyZ") {
		t.Errorf("SecretShaped(Bearer + NBSP + value) = false, want true")
	}
}

// TestBearerElidedTrailingPunct: a real token followed by "..." or "***" is a
// secret; an elision inside the value stays a placeholder.
func TestBearerElidedTrailingPunct(t *testing.T) {
	yes := []string{
		"Authorization: Bearer AbCdEf1234%5678XyZ...",
		"Authorization: Bearer AbCdEf1234%5678XyZ***",
		"Authorization: Bearer AbCdEf1234%5678XyZ...,",
		`curl -H "Authorization: Bearer AbCdEf1234%5678XyZ"`,
		"Bearer sk-realtoken0123456789abcdef...",
	}
	no := []string{
		"Authorization: Bearer ***",
		`"Bearer eyJhbG...NiJ9...";`,
		"Authorization: Bearer eyJhbG...NiJ9",
		"Authorization: Bearer AbCd...EfGh1234",
	}
	for _, in := range yes {
		if !SecretShaped(in) {
			t.Errorf("SecretShaped(%q) = false, want true", in)
		}
	}
	for _, in := range no {
		if SecretShaped(in) {
			t.Errorf("SecretShaped(%q) = true, want false", in)
		}
	}
}

// TestPlaceholderSuffixIsNotAPlaceholder: a key with a high-entropy body and a
// placeholder-looking suffix is still a secret.
func TestPlaceholderSuffixIsNotAPlaceholder(t *testing.T) {
	yes := []string{
		"OPENAI_API_KEY=sk-proj-AbCdEfGh1234567890IjKl-yourkeyhere",
		"key sk-proj-AbCdEfGh1234567890IjKl_{x}",
		"key sk-proj-AbCdEfGh1234567890IjKl-your_key_here",
		"ghp_AbCdEf1234567890IjKlMn-xxxxxxxx",
		"Authorization: Bearer AbCdEf1234%5678XyZ0123-yourtoken",
	}
	for _, in := range yes {
		if !SecretShaped(in) {
			t.Errorf("SecretShaped(%q) = false, want true", in)
		}
	}
	// Short prefixes with a placeholder body stay placeholders.
	no := []string{
		"sk-yourkeyhere0123456789",
		"ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
		"Authorization: Bearer your_token_value_123456",
	}
	for _, in := range no {
		if SecretShaped(in) {
			t.Errorf("SecretShaped(%q) = true, want false", in)
		}
	}
}

// FuzzSecretShapedNoPanic: SecretShaped never panics and never misreports a
// string with no token shape at all.
func FuzzSecretShapedNoPanic(f *testing.F) {
	seeds := []string{"Bearer  ", "Bearer  ", "sk-proj-0123456789abcdefSECRET", "eyJhbG...NiJ9...", "aws_secret_access_key= x", "AKIAABCDEFGHIJKLMNOP"}
	for _, sp := range uniSpaces {
		seeds = append(seeds, "Bearer"+sp+"x", "Bearer "+sp)
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_ = SecretShaped(s)
		if !utf8.ValidString(s) {
			return
		}
		if SecretShaped(s) && Redact(s) == s {
			t.Errorf("SecretShaped(%q) is true but Redact leaves it unchanged", s)
		}
	})
}

// FuzzRedactNoPanic: Redact never panics, and its output is valid UTF-8 when the
// input is.
func FuzzRedactNoPanic(f *testing.F) {
	seeds := []string{"Bearer  ", "sk-proj-0123456789abcdefSECRET end", "ghp_0123456789abcdefghijKL", "xoxb-1234567890-abcdefghij", "AIzaSyA-0123456789abcdefghijklmnopqrstu"}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := Redact(s)
		if utf8.ValidString(s) && !utf8.ValidString(out) {
			t.Errorf("Redact(%q) produced invalid UTF-8", s)
		}
		if strings.Contains(s, "sk-proj-0123456789abcdefSECRET") && strings.Contains(out, "SECRET") {
			t.Errorf("Redact(%q) left the secret: %q", s, out)
		}
	})
}
