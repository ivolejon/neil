package sandbox

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHostAllowed(t *testing.T) {
	allow := []string{"api.anthropic.com", "example.com"}
	for _, host := range []string{"api.anthropic.com", "API.Anthropic.com.", "example.com", "sub.example.com", "a.b.example.com"} {
		if !HostAllowed(host, allow) {
			t.Errorf("expected %q allowed", host)
		}
	}
	for _, host := range []string{"", "evil.com", "example.com.evil.com", "notexample.com", "anthropic.com"} {
		if HostAllowed(host, allow) {
			t.Errorf("expected %q blocked", host)
		}
	}
}

func buildClientHello(sni string) []byte {
	// Minimal TLS 1.2 ClientHello with one SNI extension.
	name := []byte(sni)
	sniEntry := append([]byte{0x00, byte(len(name) >> 8), byte(len(name))}, name...)
	sniList := append([]byte{byte(len(sniEntry) >> 8), byte(len(sniEntry))}, sniEntry...)
	ext := append([]byte{0x00, 0x00, byte(len(sniList) >> 8), byte(len(sniList))}, sniList...)
	body := []byte{0x03, 0x03}
	body = append(body, make([]byte, 32)...)
	body = append(body, 0x00)                   // session id len
	body = append(body, 0x00, 0x02, 0x13, 0x01) // cipher suites
	body = append(body, 0x01, 0x00)             // compression
	extLen := make([]byte, 2)
	binary.BigEndian.PutUint16(extLen, uint16(len(ext)))
	body = append(body, extLen...)
	body = append(body, ext...)
	handshakeLen := make([]byte, 3)
	l := len(body)
	handshakeLen[0], handshakeLen[1], handshakeLen[2] = byte(l>>16), byte(l>>8), byte(l)
	payload := append([]byte{0x01}, handshakeLen...)
	payload = append(payload, body...)
	record := []byte{0x16, 0x03, 0x03, byte(len(payload) >> 8), byte(len(payload))}
	return append(record, payload...)
}

func TestPeekClientHelloSNI(t *testing.T) {
	hello := buildClientHello("api.anthropic.com")
	br := bufio.NewReader(bytes.NewReader(hello))
	prefix, sni, err := peekClientHello(br)
	if err != nil {
		t.Fatal(err)
	}
	if sni != "api.anthropic.com" || !bytes.Equal(prefix, hello) {
		t.Fatalf("sni=%q prefixMatch=%v", sni, bytes.Equal(prefix, hello))
	}
	// Non-TLS streams keep their bytes for relaying.
	plain := []byte("GET / HTTP/1.1\r\n\r\n")
	br = bufio.NewReader(bytes.NewReader(plain))
	prefix, sni, err = peekClientHello(br)
	if err != nil || sni != "" || !bytes.Equal(prefix, plain[:5]) {
		t.Fatalf("plain prefix=%q sni=%q err=%v", prefix, sni, err)
	}
	rest, _ := io.ReadAll(br)
	if string(rest) != string(plain[5:]) {
		t.Fatalf("remaining bytes = %q", rest)
	}
}

type runningProxy struct {
	addr   string
	config ProxyConfig
	logDir string
	server *http.Server
}

func startProxy(t *testing.T, allow []string) runningProxy {
	t.Helper()
	dir := t.TempDir()
	cfg := ProxyConfig{Listen: "127.0.0.1:0", LogPath: filepath.Join(dir, "blocked.jsonl"), Token: "secret-token", AllowHosts: allow}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: newSandboxProxy(cfg)}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	return runningProxy{addr: ln.Addr().String(), config: cfg, logDir: dir, server: server}
}

func authHeader(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

func TestProxyHTTPAllowlist(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello from target")
	}))
	defer target.Close()
	targetURL := strings.TrimPrefix(target.URL, "http://")
	proxy := startProxy(t, []string{"localhost"})
	conn, err := net.Dial("tcp", proxy.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req := "GET http://localhost:" + targetURL[strings.LastIndex(targetURL, ":")+1:] + "/ HTTP/1.1\r\nHost: localhost\r\nProxy-Authorization: " + authHeader("agent-1", "secret-token") + "\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "hello from target" {
		t.Fatalf("status=%d body=%q", resp.StatusCode, body)
	}
	blocked := readBlocked(t, proxy.config.LogPath)
	if len(blocked) != 0 {
		t.Fatalf("unexpected blocked entries: %+v", blocked)
	}

	conn2, err := net.Dial("tcp", proxy.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn2.Close()
	denied := "GET http://evil.example/ HTTP/1.1\r\nHost: evil.example\r\nProxy-Authorization: " + authHeader("agent-1", "secret-token") + "\r\n\r\n"
	_, _ = io.WriteString(conn2, denied)
	resp2, err := http.ReadResponse(bufio.NewReader(conn2), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("denied status = %d", resp2.StatusCode)
	}
	blocked = readBlocked(t, proxy.config.LogPath)
	if len(blocked) != 1 || blocked[0].Host != "evil.example" || blocked[0].Agent != "agent-1" || blocked[0].Reason != "host not allowlisted" {
		t.Fatalf("blocked entries = %+v", blocked)
	}
}

