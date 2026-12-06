package textdiff

import "testing"

const redactSecret = "SUPERSECRET-VALUE-123"

func TestSensitiveLinesJSONEnvObject(t *testing.T) {
	src := []byte("{\n  \"mcpServers\": {\n    \"files\": {\n      \"env\": {\n        \"FS_ROOT\": \"" + redactSecret + "\"\n      },\n      \"command\": \"npx\"\n    }\n  }\n}\n")
	sens := sensitiveLines(src)
	if !sens[`"FS_ROOT": "`+redactSecret+`"`] {
		t.Fatalf("JSON env value not marked sensitive: %v", sens)
	}
	if sens[`"command": "npx"`] {
		t.Fatal("command line wrongly marked sensitive")
	}
}
