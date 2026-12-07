//go:build unix

package ui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/1xxalexx1/bearcub/internal/agents"
)

// The flood harness runs real PTY children that print a lot of text, through
// the real Session, emulator, Update and View, under a real tea.Program. The
// program is the one Bubble Tea runs, so View is called the way it is in the
// app. Output goes to io.Discard.
//
// Set BEARCUB_FLOOD_LINES to change the number of lines each child prints
// (default 5000, a quick check). The numbers in docs/features/pty-pane.md came
// from BEARCUB_FLOOD_LINES=200000.

// floodLines is how many lines each flooding child prints.
func floodLines(t *testing.T) int {
	t.Helper()
	if v := os.Getenv("BEARCUB_FLOOD_LINES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			t.Fatalf("BEARCUB_FLOOD_LINES=%q is not a positive number", v)
		}
		return n
	}
	return 5000
}

// floodScript writes an executable named hermes that prints lines lines of
// coloured text and exits. It is the fake agent for the flood tests.
func floodScript(t *testing.T, lines int) string {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "hermes")
	body := fmt.Sprintf("#!/bin/sh\nyes \"$(printf 'some line of text with colours \\033[31mred\\033[0m')\" | head -n %d\n", lines)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// floodHarness is the tea.Model the program runs. It counts Update and View
// calls and output bytes, and quits idleFor after the last child exits.
type floodHarness struct {
	m        Model
	init     tea.Cmd
	want     int           // children expected to exit
	idleFor  time.Duration // how long to keep running after the last exit
	exits    int
	updates  atomic.Int64
	views    atomic.Int64
	outMsgs  atomic.Int64
	outBytes atomic.Int64
	lastExit atomic.Int64 // unix nanos of the last exit, 0 until one happens
	cpuAtEnd atomic.Int64 // process CPU nanos when the last child exited
	updAtEnd atomic.Int64 // Update calls up to the last exit
}

type floodQuitMsg struct{}

func (h *floodHarness) Init() tea.Cmd { return h.init }

func (h *floodHarness) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	h.updates.Add(1)
	switch msg := msg.(type) {
	case outputMsg:
		h.outMsgs.Add(1)
		h.outBytes.Add(int64(len(msg.data)))
	case exitMsg:
		h.exits++
		h.lastExit.Store(time.Now().UnixNano())
		if h.exits == h.want {
			cpu, _ := rusage(nil)
			h.cpuAtEnd.Store(int64(cpu))
			h.updAtEnd.Store(h.updates.Load())
			return h, tea.Tick(h.idleFor, func(time.Time) tea.Msg { return floodQuitMsg{} })
		}
	case floodQuitMsg:
		return h, tea.Quit
	}
	next, cmd := h.m.Update(msg)
	h.m = next.(Model)
	return h, cmd
}

func (h *floodHarness) View() string {
	h.views.Add(1)
	return h.m.View()
}

// rusage returns the user+system CPU time of this process.
func rusage(t *testing.T) (cpu time.Duration, maxRSSKB int64) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil && t != nil {
		t.Fatal(err)
	}
	tv := func(x syscall.Timeval) time.Duration { return time.Duration(x.Nano()) }
	return tv(ru.Utime) + tv(ru.Stime), int64(ru.Maxrss)
}

// floodResult is what one run measured.
type floodResult struct {
	wall, cpu, idleCPU, idleWall time.Duration
	updates, views               int64
	outMsgs, outBytes            int64
	allocMB                      float64
	maxRSSMB                     float64
	idleUpdates                  int64 // Update calls after the last exit (ticks, timers)
}

