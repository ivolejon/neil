package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

// The same Linux test binary is built into the test image, so both sides use
// the real store implementation, not just shell commands that mimic it.
func TestMain(m *testing.M) {
	if mode := os.Getenv("NEIL_TEST_LOCK_WORKER"); mode != "" {
		dir, err := os.Getwd()
		if err == nil {
			err = lockWorker(dir, mode)
		}
		if errors.Is(err, store.ErrDirectoryLockTimeout) {
			os.Exit(42)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const lockStressIterations = 25

func lockWorker(dir, mode string) error {
	switch mode {
	case "try":
		return store.WithLockTimeout(dir, "real-docker", 0, func() error { return nil })
	case "hold":
		return store.WithLockTimeout(dir, "real-docker", time.Second, func() error {
			if err := os.WriteFile(filepath.Join(dir, "worker-ready"), nil, 0o600); err != nil {
				return err
			}
			if !waitForRealFile(filepath.Join(dir, "worker-release"), 20*time.Second) {
				return errors.New("test did not release its lock worker")
			}
			return nil
		})
	case "increment":
		path := filepath.Join(dir, "counter")
		for range lockStressIterations {
			if err := store.WithLockTimeout(dir, "real-docker", 3*time.Second, func() error {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				n, err := strconv.Atoi(string(data))
				if err != nil {
					return err
				}
				time.Sleep(5 * time.Millisecond) // let a lock bug manifest as lost updates
				return store.AtomicWrite(path, []byte(strconv.Itoa(n+1)))
			}); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown test worker mode %q", mode)
	}
}

func testRealDockerDirectoryLocks(t *testing.T, rt *Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	guest := func(ctx context.Context, mode string) error {
		out, err := rt.RunChecks(ctx, rt.runDir, "NEIL_TEST_LOCK_WORKER="+mode+" /usr/local/bin/lock-worker", "")
		if err != nil {
			return fmt.Errorf("guest %s: %w: %s", mode, err, out)
		}
		return nil
	}
	if err := store.WithLock(rt.runDir, "real-docker", func() error {
		if err := guest(ctx, "try"); exitCode(err) != 42 {
			return fmt.Errorf("guest didn't observe the host lock: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := guest(ctx, "try"); err != nil {
		t.Fatalf("guest didn't acquire after host released: %v", err)
	}

	ready := filepath.Join(rt.runDir, "worker-ready")
	release := filepath.Join(rt.runDir, "worker-release")
	counter := filepath.Join(rt.runDir, "counter")
	writeRealFixture(t, counter, "0")
	// Take the guest lock before the host begins contending. Once the guest
	// releases, run both writers concurrently and verify every update survived.
	done := make(chan error, 1)
	go func() {
		out, err := rt.RunChecks(ctx, rt.runDir, `set -eu
 NEIL_TEST_LOCK_WORKER=hold /usr/local/bin/lock-worker
 NEIL_TEST_LOCK_WORKER=increment /usr/local/bin/lock-worker`, "")
		if err != nil {
			err = fmt.Errorf("guest contention run: %w: %s", err, out)
		}
		done <- err
	}()
	if !waitForRealFile(ready, 10*time.Second) {
		cancel()
		t.Fatalf("guest did not take the lock: %v", <-done)
	}
	if err := lockWorker(rt.runDir, "try"); !errors.Is(err, store.ErrDirectoryLockTimeout) {
		t.Errorf("host didn't observe the guest lock: %v", err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		cancel()
		<-done
		t.Fatal(err)
	}
	hostErr := lockWorker(rt.runDir, "increment")
	if err := errors.Join(hostErr, <-done); err != nil {
		t.Fatal(err)
	}
	if got := string(mustRead(t, counter)); got != strconv.Itoa(2*lockStressIterations) {
		t.Errorf("lost concurrent updates: counter=%s, want %d", got, 2*lockStressIterations)
	}

	// A killed holder must not be mistaken for an unlocked run. Cancelling
	// the guest removes the container but leaves the lock unavailable.
	if err := errors.Join(os.Remove(ready), os.Remove(release)); err != nil {
		t.Fatal(err)
	}
	childCtx, stopChild := context.WithCancel(ctx)
	go func() { done <- guest(childCtx, "hold") }()
	started := waitForRealFile(ready, 10*time.Second)
	stopChild()
	if err := <-done; !started || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel lock holder: started=%v, err=%v", started, err)
	}
	assertNoRealContainers(t, rt.runDir)
	if err := lockWorker(rt.runDir, "try"); !errors.Is(err, store.ErrDirectoryLockTimeout) {
		t.Errorf("host did not honor abandoned lock: %v", err)
	}
	if err := guest(ctx, "try"); exitCode(err) != 42 {
		t.Errorf("guest did not honor abandoned lock: %v", err)
	}
}
