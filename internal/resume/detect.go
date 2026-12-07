package resume

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// KindSpend is the Kind of a hit for a spend or credit cap ("monthly spend
// limit", "out of usage credits"). Waiting does not clear these, so auto-resume
// must not schedule them. The zero Kind is an ordinary usage or rate limit.
const KindSpend = "spend"

// Hit is one limit found in agent output. ResetAt is zero when the text gives
// no usable reset time. Kind is "" for a usage or rate limit and KindSpend for
// a spend cap.
type Hit struct {
	Pattern string
	// Phrase is the text the pattern matched, as printed (it may hold a newline
	// when the phrase wraps). The UI keys its freshness on Pattern and the
	// normalised Phrase, so a re-wrapped copy is the same limit.
	Phrase  string
	Kind    string
	ResetAt time.Time
	// TooFar is set when the text gave a reset more than maxResetAhead away. The
	// reset is then ignored (ResetAt is zero) and the fallback wait applies.
	TooFar bool
	// Line is the output line the limit was matched on (the history shows it).
	// It is agent text: callers sanitize it before showing it.
	Line string
	// FromConfig is set when the hit came from a [[resume.pattern]] of the
	// config, not from a built-in detector.
	FromConfig bool
}

// gate is an extra check a builtin match must pass after its regexp matches.
type gate int

const (
	gateNone gate = iota
	// gateEvent: the phrase must start its line, after an optional status glyph
	// and agent or error label ("⎿", "Claude AI", "Error:", "rpc error -32603:"),
	// and must not be followed by a percentage, "alert" or a table pipe. Mid-
	// sentence uses, indented, list, quoted and table lines are printed text.
	gateEvent
	// gateHermesClock: "Limit resets at HH:MM" must be on its own line, or sit
	// on the line right after (or after it on the same line) a hermes lead.
	gateHermesClock
	// gateEventNotRetry: gateEvent, and the line of the match must not say
	// "retry"/"retrying", and must not be Hermes's "Model fallback:" notice.
	// Claude prints retry waits with a status code, and those are not limit
	// events. Hermes's switch notice (agent/chat_completion_helpers.py:2021)
	// echoes the provider's "HTTP 429" and the turn goes on on the fallback
	// model, so it is not a limit event. Every status-code rule uses this gate:
	// a code in prose or data ("handles HTTP 429 responses", `"code": 429,`)
	// is not an event.
	gateEventNotRetry
	// gateEventNotFast: gateEvent, and the line of the match has no "fast" word.
	// Claude's fast-mode limits ("your fast limit") are not resume triggers.
	gateEventNotFast
	// gateMessage: the line of the match must start the line (after the event
	// glyphs and labels, or after a provider label from hermesProviders), and must
	// not be a table row or a percentage readout; see acceptMessage. Hermes's own
	// copy uses it in every scan, and DetectMessage reads a turn's final message
	// with it.
	gateMessage
	// gateCodexCell: Codex's own usage and rate-limit copy is read only when the
	// line is Codex's error cell, "■ {message}" (tui/src/history_cell/notices.rs:363-367),
	// or exec's "ERROR: {message}" (exec/src/event_processor_with_human_output.rs:264).
	// Every usage-limit error reaches the TUI through on_error, which adds that
	// cell (tui/src/chatwidget/turn_runtime.rs:407-410, :480-534), so a bare line
	// is not Codex's error. A retry-status detail line is bare, so it cannot arm.
	gateCodexCell
	// gateCodexCellNotRetry: gateCodexCell, and the line of the match does not
	// say "retry" and is not Hermes's fallback notice (gateEventNotRetry's rule).
	gateCodexCellNotRetry
)

// fastWordRe is the fast-mode word that gateEventNotFast rejects.
var fastWordRe = regexp.MustCompile(`(?i)\bfast\b`)

// builtin is a built-in detector. agent "*" applies to every agent, and "!name"
// to every agent but name (agentFor).
// UNVERIFIED for claude and hermes (no captured output yet; see
// docs/agents/*.md). The codex entries are taken from the Codex source at
// rust-v0.172.0 (docs/agents/codex.md), cited at each entry. The vibe entries
// are taken from the Vibe 3.1.3 source, cited at each entry and in docs/agents/vibe.md.
type builtin struct {
	agent string
	kind  string
	gate  gate
	re    *regexp.Regexp
	// tui: the copy is the TUI's own turn-error text, not the final message of
	// an ACP turn, so DetectMessage skips it (see tuiOnlyPatterns).
	tui bool
}

// tuiOnlyPatterns are the hermes built-ins whose copy only the TUI prints
// (ui-tui/src/i18n/en/userMessages.ts:86, :118 and libText.ts:63, :69) or that
// the credit tracker prints as a status notice (agent/credits_tracker.py:186-188).
// They are never a turn's final message, so DetectMessage does not read them.
// The keys are the table's own pattern strings.
var tuiOnlyPatterns = map[string]bool{
	`\bthe model provider reports no credit left\b`:     true,
	`\byour nous credit balance is exhausted\b`:         true,
	`\breports your credits or billing are exhausted\b`: true,
	`\bthe model provider is rate-limiting requests\b`:  true,
	`\b(?:credit access|included usage) paused\b`:       true,
}

func mustBuiltins(list []struct {
	agent, kind string
	gate        gate
	re          string
}) []builtin {
	out := make([]builtin, 0, len(list))
	for _, b := range list {
		out = append(out, builtin{agent: b.agent, kind: b.kind, gate: b.gate, re: regexp.MustCompile("(?i)" + b.re), tui: tuiOnlyPatterns[b.re]})
	}
	return out
}

// eventPrefixRe is what may come before a limit phrase on its line: nothing,
// or one of the agents' own status glyphs (⎿ tool-result connector, ✗, ✕, ●, ⚠;
// ✕ is Hermes's window-limit and credit notice mark, agent/credits_tracker.py;
// ⏳ is Hermes's Nous wait line, agent/turn_api_call.py:267),
// which may sit after the indentation Claude Code puts in front of a connector,
// then any run of agent or error labels ("Claude AI", "Error:", "acp:",
// "rpc error -32603:", "API error occurred:" (Vibe's SDK line), "Provider said:"
// (Hermes's provider text, agent/turn_failure_copy.py)). Anything else
// (indentation, a list marker, a quote mark, a table pipe, a diff sign, words of
// prose) means the phrase is printed text.
//
// ■ is not here: it is Codex's error cell ("■ {message}",
// codex-rs/tui/src/history_cell/notices.rs:363-367 at rust-v0.172.0), and only
// the Codex copies of the rules read it (withCodexCells, gateCodexCell).
var eventPrefixRe = regexp.MustCompile(`(?i)^(?:\s*[⎿✗✕●⚠⏳]\s*)?(?:(?:claude(?:\s+ai)?|acp|vibe|codex|hermes|your|error|warning|api\s+error(?:\s+occurred)?|provider\s+said|rpc\s+error(?:\s+-?\d+)?)[\s:]*)*$`)

// eventTailRe is what may not follow a limit phrase: a percentage readout
// ("limit reached 80%") or an alert setting ("spend limit reached alert").
var eventTailRe = regexp.MustCompile(`(?i)^[\s(\[]*(?:\d+(?:\.\d+)?\s*%|alerts?\b)`)

