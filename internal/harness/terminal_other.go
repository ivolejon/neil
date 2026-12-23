//go:build !darwin && !linux

package harness

import (
	"errors"
	"os"
)

// IsTerminal falls back to the character-device check on unsupported systems.
func IsTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func makeRaw(*os.File) (func(), error) {
	return nil, errors.New("raw terminal mode is not supported on this platform")
}
