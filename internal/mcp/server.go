// Package mcp implements Neil's opt-in stdio MCP adapter. It is intentionally
// thin: every tool maps to the canonical CLI and therefore reuses the same
// identity, validation, locking and audit behavior.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ivolejon/neil/internal/cli"
)

const defaultProtocolVersion = "2024-11-05"
const maxMessageBytes = 1 << 20

type schemaProperty struct {
	Type        string          `json:"type"`
	Description string          `json:"description,omitempty"`
	Items       *schemaProperty `json:"items,omitempty"`
	Minimum     *int            `json:"minimum,omitempty"`
}

type inputSchema struct {
	Type                 string                    `json:"type"`
	Properties           map[string]schemaProperty `json:"properties,omitempty"`
	Required             []string                  `json:"required,omitempty"`
	AdditionalProperties bool                      `json:"additionalProperties"`
}

type tool struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema inputSchema `json:"inputSchema"`
	run         func(args map[string]any) ([]string, error)
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolCallResult struct {
	Content []contentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type server struct {
	version string
	getenv  func(string) string
	cwd     string
	tools   []*tool
	byName  map[string]*tool
}

// Serve runs an MCP stdio server until EOF or a transport error. Protocol
// messages are newline-delimited JSON-RPC 2.0 objects; diagnostics are never
// written to stdout.
func Serve(ctx context.Context, in io.Reader, out io.Writer, version string, getenv func(string) string, cwd string) error {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	s := newServer(version, getenv, cwd)
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), maxMessageBytes)
	writer := bufio.NewWriter(out)
	defer writer.Flush()

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var request rpcRequest
		if err := json.Unmarshal(line, &request); err != nil {
			if writeErr := writeResponse(writer, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: -32700, Message: "parse error"}}); writeErr != nil {
				return writeErr
			}
			continue
		}
		if request.JSONRPC != "2.0" || request.Method == "" {
			if len(request.ID) == 0 {
				continue
			}
			if err := writeResponse(writer, rpcResponse{JSONRPC: "2.0", ID: normalizeID(request.ID), Error: &rpcError{Code: -32600, Message: "invalid request"}}); err != nil {
				return err
			}
			continue
		}
		if len(request.ID) == 0 {
			// Notifications (including notifications/initialized) have no reply.
			continue
		}
		result, rpcErr := s.handle(ctx, request)
		response := rpcResponse{JSONRPC: "2.0", ID: normalizeID(request.ID)}
		if rpcErr != nil {
			response.Error = rpcErr
		} else {
			encoded, err := json.Marshal(result)
			if err != nil {
				response.Error = &rpcError{Code: -32603, Message: "internal error"}
			} else {
				response.Result = encoded
			}
		}
		if err := writeResponse(writer, response); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read MCP input: %w", err)
	}
	return nil
}

func normalizeID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func writeResponse(w *bufio.Writer, response rpcResponse) error {
	encoded, err := json.Marshal(response)
	if err != nil {
		return err
	}
	if _, err := w.Write(append(encoded, '\n')); err != nil {
		return err
	}
	return w.Flush()
}

func newServer(version string, getenv func(string) string, cwd string) *server {
	if version == "" {
		version = "dev"
	}
	s := &server{version: version, getenv: getenv, cwd: cwd, byName: make(map[string]*tool)}
	s.registerTools()
	return s
}

func noArgs(args map[string]any) error { return nil }

