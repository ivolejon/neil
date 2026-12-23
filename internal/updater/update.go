// Package updater implements `neil update` from published GitHub releases.
package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	defaultAPIBase = "https://api.github.com/repos/ivolejon/neil"
	maxDownload    = 128 << 20
)

type Options struct {
	CurrentVersion string
	TargetPath     string
	APIBase        string
	Client         *http.Client
	Out            io.Writer
	GOOS, GOARCH   string
	CheckOnly      bool
}

type releaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type release struct {
	TagName string         `json:"tag_name"`
	Assets  []releaseAsset `json:"assets"`
}

func sameVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

func fetchBytes(ctx context.Context, client *http.Client, url, version string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "neil/"+version)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDownload {
		return nil, errors.New("download is larger than 128 MiB")
	}
	return data, nil
}

func checksumFor(sums []byte, name string) (string, error) {
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			if len(fields[0]) == 64 {
				if _, err := hex.DecodeString(fields[0]); err == nil {
					return strings.ToLower(fields[0]), nil
				}
			}
			return "", fmt.Errorf("invalid checksum for %s", name)
		}
	}
	return "", fmt.Errorf("checksum for %s is missing", name)
}

func extractBinary(archive []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("open gzip archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read archive: %w", err)
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if hdr.Typeflag != tar.TypeReg || name != "neil" {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxDownload+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxDownload {
			return nil, errors.New("binary is larger than 128 MiB")
		}
		return data, nil
	}
	return nil, errors.New("release archive does not contain neil")
}

func installBinary(target string, data []byte) error {
	mode := os.FileMode(0755)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm() | 0700
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".neil-update-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, target)
}

// Update checks the latest GitHub release and replaces TargetPath when needed.
func Update(ctx context.Context, opts Options) error {
	if opts.Out == nil {
		opts.Out = os.Stdout
	}
	if opts.Client == nil {
		opts.Client = &http.Client{Timeout: 2 * time.Minute}
	}
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.GOARCH == "" {
		opts.GOARCH = runtime.GOARCH
	}
	if opts.APIBase == "" {
		opts.APIBase = defaultAPIBase
	}
	if opts.GOOS != "darwin" && opts.GOOS != "linux" {
		return fmt.Errorf("unsupported operating system %q", opts.GOOS)
	}
	if opts.GOARCH != "amd64" && opts.GOARCH != "arm64" {
		return fmt.Errorf("unsupported architecture %q", opts.GOARCH)
	}
	data, err := fetchBytes(ctx, opts.Client, strings.TrimRight(opts.APIBase, "/")+"/releases/latest", opts.CurrentVersion)
	if err != nil {
		return fmt.Errorf("fetch latest release: %w", err)
	}
	var rel release
	if err := json.Unmarshal(data, &rel); err != nil {
		return fmt.Errorf("parse latest release: %w", err)
	}
	if rel.TagName == "" {
		return errors.New("latest release has no tag")
	}
	fmt.Fprintf(opts.Out, "Current: %s\nLatest:  %s\n", opts.CurrentVersion, rel.TagName)
	upToDate := opts.CurrentVersion != "" && opts.CurrentVersion != "dev" && sameVersion(opts.CurrentVersion, rel.TagName)
	if opts.CheckOnly {
		if upToDate {
			fmt.Fprintln(opts.Out, "neil is up to date.")
		} else {
			fmt.Fprintln(opts.Out, "Update available.")
		}
		return nil
	}
	if upToDate {
		fmt.Fprintln(opts.Out, "neil is already up to date.")
		return nil
	}
	assetName := fmt.Sprintf("neil-%s-%s.tar.gz", opts.GOOS, opts.GOARCH)
	var assetURL, sumsURL string
	for _, asset := range rel.Assets {
		switch asset.Name {
		case assetName:
			assetURL = asset.BrowserDownloadURL
		case "SHA256SUMS":
			sumsURL = asset.BrowserDownloadURL
		}
	}
	if assetURL == "" {
		return fmt.Errorf("release %s has no asset %s", rel.TagName, assetName)
	}
	if sumsURL == "" {
		return fmt.Errorf("release %s has no SHA256SUMS", rel.TagName)
	}
	fmt.Fprintf(opts.Out, "Downloading %s...\n", assetName)
	archive, err := fetchBytes(ctx, opts.Client, assetURL, opts.CurrentVersion)
	if err != nil {
		return fmt.Errorf("download %s: %w", assetName, err)
	}
	sums, err := fetchBytes(ctx, opts.Client, sumsURL, opts.CurrentVersion)
	if err != nil {
		return fmt.Errorf("download SHA256SUMS: %w", err)
	}
	expected, err := checksumFor(sums, assetName)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(archive)
	if actual := hex.EncodeToString(sum[:]); actual != expected {
		return fmt.Errorf("checksum mismatch for %s", assetName)
	}
	binary, err := extractBinary(archive)
	if err != nil {
		return err
	}
	target, err := os.Executable()
	if opts.TargetPath != "" {
		target = opts.TargetPath
	}
	if err != nil && opts.TargetPath == "" {
		return fmt.Errorf("locate current executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	if err := installBinary(target, binary); err != nil {
		return fmt.Errorf("install %s: %w", target, err)
	}
	fmt.Fprintf(opts.Out, "Updated %s to %s.\n", target, rel.TagName)
	fmt.Fprintln(opts.Out, "Run 'neil install' to refresh installed harness integrations.")
	return nil
}

// Run parses the `neil update` command.
func Run(ctx context.Context, args []string, currentVersion string, out io.Writer) error {
	check := false
	for _, arg := range args {
		switch arg {
		case "--help", "-h":
			fmt.Fprintln(out, "Usage: neil update [--check]")
			return nil
		case "--check":
			check = true
		default:
			return fmt.Errorf("unknown option: %s", arg)
		}
	}
	return Update(ctx, Options{CurrentVersion: currentVersion, Out: out, CheckOnly: check})
}
