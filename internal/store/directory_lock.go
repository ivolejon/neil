package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const DirectoryLockProtocol = "directory-v1"

var ErrDirectoryLockTimeout = errors.New("directory lock still held")

// EnableDirectoryLocks selects the cross-kernel protocol for a fresh run,
// before any host or container writers start. Never convert an existing run.
func EnableDirectoryLocks(runDir string) error {
	locks := RunPaths(runDir).Locks
	if err := os.MkdirAll(locks, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(locks)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("cannot initialize directory locking in a nonempty lock directory: %s", locks)
	}
	f, err := os.OpenFile(filepath.Join(locks, DirectoryLockProtocol), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

// DirectoryLocksEnabled reads the shared marker on both host and guest.
func DirectoryLocksEnabled(runDir string) (bool, error) {
	marker := filepath.Join(RunPaths(runDir).Locks, DirectoryLockProtocol)
	info, err := os.Lstat(marker)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != 0 {
		return false, fmt.Errorf("invalid directory lock protocol marker: %s", marker)
	}
	return true, nil
}

func withDirectoryLock(path, name string, timeout time.Duration, action func() error) (result error) {
	deadline := time.Now().Add(timeout)
	for {
		// Use the SAME path as flock. An old binary cannot open a lock
		// directory as a writable file, and mkdir cannot replace a flock
		// file. A mixed-protocol run therefore errors instead of admitting
		// writers using incompatible locks.
		err := os.Mkdir(path, 0o700)
		if err == nil {
			defer func() {
				if err := syscall.Rmdir(path); err != nil {
					result = errors.Join(result, fmt.Errorf("release %s directory lock: %w", name, err))
				}
			}()
			return action()
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("acquire %s directory lock: %w", name, err)
		}
		// If the old holder released between mkdir and lstat, retry, but
		// still honor the deadline. Do not remove any incumbent lock.
		if info, err := os.Lstat(path); err == nil && !info.IsDir() {
			return fmt.Errorf("cannot use %s directory lock: %s is not a directory", name, path)
		} else if err != nil && !os.IsNotExist(err) {
			return err
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("timed out waiting for %s lock (if abandoned, stop and start a new run): %w", name, ErrDirectoryLockTimeout)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
