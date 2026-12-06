# Markdown in chat panes
Status: working (unit-tested: every construct, streaming prefixes, widths 10 to 120, mono has no colour codes, cached re-render benchmark; checked by rendering a sample transcript at 80 columns into a tmux private socket). Not yet seen in a live agent's reply.

What it does: agent messages in ACP and stream-json chat panes are rendered as Markdown-lite instead of plain text. User messages, thoughts, plans and notices are not affected. The renderer is a small local parser (`internal/mdlite`); no Markdown library is used.

Supported:
- ATX headings `#`, `##`, `###` (text only, styled per level). `####` and deeper stay literal.
- Paragraphs, soft-wrapped. A single newline joins lines; a blank line starts a new paragraph.
- `**bold**`, `__bold__`, `*italic*`, `_italic_`, `` `inline code` ``. A `_` inside a word (`snake_case_name`) is not italic.
- Fenced code blocks with ``` or ~~~ and an optional language. The language is shown on its own line, the code is drawn after a dim `│ ` gutter, keeps its indentation, is never wrapped, and a line wider than the pane is cut with `…`. Tabs become four spaces.
- An unclosed fence runs to the end of the message. This is how a streaming message shows partial code.
- Bullet lists with `-`, `*` or `+`, and numbered lists with `1.` or `1)`. Wrapped lines hang under the text. A nested item keeps the indent it was typed with (capped at half the width).
- Blockquotes (`>`), drawn with a dim `│ ` gutter. Their text is wrapped inside the gutter.
- Horizontal rules (three or more `-`, `*` or `_`), drawn as a line of `─` the width of the pane.
- Links `[text](url)` are shown as `text (url)`, with the text styled as a link.
- Backslash escapes for punctuation (`\*` is a literal star).

Anything not listed is literal text. An unclosed `**`, `*`, `` ` `` or `[` is shown as typed. Tables, images, HTML, setext headings and reference links are not supported.

Safety: the input passes through `ansi.Strip` and drops other control characters, so the agent cannot send escape sequences. The renderer never returns a line wider than the width it was given; a final check truncates any line that is.

Streaming: an agent message is rendered by `mdlite.Stream` (`internal/mdlite/stream.go`), which keeps the message's finished blocks rendered and renders only the open block when a chunk arrives. A blank line outside a fenced code block ends every block, so the text before it renders the same on its own. `Stream.Lines` always equals `Render` of the whole text (`TestStreamMatchesRenderOnFixtures`, `TestStreamMatchesRenderOnRandomDocs`: fixed seeds, random piece sizes, several widths, checked after every piece). Text with an escape sequence, a C1 control or invalid UTF-8 makes the Stream render the whole text each time, so the result stays the same.

Caching: `chatState.md` (`mdCache` in `internal/ui/chatview.go`) keeps the rendered lines of every transcript item, keyed by the item, its revision, the width and the theme (and `expand` for thoughts and tool calls). An agent message's revision is its text length (chunks only append); a tool call's is `ToolCall.Rev()`, bumped by every change. A frame does not render the transcript: `transcriptWindow` walks the items from the bottom and stops when the pane's rows are full, so a frame's Markdown and layout work depends on the visible rows, not on the transcript length. Entries of items the transcript dropped (a replaced plan) are pruned once the cache is well past the transcript.

Performance: see `features/acp-chat.md` (stream numbers and the test harness).

Themes: the styles are `Theme.Md` (`mdlite.Styles`), set in `default`, `light` and `mono`. Mono uses only bold, underline and reverse, so an italic is underlined and inline code is reversed. `TestMonoMarkdownHasNoColourCodes` checks the mono output has no colour SGR.

Key files:
- `internal/mdlite/mdlite.go`: `Styles`, `Render` (block level: fences, headings, rules, quotes, lists, paragraphs), `sanitize`. A block with no lines (an empty quote) adds no separator.
- `internal/mdlite/stream.go`: `Stream` (`NewStream`, `Write`, `Lines`): the incremental renderer for growing agent text. `stream_test.go` holds the equivalence tests and `BenchmarkStreamVsRender`.
- `internal/mdlite/inline.go`: inline parser (`parseInline`, `indexClosers`: closers and link brackets are indexed once per span, so an unmatched opener costs a binary search, not a scan to the end of the line), word wrap (`wrapWords`), hard break of long words (`breakWord`, `ansi.Hardwrap`).
- `internal/mdlite/pathological_test.go`: timing is a scaling check, not an absolute one. For each pathological shape (unmatched openers, closers only at the end, many valid spans) it renders 50KB and 200KB (best of three each) and fails when time(200KB) / time(50KB) is 8 or more; linear is about 4, quadratic about 16. A 2s absolute ceiling on the 200KB render is a backstop. Skipped under `-race` (`race_on_test.go` sets `raceBuild`). The ratio holds on a busy machine where a fixed bound flaked. `BenchmarkPathologicalInline`. The old search took 0.5s for 60KB of `*a `.
- `LastCodeBlock` (`mdlite.go`) finds the last fenced block for the palette's copy commands; its table is in `mdlite_test.go` (nested and unterminated fences, tilde, language tag, mismatched closer).
- `internal/mdlite/mdlite_test.go`: table tests per construct, streaming prefixes, width property loop over 10 to 120 on a long sample with wide, combining and emoji characters, mono colour check.
- `internal/ui/markdown_test.go`: transcript structure, mono and default colour codes, cache reuse and invalidation, the exact frame with a long Markdown transcript (`TestMarkdownTranscriptFrameIsExact`), `BenchmarkTranscript500`.
- `internal/ui/chatcache_test.go`: the window against the whole transcript cut as before, scroll kept while streaming, item cache invalidation (width, theme, revision, expand), the Stream inside the cache, pruning.

Known gaps:
- Only the subset above. No tables, no images, no nested emphasis beyond what the inline parser handles, no syntax highlighting in code.
- Long lines with many styled spans are still costly per span (one lipgloss render each): about 50 to 90ms for 200KB of such spans. Linear, not quadratic.
- A list item continues on any indented or unindented line that is not a block start (lazy continuation), which is looser than CommonMark.
- Link targets are not checked or made clickable.