func TestProxyReturnsUpstreamRedirectToClient(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/next" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Redirect(w, r, "/next", http.StatusFound)
	}))
	defer target.Close()
	url := strings.Replace(target.URL, "127.0.0.1", "localhost", 1)
	req := httptest.NewRequest(http.MethodGet, url+"/", nil)
	req.Header.Set("Proxy-Authorization", authHeader("agent-1", "token"))
	resp := httptest.NewRecorder()
	newSandboxProxy(ProxyConfig{Token: "token", AllowHosts: []string{"localhost"}}).ServeHTTP(resp, req)
	if resp.Code != http.StatusFound || resp.Header().Get("Location") != "/next" {
		t.Fatalf("expected the original redirect, got %d Location=%q", resp.Code, resp.Header().Get("Location"))
	}
}

func TestProxyCONNECTAuthAndTunnel(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			conn, err := target.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 64)
				n, err := c.Read(buf)
				if err == nil {
					_, _ = c.Write(append([]byte("echo:"), buf[:n]...))
				}
			}(conn)
		}
	}()
	proxy := startProxy(t, []string{"localhost"})

	// Missing credentials are rejected with 407 and logged.
	conn, err := net.Dial("tcp", proxy.addr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(conn, "CONNECT localhost:80 HTTP/1.1\r\nHost: localhost:80\r\n\r\n")
	line, err := bufio.NewReader(conn).ReadString('\n')
	conn.Close()
	if err != nil || !strings.Contains(line, "407") {
		t.Fatalf("unauthenticated CONNECT response = %q, %v", line, err)
	}

	// Authorized CONNECT to an allowed host relays bytes.
	conn3, err := net.Dial("tcp", proxy.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn3.Close()
	port := target.Addr().(*net.TCPAddr).Port
	connect := "CONNECT localhost:" + itoa(port) + " HTTP/1.1\r\nHost: localhost:" + itoa(port) + "\r\nProxy-Authorization: " + authHeader("agent-2", "secret-token") + "\r\n\r\n"
	if _, err := io.WriteString(conn3, connect); err != nil {
		t.Fatal(err)
	}
	reader3 := bufio.NewReader(conn3)
	if status, err := reader3.ReadString('\n'); err != nil || !strings.Contains(status, "200") {
		t.Fatalf("CONNECT status = %q, %v", status, err)
	}
	if _, err := reader3.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn3, "ping"); err != nil {
		t.Fatal(err)
	}
	_ = conn3.SetReadDeadline(time.Now().Add(3 * time.Second))
	reply := make([]byte, 9)
	if _, err := io.ReadFull(reader3, reply); err != nil {
		t.Fatal(err)
	}
	if string(reply) != "echo:ping" {
		t.Fatalf("tunnel reply = %q", reply)
	}

	// Denied host is rejected before dialing and logged.
	conn4, err := net.Dial("tcp", proxy.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn4.Close()
	denied := "CONNECT blocked.example:443 HTTP/1.1\r\nHost: blocked.example:443\r\nProxy-Authorization: " + authHeader("agent-3", "secret-token") + "\r\n\r\n"
	_, _ = io.WriteString(conn4, denied)
	statusLine, err := bufio.NewReader(conn4).ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "403") {
		t.Fatalf("denied CONNECT = %q, %v", statusLine, err)
	}
	entries := readBlocked(t, proxy.config.LogPath)
	found := false
	for _, entry := range entries {
		if entry.Host == "blocked.example" && entry.Agent == "agent-3" && entry.Reason == "host not allowlisted" {
			found = true
		}
	}
	if !found {
		t.Fatalf("blocked log missing denied CONNECT: %+v", entries)
	}
}

func readBlocked(t *testing.T, path string) []blockedAttempt {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var entries []blockedAttempt
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var entry blockedAttempt
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("bad blocked log line %q: %v", line, err)
		}
		entries = append(entries, entry)
	}
	return entries
}
