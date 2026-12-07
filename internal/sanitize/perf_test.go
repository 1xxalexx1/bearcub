package sanitize_test

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/sanitize"
)

// noMatchText is about n bytes of prose-like text with no token shape: words,
// punctuation and newlines, with the literal prefixes that trigger shapes
// ("sk-", "bearer", ...) only as ordinary words.
func noMatchText(n int, seed int64, words []string) string {
	r := rand.New(rand.NewSource(seed))
	var b strings.Builder
	for b.Len() < n {
		b.WriteString(words[r.Intn(len(words))])
		switch r.Intn(10) {
		case 0:
			b.WriteString(".\n")
		case 1:
			b.WriteString(", ")
		default:
			b.WriteByte(' ')
		}
	}
	return b.String()[:n]
}

// prose has no shape literal at all; trigger has "bearer" and "sk", which
// make the gated regexes run.
var prose = []string{"the", "task", "risk", "token", "auth", "config", "agent", "skill", "file", "line", "value", "plan", "review", "risk-assessment", "task-execution"}
var trigger = append([]string{"bearer", "sk", "gh", "xox", "akia", "eyj", "k_live", "AIza"}, prose...)

func BenchmarkRedactNoMatch1MB(b *testing.B) {
	in := noMatchText(1<<20, 1, prose)
	b.SetBytes(int64(len(in)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitize.Redact(in)
	}
}

func BenchmarkRedactTrigger1MB(b *testing.B) {
	in := noMatchText(1<<20, 2, trigger)
	b.SetBytes(int64(len(in)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitize.Redact(in)
	}
}

func BenchmarkShortProse1MB(b *testing.B) {
	in := noMatchText(1<<20, 3, prose)
	b.SetBytes(int64(len(in)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitize.Short(in, 1<<30)
	}
}

func BenchmarkTextProse1MB(b *testing.B) {
	in := noMatchText(1<<20, 4, prose)
	b.SetBytes(int64(len(in)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitize.Text(in)
	}
}
