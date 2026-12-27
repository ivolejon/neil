package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDirectoryLocksDoNotStealOrMixProtocols(t *testing.T) {
	dir := t.TempDir()
	if err := EnableDirectoryLocks(dir); err != nil {
		t.Fatal(err)
	}
	if err := EnableDirectoryLocks(dir); err == nil {
		t.Fatal("allowed reinitializing the lock protocol")
	}
	lock := filepath.Join(RunPaths(dir).Locks, "work.lock")
	boom := errors.New("action failed")
	err := WithLock(dir, "work", func() error {
		if err := WithLockTimeout(dir, "work", 0, func() error {
			t.Fatal("second holder entered")
			return nil
		}); !errors.Is(err, ErrDirectoryLockTimeout) {
			t.Errorf("unexpected contention error: %v", err)
		}
		if f, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600); err == nil {
			f.Close()
			t.Error("old flock code could open the held directory lock as a file")
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("lock swallowed the callback error: %v", err)
	}
	if err := WithLock(dir, "work", func() error { return nil }); err != nil {
		t.Fatalf("lock was not released after the callback errored: %v", err)
	}

	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WithLockTimeout(dir, "work", 0, func() error {
		t.Fatal("abandoned lock was stolen")
		return nil
	}); !errors.Is(err, ErrDirectoryLockTimeout) {
		t.Fatalf("unexpected abandoned lock error: %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WithLockTimeout(dir, "work", 0, func() error {
		t.Fatal("a directory lock replaced an existing flock file")
		return nil
	}); err == nil || errors.Is(err, ErrDirectoryLockTimeout) {
		t.Fatalf("expected a protocol error for a flock file: %v", err)
	}
}
