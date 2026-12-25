package mcp_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/mcp"
	"github.com/ivolejon/neil/internal/store"
)

func fixtureRun(t *testing.T) (string, func(string) string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(`{"initialAgents":2,"maxAgents":3,"claimTtlSeconds":60}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"agent-1", "agent-2"} {
		if err := store.OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"NEIL_RUN": dir, "NEIL_AGENT": "agent-1"}
	return dir, func(key string) string { return env[key] }
}

func serve(t *testing.T, dir string, getenv func(string) string, lines []string) []map[string]any {
	t.Helper()
	var output strings.Builder
	input := strings.Join(lines, "\n") + "\n"
	if err := mcp.Serve(context.Background(), strings.NewReader(input), &output, "test-version", getenv, dir); err != nil {
		t.Fatalf("serve: %v", err)
	}
	var responses []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		if line == "" {
			continue
		}
		var response map[string]any
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			t.Fatalf("non-JSON line on stdout: %q: %v", line, err)
		}
		if response["jsonrpc"] != "2.0" {
			t.Fatalf("invalid response envelope: %v", response)
		}
		responses = append(responses, response)
	}
	return responses
}

func responseByID(t *testing.T, responses []map[string]any, id float64) map[string]any {
	t.Helper()
	for _, r := range responses {
		if v, ok := r["id"].(float64); ok && v == id {
			return r
		}
	}
	t.Fatalf("missing response id %v in %v", id, responses)
	return nil
}

func resultText(t *testing.T, response map[string]any) string {
	t.Helper()
	result, ok := response["result"].(map[string]any)
	if !ok {
		t.Fatalf("missing result: %v", response)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("missing content: %v", response)
	}
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	return text
}

func TestMCPInitializeListBoardMessagesAndRecruit(t *testing.T) {
	dir, getenv := fixtureRun(t)
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"board_write","arguments":{"type":"FACT","text":"mcp board fact"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"board_read","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"board_grep","arguments":{"words":"mcp","types":"FACT","limit":5}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"board_unfold","arguments":{"labels":["G3"]}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"msg_send","arguments":{"to":"agent-2","text":"mcp hello"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"claim","arguments":{"text":"mcp work","delegation":"mcp"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"recruit","arguments":{"task":"mcp follow up"}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"recruit_status","arguments":{}}}`,
	}
	responses := serve(t, dir, getenv, lines)
	if len(responses) != 10 {
		t.Fatalf("got %d responses, want 10 (notification must not respond): %v", len(responses), responses)
	}
	init := responseByID(t, responses, 1)["result"].(map[string]any)
	if init["protocolVersion"] != "2025-03-26" {
		t.Fatalf("initialize result: %v", init)
	}
	info := init["serverInfo"].(map[string]any)
	if info["name"] != "neil" || info["version"] != "test-version" {
		t.Fatalf("serverInfo: %v", info)
	}
	tools := responseByID(t, responses, 2)["result"].(map[string]any)["tools"].([]any)
	names := make(map[string]bool)
	for _, raw := range tools {
		tool := raw.(map[string]any)
		names[tool["name"].(string)] = true
		if tool["inputSchema"].(map[string]any)["type"] != "object" {
			t.Errorf("tool schema is not object: %v", tool)
		}
	}
	for _, want := range []string{"board_read", "board_write", "board_grep", "board_unfold", "msg_send", "msg_inbox", "msg_ack", "claim", "recruit", "recruit_status", "retire"} {
		if !names[want] {
			t.Errorf("tools/list missing %s: %v", want, names)
		}
	}
	for _, unwanted := range []string{"read_file", "shell", "exec", "merge"} {
		if names[unwanted] {
			t.Errorf("unexpected privileged tool %s", unwanted)
		}
	}
	if text := resultText(t, responseByID(t, responses, 3)); text != "admitted G3" {
		t.Errorf("board_write text = %q", text)
	}
	if text := resultText(t, responseByID(t, responses, 4)); !strings.Contains(text, "mcp board fact") {
		t.Errorf("board_read missing note: %q", text)
	}
	if text := resultText(t, responseByID(t, responses, 5)); !strings.Contains(text, "mcp board fact") {
		t.Errorf("board_grep missing note: %q", text)
	}
	if text := resultText(t, responseByID(t, responses, 6)); !strings.Contains(text, "mcp board fact") {
		t.Errorf("board_unfold missing note: %q", text)
	}
	if text := resultText(t, responseByID(t, responses, 7)); !strings.Contains(text, "sent M1") {
		t.Errorf("msg_send text = %q", text)
	}
	if text := resultText(t, responseByID(t, responses, 8)); !strings.Contains(text, "claimed G4") {
		t.Errorf("claim text = %q", text)
	}
	if text := resultText(t, responseByID(t, responses, 9)); !strings.Contains(text, "queued recruit request RQ1") {
		t.Errorf("recruit text = %q", text)
	}
	if text := resultText(t, responseByID(t, responses, 10)); !strings.Contains(text, "Active claims: 1") || !strings.Contains(text, "Queued") && !strings.Contains(text, "queued (not accepted)") {
		t.Errorf("recruit_status text = %q", text)
	}
	notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil || len(notes) != 4 || notes[2].Type != "FACT" || notes[2].Text != "mcp board fact" || notes[3].Type != "CLAIM" || notes[3].Text != "mcp work" {
		t.Fatalf("stored board notes: %+v, %v", notes, err)
	}
	messages, err := store.ReadMessages(dir)
	if err != nil || len(messages) != 1 || messages[0].To != "agent-2" || messages[0].Text != "mcp hello" {
		t.Fatalf("stored messages: %+v, %v", messages, err)
	}

	// Read and acknowledge the message as the recipient identity.
	recipientEnv := map[string]string{"NEIL_RUN": dir, "NEIL_AGENT": "agent-2"}
	recipient := func(key string) string { return recipientEnv[key] }
	responses = serve(t, dir, recipient, []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"msg_inbox","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"msg_ack","arguments":{"id":"M1"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"retire","arguments":{"reason":"done"}}}`,
	})
	if text := resultText(t, responses[0]); !strings.Contains(text, "mcp hello") {
		t.Errorf("msg_inbox text = %q", text)
	}
	if text := resultText(t, responses[1]); !strings.Contains(text, "acknowledged M1") {
		t.Errorf("msg_ack text = %q", text)
	}
	if text := resultText(t, responses[2]); !strings.Contains(text, "retired agent-2") {
		t.Errorf("retire text = %q", text)
	}
}