func (s *server) registerTools() {
	none := inputSchema{Type: "object", AdditionalProperties: false}
	s.addTool(&tool{
		Name: "board_read", Description: "Read recent shared board notes, claims, findings and summaries.",
		InputSchema: none,
		run:         func(map[string]any) ([]string, error) { return []string{"board", "read"}, nil },
	})
	s.addTool(&tool{
		Name: "board_write", Description: "Publish one validated shared board note. Does not read client file paths.",
		InputSchema: inputSchema{
			Type: "object", AdditionalProperties: false,
			Properties: map[string]schemaProperty{
				"type":       {Type: "string", Description: "Board note type (for example FACT, OBSERVED, FAIL, CLAIM, INVENTORY, PATCH_SUMMARY, SUGGESTION, TEST_RESULT)."},
				"text":       {Type: "string", Description: "Single-line note text within the board rules for the selected type."},
				"delegation": {Type: "string", Description: "Optional delegation id."},
			},
			Required: []string{"type", "text"},
		},
		run: func(args map[string]any) ([]string, error) {
			argv := []string{"board", "write", args["type"].(string), args["text"].(string)}
			if d, ok := args["delegation"].(string); ok && d != "" {
				argv = append(argv, "--delegation", d)
			}
			return argv, nil
		},
	})
	s.addTool(&tool{
		Name: "board_grep", Description: "Search the full shared board history with CLI boolean word syntax.",
		InputSchema: inputSchema{
			Type: "object", AdditionalProperties: false,
			Properties: map[string]schemaProperty{
				"words": {Type: "string", Description: "Optional search words; use | for OR and & for AND."},
				"types": {Type: "string", Description: "Optional note type filter, for example FACT|FAIL."},
				"limit": {Type: "integer", Description: "Optional positive result limit.", Minimum: intPtr(1)},
			},
		},
		run: func(args map[string]any) ([]string, error) {
			argv := []string{"board", "grep"}
			if words, ok := args["words"].(string); ok && words != "" {
				argv = append(argv, words)
			}
			if types, ok := args["types"].(string); ok && types != "" {
				argv = append(argv, "--types", types)
			}
			if limit, ok := args["limit"].(json.Number); ok {
				argv = append(argv, "--limit", limit.String())
			}
			return argv, nil
		},
	})
	s.addTool(&tool{
		Name: "board_unfold", Description: "Read bounded stored details for one or more board note labels.",
		InputSchema: inputSchema{
			Type: "object", AdditionalProperties: false,
			Properties: map[string]schemaProperty{
				"labels": {Type: "array", Description: "Board labels such as G1, G2.", Items: &schemaProperty{Type: "string"}},
			},
			Required: []string{"labels"},
		},
		run: func(args map[string]any) ([]string, error) {
			raw, _ := args["labels"].([]any)
			labels := make([]string, 0, len(raw))
			for _, value := range raw {
				labels = append(labels, value.(string))
			}
			return []string{"board", "unfold", strings.Join(labels, ",")}, nil
		},
	})
	s.addTool(&tool{
		Name: "msg_send", Description: "Send a message to team or one active agent using the CLI's recipient validation.",
		InputSchema: inputSchema{
			Type: "object", AdditionalProperties: false,
			Properties: map[string]schemaProperty{
				"to":   {Type: "string", Description: "Recipient: team or agent-N."},
				"text": {Type: "string", Description: "Message text."},
			},
			Required: []string{"to", "text"},
		},
		run: func(args map[string]any) ([]string, error) {
			return []string{"msg", "send", args["to"].(string), args["text"].(string)}, nil
		},
	})
	s.addTool(&tool{
		Name: "msg_inbox", Description: "Read unread messages for the current agent.",
		InputSchema: none,
		run:         func(map[string]any) ([]string, error) { return []string{"msg", "inbox"}, nil },
	})
	s.addTool(&tool{
		Name: "msg_ack", Description: "Acknowledge one unread message delivered to the current agent.",
		InputSchema: inputSchema{
			Type: "object", AdditionalProperties: false,
			Properties: map[string]schemaProperty{
				"id": {Type: "string", Description: "Message id such as M1."},
			},
			Required: []string{"id"},
		},
		run: func(args map[string]any) ([]string, error) {
			return []string{"msg", "ack", args["id"].(string)}, nil
		},
	})
	s.addTool(&tool{
		Name: "claim", Description: "Publish a validated CLAIM note for the current agent.",
		InputSchema: inputSchema{
			Type: "object", AdditionalProperties: false,
			Properties: map[string]schemaProperty{
				"text":       {Type: "string", Description: "Concrete claimed area or task."},
				"delegation": {Type: "string", Description: "Optional delegation id."},
			},
			Required: []string{"text"},
		},
		run: func(args map[string]any) ([]string, error) {
			argv := []string{"claim", args["text"].(string)}
			if d, ok := args["delegation"].(string); ok && d != "" {
				argv = append(argv, "--delegation", d)
			}
			return argv, nil
		},
	})
	s.addTool(&tool{
		Name: "recruit", Description: "Queue one concrete task for recruitment through the same limits as the CLI.",
		InputSchema: inputSchema{
			Type: "object", AdditionalProperties: false,
			Properties: map[string]schemaProperty{
				"task": {Type: "string", Description: "One concrete, self-contained task."},
			},
			Required: []string{"task"},
		},
		run: func(args map[string]any) ([]string, error) {
			return []string{"recruit", args["task"].(string)}, nil
		},
	})
	s.addTool(&tool{
		Name: "recruit_status", Description: "Read team capacity, work items, claims, inventories, recruit requests, duplicates and recommendations.",
		InputSchema: none,
		run:         func(map[string]any) ([]string, error) { return []string{"recruit", "--status"}, nil },
	})
	s.addTool(&tool{
		Name: "retire", Description: "Retire the current agent identity with an optional reason.",
		InputSchema: inputSchema{
			Type: "object", AdditionalProperties: false,
			Properties: map[string]schemaProperty{
				"reason": {Type: "string", Description: "Optional retirement reason."},
			},
		},
		run: func(args map[string]any) ([]string, error) {
			argv := []string{"retire"}
			if reason, ok := args["reason"].(string); ok && reason != "" {
				argv = append(argv, "--reason", reason)
			}
			return argv, nil
		},
	})
}

