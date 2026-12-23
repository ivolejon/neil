package onboarding

import (
	"bufio"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// runOutput starts a detached read-only dashboard as soon as the runner
// publishes its run directory, so the printed URL keeps working for replay
// after the foreground command exits.
type runOutput struct {
	mu         sync.Mutex
	out        io.Writer
	executable string
	buf        string
	started    bool
}

func (w *runOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.out.Write(p)
	w.buf += string(p)
	for {
		i := strings.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSuffix(w.buf[:i], "\r")
		w.buf = w.buf[i+1:]
		if !w.started && strings.HasPrefix(line, "Run directory: ") {
			dir := strings.TrimSpace(strings.TrimPrefix(line, "Run directory: "))
			if dir != "" {
				w.started = true
				w.startDashboard(dir)
			}
		}
	}
	return n, err
}

func (w *runOutput) startDashboard(dir string) {
	cmd := exec.Command(w.executable, "dashboard", dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		return
	}
	lineCh := make(chan string, 1)
	go func() {
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if err == nil {
			lineCh <- strings.TrimSpace(line)
			return
		}
		lineCh <- ""
	}()
	var url string
	select {
	case url = <-lineCh:
	case <-time.After(2 * time.Second):
	}
	_ = stdout.Close()
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		return
	}
	fmt.Fprintf(w.out, "Dashboard: %s\n", url)
	_ = cmd.Process.Release()
}
