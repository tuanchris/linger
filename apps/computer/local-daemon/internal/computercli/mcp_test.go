package computercli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/simplexai-labs/linger/apps/computer/local-daemon/internal/computerconfig"
)

func TestMCPCommands(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(filepath.Join(f.home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.home, ".claude.json"), `{"mcpServers":{"playwright":{"command":"npx","args":["secret-arg"],"env":{"TOKEN":"secret-env"}},"remote":{"type":"http","url":"https://mcp.example.com/v1?key=secret-query","headers":{"Authorization":"Bearer secret-header"}}},"claudeAiMcpEverConnected":["claude.ai Gmail"]}`)
	writeFile(t, filepath.Join(f.home, ".codex", "config.toml"), "[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\nbearer_token_env_var = \"secret-var\"\n")

	if code := f.run("mcp", "list"); code != 0 {
		t.Fatalf("list = %d: %s", code, f.stderr.String())
	}
	listed := f.stdout.String()
	for _, want := range []string{"playwright", "stdio", "remote", "mcp.example.com", "claude.ai Gmail", "claude.ai", "linear", "mcp.linear.app"} {
		if !strings.Contains(listed, want) {
			t.Fatalf("list lacks %q:\n%s", want, listed)
		}
	}
	if strings.Contains(listed, "secret") {
		t.Fatalf("list printed a server's settings:\n%s", listed)
	}

	state := filepath.Join(f.root, "state")
	allowed := func() []string {
		t.Helper()
		file, err := computerconfig.LoadMCPPassThrough(state)
		if err != nil {
			t.Fatal(err)
		}
		entry := file.Agents["agent-1"]
		return append(entry.Servers, entry.URLs...)
	}
	f.clear()
	if code := f.run("mcp", "allow", "agent-1", "playwright", "claude.ai Gmail", "--url", "https://gmail.mcp.claude.com/*", "--config", f.configPath); code != 0 {
		t.Fatalf("allow = %d: %s", code, f.stderr.String())
	}
	if got := allowed(); !slices.Equal(got, []string{"claude.ai Gmail", "playwright", "https://gmail.mcp.claude.com/*"}) {
		t.Fatalf("allowed = %v", got)
	}
	if code := f.run("mcp", "allow", "agent-1", "computer", "--config", f.configPath); code != 2 {
		t.Fatalf("a reserved name exited %d", code)
	}
	if code := f.run("mcp", "revoke", "agent-1", "playwright", "--config", f.configPath); code != 0 || !slices.Equal(allowed(), []string{"claude.ai Gmail", "https://gmail.mcp.claude.com/*"}) {
		t.Fatalf("revoke one = %d, %v", code, allowed())
	}
	f.clear()
	if code := f.run("mcp", "show", "--config", f.configPath); code != 0 || !strings.Contains(f.stdout.String(), "agent-1\n  servers: claude.ai Gmail\n  urls:    https://gmail.mcp.claude.com/*\n") {
		t.Fatalf("show = %d:\n%s", code, f.stdout.String())
	}
	if code := f.run("mcp", "revoke", "agent-1", "--config", f.configPath); code != 0 || len(allowed()) != 0 {
		t.Fatalf("revoke all = %d, %v", code, allowed())
	}
	for _, args := range [][]string{{"mcp", "allow"}, {"mcp", "allow", "agent-1"}, {"mcp", "allow", "agent-1", "--jsn"}, {"mcp", "allow", "agent-1", "--url"}, {"mcp", "show", "a", "b"}} {
		if code := f.run(args...); code != 2 {
			t.Fatalf("%v exited %d", args, code)
		}
	}
}
