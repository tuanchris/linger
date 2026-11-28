package custommcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	protocolVersion  = "2025-06-18"
	discoverTimeout  = 15 * time.Second
	maxResponseBytes = 4 << 20
	maxTools         = 200
	maxToolPages     = 20
	maxURLLength     = 2048
	maxNameLength    = 128
	maxDescription   = 1024
)

// Tool is one tool a server lists; Agents may call only listed tools.
type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ErrUnreachable reports a server that did not answer initialize and
// tools/list as a Streamable HTTP MCP server.
var ErrUnreachable = errors.New("custom MCP server is unreachable")

// ValidateURL accepts an absolute http or https URL without credentials or a
// fragment. Loopback and private addresses are allowed on purpose: a person
// running Linger on their own network adds local servers. Link-local and
// unspecified literal addresses are refused, which covers cloud metadata
// endpoints such as 169.254.169.254.
// ponytail: literal-address check only; a hostname resolving to link-local
// still passes. Pin the dialer if Linger is hosted for untrusted users.
func ValidateURL(raw string) (string, error) {
	if raw == "" || len(raw) > maxURLLength || strings.TrimSpace(raw) != raw {
		return "", ErrInvalid
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" {
		return "", ErrInvalid
	}
	// A zone (fe80::1%eth0) or a trailing dot (169.254.169.254.) would hide
	// a literal address from ParseIP.
	host := strings.TrimSuffix(parsed.Hostname(), ".")
	if strings.Contains(host, "%") {
		return "", ErrInvalid
	}
	if ip := net.ParseIP(host); ip != nil &&
		(ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()) {
		return "", ErrInvalid
	}
	return parsed.String(), nil
}

// Discover initializes a session and lists the server's tools.
func Discover(ctx context.Context, client *http.Client, endpoint string, headers map[string]string) ([]Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, discoverTimeout)
	defer cancel()
	// A redirect would reach a URL ValidateURL never saw and carry the token
	// there; it fails like any other non-2xx answer, as it does in the relay.
	noRedirects := *client
	noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	session := &rpcSession{client: &noRedirects, endpoint: endpoint, headers: headers}
	if _, err := session.call(ctx, 1, "initialize", map[string]any{
		"protocolVersion": protocolVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "linger-teamhub", "version": "1"},
	}); err != nil {
		return nil, err
	}
	if err := session.notify(ctx, "notifications/initialized"); err != nil {
		return nil, err
	}
	tools := make([]Tool, 0)
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < maxToolPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		result, err := session.call(ctx, 2+page, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var listed struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if json.Unmarshal(result, &listed) != nil {
			return nil, fmt.Errorf("%w: tools/list result is malformed", ErrUnreachable)
		}
		for _, tool := range listed.Tools {
			// Codex drops a whole server whose catalog holds one tool without
			// an inputSchema object, which would fail the Agent's Run.
			if schema := bytes.TrimSpace(tool.InputSchema); len(schema) == 0 || schema[0] != '{' {
				return nil, fmt.Errorf("%w: tool %q has no inputSchema object", ErrUnreachable, truncate(tool.Name, maxNameLength))
			}
			if tool.Name == "" || len(tool.Name) > maxNameLength || seen[tool.Name] {
				continue
			}
			seen[tool.Name] = true
			tools = append(tools, Tool{Name: tool.Name, Description: truncate(tool.Description, maxDescription)})
			if len(tools) == maxTools {
				return tools, nil
			}
		}
		if listed.NextCursor == "" {
			break
		}
		cursor = listed.NextCursor
	}
	if len(tools) == 0 {
		return nil, fmt.Errorf("%w: the server lists no tools", ErrUnreachable)
	}
	return tools, nil
}

type rpcSession struct {
	client   *http.Client
	endpoint string
	headers  map[string]string
	id       string
}

func (s *rpcSession) notify(ctx context.Context, method string) error {
	_, err := s.post(ctx, map[string]any{"jsonrpc": "2.0", "method": method}, 0)
	return err
}

func (s *rpcSession) call(ctx context.Context, id int, method string, params any) (json.RawMessage, error) {
	return s.post(ctx, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}, id)
}

// post sends one JSON-RPC message and, for a request (id > 0), returns the
// result whose id matches, from a JSON or an event-stream answer.
func (s *rpcSession) post(ctx context.Context, message any, id int) (json.RawMessage, error) {
	encoded, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	for name, value := range s.headers {
		request.Header.Set(name, value)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if s.id != "" {
		request.Header.Set("Mcp-Session-Id", s.id)
		request.Header.Set("MCP-Protocol-Version", protocolVersion)
	}
	response, err := s.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w: request failed", ErrUnreachable)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: HTTP %d", ErrUnreachable, response.StatusCode)
	}
	if s.id == "" {
		s.id = response.Header.Get("Mcp-Session-Id")
	}
	body := io.LimitReader(response.Body, maxResponseBytes)
	if id == 0 {
		_, _ = io.Copy(io.Discard, body)
		return nil, nil
	}
	var messages []json.RawMessage
	if strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		messages = eventStreamData(body)
	} else if read, err := io.ReadAll(body); err == nil {
		messages = []json.RawMessage{read}
	}
	want, _ := json.Marshal(id)
	for _, raw := range messages {
		var reply struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &reply) != nil || !bytes.Equal(bytes.TrimSpace(reply.ID), want) {
			continue
		}
		if len(reply.Error) > 0 || len(reply.Result) == 0 {
			return nil, fmt.Errorf("%w: the server answered with an error", ErrUnreachable)
		}
		return reply.Result, nil
	}
	return nil, fmt.Errorf("%w: no JSON-RPC result", ErrUnreachable)
}

// eventStreamData returns the data of each event; notifications may come
// before the result.
func eventStreamData(body io.Reader) []json.RawMessage {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), maxResponseBytes)
	var events []json.RawMessage
	var data []string
	flush := func() {
		if len(data) > 0 {
			events = append(events, json.RawMessage(strings.Join(data, "\n")))
			data = nil
		}
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			flush()
			continue
		}
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		}
	}
	flush()
	return events
}

// truncate cuts at limit bytes and drops a rune the cut split.
func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return strings.ToValidUTF8(value[:limit], "")
}
