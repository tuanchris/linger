package native

import (
	"encoding/json"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

// maxClaudeUserConfigBytes bounds the read of the user's Claude config, which
// also holds Claude's project history.
const maxClaudeUserConfigBytes = 32 << 20

// ClaudeUserServerURLs returns the sorted URLs of the named http and sse
// servers in the user's Claude config, for allowedMcpServers. A URL holding
// "*" is left out: Claude would read it as a pattern and admit more than the
// one server. An unreadable file yields none, so those servers stay blocked.
func ClaudeUserServerURLs(path string, names []string) []string {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	var config struct {
		MCPServers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	if json.NewDecoder(io.LimitReader(file, maxClaudeUserConfigBytes)).Decode(&config) != nil {
		return nil
	}
	var urls []string
	for _, name := range names {
		server, ok := config.MCPServers[name]
		if !ok || strings.Contains(server.URL, "*") ||
			!(strings.HasPrefix(server.URL, "http://") || strings.HasPrefix(server.URL, "https://")) {
			continue
		}
		urls = append(urls, server.URL)
	}
	slices.Sort(urls)
	return slices.Compact(urls)
}

// MCPPassThrough names the Computer user's own MCP servers that one Agent's
// Claude and Codex Runs may use. The owner sets it at the machine with
// `linger-computer mcp allow`; nothing on the wire can.
type MCPPassThrough struct {
	// Servers are server names: a user-scope server in the user's Claude
	// configuration or a claude.ai connector ("claude.ai Gmail"), or a key of
	// mcp_servers in the user's Codex config.toml. A name is what lets a
	// server's tools run.
	Servers []string `json:"servers,omitempty"`
	// URLs are Claude allowedMcpServers serverUrl patterns. They let claude.ai
	// and remote connectors connect, which they do not by name; their tools
	// still run only when the server's name is in Servers.
	URLs []string `json:"urls,omitempty"`
}

// Empty reports that the Agent uses none of the user's servers.
func (p MCPPassThrough) Empty() bool { return len(p.Servers) == 0 && len(p.URLs) == 0 }

// Sorted returns a copy with both lists sorted and deduplicated, so equal
// allowlists give byte-equal argv and configuration.
func (p MCPPassThrough) Sorted() MCPPassThrough {
	sorted := func(values []string) []string {
		out := slices.Clone(values)
		slices.Sort(out)
		return slices.Compact(out)
	}
	return MCPPassThrough{Servers: sorted(p.Servers), URLs: sorted(p.URLs)}
}

// ReservedMCPServerNames are daemon-owned server names a pass-through
// server may not take; relay names are dynamic, and the daemon's server
// wins a collision with one of those.
var ReservedMCPServerNames = []string{"computer", "browser"}

var (
	claudeMCPNameUnsafe     = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
	claudeServerNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

// ClaudeMCPToolPrefix is the prefix of every tool Claude names for server:
// "claude.ai Gmail" becomes mcp__claude_ai_Gmail__.
func ClaudeMCPToolPrefix(server string) string {
	return "mcp__" + claudeMCPNameUnsafe.ReplaceAllString(server, "_") + "__"
}

// claudePassThroughTool reports whether tool belongs to an allowlisted
// server that is not one of the daemon's.
func claudePassThroughTool(servers, daemonServers []string, tool string) bool {
	for _, server := range servers {
		prefix := ClaudeMCPToolPrefix(server)
		if !strings.HasPrefix(tool, prefix) {
			continue
		}
		if !slices.ContainsFunc(daemonServers, func(daemon string) bool { return ClaudeMCPToolPrefix(daemon) == prefix }) {
			return true
		}
	}
	return false
}
