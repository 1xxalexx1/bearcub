package workspace

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestBillingMarkRoundTrips: the billing mark of a pty leaf is saved and loaded,
// and is written only when true. It is never written for a chat leaf.
func TestBillingMarkRoundTrips(t *testing.T) {
	dir := isolate(t)
	cwd := filepath.Join(dir, "proj")
	ws := Workspace{Path: cwd, Tabs: []Tab{{Root: &Node{Kind: KindPTY, Agent: "claude", Billing: true}}}}
	file, err := DefaultPath(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(file, ws); err != nil {
		t.Fatal(err)
	}
	got, err := Load(file, cwd)
	if err != nil || got == nil {
		t.Fatalf("load: %v", err)
	}
	if !got.Tabs[0].Root.Billing {
		t.Fatal("billing_seen lost on round trip")
	}
	data, _ := Encode(Workspace{Path: cwd, Tabs: []Tab{{Root: &Node{Kind: KindPTY, Agent: "claude"}}}})
	if strings.Contains(string(data), "billing_seen") {
		t.Fatal("false is the default and is not written")
	}
	chat, _ := Encode(Workspace{Path: cwd, Tabs: []Tab{{Root: &Node{Kind: KindChat, Agent: "claude", Billing: true}}}})
	if strings.Contains(string(chat), "billing_seen") {
		t.Fatal("a chat leaf has no billing mark and must not write one")
	}
}
