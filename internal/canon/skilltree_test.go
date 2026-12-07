package canon

import (
	"bytes"
	"testing"

	"github.com/1xxalexx1/bearcub/internal/agentconfig"
)

// TestSkillTreeRoundTripsBinaryBytes imports a skill with nested and binary
// files, saves the store, loads it back, and checks every byte.
func TestSkillTreeRoundTripsBinaryBytes(t *testing.T) {
	bin := []byte{0x00, 0x01, 0xff, 0x80, 'b', 'i', 'n'}
	snaps := []agentconfig.Snapshot{{
		Agent: "claude",
		Skills: []agentconfig.Skill{{
			Name:    "tool",
			Content: "---\ndescription: tool\n---\n",
			Files: map[string][]byte{
				"SKILL.md":        []byte("---\ndescription: tool\n---\n"),
				"scripts/run.sh":  []byte("echo run\n"),
				"assets/blob.bin": bin,
			},
		}},
	}}
	s := FromSnapshots(snaps)
	root := t.TempDir()
	if err := s.Save(root, SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	got := loaded.Skills["tool"].Files
	if len(got) != 3 {
		t.Fatalf("files after load = %d, want 3", len(got))
	}
	if !bytes.Equal(got["assets/blob.bin"], bin) {
		t.Fatalf("binary file changed on round trip: %x", got["assets/blob.bin"])
	}
	if !bytes.Equal(got["scripts/run.sh"], []byte("echo run\n")) {
		t.Fatal("script changed on round trip")
	}
}