func intPtr(value int) *int { return &value }

func (s *server) addTool(t *tool) {
	s.tools = append(s.tools, t)
	s.byName[t.Name] = t
}

type initializeParams struct {
	ProtocolVersion string `json:"protocolVersion"`
}

type callParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (s *server) handle(ctx context.Context, request rpcRequest) (any, *rpcError) {
	switch request.Method {
	case "initialize":
		params := initializeParams{}
		if len(bytes.TrimSpace(request.Params)) > 0 {
			if err := json.Unmarshal(request.Params, &params); err != nil {
				return nil, &rpcError{Code: -32602, Message: "invalid initialize params"}
			}
		}
		protocol := strings.TrimSpace(params.ProtocolVersion)
		if protocol == "" {
			protocol = defaultProtocolVersion
		}
		return map[string]any{
			"protocolVersion": protocol,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "neil", "version": s.version},
			"instructions":    "Thin stdio adapter to the neil agent CLI. Start inside an active Neil agent turn with NEIL_RUN and NEIL_AGENT set; CLI remains canonical.",
		}, nil
	case "notifications/initialized":
		return map[string]any{}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.tools}, nil
	case "tools/call":
		var params callParams
		if err := json.Unmarshal(request.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return nil, &rpcError{Code: -32602, Message: "invalid tools/call params"}
		}
		t := s.byName[params.Name]
		if t == nil {
			return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool %q", params.Name)}
		}
		args, err := decodeArguments(params.Arguments)
		if err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid tool arguments: " + err.Error()}
		}
		if err := validateArguments(t.InputSchema, args); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid tool arguments: " + err.Error()}
		}
		argv, err := t.run(args)
		if err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid tool arguments: " + err.Error()}
		}
		if err := ctx.Err(); err != nil {
			return nil, &rpcError{Code: -32603, Message: "server cancelled"}
		}
		out, err := cli.Main(argv, s.getenv, s.cwd)
		if err != nil {
			return toolCallResult{Content: []contentBlock{{Type: "text", Text: err.Error()}}, IsError: true}, nil
		}
		return toolCallResult{Content: []contentBlock{{Type: "text", Text: out}}}, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found"}
	}
}

func decodeArguments(raw json.RawMessage) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	if dec.More() {
		return nil, errors.New("arguments must be a single JSON object")
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("arguments must be a JSON object")
	}
	return obj, nil
}

func validateArguments(schema inputSchema, args map[string]any) error {
	for key := range args {
		if _, ok := schema.Properties[key]; !ok {
			return fmt.Errorf("unknown argument %q", key)
		}
	}
	for _, required := range schema.Required {
		if _, ok := args[required]; !ok {
			return fmt.Errorf("missing required argument %q", required)
		}
	}
	for key, value := range args {
		prop := schema.Properties[key]
		if err := validateValue(key, prop, value); err != nil {
			return err
		}
	}
	return nil
}

func validateValue(name string, prop schemaProperty, value any) error {
	switch prop.Type {
	case "string":
		if _, ok := value.(string); !ok {
			return fmt.Errorf("argument %q must be a string", name)
		}
	case "integer":
		number, ok := value.(json.Number)
		if !ok {
			return fmt.Errorf("argument %q must be an integer", name)
		}
		n, err := strconv.ParseInt(number.String(), 10, 64)
		if err != nil || strconv.FormatInt(n, 10) != number.String() {
			return fmt.Errorf("argument %q must be an integer", name)
		}
		if prop.Minimum != nil && int(n) < *prop.Minimum {
			return fmt.Errorf("argument %q must be at least %d", name, *prop.Minimum)
		}
	case "array":
		list, ok := value.([]any)
		if !ok {
			return fmt.Errorf("argument %q must be an array", name)
		}
		if prop.Items != nil {
			for _, item := range list {
				if err := validateValue(name, *prop.Items, item); err != nil {
					return err
				}
			}
		}
	default:
		return fmt.Errorf("unsupported schema type %q for %q", prop.Type, name)
	}
	return nil
}