// builtins match limit EVENTS, not topics. Ordinary agent prose ("I added a
// rate limit of 100 requests per minute", "the retry loop will try again in a
// moment") must not match, because a match with auto-resume on types into a
// live agent. A reset time is never a detector of its own: it is read only from
// the line of a match (or the line after it), see match.
//
// Chat panes scan error text, RPC errors and notices only, never model prose;
// see docs/features/auto-resume.md.
//
// Gate audit (every built-in is gated; none is a bare phrase):
//   - "*" spend, usage, quota and "limit will reset" lines: gateEvent (the event
//     prefix, no percentage or alert tail, no table pipe).
//   - "*" status-code lines (HTTP/API Error/Error: 429, "429 Too Many Requests",
//     "Request rejected (429)", Vibe's "API error occurred: Status 429"):
//     gateEventNotRetry. A code in prose, JSON or a log line is printed text.
//   - "*" "you've hit your ... limit" lines: gateEventNotFast (fast mode is not a trigger).
//   - Vibe lines: gateEvent (Vibe's own gave-up copy, its exact format).
//   - Hermes's own copy (every "hermes" line but the clock): gateMessage, the
//     event prefix or a provider label ("OpenRouter rate-limited ..."), so a
//     phrase quoted, indented or mid-sentence in prose is not a limit.
//   - Hermes "Limit resets at HH:MM": gateHermesClock (its own line, or under a lead).
//
// A user's own extra pattern (config [resume] patterns) is not gated: the user
// wrote it, and it is the only text the user can add to the scan.
//
// Claude Code (2.1.332 strings, not a live limit): "You've hit your limit",
// "You’ve hit your session limit" (fast-mode limits are not triggers), each with an
// optional " · resets 3pm" on the same line. The apostrophe may be ASCII or
// curly (U+2019). Spend caps come first, so "You've hit your monthly spend
// limit" is a spend hit, not a usage limit.
var builtins = withCodexCells(mustBuiltins([]struct {
	agent, kind string
	gate        gate
	re          string
}{
	// Codex spend, plan and credit copy (KindSpend: waiting does not clear it).
	// Source at codex-rs, rust-v0.172.0. These go before the generic usage lines
	// below, because the first matching built-in wins.
	// protocol/src/error.rs:231 (QuotaExceeded, from insufficient_quota or
	// credit_balance_exhausted, codex-api/src/error.rs:106 and codex-api/src/api_bridge.rs:274).
	{"*", KindSpend, gateEvent, `\bquota exceeded\. check your plan and billing details\b`},
	// protocol/src/error.rs:233-236: "Your API key|project|organization has reached its spend limit."
	{"*", KindSpend, gateEvent, `\byour api (?:key|project|organi[sz]ation) has reached its spend limit\b`},
	// protocol/src/error.rs:239-241 (UsageNotIncluded): a plan that cannot use Codex.
	{"*", KindSpend, gateEvent, `\bto use codex with your chatgpt plan, upgrade to plus\b`},
	// Workspace credits: protocol/src/error.rs:905 and :911 (UsageLimitReached type
	// WorkspaceOwner/MemberCreditsDepleted), tui/src/chatwidget/turn_runtime.rs:507
	// ("You're out of credits. Your workspace is out of credits.") and
	// tui/src/chatwidget/rate_limits.rs:646.
	{"*", KindSpend, gateEvent, `\b(?:you(?:['’]re| are)|your workspace is) out of credits\b`},
	// Workspace spend cap set by the owner: protocol/src/error.rs:917 and :923.
	{"*", KindSpend, gateEvent, `\byou hit your spend cap set (?:in your workspace|by the owner of your workspace)\b`},
	// The owner-cap copy the TUI prints itself (turn_runtime.rs:512).
	{"*", KindSpend, gateEvent, `\busage limit reached\. you(?:['’]ve| have) reached your usage limit\. increase your limits\b`},
	// The TUI's workspace-credit prompt title (rate_limits.rs:645).
	{"*", KindSpend, gateEvent, `\byou(?:['’]ve| have) reached your workspace credit limit\b`},
	{"*", KindSpend, gateEvent, `\bspend limit (?:reached|hit|exceeded)\b`},
	{"*", KindSpend, gateEvent, `\byou(?:['’]ve| have) (?:reached|hit|exceeded) your [^\n]{0,40}?spend limit\b`},
	// 2.1.332 strings 467061, 467071, 477827 ("Your organization is out of usage
	// credits."), 595416 ("Usage credits ran out before the response was finished").
	{"*", KindSpend, gateEvent, `\b(?:you(?:['’]re| are)|your (?:org|organi[sz]ation) (?:is|are)) out of (?:usage credits|extra usage)\b`},
	{"*", KindSpend, gateEvent, `\busage credits ran out\b`},
	// Hermes goes before the generic 429 line: its final message carries a
	// "Provider said: ... 429" line, and the reset must come from the lead line.
	// Hermes v0.23.5 source strings (agent/turn_failure_copy.py), not a live
	// limit. "Retrying in 4.2s (attempt 2/5)..." (agent/turn_recovery.py:1529)
	// is Hermes retrying by itself and is deliberately not a detector, and
	// neither is "rate limited — resets in 2h, retrying in 300s" (1541).
	//
	// Spend and billing first, so a "Limit resets at" line printed after a
	// billing message (agent/turn_recovery.py _stamp_limit_reset) is still a
	// spend hit when both lines are in one scan. Each phrase is a whole Hermes
	// sentence or label, not a word: provider text echoed after "Provider said:"
	// or a fallback notice must not match.
	//
	// "Billing or credits exhausted: <summary>" is the final text
	// (agent/conversation_loop.py:610). The "— switching to fallback provider"
	// line (agent/turn_recovery.py:1753) and the "❌ Billing ... —" status
	// (1235) use an em dash and are not matched. The unverified billing copy
	// ("Provider reported usage/credit exhaustion (unverified ...)", 607) is
	// not a spend hit either: it says the error may be a content-filter reject.
	{"hermes", KindSpend, gateMessage, `\bbilling or credits exhausted:`},
	// agent/conversation_loop.py:581 (billing, a provider other than Anthropic) and
	// :566 (Anthropic subscription extra-usage exhausted; the "may be" hedge at 551 is excluded).
	{"hermes", KindSpend, gateMessage, `\breported that billing, credits, or account entitlement is exhausted\b`},
	{"hermes", KindSpend, gateMessage, `\breported that your claude subscription usage is exhausted\b`},
	// The TUI's own turn-error copy: ui-tui/src/i18n/en/userMessages.ts:86, 90, 141.
	{"hermes", KindSpend, gateMessage, `\bthe model provider reports no credit left\b`},
	// Credit access paused (no credits) and included usage paused (payment
	// failed or no card): agent/credits_tracker.py:186-188, the "✕" notices.
	{"hermes", KindSpend, gateMessage, `\b(?:credit access|included usage) paused\b`},
	// TUI billing dialog: ui-tui/src/i18n/en/libText.ts:63 and :69.
	{"hermes", KindSpend, gateMessage, `\byour nous credit balance is exhausted\b`},
	{"hermes", KindSpend, gateMessage, `\breports your credits or billing are exhausted\b`},
	// Hermes v0.23.5 source strings (agent/turn_failure_copy.py), not a live
	// limit. "rate-limited every one of N attempts" is the final line after
	// Hermes's own retries; "is rate-limiting requests right now" is the
	// first-attempt lead. The "its usage limit resets in ~5h" tail is the
	// one exhausted_copy writes (line 439), with format_reset_window's "~5h"
	// or "~45 min" (agent/retry_utils.py:104-107). The bare "usage limit
	// resets in" phrase is not matched: a provider body can echo it after a
	// fallback notice ("rate limit: ...").
	{"hermes", "", gateMessage, `\brate-limited every one of \d+ attempts\b`},
	{"hermes", "", gateMessage, `\bis rate-limiting requests right now\b`},
	{"hermes", "", gateMessage, `\bits usage limit resets in ~\d+(?:h| min)\b`},
	// No reset time: the TUI's "Wait a moment, then /retry" copy for a rate
	// limit (ui-tui/src/i18n/en/userMessages.ts:118 and :134). Fallback notices
	// say "is rate-limiting requests" mid-sentence, and they are not matched.
	{"hermes", "", gateMessage, `\bthe model provider is rate-limiting requests\b`},
	// The Nous account rate limit, with "it resets in 2m 14s" (agent/turn_api_call.py:267).
	{"hermes", "", gateMessage, `\bnous account has hit its rate limit\b`},
	// The free tier's sign-in wall. Its reset is spoken ("It refreshes in about
	// 5 minutes", hermes_cli/anon_sign_in.py:38), so it has no reset time and
	// takes the fallback wait (anon_sign_in.py:38-40).
	{"hermes", "", gateMessage, `\byou(?:['’]ve| have) used up the allowance for chatting without signing in\b`},
	// Case-sensitive on purpose: the source string starts with a capital "L",
	// and lowercase prose ("the limit resets at 12:00") must not match.
	{"hermes", "", gateHermesClock, `(?-i:\bLimit resets at \d{1,2}:\d{2}\b)`},
	// Fast mode limits are not triggers (strings 747065, 747237, 659810-659813:
	// fast mode is a separate high-speed rate limit with its own reset). Neither
	// the generic line nor the "you've hit your" line may match a fast form.
	{"!codex", "", gateEvent, `\b(?:usage|rate|session|weekly|5-hour|daily) limit (?:reached|hit|exceeded)\b`},
	{"!codex", "", gateEventNotFast, `\byou(?:['’]ve| have) (?:reached|hit|exceeded) (?:your|the) .{0,30}?limit\b`},
	// Codex's usage and rate-limit copy, read only from its error cell or exec's
	// ERROR: line (gateCodexCell). "rate limit exceeded: …" and "Please try again in
	// 11.054s." on a bare line, or under a "Reconnecting... 2/5" retry, are not hits.
	{"codex", "", gateCodexCell, `\b(?:usage|rate|session|weekly|5-hour|daily) limit (?:reached|hit|exceeded)\b`},
	{"codex", "", gateCodexCell, `\byou(?:['’]ve| have) (?:reached|hit|exceeded) (?:your|the) .{0,30}?limit\b`},
	{"*", "", gateEvent, `\blimit will reset\b`},
	{"*", "", gateEvent, `\bquota (?:exceeded|exhausted)\b`},
	// Claude 2.1.332 (strings 595425-595429): "Request rejected (429)". A 429 line
	// that also says "retrying" is Claude retrying by itself (strings 490739,
	// 591522, 608101), so gateEventNotRetry drops it.
	// Every status-code form needs an event prefix: a code in prose or data
	// ("handles HTTP 429 responses", `"code": 429,`, "status=429 backing off")
	// is printed text. "HTTP 429" and "Error: 429" take a space or colon before
	// the code, not "=", and "code" is not a form (a JSON field).
	//
	// Claude's own status-code lines are its "API Error" forms only: "API Error:
	// 429", "API Error (429)", "API Error ... status 429", and "Request rejected
	// (429)". Under the tool-result connector (⎿) a "HTTP 429" or "Error: 429"
	// line is tool output (a fetch, an API the tool called), and so is a bare
	// "429 Too Many Requests" or "Error: 429 ..." line. So the bare forms are not
	// rules for claude ("!claude" below).
	{"*", "", gateEventNotRetry, `\bapi\s+error(?:\s*[:(]\s*|\s+)429\b|\bapi\s+error[^\n]{0,40}?\bstatus\s+429\b|\brequest rejected \(429\)`},
	// Every other agent: "HTTP 429", "Error: 429" and a bare "429 Too Many Requests"
	// line (Hermes's provider lines, "Provider said: HTTP 429: ..."). Vibe's SDK line
	// is the api-error form above. Codex prints no bare "429 Too Many Requests" line
	// in its source; its 429 copy is the gave-up sentence below.
	{"!claude", "", gateEventNotRetry, `\b(?:http|error)(?:\s*[:(]\s*|\s+)429\b|\b429 too many requests\b`},
	// Codex gave up on a 429 with no usage-limit body: RetryLimitReachedError,
	// "exceeded retry limit, last status: {status}{, request id: …}"
	// (protocol/src/error.rs:855-863, status 429 from api_bridge.rs:229-252 and
	// :278, "429 Too Many Requests" is the http crate's status text). It prints
	// no reset time. Gated by gateCodexCell (the error cell or exec's ERROR: label
	// only), not gateEventNotRetry: the sentence has "retry" in it. Codex's retry copy ("Reconnecting... 2/5", responses_retry.rs:174,
	// and "Server is busy, reconnecting 2/5", tui/src/chatwidget/protocol.rs:249) is
	// not this sentence, and when the sentence sits behind that copy on one line
	// the event prefix rejects it. A sentence on a line of its own is still read
	// as an event: the TUI's status-details layout is not verified.
	{"codex", "", gateCodexCell, `\bexceeded retry limit, last status: 429 too many requests\b`},
	// Vibe 3.1.3. An HTTP 402 from the provider becomes code
	// model_billing_denied, whose message is the provider's own explanation
	// (mistralai_vibe_local_harness/vibe/_completion.py:991-1004, _stream_failure),
	// and ACP passes it on as InternalError -32603 (vibe/acp/exceptions.py:223-224).
	// Real text seen over ACP: "Vibe budget exhausted." (docs/agents/vibe.md).
	// Waiting does not refill the budget, so it is a spend cap.
	{"vibe", KindSpend, gateEvent, `\bbudget exhausted\b`},
	// Vibe 3.1.3 gave up on a 429: RateLimitError, code -31001
	// (vibe/acp/exceptions.py:94-101), message "Rate limit exceeded for <provider>
	// (model: <model>).". It prints no reset time, so the fallback wait applies.
	// The "(model: ...)" shape pins the exact Vibe format. While Vibe retries, it
	// sends a session/retrying notice instead, which is never a limit hit.
	{"vibe", "", gateEvent, `\bRate limit exceeded for \S+ \(model: [^)\n]+\)`},
}))

