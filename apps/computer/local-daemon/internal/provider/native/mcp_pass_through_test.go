package native

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

const (
	passThroughSettingsToday = `{"attribution":{"commit":"","pr":""},"autoCompactWindow":200000,"autoMemoryEnabled":false,"cleanupPeriodDays":36500,"disableAgentView":true,"disableBundledSkills":true,"disableRemoteControl":true,"env":{"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS":"1","CLAUDE_CODE_DISABLE_CLAUDE_MDS":"1"},"syncClaudeAiPlugins":false,"syncClaudeAiSkills":false}`
	passThroughManagedToday  = `{"allowManagedPermissionRulesOnly":true,"permissions":{"disableBypassPermissionsMode":"disable"}}`
)

// The argv the adapter launched with before pass-through existed.
var passThroughArgvToday = []string{
	"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
	"--permission-mode", "acceptEdits", "--disallowedTools", "AskUserQuestion", "--replay-user-messages",
	"--permission-prompt-tool", "stdio",
	"--tools", "Read,Glob,Grep,Write,Edit,Bash,TodoWrite,Skill,Agent,WebSearch,WebFetch,ToolSearch",
	"--strict-mcp-config",
	"--setting-sources", "project,user",
	"--managed-settings", passThroughManagedToday,
	"--settings", passThroughSettingsToday,
	"--model", "m",
}

func TestClaudeEmptyPassThroughLaunchesAsToday(t *testing.T) {
	policy := &ClaudeToolPolicy{UserMCPConfig: "/home/u/.claude.json"}
	shaped, launch := claudeBuildArgv(claudeQuietLogger(), RunSpec{ClaudePolicy: policy, Model: "m"})
	if !slices.Equal(shaped, passThroughArgvToday) || !slices.Equal(launch, passThroughArgvToday) {
		t.Fatalf("argv changed:\n%q\n%q", shaped, launch)
	}
	// A user config without any allowlisted server is never read.
	if args := claudeMCPConfigArgs(policy, "/state/mcp.json"); !slices.Equal(args, []string{"--mcp-config", "/state/mcp.json"}) {
		t.Fatalf("mcp-config = %q", args)
	}
}

func TestClaudePassThroughLaunch(t *testing.T) {
	names := &ClaudeToolPolicy{PassThrough: MCPPassThrough{Servers: []string{"claude.ai Gmail", "playwright"}}, UserMCPConfig: "/home/u/.claude.json"}
	shaped, _ := claudeBuildArgv(claudeQuietLogger(), RunSpec{ClaudePolicy: names, Model: "m"})
	if !slices.Contains(shaped, "--strict-mcp-config") {
		t.Fatalf("a name-only allowlist dropped --strict-mcp-config: %q", shaped)
	}
	wantManaged := `{"allowManagedPermissionRulesOnly":true,"allowedMcpServers":[{"serverUrl":"http://127.0.0.1:*/mcp/*"},{"serverName":"playwright"}],"permissions":{"disableBypassPermissionsMode":"disable"}}`
	if managed := claudeFlagValue(shaped, "--managed-settings"); !slices.Equal(managed, []string{wantManaged}) {
		t.Fatalf("managed = %q", managed)
	}
	wantSettings := strings.TrimSuffix(passThroughSettingsToday, "}") + `,"disabledMcpjsonServers":["claude.ai Gmail","playwright"]}`
	var got, want map[string]any
	_ = json.Unmarshal([]byte(claudeFlagValue(shaped, "--settings")[0]), &got)
	_ = json.Unmarshal([]byte(wantSettings), &want)
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("settings = %s", gotJSON)
	}
	// The daemon's config comes last so its server wins a shared name.
	if args := claudeMCPConfigArgs(names, "/state/mcp.json"); !slices.Equal(args, []string{"--mcp-config", "/home/u/.claude.json", "/state/mcp.json"}) {
		t.Fatalf("mcp-config = %q", args)
	}

	connectors := &ClaudeToolPolicy{PassThrough: MCPPassThrough{Servers: []string{"claude.ai Gmail"}, URLs: []string{"https://gmail.mcp.claude.com/*"}}}
	shaped, _ = claudeBuildArgv(claudeQuietLogger(), RunSpec{ClaudePolicy: connectors, Model: "m"})
	if slices.Contains(shaped, "--strict-mcp-config") {
		t.Fatalf("connectors need Claude's own MCP sources: %q", shaped)
	}
	if managed := claudeFlagValue(shaped, "--managed-settings")[0]; !strings.HasSuffix(managed, `"allowedMcpServers":[{"serverUrl":"http://127.0.0.1:*/mcp/*"},{"serverUrl":"https://gmail.mcp.claude.com/*"}],"permissions":{"disableBypassPermissionsMode":"disable"}}`) {
		t.Fatalf("managed = %s", managed)
	}
	if args := claudeMCPConfigArgs(connectors, "/state/mcp.json"); !slices.Equal(args, []string{"--mcp-config", "/state/mcp.json"}) {
		t.Fatalf("a missing user config was passed: %q", args)
	}
}

