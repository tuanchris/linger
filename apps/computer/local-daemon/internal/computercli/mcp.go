package computercli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/simplexai-labs/linger/apps/computer/local-daemon/internal/computerconfig"
	"github.com/simplexai-labs/linger/apps/computer/local-daemon/internal/provider/native"
	localworkspace "github.com/simplexai-labs/linger/apps/computer/local-daemon/internal/workspace"
)

const maxUserMCPConfigBytes = 32 << 20

// userMCPServer is one of the user's own servers as mcp list shows it: never
// its command, arguments, environment, headers or a URL's path and query,
// which can hold credentials.
type userMCPServer struct {
	Runtime   string `json:"runtime"`
	Name      string `json:"name"`
	Transport string `json:"transport"`
	Host      string `json:"host,omitempty"`
}

func (c *cli) executeMCP(parsed command) (int, error) {
	if parsed.name == "mcp-list" {
		servers, err := c.userMCPServers()
		if err != nil {
			return 0, err
		}
		if parsed.json {
			c.out(marshalReport(map[string]any{"servers": servers}))
		} else {
			c.out(formatUserMCPServers(servers))
		}
		return 0, nil
	}
	stateDirectory, err := loadStateDirectory(parsed.configPath)
	if err != nil {
		return 0, err
	}
	file, err := computerconfig.LoadMCPPassThrough(stateDirectory)
	if err != nil {
		return 0, wrapError(categoryConfiguration, err.Error(), err)
	}
	switch parsed.name {
	case "mcp-allow":
		current := file.Agents[parsed.agentID]
		next := native.MCPPassThrough{Servers: append(current.Servers, parsed.mcpServers...), URLs: append(current.URLs, parsed.mcpURLs...)}
		if err := computerconfig.ValidateMCPPassThrough(parsed.agentID, next); err != nil {
			return 0, newError(categoryUsage, err.Error())
		}
		file.Agents[parsed.agentID] = next.Sorted()
	case "mcp-revoke":
		current := file.Agents[parsed.agentID]
		if len(parsed.mcpServers) == 0 && len(parsed.mcpURLs) == 0 {
			current = native.MCPPassThrough{}
		}
		current.Servers = slices.DeleteFunc(current.Servers, func(name string) bool { return slices.Contains(parsed.mcpServers, name) })
		current.URLs = slices.DeleteFunc(current.URLs, func(pattern string) bool { return slices.Contains(parsed.mcpURLs, pattern) })
		file.Agents[parsed.agentID] = current
	case "mcp-show":
		if parsed.agentID != "" {
			file.Agents = map[string]native.MCPPassThrough{parsed.agentID: file.Agents[parsed.agentID]}
		}
		c.showMCPPassThrough(file, parsed.json)
		return 0, nil
	}
	if err := computerconfig.SaveMCPPassThrough(stateDirectory, file); err != nil {
		return 0, err
	}
	c.showMCPPassThrough(computerconfig.MCPPassThroughFile{Agents: map[string]native.MCPPassThrough{parsed.agentID: file.Agents[parsed.agentID]}}, parsed.json)
	if allowed := file.Agents[parsed.agentID]; len(allowed.URLs) > 0 && len(allowed.Servers) == 0 && !parsed.json {
		c.out("A URL pattern only lets a connector connect. Also allow each connector by name, for example \"claude.ai Gmail\", so its tools can run.\n")
	}
	if !parsed.json {
		c.out("Takes effect from the Agent's next Run.\n")
	}
	return 0, nil
}

func (c *cli) showMCPPassThrough(file computerconfig.MCPPassThroughFile, asJSON bool) {
	agents := map[string]native.MCPPassThrough{}
	for agentID, allowed := range file.Agents {
		if !allowed.Empty() {
			agents[agentID] = allowed
		}
	}
	if asJSON {
		c.out(marshalReport(map[string]any{"agents": agents}))
		return
	}
	if len(agents) == 0 {
		c.out("No Agent uses your own MCP servers.\n")
		return
	}
	ids := make([]string, 0, len(agents))
	for agentID := range agents {
		ids = append(ids, agentID)
	}
	sort.Strings(ids)
	var text strings.Builder
	for _, agentID := range ids {
		allowed := agents[agentID]
		text.WriteString(agentID + "\n")
		if len(allowed.Servers) > 0 {
			text.WriteString("  servers: " + strings.Join(allowed.Servers, ", ") + "\n")
		}
		if len(allowed.URLs) > 0 {
			text.WriteString("  urls:    " + strings.Join(allowed.URLs, ", ") + "\n")
		}
	}
	c.out(text.String())
}

