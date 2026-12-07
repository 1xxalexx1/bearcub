package configwrite

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/1xxalexx1/bearcub/internal/canon"
)

// planInstructions plans the bearcub block in the agent's instruction file.
func planInstructions(agent, body, home string) ([]Change, error) {
	p := instructionPath(agent, home)
	old, exists, err := readTarget(p)
	if err != nil {
		return nil, err
	}
	next, err := replaceBlock(old, body)
	if err != nil {
		return nil, fmt.Errorf("configwrite: %s: %w", agent, err)
	}
	// A file with text that is exactly the canonical body (trailing whitespace
	// aside) and no bearcub block yet is moved: the text goes into the block
	// instead of being appended after itself. Otherwise it would appear twice.
	if exists && !bytes.Equal(old, next) && strings.TrimSpace(body) != "" {
		if _, _, found, ferr := canon.FindBlock(string(old)); ferr == nil && !found &&
			strings.TrimRight(string(old), " \t\r\n") == strings.TrimRight(body, " \t\r\n") {
			if next, err = replaceBlock(nil, body); err != nil {
				return nil, fmt.Errorf("configwrite: %s: %w", agent, err)
			}
		}
	}
	if bytes.Equal(old, next) {
		return nil, nil
	}
	kind := KindUpdate
	if !exists {
		kind = KindCreate
		old = nil
	}
	return []Change{{
		Agent: agent,
		Path:  p,
		Kind:  kind,
		Old:   old,
		New:   next,
		Owned: "instructions block (" + canon.BlockBegin + " ... " + canon.BlockEnd + ")",
	}}, nil
}

// replaceBlock returns src with the managed block set to body. An existing
// block is replaced in place. A missing block is appended after a blank line.
// An empty body removes the block. Everything outside the markers is kept
// byte for byte.
func replaceBlock(src []byte, body string) ([]byte, error) {
	text := string(src)
	start, end, found, err := canon.FindBlock(text)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(body) == "" {
		if !found {
			return src, nil
		}
		return []byte(text[:start] + text[end:]), nil
	}
	if strings.Contains(body, canon.BlockBegin) || strings.Contains(body, canon.BlockEnd) {
		return nil, fmt.Errorf("instruction text contains a bearcub marker")
	}
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	block := canon.BlockBegin + "\n" + body + canon.BlockEnd + "\n"

	switch {
	case found:
		return []byte(text[:start] + block + text[end:]), nil
	case text == "":
		return []byte(block), nil
	case strings.HasSuffix(text, "\n"):
		return []byte(text + "\n" + block), nil
	default:
		return []byte(text + "\n\n" + block), nil
	}
}