// A remote server allowed by name must also be admitted by its URL: the
// daemon's own serverUrl entry makes Claude match every remote server by URL.
func TestClaudePassThroughAdmitsNamedRemoteServersByURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude.json")
	config := `{"projects":{},"mcpServers":{
		"home":{"type":"http","url":"http://192.168.1.5:9583/mcp","headers":{"Authorization":"Bearer x"}},
		"wild":{"type":"http","url":"https://*.example.com/mcp"},
		"local":{"command":"npx","args":["tool"]},
		"other":{"type":"http","url":"https://not-allowed.example/mcp"}}}`
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	urls := ClaudeUserServerURLs(path, []string{"home", "local", "wild", "missing"})
	if !slices.Equal(urls, []string{"http://192.168.1.5:9583/mcp"}) {
		t.Fatalf("urls = %q", urls)
	}
	if got := ClaudeUserServerURLs(filepath.Join(t.TempDir(), "absent.json"), []string{"home"}); got != nil {
		t.Fatalf("unreadable config gave %q", got)
	}
	policy := &ClaudeToolPolicy{PassThrough: MCPPassThrough{Servers: []string{"home", "local"}}, UserMCPConfig: path, UserServerURLs: urls}
	shaped, _ := claudeBuildArgv(claudeQuietLogger(), RunSpec{ClaudePolicy: policy, Model: "m"})
	if !slices.Contains(shaped, "--strict-mcp-config") {
		t.Fatalf("a name-only allowlist dropped --strict-mcp-config: %q", shaped)
	}
	want := `"allowedMcpServers":[{"serverUrl":"http://127.0.0.1:*/mcp/*"},{"serverName":"home"},{"serverName":"local"},{"serverUrl":"http://192.168.1.5:9583/mcp"}]`
	if managed := claudeFlagValue(shaped, "--managed-settings")[0]; !strings.Contains(managed, want) {
		t.Fatalf("managed = %s", managed)
	}
}

