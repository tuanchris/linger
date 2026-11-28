package computerconfig

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/simplexai-labs/linger/apps/computer/local-daemon/internal/platform/privatefs"
	"github.com/simplexai-labs/linger/apps/computer/local-daemon/internal/provider/native"
)

func TestMCPPassThroughFile(t *testing.T) {
	state := t.TempDir()
	if file, err := LoadMCPPassThrough(state); err != nil || len(file.Agents) != 0 {
		t.Fatalf("missing file = %+v, %v", file, err)
	}
	err := SaveMCPPassThrough(state, MCPPassThroughFile{Agents: map[string]native.MCPPassThrough{
		"agent-1": {Servers: []string{"playwright", "claude.ai Gmail", "playwright"}, URLs: []string{"https://*.anthropic.com/*"}},
		"agent-2": {},
	}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, MCPPassThroughFileName)
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("file = %v, %v", info, err)
	}
	file, err := LoadMCPPassThrough(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := file.Agents["agent-2"]; kept || len(file.Agents) != 1 {
		t.Fatalf("agents = %+v", file.Agents)
	}
	if got := file.Agents["agent-1"]; !slices.Equal(got.Servers, []string{"claude.ai Gmail", "playwright"}) || !slices.Equal(got.URLs, []string{"https://*.anthropic.com/*"}) {
		t.Fatalf("agent-1 = %+v", got)
	}

	// A newer writer's extra fields do not stop this reader.
	if err := privatefs.WriteFile(path, []byte(`{"agents":{"a":{"servers":["x"],"later":true}},"version":2}`), false); err != nil {
		t.Fatal(err)
	}
	if file, err := LoadMCPPassThrough(state); err != nil || !slices.Equal(file.Agents["a"].Servers, []string{"x"}) {
		t.Fatalf("forward file = %+v, %v", file, err)
	}
	if err := privatefs.WriteFile(path, []byte(`{"agents":{"a":{"servers":["computer"]}}}`), false); err != nil {
		t.Fatal(err)
	}
	if file, err := LoadMCPPassThrough(state); err == nil || len(file.Agents) != 0 {
		t.Fatalf("a reserved name loaded: %+v", file)
	}
}

func TestValidateMCPPassThrough(t *testing.T) {
	for _, bad := range []struct {
		agent   string
		allowed native.MCPPassThrough
	}{
		{"", native.MCPPassThrough{Servers: []string{"x"}}},
		{"a b", native.MCPPassThrough{Servers: []string{"x"}}},
		{"a", native.MCPPassThrough{Servers: []string{" x"}}},
		{"a", native.MCPPassThrough{Servers: []string{"browser"}}},
		{"a", native.MCPPassThrough{URLs: []string{"*.example.com"}}},
		{"a", native.MCPPassThrough{URLs: []string{"https://a b"}}},
	} {
		if ValidateMCPPassThrough(bad.agent, bad.allowed) == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if err := ValidateMCPPassThrough("agent", native.MCPPassThrough{Servers: []string{"claude.ai Gmail"}, URLs: []string{"http://127.0.0.1:8080/*"}}); err != nil {
		t.Fatal(err)
	}
}
