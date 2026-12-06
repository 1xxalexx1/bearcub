//go:build !unix

package configcli

import "testing"

// fifoMake has no named pipes to make on this platform.
func fifoMake(t *testing.T, p string) {
	t.Helper()
	t.Skip("named pipes need a unix platform")
}