// withCodexCells adds Codex's error-cell copy of each global built-in that
// Codex is subject to. A "*" or "!claude" rule with gateEvent or gateEventNotRetry
// is read for Codex in its ■ error cell (gateCodexCell or gateCodexCellNotRetry)
// as well as on an ordinary event line, so the ■ glyph is accepted only where
// Codex prints it. Each copy follows its original, so the first match still
// decides, and the spend rules reach the Codex cell the same way (they are
// shared, see docs/features/auto-resume.md).
func withCodexCells(list []builtin) []builtin {
	out := make([]builtin, 0, len(list)*2)
	for _, b := range list {
		out = append(out, b)
		if !agentFor(b.agent, "codex") {
			continue
		}
		var g gate
		switch b.gate {
		case gateEvent:
			g = gateCodexCell
		case gateEventNotRetry:
			g = gateCodexCellNotRetry
		default:
			continue
		}
		c := b
		c.agent, c.gate = "codex", g
		out = append(out, c)
	}
	return out
}

// hermesClockRe reads the absolute clock of "Limit resets at 15:42 (in 2h
// 05m).". The clock is the reset time; the "(in ...)" part is only a duration.
var hermesClockRe = regexp.MustCompile(`\bLimit resets at \d{1,2}:\d{2}\b`)

// Detect looks for a limit in text with the built-in detectors and the
// config's extra patterns. now is the reference for relative and clock times.
// agent is the family the built-in detectors read the agent by. A config
// pattern matches when its agent names that family, or one of names (the pane's
// own agent name, so a pattern can name a custom agent that has no family).
func (c Config) Detect(agent, text string, now time.Time, names ...string) (Hit, bool) {
	for _, b := range builtins {
		if h, ok := match(b.re, b.gate, b.agent, agent, text, now); ok {
			h.Kind = b.kind
			return h, true
		}
	}
	for _, p := range c.Patterns {
		for _, who := range append([]string{agent}, names...) {
			if h, ok := match(p.re, gateNone, p.Agent, who, text, now); ok {
				h.FromConfig = true
				return h, true
			}
		}
	}
	return Hit{}, false
}

// Detect uses only the built-in detectors.
func Detect(agent, text string, now time.Time) (Hit, bool) {
	return Config{}.Detect(agent, text, now)
}