// runFlood starts n panes, each running a flood child of lines lines, and runs
// the program until all have exited and idleFor more has passed.
func runFlood(t *testing.T, n, lines int, idleFor time.Duration) floodResult {
	t.Helper()
	script := floodScript(t, lines)
	list := []agents.Agent{{Name: "hermes", Binary: "hermes", Path: script, Found: true}}

	m := detectModel(list)
	var cmds []tea.Cmd
	step := func(msg tea.Msg) {
		next, cmd := m.Update(msg)
		m = next.(Model)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	// Start the first pane's child; split for the others. Each start command
	// runs here, the way the program would run it.
	for i := 0; i < n; i++ {
		if i > 0 {
			step(keyRune('|'))
			step(ctrlA())
			step(keyRune('|'))
		}
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		m = next.(Model)
		if cmd == nil {
			t.Fatal("enter did not start a launch")
		}
		msg := msgOf(cmd).(startedMsg)
		if msg.err != nil {
			t.Fatalf("start: %v", msg.err)
		}
		t.Cleanup(func() { msg.session.Stop(time.Second) })
		step(msg)
	}
	// Splitting makes the panes smaller; that is the real 3-pane layout.
	m = sized(m, 160, 50)
	step(tea.WindowSizeMsg{Width: 160, Height: 50})

	h := &floodHarness{m: m, init: tea.Batch(cmds...), want: n, idleFor: idleFor}

	var ms0, ms1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms0)
	cpu0, _ := rusage(t)
	start := time.Now()

	prog := tea.NewProgram(h, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutSignalHandler())
	if _, err := prog.Run(); err != nil {
		t.Fatal(err)
	}
	end := time.Now()
	cpu1, maxRSS := rusage(t)
	runtime.ReadMemStats(&ms1)

	if h.exits != n {
		t.Fatalf("%d of %d children exited", h.exits, n)
	}
	lastExit := time.Unix(0, h.lastExit.Load())
	cpuEnd := time.Duration(h.cpuAtEnd.Load())
	// The idle window is after the last exit: the tail of the run. Updates
	// counted there are ticks and other timers, not output.
	res := floodResult{
		wall:        end.Sub(start),
		cpu:         cpu1 - cpu0,
		idleWall:    end.Sub(lastExit),
		updates:     h.updates.Load(),
		views:       h.views.Load(),
		outMsgs:     h.outMsgs.Load(),
		outBytes:    h.outBytes.Load(),
		allocMB:     float64(ms1.TotalAlloc-ms0.TotalAlloc) / (1 << 20),
		maxRSSMB:    float64(maxRSS) / 1024,
		idleCPU:     cpu1 - cpuEnd,
		idleUpdates: h.updates.Load() - h.updAtEnd.Load(),
	}
	return res
}

func (r floodResult) String() string {
	return fmt.Sprintf("flood=%v wall=%v cpu=%v (%.0f%% of wall) updates=%d views=%d outputMsgs=%d output=%.1fMB alloc=%.0fMB maxRSS=%.0fMB | after last exit: %v, cpu=%v, updates=%d",
		(r.wall - r.idleWall).Round(time.Millisecond), r.wall.Round(time.Millisecond), r.cpu.Round(time.Millisecond), 100*r.cpu.Seconds()/r.wall.Seconds(),
		r.updates, r.views, r.outMsgs, float64(r.outBytes)/(1<<20), r.allocMB, r.maxRSSMB,
		r.idleWall.Round(time.Millisecond), r.idleCPU.Round(time.Millisecond), r.idleUpdates)
}

// TestFloodOnePane and TestFloodThreePanes check that a flood drains in full
// and that the program ends. With BEARCUB_FLOOD_LINES set they also log numbers.
func TestFloodOnePane(t *testing.T) {
	lines := floodLines(t)
	r := runFlood(t, 1, lines, 300*time.Millisecond)
	t.Logf("1 pane, %d lines: %s", lines, r)
	if r.outBytes < int64(lines)*40 {
		t.Fatalf("only %d bytes drained for %d lines", r.outBytes, lines)
	}
}

func TestFloodThreePanes(t *testing.T) {
	lines := floodLines(t)
	r := runFlood(t, 3, lines, 300*time.Millisecond)
	t.Logf("3 panes, %d lines each: %s", lines, r)
	if r.outBytes < 3*int64(lines)*40 {
		t.Fatalf("only %d bytes drained for 3 x %d lines", r.outBytes, lines)
	}
}
