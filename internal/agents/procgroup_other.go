//go:build !unix

package agents

import "os/exec"

// setProcessGroup is a no-op where process groups are not used: a cancel
// kills only the direct child there.
func setProcessGroup(cmd *exec.Cmd) {}