func TestMCPValidationErrorsAndMalformedInput(t *testing.T) {
	dir, getenv := fixtureRun(t)
	responses := serve(t, dir, getenv, []string{
		`not json`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"board_write","arguments":{"type":"FACT"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"board_write","arguments":{"type":"FACT","text":"ok","detail":"/etc/passwd"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"msg_send","arguments":{"to":"agent-9","text":"nope"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"board_write","arguments":{"type":"BOGUS","text":"nope"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"board_grep","arguments":{"limit":1.5}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"not-a-method","params":{}}`,
		`{"jsonrpc":"2.0","id":9,"method":"ping","params":{}}`,
	})
	if len(responses) != 10 {
		t.Fatalf("got %d responses: %v", len(responses), responses)
	}
	if errObj, ok := responses[0]["error"].(map[string]any); !ok || errObj["code"].(float64) != -32700 {
		t.Fatalf("parse error response = %v", responses[0])
	}
	for _, id := range []float64{2, 3, 4, 7} {
		response := responseByID(t, responses, id)
		if errObj, ok := response["error"].(map[string]any); !ok || errObj["code"].(float64) != -32602 {
			t.Errorf("id %v expected -32602, got %v", id, response)
		}
	}
	response := responseByID(t, responses, 5)
	if result := response["result"].(map[string]any); result["isError"] != true || !strings.Contains(resultText(t, response), "unknown agent") {
		t.Errorf("invalid recipient result = %v", response)
	}
	response = responseByID(t, responses, 6)
	if result := response["result"].(map[string]any); result["isError"] != true || !strings.Contains(resultText(t, response), "unknown note type") {
		t.Errorf("invalid board type result = %v", response)
	}
	response = responseByID(t, responses, 8)
	if errObj, ok := response["error"].(map[string]any); !ok || errObj["code"].(float64) != -32601 {
		t.Errorf("unknown method response = %v", response)
	}
	if result, ok := responseByID(t, responses, 9)["result"].(map[string]any); !ok || len(result) != 0 {
		t.Errorf("ping result = %v", responseByID(t, responses, 9))
	}

	// Missing identity is rejected by the CLI layer for every tool call.
	badEnv := func(string) string { return "" }
	responses = serve(t, dir, badEnv, []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"board_read","arguments":{}}}`,
	})
	response = responses[0]
	if result := response["result"].(map[string]any); result["isError"] != true || !strings.Contains(resultText(t, response), "NEIL_RUN and NEIL_AGENT") {
		t.Errorf("missing identity result = %v", response)
	}
}
