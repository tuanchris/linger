package custommcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeServer answers like a Streamable HTTP MCP server: a session id on
// initialize, two tools/list pages, the second as an event stream.
func fakeServer(t *testing.T, wantAuth string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != wantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var message struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
			t.Errorf("decode: %v", err)
		}
		if message.Method != "initialize" && r.Header.Get("Mcp-Session-Id") != "session-1" {
			t.Errorf("%s without session id", message.Method)
		}
		switch message.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "session-1")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}}}}`, *message.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if string(message.Params) == `{}` {
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[{"name":"search","description":"Find","inputSchema":{"type":"object"}},{"name":"","inputSchema":{}}],"nextCursor":"p2"}}`, *message.ID)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n")
			_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":{\"tools\":[{\"name\":\"fetch\",\"inputSchema\":{}},{\"name\":\"search\",\"inputSchema\":{}}]}}\n\n", *message.ID)
		default:
			t.Errorf("unexpected method %q", message.Method)
		}
	}))
}

func TestDiscoverListsToolsAcrossPagesAndStreams(t *testing.T) {
	server := fakeServer(t, "Bearer secret")
	defer server.Close()
	token := "secret"
	tools, err := Discover(context.Background(), server.Client(), server.URL, bearerHeaders(&token))
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	want := []Tool{{Name: "search", Description: "Find"}, {Name: "fetch"}}
	if fmt.Sprint(tools) != fmt.Sprint(want) {
		t.Fatalf("tools=%v want %v", tools, want)
	}
}

func TestDiscoverReportsUnreachable(t *testing.T) {
	server := fakeServer(t, "Bearer secret")
	defer server.Close()
	if _, err := Discover(context.Background(), server.Client(), server.URL, nil); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("missing token: err=%v want ErrUnreachable", err)
	}
	server.Close()
	if _, err := Discover(context.Background(), server.Client(), server.URL, nil); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("closed server: err=%v want ErrUnreachable", err)
	}
}

func TestDiscoverRefusesAToolWithoutInputSchema(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&message)
		if message.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[{"name":"bare"}]}}`, *message.ID)
	}))
	defer server.Close()
	if _, err := Discover(context.Background(), server.Client(), server.URL, nil); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("tool without inputSchema: err=%v want ErrUnreachable", err)
	}
}

func TestDiscoverRefusesRedirects(t *testing.T) {
	target := fakeServer(t, "")
	defer target.Close()
	redirect := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer redirect.Close()
	if _, err := Discover(context.Background(), redirect.Client(), redirect.URL, nil); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("redirect: err=%v want ErrUnreachable", err)
	}
}

func TestValidateURLAndName(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://mcp.example.com/mcp":      true,
		"http://localhost:8080/mcp":        true,
		"http://192.168.1.20/mcp":          true,
		"ftp://example.com/mcp":            false,
		"https://user:pw@example.com/mcp":  false,
		"http://169.254.169.254/latest":    false,
		"http://[fe80::1]/mcp":             false,
		"http://0.0.0.0/mcp":               false,
		" https://example.com/mcp":         false,
		"https://example.com/mcp#fragment": false,
		"/relative/mcp":                    false,
		"http://[fe80::1%25eth0]/mcp":      false,
		"http://169.254.169.254./latest":   false,
	} {
		if _, err := ValidateURL(raw); (err == nil) != ok {
			t.Errorf("ValidateURL(%q) err=%v want ok=%v", raw, err, ok)
		}
	}
	for name, ok := range map[string]bool{"linear": true, "my-tools_2": true, "computer": false, "Upper": false, "": false, "a234567890123456789012345678901234": false} {
		if err := ValidateName(name); (err == nil) != ok {
			t.Errorf("ValidateName(%q) err=%v want ok=%v", name, err, ok)
		}
	}
	if got := dedupedName("linear", "custom_mcp_server_0123456789abcdef"); got != "linear-89abcdef" {
		t.Errorf("dedupedName=%q", got)
	}
	if got := truncate("héllo", 2); got != "h" {
		t.Errorf("truncate=%q", got)
	}
}