// match applies one detector. The reset time is read from the line with the
// match, or the line after it when that line has no time.
func match(re *regexp.Regexp, g gate, want, agent, text string, now time.Time) (Hit, bool) {
	if !agentFor(want, agent) {
		return Hit{}, false
	}
	loc := firstAccepted(re, g, text)
	if loc == nil {
		return Hit{}, false
	}
	ls := strings.LastIndex(text[:loc[0]], "\n") + 1
	le := len(text)
	if i := strings.Index(text[loc[1]:], "\n"); i >= 0 {
		le = loc[1] + i
	}
	reset, ok := resetIn(agent, text[ls:le], now)
	if !ok && le < len(text) {
		next := text[le+1:]
		end := len(next)
		if i := strings.Index(next, "\n"); i >= 0 {
			end = i
		}
		if nextLineIsReset(next[:end]) {
			reset, ok = resetIn(agent, next[:end], now)
		}
	}
	h := Hit{Pattern: re.String(), Phrase: text[loc[0]:loc[1]], Line: text[ls:le]}
	if ok {
		h.setReset(reset, now)
	}
	return h, true
}

// agentFor reports whether a built-in whose agent column is want applies to agent:
// "*" is every agent, "!name" is every agent but name, and any other value is
// that agent alone.
func agentFor(want, agent string) bool {
	if excluded, ok := strings.CutPrefix(want, "!"); ok {
		return excluded != agent
	}
	return want == "*" || want == agent
}

// maxResetAhead is how far ahead a reset time may be. A reset further off is
// read as a wrong or stale time, and the fallback wait applies (Hit.TooFar).
const maxResetAhead = 8 * 24 * time.Hour

// setReset stores a parsed reset time on h, or marks it TooFar when it is more
// than maxResetAhead away.
func (h *Hit) setReset(reset, now time.Time) {
	if reset.After(now.Add(maxResetAhead)) {
		h.TooFar = true
		return
	}
	h.ResetAt = reset
}

// firstAccepted returns the first match of re in text that passes g, or nil.
func firstAccepted(re *regexp.Regexp, g gate, text string) []int {
	for _, loc := range re.FindAllStringIndex(text, -1) {
		if acceptAt(g, text, loc) {
			return loc
		}
	}
	return nil
}

// acceptAt reports whether the match at loc in text passes gate g.
func acceptAt(g gate, text string, loc []int) bool {
	switch g {
	case gateEvent:
		return acceptEvent(text, loc)
	case gateHermesClock:
		return acceptHermesClock(text, loc)
	case gateEventNotRetry:
		return acceptEvent(text, loc) && acceptNotRetry(text, loc)
	case gateEventNotFast:
		ls, le := lineBounds(text, loc[0], loc[1])
		return acceptEvent(text, loc) && !fastWordRe.MatchString(text[ls:le])
	case gateMessage:
		return acceptMessage(text, loc)
	case gateCodexCell:
		return acceptCodexCell(text, loc)
	case gateCodexCellNotRetry:
		return acceptCodexCell(text, loc) && acceptNotRetry(text, loc)
	}
	return true
}

// Rejection is one built-in match that the gates did not accept: the pattern
// and why it was read as printed text. Reason is one of "table", "retry",
// "fast", "informational", "prefix rule", "clock line".
type Rejection struct {
	Pattern string
	Reason  string
}

// Rejections lists the built-in matches in text (one line, or a text whose
// lines are checked alone) that a gate rejected for agent. It is the reason
// side of Detect, for diagnostics (bearcub limit-check --verbose). It reports
// nothing for a match that some gate accepts.
func Rejections(agent, text string) []Rejection {
	var out []Rejection
	seen := make(map[string]bool)
	for _, b := range builtins {
		if !agentFor(b.agent, agent) || seen[b.re.String()] {
			continue
		}
		accepted := false
		var reason string
		for _, loc := range b.re.FindAllStringIndex(text, -1) {
			if acceptAt(b.gate, text, loc) {
				accepted = true
				break
			}
			if reason == "" {
				reason = rejectReason(b.gate, text, loc)
			}
		}
		if !accepted && reason != "" {
			seen[b.re.String()] = true
			out = append(out, Rejection{Pattern: b.re.String(), Reason: reason})
		}
	}
	return out
}

// rejectReason names why acceptAt refused the match at loc.
func rejectReason(g gate, text string, loc []int) string {
	ls, le := lineBounds(text, loc[0], loc[1])
	line := text[ls:le]
	tail := text[loc[1]:le]
	switch {
	case strings.Contains(line, "|"):
		return "table"
	case (g == gateEventNotRetry || g == gateCodexCellNotRetry) && (retryWordRe.MatchString(line) || strings.Contains(line, "Model fallback:")):
		return "retry"
	case g == gateEventNotFast && fastWordRe.MatchString(line):
		return "fast"
	case eventTailRe.MatchString(tail):
		return "informational"
	case g == gateHermesClock:
		return "clock line"
	}
	return "prefix rule"
}

// lineBounds returns the start of the line holding offset i and the end of
// the line holding offset j (the newline or the end of text).
func lineBounds(text string, i, j int) (int, int) {
	ls := strings.LastIndex(text[:i], "\n") + 1
	le := len(text)
	if k := strings.Index(text[j:], "\n"); k >= 0 {
		le = j + k
	}
	return ls, le
}

// acceptEvent: the phrase starts its line (eventPrefixRe), and the rest of the
// line is not a percentage or alert readout (eventTailRe) nor a table cell: a
// pipe after the phrase makes the line a table row, which is printed text.
func acceptEvent(text string, loc []int) bool {
	ls, le := lineBounds(text, loc[0], loc[1])
	tail := text[loc[1]:le]
	return eventPrefixRe.MatchString(text[ls:loc[0]]) && !eventTailRe.MatchString(tail) && !strings.Contains(tail, "|")
}

// agentTraits are per-agent facts that change how the detectors read an agent.
type agentTraits struct {
	// limitInMessage: the agent's limit copy arrives as the final agent message
	// of a turn (ACP stopReason end_turn), not as an error. Chat panes read that
	// message with DetectMessage.
	limitInMessage bool
}

// agentTable holds the per-agent traits. Hermes over ACP: the failure copy is
// final_response, sent as agent_message_chunk text and then stopReason
// "end_turn" (acp_adapter/server.py:1049-1050, :1076).
var agentTable = map[string]agentTraits{
	"hermes": {limitInMessage: true},
}

// LimitInMessage reports whether agent's limit copy is read from the final
// message of a chat turn (see agentTraits).
func LimitInMessage(agent string) bool {
	return agentTable[agent].limitInMessage
}

// MessageWindow is how many final lines of a turn's last agent message
// DetectMessage reads. Failure copy is the end of the message; an older line
// is prose the agent wrote earlier.
const MessageWindow = 12