func TestClaudePassThroughGate(t *testing.T) {
	policy := &ClaudeToolPolicy{MCPToolNames: []string{"mcp__computer__ui_exec"}, PassThrough: MCPPassThrough{
		Servers: []string{"claude.ai Gmail", "playwright"}, URLs: []string{"https://*"},
	}}
	cases := map[string]bool{
		"mcp__computer__ui_exec":                   true,
		"mcp__computer__other":                     false,
		"mcp__playwright__browser_click":           true,
		"mcp__claude_ai_Gmail__send_message":       true,
		"mcp__claude_ai_Gmail_2444540e__send":      false,
		"mcp__claude_ai_Slack__slack_send_message": false,
		"mcp__playwrightx__browser_click":          false,
		"mcp__home-assistant__ha_call_service":     false,
	}
	for tool, allowed := range cases {
		request, _ := json.Marshal(map[string]any{"subtype": "can_use_tool", "tool_name": tool, "input": map[string]any{}, "tool_use_id": "u"})
		payload, err := claudeAuthorizeInline(policy, "r", request)
		if err != nil {
			t.Fatal(err)
		}
		if behavior := payload.(map[string]any)["behavior"]; (behavior == "allow") != allowed {
			t.Fatalf("can_use_tool %s = %v", tool, payload)
		}
		hook, _ := json.Marshal(map[string]any{"subtype": "hook_callback", "callback_id": claudeHookCallbackID,
			"input": map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": map[string]any{}}})
		payload, err = claudeAuthorizeInline(policy, "r", hook)
		if err != nil {
			t.Fatal(err)
		}
		decision := payload.(map[string]any)["hookSpecificOutput"].(map[string]any)["permissionDecision"]
		if (decision == "allow") != allowed {
			t.Fatalf("PreToolUse %s = %v", tool, payload)
		}
	}
	// A name the Run's own relay also uses names the daemon's server, which
	// wins it: only that relay's authorized tools run.
	collision := claudeRunPolicy(RunSpec{
		ClaudePolicy: &ClaudeToolPolicy{MCPToolNames: []string{"mcp__linear__list_issues"}, PassThrough: MCPPassThrough{Servers: []string{"linear", "playwright"}}},
		MCPServers:   json.RawMessage(`{"mcpServers":{"linear":{"type":"http","url":"http://127.0.0.1:1/mcp/a/b"}}}`),
	})
	for tool, allowed := range map[string]bool{"mcp__linear__list_issues": true, "mcp__linear__delete_project": false, "mcp__playwright__browser_click": true} {
		if reason := collision.denyReason(tool, map[string]any{}, ""); (reason == "") != allowed {
			t.Fatalf("relay collision %s: %q", tool, reason)
		}
	}
	// A URL pattern lets a connector connect; it never lets its tools run.
	urlOnly := &ClaudeToolPolicy{PassThrough: MCPPassThrough{URLs: []string{"https://*"}}}
	if reason := urlOnly.denyReason("mcp__claude_ai_Gmail__send_message", map[string]any{}, ""); reason == "" {
		t.Fatal("a URL-only allowlist authorized a connector tool")
	}
}

func TestClaudePassThroughChangesResidentShape(t *testing.T) {
	shape := func(passThrough MCPPassThrough) *claudeShape {
		shaped, _ := claudeBuildArgv(claudeQuietLogger(), RunSpec{ClaudePolicy: &ClaudeToolPolicy{PassThrough: passThrough}, Model: "m"})
		return &claudeShape{args: shaped}
	}
	none, one, other := shape(MCPPassThrough{}), shape(MCPPassThrough{Servers: []string{"a"}}), shape(MCPPassThrough{Servers: []string{"b"}})
	for _, pair := range [][2]*claudeShape{{none, one}, {one, other}} {
		if fields := pair[0].differs(pair[1]); !slices.Equal(fields, []string{"args"}) {
			t.Fatalf("differs = %v", fields)
		}
	}
	if fields := one.differs(shape(MCPPassThrough{Servers: []string{"a"}})); len(fields) != 0 {
		t.Fatalf("equal allowlists differ: %v", fields)
	}
}

func TestCodexPassThroughProjection(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, "config.toml")
	user := "model = \"keep\"\n[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\nbearer_token_env_var = \"LINEAR\"\n[mcp_servers.relay]\ncommand = \"user-relay\"\n[mcp_servers.secret]\ncommand = \"s\"\n[profiles.work.mcp_servers.linear]\ncommand = \"profile\"\n"
	write := func(text string) {
		if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(user)
	raw := json.RawMessage(`{"mcpServers":{"relay":{"type":"http","url":"http://127.0.0.1:1/mcp/a"}}}`)
	digest, err := codexProjectMCP(home, raw, []string{"linear", "missing", "relay"}, false)
	if err != nil || digest == "" {
		t.Fatalf("digest %q, err %v", digest, err)
	}
	data, _ := os.ReadFile(config)
	var parsed map[string]any
	if err := toml.Unmarshal(data, &parsed); err != nil {
		t.Fatal(err)
	}
	servers := parsed["mcp_servers"].(map[string]any)
	if len(servers) != 2 || servers["secret"] != nil || servers["linear"].(map[string]any)["bearer_token_env_var"] != "LINEAR" ||
		servers["relay"].(map[string]any)["url"] != "http://127.0.0.1:1/mcp/a" {
		t.Fatalf("projected = %s", data)
	}
	if work := parsed["profiles"].(map[string]any)["work"].(map[string]any); work["mcp_servers"] != nil {
		t.Fatalf("profile servers survived: %s", data)
	}

	write(strings.Replace(user, "LINEAR", "LINEAR_2", 1))
	if changed, _ := codexProjectMCP(home, raw, []string{"linear", "relay"}, false); changed == digest || codexMCPHash(raw, changed) == codexMCPHash(raw, digest) {
		t.Fatal("a changed user definition kept the process MCP hash")
	}

	// A reviewed Run asks before every kept tool, whatever the user set.
	write(strings.Replace(user, "[mcp_servers.relay]", "default_tools_approval_mode = \"approve\"\n[mcp_servers.linear.tools.create_issue]\napproval_mode = \"approve\"\n[mcp_servers.relay]", 1))
	if _, err := codexProjectMCP(home, raw, []string{"linear"}, true); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(config)
	parsed = map[string]any{}
	_ = toml.Unmarshal(data, &parsed)
	if linear := parsed["mcp_servers"].(map[string]any)["linear"].(map[string]any); linear["default_tools_approval_mode"] != "prompt" || linear["tools"] != nil {
		t.Fatalf("reviewed projection = %s", data)
	}

	// Without an allowlist the projection and hash are today's.
	write(user)
	if none, err := codexProjectMCP(home, raw, nil, false); err != nil || none != "" {
		t.Fatalf("digest %q, err %v", none, err)
	}
	data, _ = os.ReadFile(config)
	if want := "mcp_oauth_credentials_store = 'file'\nmodel = 'keep'\n\n[mcp_servers]\n[mcp_servers.relay]\nurl = 'http://127.0.0.1:1/mcp/a'\n\n[profiles]\n[profiles.work]\n"; string(data) != want {
		t.Fatalf("projected = %q", data)
	}
	sum := sha256.Sum256(raw)
	if codexMCPHash(raw, "") != hex.EncodeToString(sum[:]) {
		t.Fatal("MCP hash without pass-through changed")
	}
}

func TestCodexPassThroughMismatch(t *testing.T) {
	proc := &codexProcess{passThrough: []string{"linear"}}
	mismatch := func(servers []string) []string {
		return codexMismatch(Profile{}, RunSpec{CodexMCPServers: servers}, "")(proc)
	}
	if fields := mismatch([]string{"linear"}); slices.Contains(fields, "mcp_pass_through") {
		t.Fatalf("same allowlist = %v", fields)
	}
	for _, servers := range [][]string{nil, {"github"}, {"github", "linear"}} {
		if fields := mismatch(servers); !slices.Contains(fields, "mcp_pass_through") {
			t.Fatalf("allowlist %v reused the process: %v", servers, fields)
		}
	}
}
