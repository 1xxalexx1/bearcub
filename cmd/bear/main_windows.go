//go:build windows

package main

import (
	"fmt"
	"os"
)

// main on Windows only refuses to run. bear drives agents through Unix
// pseudo-terminals and process groups (see main.go), so there is no Windows
// build of the real entrypoint yet.
func main() {
	fmt.Fprintln(os.Stderr, "bear does not support Windows yet; use WSL")
	os.Exit(1)
}
