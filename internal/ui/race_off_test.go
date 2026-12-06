//go:build unix && !race

package ui

// raceBuild is true under the race detector, which slows code several times.
// Timing tests scale their budgets by it.
const raceBuild = false
