//go:build !darwin && !linux

package harness

import "os"

// IsTerminal falls back to the character-device check on unsupported systems.
func IsTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