// hermesProviders is the allow-list of the labels Hermes puts in front of its
// lead phrases ("{label} rate-limited every one of N attempts"). The label is
// the provider's display name, or its raw id when the provider has no display
// name (provider_label, hermes_cli/models.py:1202-1209). The list is the
// canonical provider slugs and display names (hermes_cli/models_catalog_static.py:
// 376-410), the provider aliases (models_catalog_static.py:615-646), "Custom
// endpoint" (models_catalog_static.py:485), and every provider profile under
// plugins/model-providers/ (name, display_name and aliases; they enter the picker
// tables with their display name, models_catalog_static.py:414-440), all read
// from the Hermes source tree on 2026-11-30. Matching is case-insensitive.
// A lead that is not listed is prose: "Then", "Note", "Still" and "Nothing" are
// capitalised words, and they are not labels. A custom provider id that is not
// in this list is not read as a lead.
var hermesProviders = func() map[string]bool {
	set := make(map[string]bool)
	for _, id := range []string{
		"nous",
		"fireworks",
		"openrouter",
		"moa",
		"novita",
		"lmstudio",
		"anthropic",
		"openai-codex",
		"openai-api",
		"alibaba",
		"xai-oauth",
		"xiaomi",
		"tencent-tokenhub",
		"tencent-tokenplan",
		"nvidia",
		"huggingface",
		"vertex",
		"deepseek",
		"xai",
		"zai",
		"kimi-coding",
		"kimi-coding-cn",
		"stepfun",
		"minimax",
		"minimax-oauth",
		"minimax-cn",
		"ollama-cloud",
		"arcee",
		"gmi",
		"kilocode",
		"opencode-zen",
		"opencode-go",
		"bedrock",
		"azure-foundry",
		"ai-gateway",
		"qwen-oauth",
		"nous portal",
		"fireworks ai",
		"mixture of agents",
		"novitaai",
		"lm studio",
		"chatgpt or codex subscription",
		"openai api",
		"qwen cloud",
		"xai grok oauth (supergrok / premium+)",
		"xiaomi mimo",
		"tencent tokenhub",
		"tencent tokenplan",
		"nvidia nim",
		"hugging face",
		"google vertex ai",
		"z.ai / glm",
		"kimi / kimi coding plan",
		"kimi / moonshot (china)",
		"stepfun step plan",
		"minimax (oauth)",
		"minimax (china)",
		"ollama cloud",
		"arcee ai",
		"gmi cloud",
		"kilo code",
		"opencode zen",
		"opencode go",
		"aws bedrock",
		"azure foundry",
		"vercel ai gateway",
		"qwen oauth (portal)",
		"glm",
		"z-ai",
		"z.ai",
		"zhipu",
		"google-vertex",
		"vertex-ai",
		"gcp-vertex",
		"vertexai",
		"kimi",
		"moonshot",
		"kimi-cn",
		"moonshot-cn",
		"step",
		"stepfun-coding-plan",
		"arcee-ai",
		"arceeai",
		"gmi-cloud",
		"gmicloud",
		"fireworks-ai",
		"fw",
		"actual-computer",
		"actualcomputer",
		"aci",
		"nebius",
		"nebius-tokenfactory",
		"nebius-tf",
		"token-factory",
		"tokenfactory",
		"minimax-china",
		"minimax_cn",
		"minimax-portal",
		"minimax-global",
		"minimax_oauth",
		"claude",
		"claude-code",
		"deep-seek",
		"opencode",
		"zen",
		"go",
		"opencode-go-sub",
		"aigateway",
		"vercel",
		"vercel-ai-gateway",
		"kilo",
		"kilo-code",
		"kilo-gateway",
		"dashscope",
		"aliyun",
		"qwen",
		"alibaba-cloud",
		"qwen-portal",
		"hf",
		"hugging-face",
		"huggingface-hub",
		"novita-ai",
		"mimo",
		"xiaomi-mimo",
		"tencent",
		"tokenhub",
		"tencent-cloud",
		"tencentmaas",
		"tokenplan",
		"tencent-lkeap",
		"aws",
		"aws-bedrock",
		"amazon-bedrock",
		"amazon",
		"grok",
		"grok-oauth",
		"x-ai-oauth",
		"xai-grok-oauth",
		"x-ai",
		"x.ai",
		"nim",
		"nvidia-nim",
		"build-nvidia",
		"nemotron",
		"lm-studio",
		"lm_studio",
		"chatgpt",
		"chatgpt-codex",
		"ollama",
		"ollama_cloud",
		"local",
		"vllm",
		"actual",
		"actual computer",
		"ai_gateway",
		"alibaba-coding-plan",
		"alibaba cloud (coding plan)",
		"alibaba_coding",
		"alibaba-coding",
		"dashscope-coding",
		"alibaba-coding-plan-cn",
		"alibaba cloud (coding plan, china)",
		"alibaba-coding-cn",
		"dashscope-coding-cn",
		"qwen-dashscope",
		"alibaba-cn",
		"alibaba cloud dashscope (china)",
		"dashscope-cn",
		"alibaba-cloud-cn",
		"alibaba-token-plan",
		"alibaba cloud (token plan)",
		"dashscope-token-plan",
		"alibaba-token-plan-cn",
		"alibaba cloud (token plan, china)",
		"dashscope-token-plan-cn",
		"claude-oauth",
		"azure",
		"azure-ai-foundry",
		"azure-ai",
		"commandcode",
		"commandcode-chat",
		"commandcode-anthropic",
		"commandcode (anthropic)",
		"commandcode-claude",
		"custom",
		"llamacpp",
		"llama.cpp",
		"llama-cpp",
		"deepinfra",
		"deep-infra",
		"deepinfra-ai",
		"deepseek-chat",
		"solstice",
		"solstice-oauth",
		"gemini",
		"google ai studio",
		"google",
		"google-gemini",
		"google-ai-studio",
		"meta-ai",
		"meta model api",
		"meta",
		"muse",
		"muse-spark",
		"model-api",
		"msl",
		"mini-max",
		"minimax-oauth-io",
		"nebius-token-factory",
		"nebius token factory",
		"nous research",
		"nous-portal",
		"nousresearch",
		"codex",
		"openai_codex",
		"opencode_zen",
		"opencode_go",
		"or",
		"qwen-cli",
		"router",
		"ramp router",
		"ramp-router",
		"ramp",
		"router.com",
		"upstage",
		"upstage solar",
		"solar",
		"z.ai (glm)",
		"custom endpoint",
	} {
		set[id] = true
	}
	return set
}()

// acceptMessage is the printed-text rule for Hermes's lead phrases, and for
// DetectMessage. The phrase must start its line, after the glyphs and labels of
// eventPrefixRe, or after one label in hermesProviders. The line must not hold a
// table pipe, and the rest of the line must not be a percentage or alert readout.
// Indented lines, quoted lines ("> "), list items and words of prose before the
// phrase are printed text.
func acceptMessage(text string, loc []int) bool {
	ls, le := lineBounds(text, loc[0], loc[1])
	prefix := text[ls:loc[0]]
	tail := text[loc[1]:le]
	if strings.Contains(text[ls:le], "|") || eventTailRe.MatchString(tail) {
		return false
	}
	if eventPrefixRe.MatchString(prefix) {
		return true
	}
	label, ok := strings.CutSuffix(prefix, " ")
	return ok && hermesProviders[strings.ToLower(label)]
}

// stripFences drops the lines of fenced code blocks (``` or ~~~, opening and
// closing lines included). A fence that is never closed is not a block: its
// marker line is kept as text and the lines after it are read as usual, so one
// stray marker cannot hide the rest of a message.
func stripFences(lines []string) []string {
	mask := FenceMask(lines)
	var out []string
	for i, l := range lines {
		if !mask[i] {
			out = append(out, l)
		}
	}
	return out
}

// FenceMask reports, for each line, whether it is part of a fenced code block
// (stripFences drops those lines). The rule is the one DetectMessage uses.
func FenceMask(lines []string) []bool {
	mask := make([]bool, len(lines))
	for i := 0; i < len(lines); i++ {
		fence := fenceOpen(lines[i])
		if fence == "" {
			continue
		}
		closed := -1
		for j := i + 1; j < len(lines); j++ {
			if strings.HasPrefix(strings.TrimLeft(lines[j], " "), fence) {
				closed = j
				break
			}
		}
		if closed < 0 {
			continue
		}
		for k := i; k <= closed; k++ {
			mask[k] = true
		}
		i = closed
	}
	return mask
}

// fenceOpen returns the fence marker a line opens with ("```" or "~~~"), or "".
func fenceOpen(l string) string {
	t := strings.TrimLeft(l, " ")
	switch {
	case strings.HasPrefix(t, "```"):
		return "```"
	case strings.HasPrefix(t, "~~~"):
		return "~~~"
	}
	return ""
}

