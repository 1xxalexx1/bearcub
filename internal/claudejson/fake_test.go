//go:build unix

package claudejson

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMain re-execs the test binary as a fake claude when CLAUDEJSON_FAKE is
// set. The fake never sees the real claude flags: it exits before m.Run.
func TestMain(m *testing.M) {
	if mode := os.Getenv("CLAUDEJSON_FAKE"); mode != "" {
		runFake(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runFake(mode string) {
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	emit := func(lines ...string) {
		for _, l := range lines {
			fmt.Fprintln(out, l)
		}
		out.Flush()
	}
	stdin := bufio.NewReader(os.Stdin)

	switch mode {
	case "basic":
		// Read the user line, then answer with the scripted sequence. The
		// result echoes the prompt so the test can check SendUser's encoding.
		line, err := stdin.ReadString('\n')
		if err != nil {
			fmt.Fprintln(os.Stderr, "no input:", err)
			os.Exit(3)
		}
		var u struct {
			Type    string `json:"type"`
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &u); err != nil || u.Type != "user" || len(u.Message.Content) != 1 {
			fmt.Fprintln(os.Stderr, "bad user line:", line)
			os.Exit(4)
		}
		emit(fixInit, fixMsgStart1, fixBlockStart0,
			fixTextDelta(0, "Hel"), fixTextDelta(0, "lo"),
			`{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`,
			fixToolStart1, fixInputDelta1,
			fixAssistant1, fixToolResult, fixAssistant2,
			fixResult("got: "+u.Message.Content[0].Text))
		// Like the real CLI, keep reading until stdin closes, then exit.
		_, _ = io.Copy(io.Discard, stdin)

	case "stuck":
		// Ignores stdin EOF and SIGTERM, so Close has to reach SIGKILL.
		signal.Ignore(syscall.SIGTERM)
		emit(fixInit)
		time.Sleep(time.Hour)

	case "stderr":
		fmt.Fprint(os.Stderr, strings.Repeat("x", 1<<20))
		fmt.Fprint(os.Stderr, "END-MARKER\n")
		emit(fixInit, fixResult("ok"))

	case "mixed":
		// An unknown top-level type, then a 1MB assistant text, then a result.
		big := strings.Repeat("a", 1<<20)
		emit(fixInit,
			`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed"}}`,
			`{"type":"assistant","message":{"id":"msg_big","content":[{"type":"text","text":"`+big+`"}]}}`,
			fixResult("done"))

	case "control":
		// A control_request from the CLI. The fake echoes back the first line
		// the client writes to stdin, so the test can read the answer.
		emit(fixInit, `{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"Bash"}}`)
		line, _ := stdin.ReadString('\n')
		b, _ := json.Marshal(map[string]string{"type": "fake_stdin", "line": strings.TrimSpace(line)})
		emit(string(b))
		_, _ = io.Copy(io.Discard, stdin)

	case "orphan-hang", "orphan-exit":
		// A grandchild in its own session keeps the stdout and stderr pipes
		// open. orphan-hang then sleeps until stopped; orphan-exit exits now.
		spawnOrphan(os.Getenv("CLAUDEJSON_PIDFILE"))
		emit(fixInit)
		if mode == "orphan-hang" {
			time.Sleep(time.Hour)
		}

	default:
		fmt.Fprintln(os.Stderr, "unknown fake mode", mode)
		os.Exit(5)
	}
}

// spawnOrphan starts sleep in a new session, sharing this process's stdout and
// stderr, and writes its pid to pidfile. It is never waited for.
func spawnOrphan(pidfile string) {
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "spawn orphan:", err)
		os.Exit(6)
	}
	_ = os.WriteFile(pidfile, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
}
