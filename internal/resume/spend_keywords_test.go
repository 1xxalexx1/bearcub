package resume

import "testing"

// One example line per spend built-in, keyed by its pattern. The test below
// fails when a spend built-in has no example, so a new phrase cannot be added
// without checking that the prefilter keywords reach it.
var spendExamples = []struct {
	re, line string
}{
	{`\bquota exceeded\. check your plan and billing details\b`, "Quota exceeded. Check your plan and billing details."},
	{`\byour api (?:key|project|organi[sz]ation) has reached its spend limit\b`, "Your API key has reached its spend limit."},
	{`\bto use codex with your chatgpt plan, upgrade to plus\b`, "To use Codex with your ChatGPT plan, upgrade to Plus."},
	{`\b(?:you(?:['’]re| are)|your workspace is) out of credits\b`, "You're out of credits."},
	{`\byou hit your spend cap set (?:in your workspace|by the owner of your workspace)\b`, "You hit your spend cap set in your workspace."},
	{`\busage limit reached\. you(?:['’]ve| have) reached your usage limit\. increase your limits\b`, "Usage limit reached. You've reached your usage limit. Increase your limits."},
	{`\byou(?:['’]ve| have) reached your workspace credit limit\b`, "You've reached your workspace credit limit."},
	{`\bspend limit (?:reached|hit|exceeded)\b`, "Spend limit reached."},
	{`\byou(?:['’]ve| have) (?:reached|hit|exceeded) your [^\n]{0,40}?spend limit\b`, "You've hit your monthly spend limit."},
	{`\b(?:you(?:['’]re| are)|your (?:org|organi[sz]ation) (?:is|are)) out of (?:usage credits|extra usage)\b`, "Your organization is out of usage credits."},
	{`\busage credits ran out\b`, "Usage credits ran out before the response was finished."},
	{`\bbilling or credits exhausted:`, "Billing or credits exhausted: check the account."},
	{`\breported that billing, credits, or account entitlement is exhausted\b`, "Anthropic reported that billing, credits, or account entitlement is exhausted"},
	{`\breported that your claude subscription usage is exhausted\b`, "reported that your Claude subscription usage is exhausted"},
	{`\bthe model provider reports no credit left\b`, "The model provider reports no credit left."},
	{`\b(?:credit access|included usage) paused\b`, "Credit access paused."},
	{`\byour nous credit balance is exhausted\b`, "Your Nous credit balance is exhausted."},
	{`\breports your credits or billing are exhausted\b`, "OpenRouter reports your credits or billing are exhausted."},
	{`\bbudget exhausted\b`, "Vibe budget exhausted."},
}

// Every spend phrase has an example, the example is a spend line for its own
// agent family's rule, and the prefilter keeps it.
func TestEverySpendPhraseHasAPrefilterKeyword(t *testing.T) {
	byRe := make(map[string]string, len(spendExamples))
	for _, e := range spendExamples {
		byRe[e.re] = e.line
	}
	seen := 0
	for _, b := range builtins {
		// The Codex error-cell copies (withCodexCells) repeat an original phrase
		// behind the "■ " cell; the original is checked here.
		if b.kind != KindSpend || b.gate == gateCodexCell || b.gate == gateCodexCellNotRetry {
			continue
		}
		seen++
		line, ok := byRe[b.re.String()[len("(?i)"):]]
		if !ok {
			t.Errorf("spend phrase %q has no example in spendExamples", b.re.String())
			continue
		}
		if !SpendCandidate(line) {
			t.Errorf("spend phrase %q: its example %q has no prefilter keyword", b.re.String(), line)
		}
		if firstAccepted(b.re, b.gate, spendLine(line)) == nil {
			t.Errorf("spend phrase %q does not match its example %q", b.re.String(), line)
		}
		agent := b.agent
		if agent == "*" {
			agent = "claude"
		}
		if !HasSpend(agent, line) {
			t.Errorf("spend phrase %q: HasSpend(%s) false for its example", b.re.String(), agent)
		}
	}
	if seen != len(spendExamples) {
		t.Errorf("%d spend built-ins, %d examples: the table and the examples differ", seen, len(spendExamples))
	}
}

// A usage line or ordinary output is not a spend candidate, and a candidate is
// never a verdict on its own (HasSpend decides).
func TestSpendCandidateIsOnlyAPrefilter(t *testing.T) {
	for _, l := range []string{"output line 3", "You've hit your limit · resets 3pm", "rate limit reached"} {
		if SpendCandidate(l) {
			t.Errorf("SpendCandidate(%q) = true", l)
		}
	}
	if SpendCandidate("the plan is ready") != true {
		t.Error("a word from the list is not a candidate")
	}
	if HasSpend("claude", "the plan is ready") {
		t.Error("a candidate line is a spend verdict without HasSpend's rules")
	}
}