// DetectMessage looks for a limit in the final agent message of a chat turn,
// for an agent with limitInMessage (agentTable); any other agent gives no hit.
// Only the last MessageWindow lines are read, with fenced code blocks removed.
// The detectors are the agent's own built-ins (agent "*" built-ins and the
// config's extra patterns do not apply), except the TUI-only ones (tui) and the
// clock line (gateHermesClock). So a billing line from the agent's own copy is
// a spend hit here too, and ordinary prose cannot arm a resume. Each one needs
// a line start or a provider label (gateMessage), as in Detect.
//
// A "Limit resets at HH:MM" line is not a detector on its own: it follows a lead
// line (turn_failure_copy.py:459, appended by agent/turn_recovery.py:871). When
// the window has one, its clock is the reset time; otherwise the reset is read
// from the lead line, or from the line after it when that line is reset text.
func (c Config) DetectMessage(agent, text string, now time.Time) (Hit, bool) {
	if !LimitInMessage(agent) {
		return Hit{}, false
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > MessageWindow {
		lines = lines[len(lines)-MessageWindow:]
	}
	window := strings.Join(stripFences(lines), "\n")
	for _, b := range builtins {
		if b.agent != agent || b.gate == gateHermesClock || b.tui {
			continue
		}
		if h, ok := match(b.re, b.gate, b.agent, agent, window, now); ok {
			h.Kind = b.kind
			if r, ok := messageClock(agent, window, now); ok {
				h.ResetAt, h.TooFar = time.Time{}, false
				h.setReset(r, now)
			}
			return h, true
		}
	}
	return Hit{}, false
}

// messageClock reads the reset from a "Limit resets at HH:MM" line of a message
// window. The clock wins over a duration on the lead, as in resetIn. DetectMessage
// calls it only after a lead matched.
func messageClock(agent, window string, now time.Time) (time.Time, bool) {
	for _, l := range strings.Split(window, "\n") {
		if strings.HasPrefix(l, "Limit resets at") {
			return resetIn(agent, l, now)
		}
	}
	return time.Time{}, false
}

// spendKeywords are words (lower case) that every spend phrase in builtins
// contains at least one of. SpendCandidate uses them as a cheap prefilter: a
// line with none of them cannot be a spend line, so HasSpend is not run on it.
// spend_keywords_test.go checks each spend phrase against this list.
var spendKeywords = []string{
	"quota", "spend", "plan", "credit", "increase your limits", "billing",
	"out of", "exhausted", "paused",
}

// SpendKeywords returns the prefilter keywords (a copy). The UI keeps a tail of
// output as long as the longest one, so a keyword split across reads is seen.
func SpendKeywords() []string { return append([]string(nil), spendKeywords...) }

// SpendCandidate reports whether one line could hold a spend phrase: it contains
// one of spendKeywords, ignoring case. It is a prefilter for HasSpend, never a
// verdict: a true here still needs HasSpend, and a false is final.
func SpendCandidate(line string) bool {
	if isASCII(line) {
		// The common case: no allocation, the keywords are ASCII.
		for _, k := range spendKeywords {
			if containsFoldASCII(line, k) {
				return true
			}
		}
		return false
	}
	lower := strings.ToLower(line)
	for _, k := range spendKeywords {
		if strings.Contains(lower, k) {
			return true
		}
	}
	return false
}

// isASCII reports whether s holds only ASCII bytes.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// containsFoldASCII reports whether s contains k, ignoring the case of ASCII
// letters. k is lower case ASCII.
func containsFoldASCII(s, k string) bool {
	for i := 0; i+len(k) <= len(s); i++ {
		j := 0
		for j < len(k) {
			c := s[i+j]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != k[j] {
				break
			}
			j++
		}
		if j == len(k) {
			return true
		}
	}
	return false
}

// HasSpend reports whether text holds a spend or credit-cap line for agent: a
// built-in of kind KindSpend, with its own gate. It reads all of text (a whole
// screen, or the text of a turn), not a scan window, and it ignores usage
// lines and config patterns. A spend line makes a usage limit a spend cap
// (chat.go endTurn, autoresume.go resumePTY).
//
// This is a blocker, so its line rule is looser than the arming rule: each
// logical line is read after its leading whitespace and box edges are dropped,
// and a line framed by ASCII pipes is read between the pipes (spendLines), so an
// indented, boxed, padded or pipe-framed billing line still counts. A quote, a
// list marker, a table pipe inside the line, or prose before the phrase still does not.
// Fenced code is read too: there is no fence masking for spend. A fence marker
// that scrolled off can make a real billing line look fenced, and a wrong
// "not spend" would let a usage limit be typed into a billing wall, so the
// fail-safe direction is to count a billing line whatever fence it sits in.
func HasSpend(agent, text string) bool {
	text = spendLines(text)
	for _, b := range builtins {
		if b.kind != KindSpend || !agentFor(b.agent, agent) {
			continue
		}
		if firstAccepted(b.re, b.gate, text) != nil {
			return true
		}
	}
	return false
}

// spendLines returns text with each line read as spendLine.
func spendLines(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = spendLine(l)
	}
	return strings.Join(lines, "\n")
}

// spendLine is one line as the billing wall reads it. Its leading whitespace and
// leading box-drawing or block runes are removed (isBorderSpace). A line framed by
// ASCII pipes ("| Spend limit reached. |") is read as the text between the
// edges, so the pipe border does not hide it; a pipe inside that text (a table
// cell) still fails the event gate. Only the line's start and its frame change,
// so the event gates read the phrase as it would start a line.
func spendLine(l string) string {
	l = strings.TrimLeftFunc(l, isBorderSpace)
	r := strings.TrimRightFunc(l, unicode.IsSpace)
	if len(r) >= 2 && r[0] == '|' && r[len(r)-1] == '|' {
		return strings.TrimLeftFunc(r[1:len(r)-1], unicode.IsSpace)
	}
	return l
}

// isBorderSpace is a space or a box-drawing (U+2500 to U+257F) or block (U+2580
// to U+259F) rune: the edges an agent's dialogs and padded rows are drawn with.
func isBorderSpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x2500 && r <= 0x259F)
}

// codexCellPrefixRe is the text that may come before a Codex error line: the
// error cell's "■ " (notices.rs:363-367) or exec's "ERROR: " (event_processor_with_human_output.rs:264).
// Nothing else, not even indentation.
var codexCellPrefixRe = regexp.MustCompile(`^(?:■ |ERROR: )$`)

// acceptCodexCell: the line starts with Codex's error label (codexCellPrefixRe),
// and the rest of the line is not a percentage readout or a table row.
func acceptCodexCell(text string, loc []int) bool {
	ls, le := lineBounds(text, loc[0], loc[1])
	tail := text[loc[1]:le]
	return codexCellPrefixRe.MatchString(text[ls:loc[0]]) && !eventTailRe.MatchString(tail) && !strings.Contains(tail, "|")
}

// retryWordRe is the retry wording of an agent's own retry line.
var retryWordRe = regexp.MustCompile(`(?i)\bretr(?:y|ies|ying)\b`)

// acceptNotRetry: the line of the match does not say "retry" or "retrying", and
// is not Hermes's fallback switch notice.
func acceptNotRetry(text string, loc []int) bool {
	ls, le := lineBounds(text, loc[0], loc[1])
	line := text[ls:le]
	return !retryWordRe.MatchString(line) && !strings.Contains(line, "Model fallback:")
}

func acceptHermesClock(text string, loc []int) bool {
	ls, _ := lineBounds(text, loc[0], loc[0])
	before := text[ls:loc[0]]
	if before == "" {
		return true
	}
	if isHermesLead(before) {
		return true
	}
	if ls == 0 {
		return false
	}
	ps := strings.LastIndex(text[:ls-1], "\n") + 1
	return isHermesLead(text[ps : ls-1])
}

// isHermesLead reports whether line holds a hermes limit lead: a hermes built-in
// that is not itself a clock line, accepted as a line start (gateMessage).
func isHermesLead(line string) bool {
	for _, b := range builtins {
		if b.agent == "hermes" && b.gate != gateHermesClock && firstAccepted(b.re, b.gate, line) != nil {
			return true
		}
	}
	return false
}

// resetIn reads a reset time from one line. For hermes the absolute
// "Limit resets at HH:MM" clock wins over a "(in 2h 05m)" duration on the same
// line; every other case is ParseReset.
func resetIn(agent, line string, now time.Time) (time.Time, bool) {
	if agent == "hermes" {
		if m := hermesClockRe.FindString(line); m != "" {
			if t, ok := ParseReset(m, now); ok {
				return t, true
			}
		}
	}
	return parseReset(line, now, agent == "codex")
}

