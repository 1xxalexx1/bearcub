//go:build !unix

package safefile

import "os"

// ReadFile reads the regular file at path, at most MaxSize bytes. A symlink is
// followed. The type is judged by fstat on the open file, not by the name.
func ReadFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readOpen(path, f)
}
