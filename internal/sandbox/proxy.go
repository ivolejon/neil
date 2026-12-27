package sandbox

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// ProxyConfig configures the per-run egress allowlist proxy. It is written to
// the run directory and mounted into the trusted proxy container only.
type ProxyConfig struct {
	Listen     string   `json:"listen"`
	LogPath    string   `json:"logPath"`
	Token      string   `json:"token"`
	AllowHosts []string `json:"allowHosts"`
}

// ReadProxyConfig loads a proxy config file.
func ReadProxyConfig(path string) (ProxyConfig, error) {
	var c ProxyConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("parse %s: %w", path, err)
	}
	return c, nil
}

// WriteProxyConfig writes a private proxy config file.
func WriteProxyConfig(path string, c ProxyConfig) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

// HostAllowed reports whether host matches an allowlist entry exactly or as a
// subdomain of it. Entries are plain DNS names validated at config parse.
func HostAllowed(host string, allow []string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return false
	}
	for _, entry := range allow {
		entry = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(entry), "."))
		if entry == "" {
			continue
		}
		if host == entry || strings.HasSuffix(host, "."+entry) {
			return true
		}
	}
	return false
}

type blockedAttempt struct {
	At     string `json:"at"`
	Agent  string `json:"agent"`
	Host   string `json:"host"`
	Port   string `json:"port,omitempty"`
	Reason string `json:"reason"`
}

type blockedLogger struct {
	mu   sync.Mutex
	path string
}

const blockedLogLimit = 1 << 20

