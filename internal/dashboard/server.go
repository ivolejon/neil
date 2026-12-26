package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"time"
)

type asset struct {
	name, contentType string
	data              []byte
}

// Options controls optional read-only projections of the dashboard.
type Options struct {
	// ShowCode opts in to the committed code/Git view. Without it no code,
	// diff or repository contents are read or exposed.
	ShowCode bool
}

// Serve prints its loopback URL and serves until ctx is canceled. It exposes
// only the dashboard projection and static assets, never code by default.
func Serve(ctx context.Context, dir string, out io.Writer, assets fs.FS) error {
	return ServeWithOptions(ctx, dir, out, assets, Options{})
}

// ServeWithOptions is Serve with optional projections. Code/Git data is only
// read from committed objects in the run's team repository when ShowCode is
// explicitly enabled.
func ServeWithOptions(ctx context.Context, dir string, out io.Writer, assets fs.FS, opts Options) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	run := runFiles(abs)
	if _, err := run.run(); err != nil {
		return err
	}
	pages := map[string]asset{
		"/":                  {name: "index.html", contentType: "text/html; charset=utf-8"},
		"/app.js":            {name: "app.js", contentType: "text/javascript; charset=utf-8"},
		"/style.css":         {name: "style.css", contentType: "text/css; charset=utf-8"},
		"/design-tokens.css": {name: "design-tokens.css", contentType: "text/css; charset=utf-8"},
		"/mesh.svg":          {name: "mesh.svg", contentType: "image/svg+xml"},
		"/favicon.svg":       {name: "favicon.svg", contentType: "image/svg+xml"},
	}
	for path, page := range pages {
		page.data, err = fs.ReadFile(assets, page.name)
		if err != nil {
			return fmt.Errorf("load dashboard asset %s: %w", page.name, err)
		}
		pages[path] = page
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	host := ln.Addr().String()
	if _, err := fmt.Fprintf(out, "http://%s/\n", host); err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           handlerWithOptions(run, host, pages, opts),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			_ = srv.Close()
		}
		err := <-done
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func handler(run runFiles, host string, assets map[string]asset) http.Handler {
	return handlerWithOptions(run, host, assets, Options{})
}

func handlerWithOptions(run runFiles, host string, assets map[string]asset, opts Options) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "no-referrer")
		// Use the exact numeric authority printed for this listener. Binding
		// to loopback is not sufficient when DNS points another origin here.
		if r.Host != host {
			http.Error(w, "Unexpected Host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			h.Set("Allow", http.MethodGet)
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		path := r.URL.EscapedPath()
		if path == "/api/run" {
			h.Set("Content-Type", "application/json; charset=utf-8")
			snapshot, err := run.snapshotWithOptions(snapshotOptions{ShowCode: opts.ShowCode})
			if err != nil {
				writeSnapshotError(w)
				return
			}
			_ = json.NewEncoder(w).Encode(snapshot)
			return
		}
		if path == "/api/events" {
			first, err := run.snapshotWithOptions(snapshotOptions{ShowCode: opts.ShowCode})
			if err != nil {
				writeSnapshotError(w)
				return
			}
			serveEventStream(w, r, run, opts, first, eventStreamInterval)
			return
		}
		if page, ok := assets[path]; ok {
			h.Set("Content-Type", page.contentType)
			_, _ = w.Write(page.data)
			return
		}
		http.NotFound(w, r)
	})
}

const eventStreamHeartbeat = 10 * time.Second

var eventStreamInterval = 750 * time.Millisecond

func writeSnapshotError(w http.ResponseWriter) {
	// Filesystem and decode errors can contain private paths or snippets.
	// Do not return them to the browser.
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = io.WriteString(w, `{"error":"Could not read the published run data."}`+"\n")
}

func snapshotStreamKey(s snapshot) []byte {
	// ObservedAt changes on every tick even when no recorded content changed.
	s.ObservedAt = time.Time{}
	key, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	return key
}

func writeSSEEvent(w io.Writer, rc *http.ResponseController, event, data string) error {
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	return rc.Flush()
}

func writeSSEComment(w io.Writer, rc *http.ResponseController, text string) error {
	if _, err := fmt.Fprintf(w, ": %s\n\n", text); err != nil {
		return err
	}
	return rc.Flush()
}

// serveEventStream pushes snapshots over same-origin Server-Sent Events. Each
// poll of the local run files still happens server-side; only changed content
// is sent as a full snapshot, while active runs also receive lightweight
// observed-time updates and idle streams receive keepalive comments.
func serveEventStream(w http.ResponseWriter, r *http.Request, run runFiles, opts Options, first snapshot, interval time.Duration) {
	if interval <= 0 {
		interval = eventStreamInterval
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")

	rc := http.NewResponseController(w)
	// The server has finite read/write/idle deadlines for ordinary requests;
	// this response is a long-lived stream and manages its own lifecycle.
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	payload, err := json.Marshal(first)
	if err != nil {
		return
	}
	if err := writeSSEEvent(w, rc, "snapshot", string(payload)); err != nil {
		return
	}
	lastKey := snapshotStreamKey(first)
	lastObserved := first.ObservedAt
	lastWrite := time.Now()
	hadFailure := false

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
		next, err := run.snapshotWithOptions(snapshotOptions{ShowCode: opts.ShowCode})
		if err != nil {
			if !hadFailure {
				hadFailure = true
				if err := writeSSEEvent(w, rc, "failed", `{"message":"Could not read the published run data."}`); err != nil {
					return
				}
				lastWrite = time.Now()
			}
			continue
		}
		recovered := hadFailure
		hadFailure = false
		key := snapshotStreamKey(next)
		if !recovered && bytes.Equal(key, lastKey) {
			if next.ObservedAt.After(lastObserved) {
				lastObserved = next.ObservedAt
				if next.FinishedAt == nil {
					if err := writeSSEEvent(w, rc, "observed", next.ObservedAt.UTC().Format(time.RFC3339Nano)); err != nil {
						return
					}
					lastWrite = time.Now()
				}
			}
			if time.Since(lastWrite) >= eventStreamHeartbeat {
				if err := writeSSEComment(w, rc, "keepalive"); err != nil {
					return
				}
				lastWrite = time.Now()
			}
			continue
		}
		payload, err := json.Marshal(next)
		if err != nil {
			continue
		}
		if err := writeSSEEvent(w, rc, "snapshot", string(payload)); err != nil {
			return
		}
		lastKey = key
		lastObserved = next.ObservedAt
		lastWrite = time.Now()
	}
}
