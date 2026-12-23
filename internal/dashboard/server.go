package dashboard

import (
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

// Serve prints its loopback URL and serves until ctx is canceled. It reads no
// repository contents and exposes only the dashboard projection and assets.
func Serve(ctx context.Context, dir string, out io.Writer, assets fs.FS) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	run := runFiles(abs)
	if _, err := run.run(); err != nil {
		return err
	}
	pages := map[string]asset{
		"/":          {name: "index.html", contentType: "text/html; charset=utf-8"},
		"/app.js":    {name: "app.js", contentType: "text/javascript; charset=utf-8"},
		"/style.css": {name: "style.css", contentType: "text/css; charset=utf-8"},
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
		Handler:           handler(run, host, pages),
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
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
			snapshot, err := run.snapshot()
			if err != nil {
				// Filesystem and decode errors can contain private paths or
				// snippets. Do not return them to the browser.
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"error":"Could not read the published run data."}`+"\n")
				return
			}
			_ = json.NewEncoder(w).Encode(snapshot)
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
