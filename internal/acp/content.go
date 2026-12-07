//go:build unix

package acp

import (
	"encoding/json"
	"fmt"
)

// Content block types bearcub sends in session/prompt.
const (
	BlockText         = "text"
	BlockResourceLink = "resource_link"
	BlockResource     = "resource"
)

// ContentBlock is one part of a prompt. Use TextBlock, ResourceLinkBlock or
// EmbeddedResourceBlock to build one. Which fields are used depends on Type:
// text uses Text; resource_link uses URI, Name and MimeType; resource uses
// URI, MimeType and Text (the file's text).
type ContentBlock struct {
	Type     string
	Text     string
	URI      string
	Name     string
	MimeType string
}

// TextBlock is a plain text part.
func TextBlock(text string) ContentBlock {
	return ContentBlock{Type: BlockText, Text: text}
}

// ResourceLinkBlock refers to a resource by URI without sending its content.
// Agents must accept it without the embeddedContext capability.
func ResourceLinkBlock(uri, name, mimeType string) ContentBlock {
	return ContentBlock{Type: BlockResourceLink, URI: uri, Name: name, MimeType: mimeType}
}

// EmbeddedResourceBlock sends a text resource inline. Requires the agent's
// promptCapabilities.embeddedContext.
func EmbeddedResourceBlock(uri, mimeType, text string) ContentBlock {
	return ContentBlock{Type: BlockResource, URI: uri, MimeType: mimeType, Text: text}
}

// MarshalJSON writes the wire shape for the block's type. Optional fields are
// left out when empty.
func (b ContentBlock) MarshalJSON() ([]byte, error) {
	switch b.Type {
	case BlockText:
		return json.Marshal(map[string]any{"type": BlockText, "text": b.Text})
	case BlockResourceLink:
		m := map[string]any{"type": BlockResourceLink, "uri": b.URI, "name": b.Name}
		if b.MimeType != "" {
			m["mimeType"] = b.MimeType
		}
		return json.Marshal(m)
	case BlockResource:
		r := map[string]any{"uri": b.URI, "text": b.Text}
		if b.MimeType != "" {
			r["mimeType"] = b.MimeType
		}
		return json.Marshal(map[string]any{"type": BlockResource, "resource": r})
	}
	return nil, fmt.Errorf("acp: unknown content block type %q", b.Type)
}