var (
	isoRe   = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2})?(?:Z|[+-]\d{2}:?\d{2})?`)
	epochRe = regexp.MustCompile(`(?i)(?:reset\w*|until|epoch|at)\s*:?\s*(\d{13}|\d{10})\b`)
	// relRe: "in 2h 05m", "in 1h30m" (compact, no space), "in 0m". A unit may be
	// followed straight by a digit, so the unit has no word boundary of its own;
	// the group must end before a letter (the trailing class), which keeps
	// "in 3 Mondays" from reading as minutes. Whole amounts in h, m and s only.
	relRe     = regexp.MustCompile(`(?i)\bin\s+~?((?:\d+\s*(?:hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)\s*(?:and\s+)?)+)(?:[^a-z]|$)`)
	relPartRe = regexp.MustCompile(`(?i)(\d+)\s*(hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)`)
	// codexRelRe and codexRelPartRe are the Codex form: decimal amounts and "ms"
	// too. Codex's API retry text is "Please try again in 11.054s."
	// (codex-api/src/sse/responses.rs:1120) and its server-side retry parser
	// takes "ms" (codex-api/src/sse/responses_error.rs:121). Only the codex
	// family reads them (resetIn); "ms" in another agent's text is not a wait.
	codexRelRe     = regexp.MustCompile(`(?i)\bin\s+~?((?:\d+(?:\.\d+)?\s*(?:milliseconds?|ms|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)\s*(?:and\s+)?)+)(?:[^a-z]|$)`)
	codexRelPartRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(milliseconds?|ms|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)`)
	pmRe           = regexp.MustCompile(`(?i)\b(?:at\s+)?(\d{1,2})(?::(\d{2}))?\s*(am|pm)\b`)
	h24Re          = regexp.MustCompile(`\b(\d{1,2}):(\d{2})\b`)
	// weekdayRe reads "Thu 09:00": Hermes's window reset under a week away
	// (agent/credits_tracker.py format_window_reset, "%a %H:%M").
	weekdayRe = regexp.MustCompile(`(?i)\b(mon|tue|wed|thu|fri|sat|sun)[a-z]*\.?\s+(\d{1,2}:\d{2}(?:\s*[ap]m)?)\b`)
	// monthDayRe reads the date Claude prints for a reset more than a day away:
	// "Dec 1, 3pm" or, in another year, "Dec 1, 2027, 9am" (strings 719781, JN:
	// month short, day numeric, year only when it differs from this year).
	// The day may carry an ordinal suffix: Codex prints "Dec 1st, 2026 3:05 PM"
	// (codex-rs/protocol/src/error.rs:1007-1030, format_retry_timestamp and day_suffix, rust-v0.172.0).
	monthDayRe = regexp.MustCompile(`(?i)\b(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:t|tember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\.?\s+(\d{1,2})(?:st|nd|rd|th)?\b(?:,?\s*(\d{4})\b)?`)
	ianaRe     = regexp.MustCompile(`\(([A-Za-z_]+(?:/[A-Za-z0-9_+\-]+)+)\)`)
	// utcAfterRe: UTC or GMT directly after a clock token ("3pm UTC"). A zone
	// word anywhere else on the line ("log at 12:00 UTC") is not the zone.
	utcAfterRe = regexp.MustCompile(`(?i)^\s*(?:UTC|GMT)\b`)
	// resetHeadRe: the start of a reset line, after the status glyph ("⎿"), read
	// by nextLineIsReset: "resets", "limit resets at", "your limit will reset at",
	// "try again at".
	resetHeadRe = regexp.MustCompile(`(?i)^\s*(?:[⎿✗✕●⚠]\s*)?(?:(?:your|the)\s+)?(?:limit\s+)?(?:will\s+)?(?:resets?|try\s+again|available)(?:\s+(?:at|in|on|after))?\s+`)
	parenRe     = regexp.MustCompile(`\([^)]*\)`)
	wordRe      = regexp.MustCompile(`[A-Za-z]+`)
	isoLayouts  = []string{
		"2006-01-02T15:04:05Z07:00", "2006-01-02T15:04:05Z0700", "2006-01-02T15:04Z07:00",
		"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04",
	}
)

// ParseReset reads a reset time from one line of text. It understands ISO
// timestamps, unix epoch seconds or milliseconds after "reset"/"until"/"at",
// relative waits ("in 2h", "in 45 minutes", "in 1h 30m", "in 1h30m"), and clock
// times ("3pm", "3:30pm", "15:00"), optionally followed by an IANA zone in parens
// ("(Europe/Bratislava)") or by UTC/GMT right after the clock time. A clock time
// already past means tomorrow. A date that does not exist gives no reset.
func ParseReset(s string, now time.Time) (time.Time, bool) {
	return parseReset(s, now, false)
}

// parseReset is ParseReset. codex reads the Codex wait forms too (decimal
// amounts and "ms", codexRelRe); the other agents' text is read without them.
func parseReset(s string, now time.Time, codex bool) (time.Time, bool) {
	if m := isoRe.FindString(s); m != "" {
		loc := now.Location()
		for _, l := range isoLayouts {
			if t, err := time.ParseInLocation(l, m, loc); err == nil {
				return t, true
			}
		}
	}
	if m := epochRe.FindStringSubmatch(s); m != nil {
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err == nil {
			if len(m[1]) == 13 {
				return time.UnixMilli(n), true
			}
			return time.Unix(n, 0), true
		}
	}
	rel, part := relRe, relPartRe
	if codex {
		rel, part = codexRelRe, codexRelPartRe
	}
	if m := rel.FindStringSubmatch(s); m != nil {
		var total time.Duration
		for _, p := range part.FindAllStringSubmatch(m[1], -1) {
			n, _ := strconv.ParseFloat(p[1], 64)
			unit := strings.ToLower(p[2])
			var base time.Duration
			switch {
			case strings.HasPrefix(unit, "ms"), strings.HasPrefix(unit, "milli"):
				base = time.Millisecond
			case strings.HasPrefix(unit, "h"):
				base = time.Hour
			case strings.HasPrefix(unit, "m"):
				base = time.Minute
			default:
				base = time.Second
			}
			total += time.Duration(math.Round(n * float64(base)))
		}
		// "in 0m" is a reset that is due now: it takes the fallback wait (Schedule).
		return now.Add(total), true
	}
	if m := monthDayRe.FindStringSubmatch(s); m != nil {
		// A date that does not exist ("Feb 30", "Feb 29" in a common year) gives
		// no reset. It does not fall through to a clock on the same line.
		if impossibleDate(m, now) {
			return time.Time{}, false
		}
		if t, ok := dateReset(m, s, now); ok {
			return t, true
		}
	}
	if m := weekdayRe.FindStringSubmatch(s); m != nil {
		if t, ok := weekdayReset(m, s, now); ok {
			return t, true
		}
	}
	loc, ok := clockZone(s, now)
	if !ok {
		return time.Time{}, false
	}
	hour, minute, ok := clockTime(s)
	if !ok {
		return time.Time{}, false
	}
	n := now.In(loc)
	t := time.Date(n.Year(), n.Month(), n.Day(), hour, minute, 0, 0, loc)
	if t.Before(now) {
		t = t.AddDate(0, 0, 1)
	}
	return t, true
}

var weekdays = map[string]time.Weekday{
	"mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday, "thu": time.Thursday,
	"fri": time.Friday, "sat": time.Saturday, "sun": time.Sunday,
}

// weekdayReset reads "Thu 09:00" (or "Thu 9:00pm") as the next such weekday at
// that clock time after now, in the zone of s (clockZone). The clock is read
// from the matched "Thu 09:00" text only, so a clock elsewhere on the line
// does not change the day.
func weekdayReset(m []string, s string, now time.Time) (time.Time, bool) {
	wd, ok := weekdays[strings.ToLower(m[1][:3])]
	if !ok {
		return time.Time{}, false
	}
	hour, minute, ok := clockTime(m[2])
	if !ok {
		return time.Time{}, false
	}
	loc, ok := clockZone(s, now)
	if !ok {
		return time.Time{}, false
	}
	n := now.In(loc)
	for d := 0; d < 8; d++ {
		t := time.Date(n.Year(), n.Month(), n.Day()+d, hour, minute, 0, 0, loc)
		if t.Weekday() == wd && t.After(now) {
			return t, true
		}
	}
	return time.Time{}, false
}

