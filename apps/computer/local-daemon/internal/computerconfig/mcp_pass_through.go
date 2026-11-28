package computerconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/simplexai-labs/linger/apps/computer/local-daemon/internal/platform/privatefs"
	"github.com/simplexai-labs/linger/apps/computer/local-daemon/internal/provider/native"
)

// MCPPassThroughFileName is the owner-only file in the state directory that
// names, per Agent, the Computer user's own MCP servers its Runs may use. It
// is kept apart from the Computer config so a Daemon or CLI that predates it
// still reads that config.
const MCPPassThroughFileName = "mcp-pass-through.json"

// MCPPassThroughFile is the decoded MCPPassThroughFileName.
type MCPPassThroughFile struct {
	Agents map[string]native.MCPPassThrough `json:"agents"`
}

// LoadMCPPassThrough reads the file; a missing file allows nothing.
func LoadMCPPassThrough(stateDirectory string) (MCPPassThroughFile, error) {
	file := MCPPassThroughFile{Agents: map[string]native.MCPPassThrough{}}
	encoded, err := privatefs.ReadFile(filepath.Join(stateDirectory, MCPPassThroughFileName), 1024*1024)
	if errors.Is(err, os.ErrNotExist) {
		return file, nil
	}
	if err != nil {
		return file, fmt.Errorf("read MCP pass-through: %w", err)
	}
	if err := json.Unmarshal(encoded, &file); err != nil {
		return MCPPassThroughFile{Agents: map[string]native.MCPPassThrough{}}, errors.New("MCP pass-through is not valid JSON")
	}
	if file.Agents == nil {
		file.Agents = map[string]native.MCPPassThrough{}
	}
	for agentID, allowed := range file.Agents {
		if err := ValidateMCPPassThrough(agentID, allowed); err != nil {
			return MCPPassThroughFile{Agents: map[string]native.MCPPassThrough{}}, err
		}
		file.Agents[agentID] = allowed.Sorted()
	}
	return file, nil
}

// SaveMCPPassThrough replaces the file, dropping Agents left with nothing.
func SaveMCPPassThrough(stateDirectory string, file MCPPassThroughFile) error {
	out := MCPPassThroughFile{Agents: map[string]native.MCPPassThrough{}}
	for agentID, allowed := range file.Agents {
		if err := ValidateMCPPassThrough(agentID, allowed); err != nil {
			return err
		}
		if !allowed.Empty() {
			out.Agents[agentID] = allowed.Sorted()
		}
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return privatefs.WriteFile(filepath.Join(stateDirectory, MCPPassThroughFileName), append(encoded, '\n'), false)
}

// ValidateMCPPassThrough checks one Agent's entries. A server may not take a
// daemon-owned name, and a URL pattern must be an http or https pattern.
func ValidateMCPPassThrough(agentID string, allowed native.MCPPassThrough) error {
	if !printableToken(agentID) {
		return errors.New("MCP pass-through Agent id is invalid")
	}
	for _, server := range allowed.Servers {
		if strings.TrimSpace(server) != server || server == "" || strings.IndexFunc(server, unicode.IsControl) >= 0 {
			return fmt.Errorf("MCP server name %q is invalid", server)
		}
		for _, reserved := range native.ReservedMCPServerNames {
			if native.ClaudeMCPToolPrefix(server) == native.ClaudeMCPToolPrefix(reserved) {
				return fmt.Errorf("MCP server name %q is reserved for the Computer's own tools", server)
			}
		}
	}
	for _, pattern := range allowed.URLs {
		if !printableToken(pattern) || !(strings.HasPrefix(pattern, "https://") || strings.HasPrefix(pattern, "http://")) {
			return fmt.Errorf("MCP server URL pattern %q must start with https:// or http://", pattern)
		}
	}
	return nil
}

func printableToken(value string) bool {
	return value != "" && strings.IndexFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}
