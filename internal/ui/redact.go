//go:build unix

package ui

// Redaction for child text shown in the UI: the stderr tail and error text of
// a chat pane. Child output is data. A child can echo an API key it inherited
// from its environment, and the UI must not show it.
//
// Only token-shaped strings are masked, by internal/sanitize (shared with the
// transcript export). Preset keys never reach chat panes: presets launch PTY
// panes only, and chat launches pass no injected env. If a chat launch ever
// injects a secret, mask that exact value too, by building a replacer at
// launch and keeping only the replacer in the pane.

import "github.com/1xxalexx1/bearcub/internal/sanitize"

// redactPatterns replaces every token-shaped string in s.
func redactPatterns(s string) string { return sanitize.Redact(s) }
