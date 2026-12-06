//go:build unix && race

package chat

// raceEnabled relaxes the timing bound: the race detector slows appends several times.
const raceEnabled = true
