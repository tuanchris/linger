package integration_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/simplexai-labs/linger/apps/teamhub/internal/config"
)

// fakeCustomMcpServer is a stateless Streamable HTTP MCP server with one tool
// that requires the Bearer token.
func fakeCustomMcpServer(t *testing.T, token string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var message struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&message)
		w.Header().Set("Content-Type", "application/json")
		switch message.Method {
		case "initialize":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}}}}`, *message.ID)
		case "tools/list":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[{"name":"lookup","description":"Look a thing up","inputSchema":{"type":"object"}}]}}`, *message.ID)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestCustomMcpServerLifecycleGrantsAndCredentials(t *testing.T) {
	allowParallelIntegrationTest(t)
	databaseURL := newIntegrationDatabase(t)
	pool, err := pgxpool.New(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	cfg := config.ForTest(func(c *config.Config) {
		c.DatabaseURL = databaseURL
		c.SessionTTL = time.Hour
		c.CookieName = "teamhub_session"
		c.ArtifactStorageRoot = t.TempDir()
		c.TeamHubInternalToken = teamHubInternalToken
		c.NodeServicesInternalToken = nodeServicesInternalToken
		c.AgentRunTokenSecret = agentRunTokenSecret
		c.ExternalApps.SecretEncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	})
	application, err := newIntegrationApp(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(application.Close)
	server := httptest.NewServer(application.Handler())
	registerIntegrationServerCleanup(t, server)
	env := &testEnv{t: t, databaseURL: databaseURL, pool: pool, server: server}
	alice := env.login("alice", alicePassword)

	const agentActorID = "actor_anotherme_custom_mcp"
	const agentManagementID = "management-custom-mcp"
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO actors(id,tenant_id,kind,display_name,handle)
		VALUES($1,$2,'agent','Alice''s AnotherMe','@alice-custom-mcp')`, agentActorID, acmeTenant); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO agent_registrations(
			actor_id,tenant_id,agent_management_id,status,description,instructions,
			runtime_model,created_by_actor_id,visibility_scope,agent_type,represented_human_actor_id,
			computer_id,local_runtime_type,workspace_grant_id
		) VALUES($1,$2,$3,'active','Private delegate','Delegate safely','openai/gpt-5.4',
			'actor_acme_alice','sponsor','anotherme','actor_acme_alice','computer_fixture','codex','grant_files')`,
		agentActorID, acmeTenant, agentManagementID); err != nil {
		t.Fatal(err)
	}

	const token = "custom-mcp-secret-token"
	upstream := fakeCustomMcpServer(t, token)

	expect := func(status, want int, body []byte, what string) {
		t.Helper()
		if status != want {
			t.Fatalf("%s: %d want %d %s", what, status, want, body)
		}
		if bytes.Contains(body, []byte(token)) {
			t.Fatalf("%s returned the token: %s", what, body)
		}
	}
	status, _, body := env.request(alice, http.MethodPost, "/v0/custom-mcp-servers", map[string]any{"name": "lookup", "url": upstream.URL, "bearer_token": "wrong"}, "")
	expect(status, http.StatusBadRequest, body, "wrong token")
	if !strings.Contains(string(body), "CUSTOM_MCP_UNREACHABLE") {
		t.Fatalf("wrong token code: %s", body)
	}
	status, _, body = env.request(alice, http.MethodPost, "/v0/custom-mcp-servers", map[string]any{"name": "computer", "url": upstream.URL}, "")
	expect(status, http.StatusBadRequest, body, "reserved name")
	status, _, body = env.request(alice, http.MethodPost, "/v0/custom-mcp-servers", map[string]any{"name": "lookup", "url": "http://169.254.169.254/mcp"}, "")
	expect(status, http.StatusBadRequest, body, "link-local URL")

	status, _, body = env.request(alice, http.MethodPost, "/v0/custom-mcp-servers", map[string]any{"name": "lookup", "url": upstream.URL, "bearer_token": token}, "")
	expect(status, http.StatusCreated, body, "create")
	var created struct {
		ID             string `json:"id"`
		HasBearerToken bool   `json:"has_bearer_token"`
		Revision       int64  `json:"revision"`
		Tools          []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	decode(t, body, &created)
	if !created.HasBearerToken || created.Revision != 1 || len(created.Tools) != 1 || created.Tools[0].Name != "lookup" {
		t.Fatalf("created=%+v", created)
	}
	status, _, body = env.request(alice, http.MethodPost, "/v0/custom-mcp-servers", map[string]any{"name": "lookup", "url": upstream.URL, "bearer_token": token}, "")
	expect(status, http.StatusConflict, body, "duplicate name")
	status, _, body = env.request(alice, http.MethodGet, "/v0/custom-mcp-servers", nil, "")
	expect(status, http.StatusOK, body, "list")
	if !strings.Contains(string(body), `"token_storage_available":true`) || !strings.Contains(string(body), created.ID) {
		t.Fatalf("list=%s", body)
	}
	var sealed []byte
	if err := pool.QueryRow(t.Context(), `SELECT sealed_bearer_token FROM custom_mcp_servers WHERE id=$1`, created.ID).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte(token)) {
		t.Fatalf("token is not sealed: err=%v", err)
	}

	grantsPath := "/v0/custom-mcp-servers/" + created.ID + "/agent-grants"
	status, _, body = env.request(alice, http.MethodGet, grantsPath, nil, "")
	expect(status, http.StatusOK, body, "list grants")
	if !strings.Contains(string(body), agentActorID) || strings.Contains(string(body), `"granted":true`) {
		t.Fatalf("grants before=%s", body)
	}
	resourcesPath := "/v0/agents/" + agentManagementID + "/effective-resources"
	credentialPath := "/v0/agents/" + agentManagementID + "/custom-mcp-servers/" + created.ID + "/credentials"
	readServers := func() []map[string]any {
		t.Helper()
		status, _, body := agentWorkItemRequest(t, env, http.MethodGet, resourcesPath, teamHubInternalToken, "", nil)
		expect(status, http.StatusOK, body, "effective resources")
		var resources struct {
			CustomMcpServers []map[string]any `json:"custom_mcp_servers"`
		}
		decode(t, body, &resources)
		return resources.CustomMcpServers
	}
	if servers := readServers(); len(servers) != 0 {
		t.Fatalf("ungranted servers=%v", servers)
	}
	status, _, body = agentWorkItemRequest(t, env, http.MethodPost, credentialPath, teamHubInternalToken, "", map[string]any{"revision": 1})
	expect(status, http.StatusNotFound, body, "credential before grant")

	status, _, body = env.request(alice, http.MethodPut, grantsPath+"/"+agentActorID, map[string]any{"granted": true}, "")
	expect(status, http.StatusOK, body, "grant")
	servers := readServers()
	if len(servers) != 1 || servers[0]["mcp_id"] != created.ID || servers[0]["name"] != "lookup" ||
		fmt.Sprint(servers[0]["tool_names"]) != "[lookup]" || servers[0]["url"] != upstream.URL {
		t.Fatalf("granted servers=%v", servers)
	}
	status, _, body = agentWorkItemRequest(t, env, http.MethodPost, credentialPath, teamHubInternalToken, "", map[string]any{"revision": 1})
	if status != http.StatusOK || !strings.Contains(string(body), `"Authorization":"Bearer `+token+`"`) {
		t.Fatalf("credential: %d %s", status, body)
	}
	status, _, body = agentWorkItemRequest(t, env, http.MethodPost, credentialPath, "", "", map[string]any{"revision": 1})
	expect(status, http.StatusUnauthorized, body, "credential without service token")

	status, _, body = env.request(alice, http.MethodPatch, "/v0/custom-mcp-servers/"+created.ID, map[string]any{"expected_revision": 1, "name": "lookup-two"}, "")
	expect(status, http.StatusOK, body, "rename")
	status, _, body = env.request(alice, http.MethodPatch, "/v0/custom-mcp-servers/"+created.ID, map[string]any{"expected_revision": 1, "name": "lookup-three"}, "")
	expect(status, http.StatusConflict, body, "stale rename")
	status, _, body = agentWorkItemRequest(t, env, http.MethodPost, credentialPath, teamHubInternalToken, "", map[string]any{"revision": 1})
	expect(status, http.StatusConflict, body, "credential at stale revision")
	status, _, body = env.request(alice, http.MethodPatch, "/v0/custom-mcp-servers/"+created.ID, map[string]any{"expected_revision": 2, "clear_bearer_token": true}, "")
	expect(status, http.StatusBadRequest, body, "clear token the server needs")

	// An Agent holds at most 20 servers, the Runtime's MCP resource limit.
	for index := range 19 {
		id := fmt.Sprintf("custom_mcp_server_fill_%02d", index)
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO custom_mcp_servers(id,account_id,name,url,tools,checked_at)
			VALUES($1,'account_alice',$2,'https://fill.example/mcp','[]',now())`, id, fmt.Sprintf("fill-%02d", index)); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO custom_mcp_agent_grants(server_id,agent_actor_id,tenant_id,granted_by_actor_id,status)
			VALUES($1,$2,$3,'actor_acme_alice','active')`, id, agentActorID, acmeTenant); err != nil {
			t.Fatal(err)
		}
	}
	status, _, body = env.request(alice, http.MethodPost, "/v0/custom-mcp-servers", map[string]any{"name": "one-too-many", "url": upstream.URL, "bearer_token": token}, "")
	expect(status, http.StatusCreated, body, "create past the limit")
	var extra struct {
		ID string `json:"id"`
	}
	decode(t, body, &extra)
	status, _, body = env.request(alice, http.MethodPut, "/v0/custom-mcp-servers/"+extra.ID+"/agent-grants/"+agentActorID, map[string]any{"granted": true}, "")
	expect(status, http.StatusConflict, body, "grant past the limit")
	if !strings.Contains(string(body), "CUSTOM_MCP_AGENT_LIMIT") {
		t.Fatalf("limit code: %s", body)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM custom_mcp_servers WHERE id LIKE 'custom_mcp_server_fill_%'`); err != nil {
		t.Fatal(err)
	}

	status, _, body = env.request(alice, http.MethodPut, grantsPath+"/"+agentActorID, map[string]any{"granted": false}, "")
	expect(status, http.StatusOK, body, "revoke")
	status, _, body = agentWorkItemRequest(t, env, http.MethodPost, credentialPath, teamHubInternalToken, "", map[string]any{"revision": 2})
	expect(status, http.StatusNotFound, body, "credential after revoke")
	if servers := readServers(); len(servers) != 0 {
		t.Fatalf("revoked servers=%v", servers)
	}

	status, _, body = env.request(alice, http.MethodDelete, "/v0/custom-mcp-servers/"+created.ID, nil, "")
	expect(status, http.StatusNoContent, body, "delete")
	status, _, body = env.request(alice, http.MethodDelete, "/v0/custom-mcp-servers/"+created.ID, nil, "")
	expect(status, http.StatusNotFound, body, "delete again")
}