// userMCPServers reads the server names in the user's own Claude and Codex
// configuration, where the Daemon reads them for a Run.
func (c *cli) userMCPServers() ([]userMCPServer, error) {
	environment := map[string]string{}
	for key, value := range c.deps.environment {
		environment[key] = value
	}
	if environment["HOME"] == "" {
		environment["HOME"] = c.deps.homeDirectory
	}
	var servers []userMCPServer
	if path := localworkspace.ClaudeUserConfigFile(environment); path != "" {
		data, err := readUserMCPConfig(path)
		if err != nil {
			return nil, err
		}
		var claude struct {
			MCPServers map[string]struct {
				Type    string `json:"type"`
				URL     string `json:"url"`
				Command string `json:"command"`
			} `json:"mcpServers"`
			Connectors []string `json:"claudeAiMcpEverConnected"`
		}
		if len(data) > 0 && json.Unmarshal(data, &claude) != nil {
			return nil, newError(categoryConfiguration, "Claude config "+path+" is not valid JSON")
		}
		for name, server := range claude.MCPServers {
			servers = append(servers, userMCPServer{Runtime: "claude", Name: name, Transport: mcpTransport(server.Type, server.URL, server.Command), Host: mcpHost(server.URL)})
		}
		for _, name := range claude.Connectors {
			servers = append(servers, userMCPServer{Runtime: "claude", Name: name, Transport: "claude.ai"})
		}
	}
	if home, err := localworkspace.CodexSourceHome(environment); err == nil {
		data, err := readUserMCPConfig(filepath.Join(home, "config.toml"))
		if err != nil {
			return nil, err
		}
		var codex struct {
			MCPServers map[string]struct {
				URL     string `toml:"url"`
				Command string `toml:"command"`
			} `toml:"mcp_servers"`
		}
		if len(data) > 0 && toml.Unmarshal(data, &codex) != nil {
			return nil, newError(categoryConfiguration, "Codex config "+filepath.Join(home, "config.toml")+" is not valid TOML")
		}
		for name, server := range codex.MCPServers {
			servers = append(servers, userMCPServer{Runtime: "codex", Name: name, Transport: mcpTransport("", server.URL, server.Command), Host: mcpHost(server.URL)})
		}
	}
	sort.Slice(servers, func(i, j int) bool {
		if servers[i].Runtime != servers[j].Runtime {
			return servers[i].Runtime < servers[j].Runtime
		}
		return servers[i].Name < servers[j].Name
	})
	return servers, nil
}

func readUserMCPConfig(path string) ([]byte, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxUserMCPConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxUserMCPConfigBytes {
		return nil, newError(categoryConfiguration, path+" is too large")
	}
	return data, nil
}

func mcpTransport(kind, address, command string) string {
	switch {
	case kind != "":
		return kind
	case address != "":
		return "http"
	case command != "":
		return "stdio"
	}
	return "unknown"
}

func mcpHost(address string) string {
	parsed, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return parsed.Host
}

func formatUserMCPServers(servers []userMCPServer) string {
	if len(servers) == 0 {
		return "No MCP servers found in your Claude or Codex configuration.\n"
	}
	rows := [][]string{{"RUNTIME", "NAME", "TRANSPORT", "HOST"}}
	for _, server := range servers {
		rows = append(rows, []string{server.Runtime, server.Name, server.Transport, server.Host})
	}
	widths := make([]int, 3)
	for _, row := range rows {
		for column := range widths {
			widths[column] = max(widths[column], len(row[column]))
		}
	}
	var text strings.Builder
	for _, row := range rows {
		line := fmt.Sprintf("%-*s  %-*s  %-*s  %s", widths[0], row[0], widths[1], row[1], widths[2], row[2], row[3])
		text.WriteString(strings.TrimRight(line, " ") + "\n")
	}
	return text.String()
}