var monthNums = map[string]time.Month{
	"jan": time.January, "feb": time.February, "mar": time.March, "apr": time.April,
	"may": time.May, "jun": time.June, "jul": time.July, "aug": time.August,
	"sep": time.September, "oct": time.October, "nov": time.November, "dec": time.December,
}

// resetPassedWithin is how far back a year-less date may be and still count as a
// reset that has just passed. A reset printed without a year is the next such
// date, so a date further back than this is next year's (a "Mar 1" read on
// Nov 30 is March, not a reset that passed).
const resetPassedWithin = 7 * 24 * time.Hour

// impossibleDate reports whether the month-day match m names a day that does not
// exist in its year: the explicit year, or this year when none is printed.
func impossibleDate(m []string, now time.Time) bool {
	month, ok := monthNums[strings.ToLower(m[1][:3])]
	if !ok {
		return false
	}
	day, _ := strconv.Atoi(m[2])
	year := now.Year()
	if m[3] != "" {
		year, _ = strconv.Atoi(m[3])
	}
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	return day < 1 || day > last
}

// dateReset reads "Mon D[, YYYY], H[:MM](am|pm)" from s. With a year the date is
// that year. Without one it is this year's date, or next year's when this year's
// date passed more than resetPassedWithin ago. A date that passed less than that
// ago (Dec 31 read on Jan 1) is a reset that has just happened: it is now, so the
// caller takes the fallback wait. A date with no clock time is not a reset time.
func dateReset(m []string, s string, now time.Time) (time.Time, bool) {
	month, ok := monthNums[strings.ToLower(m[1][:3])]
	if !ok {
		return time.Time{}, false
	}
	day, _ := strconv.Atoi(m[2])
	hour, minute, ok := clockTime(s)
	if !ok {
		return time.Time{}, false
	}
	loc, ok := clockZone(s, now)
	if !ok {
		return time.Time{}, false
	}
	year, explicit := now.In(loc).Year(), m[3] != ""
	if explicit {
		year, _ = strconv.Atoi(m[3])
	}
	t := time.Date(year, month, day, hour, minute, 0, 0, loc)
	if t.Day() != day {
		return time.Time{}, false
	}
	if !explicit {
		// A date that passed within the window is a reset that has just happened,
		// whether it is this year's (Nov 30 9am at 9:05) or last year's (Dec 31
		// read on Jan 1, when this year's Dec 31 is still ahead).
		prev := time.Date(year-1, month, day, hour, minute, 0, 0, loc)
		if prev.Day() == day && now.Sub(prev) >= 0 && now.Sub(prev) < resetPassedWithin {
			return now, true
		}
		if t.Before(now) {
			if now.Sub(t) < resetPassedWithin {
				return now, true
			}
			t = t.AddDate(1, 0, 0)
		}
	}
	return t, true
}

// clockTime returns the hour and minute of the first clock time in s.
func clockTime(s string) (int, int, bool) {
	h, mi, _, ok := clockMatch(s)
	return h, mi, ok
}

// clockMatch reads the first clock time in s: a 12-hour time (pmRe) if there is
// one, else a 24-hour time. It also returns where that clock token ends in s, so
// a zone word can be read right after it.
func clockMatch(s string) (h, mi, end int, ok bool) {
	if idx := pmRe.FindStringSubmatchIndex(s); idx != nil {
		m := pmRe.FindStringSubmatch(s)
		h, _ := strconv.Atoi(m[1])
		mi := 0
		if m[2] != "" {
			mi, _ = strconv.Atoi(m[2])
		}
		if h < 1 || h > 12 || mi > 59 {
			return 0, 0, 0, false
		}
		if strings.EqualFold(m[3], "pm") && h != 12 {
			h += 12
		}
		if strings.EqualFold(m[3], "am") && h == 12 {
			h = 0
		}
		return h, mi, idx[1], true
	}
	if idx := h24Re.FindStringSubmatchIndex(s); idx != nil {
		m := h24Re.FindStringSubmatch(s)
		h, _ := strconv.Atoi(m[1])
		mi, _ := strconv.Atoi(m[2])
		if h > 23 || mi > 59 {
			return 0, 0, 0, false
		}
		return h, mi, idx[1], true
	}
	return 0, 0, 0, false
}

// clockZone is the zone a clock time is read in: an IANA zone in parens, UTC or
// GMT when that word directly follows the clock time, or the zone of now. An
// unknown IANA name falls back to now's zone. A UTC word elsewhere on the line
// is not the zone of the reset.
func clockZone(s string, now time.Time) (*time.Location, bool) {
	if m := ianaRe.FindStringSubmatch(s); m != nil {
		if loc, err := time.LoadLocation(m[1]); err == nil {
			return loc, true
		}
		return now.Location(), true
	}
	if _, _, end, ok := clockMatch(s); ok && utcAfterRe.MatchString(s[end:]) {
		return time.UTC, true
	}
	return now.Location(), true
}

// nextLineIsReset reports whether a line below a limit line is reset text: a reset
// head ("resets", "limit resets at", "try again at", "available"; resetHeadRe),
// then a time and nothing but time words after it. Parenthesised parts ("(in 2h
// 05m)") and zone words are allowed; "Try again at 4pm for the tests" is not.
func nextLineIsReset(line string) bool {
	loc := resetHeadRe.FindStringIndex(line)
	if loc == nil {
		return false
	}
	rest := parenRe.ReplaceAllString(line[loc[1]:], " ")
	for _, w := range wordRe.FindAllString(rest, -1) {
		if !timeWord(strings.ToLower(w)) {
			return false
		}
	}
	return true
}

// timeWordSet is what may follow a reset time on a reset line: units, zones,
// the connecting words, and the ISO "T"/"Z" of a timestamp.
var timeWordSet = map[string]bool{
	"am": true, "pm": true, "utc": true, "gmt": true, "z": true, "t": true,
	"in": true, "at": true, "and": true,
	"h": true, "hr": true, "hrs": true, "hour": true, "hours": true,
	"m": true, "min": true, "mins": true, "minute": true, "minutes": true,
	"s": true, "sec": true, "secs": true, "second": true, "seconds": true,
}

// timeWord reports whether w (lower case) may appear on a reset line after the
// reset time: a word of timeWordSet, or the name or a prefix (three letters or
// more) of a month or weekday ("Dec", "December", "Thu").
func timeWord(w string) bool {
	if timeWordSet[w] {
		return true
	}
	if len(w) < 3 {
		return false
	}
	for _, full := range []string{"january", "february", "march", "april", "may", "june", "july",
		"august", "september", "october", "november", "december",
		"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"} {
		if strings.HasPrefix(full, w) {
			return true
		}
	}
	return false
}

// MinResetWait is the shortest wait a parsed reset time is scheduled after
// detection. A reset read as less than this (Codex's "11.054s", or any "30s")
// is retry text the agent may clear by itself: the fire is no sooner than
// detection plus MinResetWait plus the jitter.
const MinResetWait = time.Minute

// Schedule returns when attempt (1-based) should fire. With a reset time that
// is still ahead, it is the reset plus Jitter. Otherwise it is now plus
// FallbackWait doubled for each earlier attempt, capped at MaxBackoff.
func Schedule(hit Hit, attempt int, now time.Time, cfg Config) time.Time {
	if !hit.ResetAt.IsZero() && hit.ResetAt.After(now) {
		if hit.ResetAt.Sub(now) < MinResetWait {
			return now.Add(MinResetWait + cfg.Jitter)
		}
		return hit.ResetAt.Add(cfg.Jitter)
	}
	if attempt < 1 {
		attempt = 1
	}
	wait := cfg.FallbackWait
	for i := 1; i < attempt && wait < MaxBackoff; i++ {
		wait *= 2
	}
	if wait > MaxBackoff {
		wait = MaxBackoff
	}
	return now.Add(wait)
}

// HumanWait is a short duration for titles: "45s", "30m", "2h05m".
func HumanWait(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Round(time.Minute).Minutes()))
	}
	m := int(d.Round(time.Minute).Minutes())
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}
