package agentconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// JSONDuplicateKey returns the path of the first object key that appears twice
// in the same object, at any depth ("mcpServers.github"), or "" when no key
// repeats. data must already be valid JSON. encoding/json keeps only the last
// of two equal keys, so a caller that rewrites such a file would silently drop
// one of them; the path names the key without echoing its value.
func JSONDuplicateKey(data []byte) (string, error) {
	s := &dupScanner{dec: json.NewDecoder(bytes.NewReader(data))}
	return s.value("")
}

type dupScanner struct {
	dec *json.Decoder
}

func (s *dupScanner) value(path string) (string, error) {
	tok, err := s.dec.Token()
	if err != nil {
		return "", err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return "", nil // scalar
	}
	switch d {
	case '{':
		seen := map[string]bool{}
		for s.dec.More() {
			kt, err := s.dec.Token()
			if err != nil {
				return "", err
			}
			key, _ := kt.(string)
			p := key
			if path != "" {
				p = path + "." + key
			}
			if seen[key] {
				return p, nil
			}
			seen[key] = true
			if dup, err := s.value(p); err != nil || dup != "" {
				return dup, err
			}
		}
	case '[':
		for i := 0; s.dec.More(); i++ {
			if dup, err := s.value(fmt.Sprintf("%s[%d]", path, i)); err != nil || dup != "" {
				return dup, err
			}
		}
	}
	_, err = s.dec.Token() // closing delimiter
	return "", err
}
