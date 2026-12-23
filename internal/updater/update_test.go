package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func archiveWithBinary(t *testing.T, content []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "neil", Mode: 0755, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func releaseServer(t *testing.T, archive []byte, sums string) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	handler := http.NewServeMux()
	handler.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(release{TagName: "v0.2.0", Assets: []releaseAsset{
			{Name: "neil-linux-amd64.tar.gz", BrowserDownloadURL: server.URL + "/asset"},
			{Name: "SHA256SUMS", BrowserDownloadURL: server.URL + "/sums"},
		}})
	})
	handler.HandleFunc("/asset", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive) })
	handler.HandleFunc("/sums", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(sums)) })
	server = httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func TestUpdateDownloadsVerifiesAndReplaces(t *testing.T) {
	content := []byte("#!/bin/sh\necho new\n")
	archive := archiveWithBinary(t, content)
	sum := sha256.Sum256(archive)
	sums := hex.EncodeToString(sum[:]) + "  neil-linux-amd64.tar.gz\n"
	server := releaseServer(t, archive, sums)
	target := filepath.Join(t.TempDir(), "neil")
	if err := os.WriteFile(target, []byte("old binary"), 0755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := Update(context.Background(), Options{
		CurrentVersion: "v0.1.0", TargetPath: target, APIBase: server.URL,
		Client: server.Client(), Out: &out, GOOS: "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatalf("Update: %v\n%s", err, out.String())
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("binary not replaced: %q %v", got, err)
	}
	if !strings.Contains(out.String(), "Updated") || !strings.Contains(out.String(), "v0.2.0") {
		t.Fatalf("unexpected output: %s", out.String())
	}
}

func TestUpdateAlreadyUpToDateAndCheck(t *testing.T) {
	server := releaseServer(t, nil, "")
	target := filepath.Join(t.TempDir(), "neil")
	if err := os.WriteFile(target, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := Update(context.Background(), Options{
		CurrentVersion: "v0.2.0", TargetPath: target, APIBase: server.URL,
		Client: server.Client(), Out: &out, GOOS: "linux", GOARCH: "amd64",
	})
	if err != nil || !strings.Contains(out.String(), "already up to date") {
		t.Fatalf("unexpected up-to-date result: %v\n%s", err, out.String())
	}
	if got, _ := os.ReadFile(target); string(got) != "old" {
		t.Fatalf("target changed when up to date: %q", got)
	}
	out.Reset()
	err = Update(context.Background(), Options{
		CurrentVersion: "v0.1.0", APIBase: server.URL, Client: server.Client(),
		Out: &out, GOOS: "linux", GOARCH: "amd64", CheckOnly: true,
	})
	if err != nil || !strings.Contains(out.String(), "Update available") {
		t.Fatalf("unexpected check result: %v\n%s", err, out.String())
	}
}

func TestUpdateRejectsChecksumMismatch(t *testing.T) {
	archive := archiveWithBinary(t, []byte("new"))
	server := releaseServer(t, archive, strings.Repeat("0", 64)+"  neil-linux-amd64.tar.gz\n")
	target := filepath.Join(t.TempDir(), "neil")
	if err := os.WriteFile(target, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
	err := Update(context.Background(), Options{
		CurrentVersion: "v0.1.0", TargetPath: target, APIBase: server.URL,
		Client: server.Client(), Out: &bytes.Buffer{}, GOOS: "linux", GOARCH: "amd64",
	})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum error, got %v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "old" {
		t.Fatalf("target changed after checksum failure: %q", got)
	}
}
