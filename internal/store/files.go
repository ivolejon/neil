// Package store manages the durable state shared by Neil and its agents.
package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type Paths struct {
	Shared, Identities, Board, Messages, Reviews, Events, Cursors, Locks, Bin, TeamGit string
	RecruitRequests, RecruitDecisions                                                  string
	MessageDeliveries, MessageAcks, Usage                                              string
	WorkItems                                                                          string
}

func RunPaths(dir string) Paths {
	s := filepath.Join(dir, "shared")
	return Paths{
		Shared: s, Identities: filepath.Join(s, "identities.jsonl"), Board: filepath.Join(s, "board.jsonl"),
		Messages: filepath.Join(s, "messages.jsonl"), Reviews: filepath.Join(s, "reviews.jsonl"), Events: filepath.Join(s, "events.jsonl"),
		RecruitRequests: filepath.Join(s, "recruit-requests.jsonl"), RecruitDecisions: filepath.Join(s, "recruit-decisions.jsonl"),
		MessageDeliveries: filepath.Join(s, "message-deliveries.jsonl"), MessageAcks: filepath.Join(s, "message-acks.jsonl"),
		Usage:     filepath.Join(s, "usage.jsonl"),
		WorkItems: filepath.Join(s, "work-items.jsonl"),
		Cursors:   filepath.Join(s, "cursors"), Locks: filepath.Join(s, "locks"),
		Bin: filepath.Join(s, "bin"), TeamGit: filepath.Join(s, "team.git"),
	}
}

func EnsureSharedLayout(dir string) (Paths, error) {
	p := RunPaths(dir)
	for _, d := range []string{p.Cursors, p.Locks, p.Bin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return Paths{}, err
		}
	}
	return p, nil
}

// WithLock serializes writers in this run, even across processes. The default
// protocol uses flock and the kernel releases it when the owner exits. Runs
// explicitly marked for cross-kernel directory locks cannot recover a lock
// abandoned by a killed process; they time out instead of stealing the lock.
func WithLock(dir, name string, action func() error) error {
	return WithLockTimeout(dir, name, 30*time.Second, action)
}

// WithLockTimeout specifies how long to wait for another writer, not a limit
// on how long the owner may hold its lock.
func WithLockTimeout(dir, name string, timeout time.Duration, action func() error) error {
	locks := RunPaths(dir).Locks
	if err := os.MkdirAll(locks, 0o700); err != nil {
		return err
	}
	path := filepath.Join(locks, name+".lock")
	directory, err := DirectoryLocksEnabled(dir)
	if err != nil {
		return err
	}
	if directory {
		return withDirectoryLock(path, name, timeout, action)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	deadline := time.Now().Add(timeout)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return action()
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return err
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("timed out waiting for %s lock", name)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func AtomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".neil-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func ReadJSONL[T any](path string) ([]T, error) {
	data, err := readOptional(path)
	if err != nil {
		return nil, err
	}
	var records []T
	for i, line := range bytes.Split(data, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var record T
		if err := json.Unmarshal(line, &record); err != nil {
			return nil, fmt.Errorf("invalid JSON on line %d of %s: %w", i+1, path, err)
		}
		records = append(records, record)
	}
	return records, nil
}

// AppendJSONL publishes the whole new log atomically so concurrent readers
// never observe a partial record. The caller must hold the log's writer lock.
func AppendJSONL(path string, record any) error {
	line, err := json.Marshal(record)
	if err != nil {
		return err
	}
	data, err := readOptional(path)
	if err != nil {
		return err
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	data = append(data, line...)
	return AtomicWrite(path, append(data, '\n'))
}

func timestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}
