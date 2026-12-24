package runner

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

const piUsagePollInterval = 50 * time.Millisecond

type piUsageResult struct {
	reported bool
	err      error
}

// followPiUsage tails the real stdout file without putting a pipe between Pi
// and its log. Stopping waits for a final drain on the same reader and parser,
// so events written just before exit are included without replaying any lines.
func followPiUsage(path string, meta UsageMeta, publish func(store.UsageRecord) error) func() piUsageResult {
	stop := make(chan struct{})
	done := make(chan piUsageResult, 1)
	go func() {
		var state piUsageResult
		defer func() { done <- state }()
		var file *os.File
		defer func() {
			if file != nil {
				file.Close()
			}
		}()
		var reader *bufio.Reader
		var partial []byte
		var parser piUsageParser
		drain := func(final bool) error {
			if file == nil {
				var err error
				file, err = os.Open(path)
				if errors.Is(err, os.ErrNotExist) && !final {
					return nil // runAdapter hasn't created stdout yet.
				}
				if err != nil {
					return fmt.Errorf("open Pi output for usage: %w", err)
				}
				reader = bufio.NewReader(file)
			}
			for {
				line, err := reader.ReadBytes('\n')
				if err != nil && err != io.EOF {
					return fmt.Errorf("read Pi output for usage: %w", err)
				}
				if len(partial) != 0 {
					line = append(partial, line...)
				}
				if err == io.EOF && !final {
					partial = line // EOF during a turn is temporary, not a delimiter.
					return nil
				}
				partial = nil
				if usage, ok := parser.parseLine(line, meta); ok {
					if err := publish(usage); err != nil {
						return err
					}
					state.reported = true
				}
				if err == io.EOF {
					return nil // A valid final line may have no trailing newline.
				}
			}
		}
		ticker := time.NewTicker(piUsagePollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if state.err = drain(false); state.err != nil {
					return
				}
			case <-stop:
				state.err = drain(true)
				return
			}
		}
	}()
	return func() piUsageResult {
		close(stop)
		return <-done
	}
}