func (l *blockedLogger) Log(agent, host, port, reason string) {
	entry := blockedAttempt{At: time.Now().UTC().Format(time.RFC3339), Agent: agent, Host: host, Port: port, Reason: reason}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	fmt.Fprintf(os.Stderr, "sandbox-proxy blocked %s %s:%s (%s)\n", agent, host, port, reason)
	if l == nil || l.path == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if info, err := os.Stat(l.path); err == nil && info.Size() >= blockedLogLimit {
		return
	} else if err != nil && !os.IsNotExist(err) {
		return
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

type sandboxProxy struct {
	allow  []string
	token  string
	logger *blockedLogger
	client *http.Client
}

func newSandboxProxy(c ProxyConfig) *sandboxProxy {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &sandboxProxy{
		allow: c.AllowHosts, token: c.Token, logger: &blockedLogger{path: c.LogPath},
		client: &http.Client{
			Transport: transport,
			// Return redirects to the caller so the next request must pass
			// the allowlist independently, rather than following it here.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// authenticate extracts the agent name and verifies the shared run token.
func (p *sandboxProxy) authenticate(r *http.Request) (string, bool) {
	header := r.Header.Get("Proxy-Authorization")
	if header == "" {
		return "unknown", false
	}
	if !strings.HasPrefix(strings.ToLower(header), "basic ") {
		return "unknown", false
	}
	payload, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len("basic "):]))
	if err != nil {
		return "unknown", false
	}
	agent, password, ok := strings.Cut(string(payload), ":")
	if !ok || password != p.token || p.token == "" {
		return sanitizeName(agent), false
	}
	return sanitizeName(agent), true
}

func (p *sandboxProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	agent, ok := p.authenticate(r)
	if !ok {
		host, port := splitHostPort(r.Host, "")
		p.logger.Log(agent, host, port, "unauthorized")
		w.Header().Set("Proxy-Authenticate", `Basic realm="neil"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r, agent)
		return
	}
	p.handleHTTP(w, r, agent)
}

func splitHostPort(hostport, defaultPort string) (string, string) {
	hostport = strings.TrimSpace(hostport)
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.Trim(hostport, "[]")
		port = defaultPort
	}
	return strings.ToLower(strings.TrimSuffix(host, ".")), port
}

func (p *sandboxProxy) handleHTTP(w http.ResponseWriter, r *http.Request, agent string) {
	if !r.URL.IsAbs() || r.URL.Host == "" {
		http.Error(w, "absolute URL required", http.StatusBadRequest)
		return
	}
	host, port := splitHostPort(r.URL.Host, "80")
	if !HostAllowed(host, p.allow) {
		p.logger.Log(agent, host, port, "host not allowlisted")
		http.Error(w, "host not allowlisted", http.StatusForbidden)
		return
	}
	outbound := r.Clone(r.Context())
	outbound.RequestURI = ""
	outbound.Header.Del("Proxy-Authorization")
	outbound.Header.Del("Proxy-Connection")
	resp, err := p.client.Do(outbound)
	if err != nil {
		http.Error(w, "upstream request failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for key, values := range resp.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (p *sandboxProxy) handleConnect(w http.ResponseWriter, r *http.Request, agent string) {
	host, port := splitHostPort(r.Host, "443")
	if !HostAllowed(host, p.allow) {
		p.logger.Log(agent, host, port, "host not allowlisted")
		http.Error(w, "host not allowlisted", http.StatusForbidden)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	clientConn, clientBuf, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()
	if _, err := io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	br := bufio.NewReader(clientBuf)
	var prefix []byte
	if port == "443" {
		_ = clientConn.SetReadDeadline(time.Now().Add(10 * time.Second))
		record, sni, peekErr := peekClientHello(br)
		if peekErr != nil {
			p.logger.Log(agent, host, port, "tls handshake unreadable")
			return
		}
		prefix = record
		if sni != "" {
			sni = strings.ToLower(strings.TrimSuffix(sni, "."))
			if sni != host {
				p.logger.Log(agent, sni, port, "sni mismatch")
				return
			}
			if !HostAllowed(sni, p.allow) {
				p.logger.Log(agent, sni, port, "sni not allowlisted")
				return
			}
		}
		_ = clientConn.SetReadDeadline(time.Time{})
	}
	targetConn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 10*time.Second)
	if err != nil {
		p.logger.Log(agent, host, port, "dial failed")
		return
	}
	defer targetConn.Close()
	if len(prefix) > 0 {
		if _, err := targetConn.Write(prefix); err != nil {
			return
		}
	}
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(targetConn, br)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, targetConn)
		done <- struct{}{}
	}()
	<-done
}

// peekClientHello reads the first TLS record from br and returns the bytes to
// forward plus the SNI host name when the record is a TLS ClientHello. When
// the stream is not TLS it returns the bytes read so they can be relayed as-is.
func peekClientHello(br *bufio.Reader) (prefix []byte, sni string, err error) {
	header := make([]byte, 5)
	if _, err := io.ReadFull(br, header); err != nil {
		return nil, "", err
	}
	recordLen := int(binary.BigEndian.Uint16(header[3:5]))
	if header[0] != 0x16 || header[1] != 0x03 || recordLen <= 0 || recordLen > 16384 {
		return header, "", nil
	}
	// A ClientHello can span multiple TLS records in theory, but every
	// practical client sends it in one record; read the announced length.
	payload := make([]byte, recordLen)
	if _, err := io.ReadFull(br, payload); err != nil {
		return nil, "", err
	}
	prefix = append(append([]byte(nil), header...), payload...)
	if name, ok := parseSNI(payload); ok {
		return prefix, name, nil
	}
	return prefix, "", nil
}

func parseSNI(payload []byte) (string, bool) {
	// Handshake header: type(1) length(3).
	if len(payload) < 4 || payload[0] != 0x01 {
		return "", false
	}
	body := payload[4:]
	// legacy_version(2) + random(32)
	if len(body) < 34 {
		return "", false
	}
	pos := 34
	if pos >= len(body) {
		return "", false
	}
	sidLen := int(body[pos])
	pos += 1 + sidLen
	if pos+2 > len(body) {
		return "", false
	}
	cipherLen := int(binary.BigEndian.Uint16(body[pos : pos+2]))
	pos += 2 + cipherLen
	if pos >= len(body) {
		return "", false
	}
	compLen := int(body[pos])
	pos += 1 + compLen
	if pos+2 > len(body) {
		return "", false
	}
	extTotal := int(binary.BigEndian.Uint16(body[pos : pos+2]))
	pos += 2
	end := pos + extTotal
	if end > len(body) {
		end = len(body)
	}
	for pos+4 <= end {
		extType := binary.BigEndian.Uint16(body[pos : pos+2])
		extLen := int(binary.BigEndian.Uint16(body[pos+2 : pos+4]))
		pos += 4
		if pos+extLen > end {
			return "", false
		}
		if extType == 0x0000 {
			data := body[pos : pos+extLen]
			if len(data) < 2 {
				return "", false
			}
			listLen := int(binary.BigEndian.Uint16(data[0:2]))
			entry := data[2:]
			if listLen > len(entry) {
				listLen = len(entry)
			}
			entry = entry[:listLen]
			for len(entry) >= 3 {
				nameType := entry[0]
				nameLen := int(binary.BigEndian.Uint16(entry[1:3]))
				entry = entry[3:]
				if nameLen > len(entry) {
					return "", false
				}
				if nameType == 0 {
					return string(entry[:nameLen]), true
				}
				entry = entry[nameLen:]
			}
			return "", false
		}
		pos += extLen
	}
	return "", false
}

// RunProxy serves the sandbox egress proxy. It is invoked inside the trusted
// sidecar container as "neil sandbox-proxy --config <path>".
func RunProxy(ctx context.Context, args []string, out io.Writer) error {
	configPath := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--config":
			if i+1 >= len(args) {
				return errors.New("sandbox-proxy requires --config <path>")
			}
			i++
			configPath = args[i]
		default:
			return fmt.Errorf("unknown sandbox-proxy argument %q", args[i])
		}
	}
	if configPath == "" {
		return errors.New("sandbox-proxy requires --config <path>")
	}
	cfg, err := ReadProxyConfig(configPath)
	if err != nil {
		return err
	}
	if cfg.Listen == "" || cfg.Token == "" {
		return errors.New("sandbox-proxy config requires listen and token")
	}
	for _, host := range cfg.AllowHosts {
		if !ValidAllowedHost(host) {
			return fmt.Errorf("sandbox-proxy allowlist contains invalid host %q", host)
		}
	}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: newSandboxProxy(cfg)}
	fmt.Fprintf(out, "sandbox-proxy listening on %s\n", listener.Addr().String())
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
		return nil
	}
}
