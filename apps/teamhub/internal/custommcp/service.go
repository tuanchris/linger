// Package custommcp stores the Streamable HTTP MCP servers an Account adds,
// checks them, and grants them to Agents. Agent Service relays each Runtime
// call to the server and asks Credential first, so a revoked grant or a
// deleted server stops the next call.
package custommcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	idgen "github.com/simplexai-labs/linger/apps/teamhub/internal/ids"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/secretbox"
)

var (
	// ErrInvalid reports a malformed name, URL or token.
	ErrInvalid = errors.New("invalid custom MCP server request")
	// ErrNotFound reports a server, grant or Agent the caller cannot use.
	ErrNotFound = errors.New("custom MCP server not found")
	// ErrConflict reports a taken name or a stale revision.
	ErrConflict = errors.New("custom MCP server conflicts with current state")
	// ErrAgentServerLimit reports a grant past MaxAgentServers for one Agent.
	ErrAgentServerLimit = errors.New("the Agent already has the most custom MCP servers")
	// ErrTokenStorageUnavailable reports a token the deployment cannot seal.
	ErrTokenStorageUnavailable = errors.New("custom MCP token storage is unavailable")
)

// MaxAgentServers matches the Runtime resource limit for MCP servers.
const MaxAgentServers = 20

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// reservedNames are MCP server names the Computer Daemon or TeamHub already
// give an Agent.
var reservedNames = map[string]bool{"computer": true, "teamhub": true, "browser": true}

// Server is one saved server without its token.
type Server struct {
	ID             string
	Name           string
	URL            string
	HasBearerToken bool
	Tools          []Tool
	Revision       int64
	CheckedAt      time.Time
	CreatedAt      time.Time
}

// AgentAccess is one eligible Agent and its grant state.
type AgentAccess struct {
	AgentActorID      string
	AgentManagementID string
	AgentDisplayName  string
	TenantID          string
	Granted           bool
	Revision          int64
}

// AgentServer is one server granted to an Agent, as Agent Service relays it.
type AgentServer struct {
	ID        string
	Name      string
	URL       string
	ToolNames []string
	Revision  int64
}

// Service owns custom MCP servers and their Agent grants.
type Service struct {
	pool   *pgxpool.Pool
	box    *secretbox.Box
	client *http.Client
}

// New returns a Service; box nil means tokens cannot be saved.
func New(pool *pgxpool.Pool, box *secretbox.Box, client *http.Client) *Service {
	if client == nil {
		client = &http.Client{Timeout: discoverTimeout}
	}
	return &Service{pool: pool, box: box, client: client}
}

// TokenStorageAvailable reports whether a Bearer token can be saved.
func (s *Service) TokenStorageAvailable() bool { return s.box != nil }

// ValidateName accepts a lowercase slug that is not reserved.
func ValidateName(name string) error {
	if !namePattern.MatchString(name) || reservedNames[name] {
		return ErrInvalid
	}
	return nil
}

const serverColumns = `id,name,url,sealed_bearer_token IS NOT NULL,tools,revision,checked_at,created_at`

func scanServer(row pgx.Row) (Server, error) {
	var server Server
	var tools []byte
	err := row.Scan(&server.ID, &server.Name, &server.URL, &server.HasBearerToken, &tools,
		&server.Revision, &server.CheckedAt, &server.CreatedAt)
	if err != nil {
		return Server{}, err
	}
	if err := json.Unmarshal(tools, &server.Tools); err != nil {
		return Server{}, err
	}
	return server, nil
}

// List returns the Account's servers by name.
func (s *Service) List(ctx context.Context, accountID string) ([]Server, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+serverColumns+` FROM custom_mcp_servers
		WHERE account_id=$1 ORDER BY name`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	servers := make([]Server, 0)
	for rows.Next() {
		server, err := scanServer(rows)
		if err != nil {
			return nil, err
		}
		servers = append(servers, server)
	}
	return servers, rows.Err()
}

// Create checks the server and saves it with the tools it lists.
func (s *Service) Create(ctx context.Context, accountID, name, rawURL string, token *string) (Server, error) {
	if accountID == "" || ValidateName(name) != nil {
		return Server{}, ErrInvalid
	}
	endpoint, err := ValidateURL(rawURL)
	if err != nil {
		return Server{}, err
	}
	sealed, err := s.seal(token)
	if err != nil {
		return Server{}, err
	}
	tools, err := Discover(ctx, s.client, endpoint, bearerHeaders(token))
	if err != nil {
		return Server{}, err
	}
	encodedTools, err := json.Marshal(tools)
	if err != nil {
		return Server{}, err
	}
	server, err := scanServer(s.pool.QueryRow(ctx, `
		INSERT INTO custom_mcp_servers(id,account_id,name,url,sealed_bearer_token,tools,checked_at)
		VALUES($1,$2,$3,$4,$5,$6,now())
		RETURNING `+serverColumns,
		idgen.New("custom_mcp_server"), accountID, name, endpoint, sealed, encodedTools))
	return server, mapDatabaseError(err)
}

// Update changes a server, checks it again and replaces its tool list.
// Omitted fields keep their value; clearToken removes the token.
func (s *Service) Update(ctx context.Context, accountID, id string, expectedRevision int64, name, rawURL, token *string, clearToken bool) (Server, error) {
	if accountID == "" || id == "" || expectedRevision < 1 || (clearToken && token != nil) {
		return Server{}, ErrInvalid
	}
	var current struct {
		name, url string
		sealed    []byte
		revision  int64
	}
	err := s.pool.QueryRow(ctx, `SELECT name,url,sealed_bearer_token,revision FROM custom_mcp_servers
		WHERE id=$1 AND account_id=$2`, id, accountID).Scan(&current.name, &current.url, &current.sealed, &current.revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return Server{}, ErrNotFound
	} else if err != nil {
		return Server{}, err
	}
	if current.revision != expectedRevision {
		return Server{}, ErrConflict
	}
	nextName, nextURL := current.name, current.url
	if name != nil {
		if ValidateName(*name) != nil {
			return Server{}, ErrInvalid
		}
		nextName = *name
	}
	if rawURL != nil {
		if nextURL, err = ValidateURL(*rawURL); err != nil {
			return Server{}, err
		}
	}
	nextSealed := current.sealed
	switch {
	case clearToken:
		nextSealed = nil
	case token != nil:
		if nextSealed, err = s.seal(token); err != nil {
			return Server{}, err
		}
	}
	plaintext, err := s.open(nextSealed)
	if err != nil {
		return Server{}, err
	}
	tools, err := Discover(ctx, s.client, nextURL, bearerHeaders(plaintext))
	if err != nil {
		return Server{}, err
	}
	encodedTools, err := json.Marshal(tools)
	if err != nil {
		return Server{}, err
	}
	server, err := scanServer(s.pool.QueryRow(ctx, `
		UPDATE custom_mcp_servers
		SET name=$4,url=$5,sealed_bearer_token=$6,tools=$7,revision=revision+1,checked_at=now(),updated_at=now()
		WHERE id=$1 AND account_id=$2 AND revision=$3
		RETURNING `+serverColumns,
		id, accountID, expectedRevision, nextName, nextURL, nextSealed, encodedTools))
	if errors.Is(err, pgx.ErrNoRows) {
		return Server{}, ErrConflict
	}
	return server, mapDatabaseError(err)
}

// Delete removes the server and its grants.
func (s *Service) Delete(ctx context.Context, accountID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM custom_mcp_servers WHERE id=$1 AND account_id=$2`, id, accountID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// eligibleAgents is the external connection rule: the Account's AnotherMe,
// general Agents that share a Room with its Human, and Agents already granted.
// $3 false limits the last group to revoking: an Agent that no longer shares
// a Room cannot be granted again.
const eligibleAgents = `
	FROM agent_registrations registration
	JOIN actors grantor
	  ON grantor.account_id=$1
	 AND grantor.tenant_id=registration.tenant_id
	 AND grantor.kind='human'
	JOIN actors agent
	  ON agent.id=registration.actor_id
	 AND agent.tenant_id=registration.tenant_id
	 AND agent.kind='agent'
	LEFT JOIN custom_mcp_agent_grants grant_row
	  ON grant_row.server_id=$2 AND grant_row.agent_actor_id=registration.actor_id
	WHERE registration.agent_type IN ('anotherme','general')
	  AND (registration.represented_human_actor_id=grantor.id OR (grant_row.server_id IS NOT NULL AND NOT $3) OR EXISTS (
	      SELECT 1 FROM active_room_members human_room JOIN active_room_members agent_room
	      ON agent_room.room_id=human_room.room_id AND agent_room.actor_id=registration.actor_id
	      WHERE human_room.actor_id=grantor.id AND human_room.tenant_id=registration.tenant_id))
	  AND registration.status='active'
	  AND registration.agent_management_id IS NOT NULL`

func (s *Service) ownsServer(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, accountID, serverID string) error {
	var found bool
	err := q.QueryRow(ctx, `SELECT true FROM custom_mcp_servers WHERE id=$1 AND account_id=$2`, serverID, accountID).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// ListAgentAccess lists the Agents the owner may grant the server to.
func (s *Service) ListAgentAccess(ctx context.Context, accountID, serverID string) ([]AgentAccess, error) {
	if err := s.ownsServer(ctx, s.pool, accountID, serverID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT registration.actor_id,registration.agent_management_id,registration.tenant_id,agent.display_name,
		       coalesce(grant_row.status='active',false),coalesce(grant_row.revision,0)`+eligibleAgents+`
		ORDER BY agent.display_name COLLATE "C",registration.actor_id`, accountID, serverID, false)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	access := make([]AgentAccess, 0)
	for rows.Next() {
		var item AgentAccess
		if err := rows.Scan(&item.AgentActorID, &item.AgentManagementID, &item.TenantID,
			&item.AgentDisplayName, &item.Granted, &item.Revision); err != nil {
			return nil, err
		}
		access = append(access, item)
	}
	return access, rows.Err()
}

// SetAgentAccess grants or revokes one eligible Agent's access.
func (s *Service) SetAgentAccess(ctx context.Context, accountID, serverID, agentActorID string, granted bool) (AgentAccess, error) {
	if accountID == "" || serverID == "" || agentActorID == "" {
		return AgentAccess{}, ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AgentAccess{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`,
		"custom-mcp-grant:"+serverID+":"+agentActorID); err != nil {
		return AgentAccess{}, err
	}
	if err := s.ownsServer(ctx, tx, accountID, serverID); err != nil {
		return AgentAccess{}, err
	}
	var access AgentAccess
	var grantorID, status string
	var revision *int64
	err = tx.QueryRow(ctx, `
		SELECT registration.actor_id,registration.agent_management_id,registration.tenant_id,agent.display_name,
		       grantor.id,coalesce(grant_row.status,''),grant_row.revision`+eligibleAgents+`
		  AND registration.actor_id=$4
		FOR SHARE OF registration,grantor,agent`, accountID, serverID, granted, agentActorID).Scan(
		&access.AgentActorID, &access.AgentManagementID, &access.TenantID, &access.AgentDisplayName,
		&grantorID, &status, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentAccess{}, ErrNotFound
	} else if err != nil {
		return AgentAccess{}, err
	}
	access.Granted = granted
	if granted && status != "active" {
		// The Runtime takes at most MaxAgentServers; a grant past that would
		// show as on while the Agent never sees the server.
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM custom_mcp_agent_grants
			WHERE agent_actor_id=$1 AND tenant_id=$2 AND status='active'`,
			agentActorID, access.TenantID).Scan(&active); err != nil {
			return AgentAccess{}, err
		}
		if active >= MaxAgentServers {
			return AgentAccess{}, ErrAgentServerLimit
		}
	}
	switch {
	case revision == nil && !granted:
		return access, nil
	case revision == nil:
		access.Revision = 1
		_, err = tx.Exec(ctx, `
			INSERT INTO custom_mcp_agent_grants(server_id,agent_actor_id,tenant_id,granted_by_actor_id,status)
			VALUES($1,$2,$3,$4,'active')`, serverID, agentActorID, access.TenantID, grantorID)
	case (status == "active") == granted:
		access.Revision = *revision
	default:
		access.Revision = *revision + 1
		_, err = tx.Exec(ctx, `
			UPDATE custom_mcp_agent_grants
			SET status=CASE WHEN $3 THEN 'active' ELSE 'revoked' END,revision=$4,
			    granted_by_actor_id=CASE WHEN $3 THEN $5 ELSE granted_by_actor_id END,updated_at=now()
			WHERE server_id=$1 AND agent_actor_id=$2`, serverID, agentActorID, granted, access.Revision, grantorID)
	}
	if err != nil {
		return AgentAccess{}, mapDatabaseError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentAccess{}, err
	}
	return access, nil
}

// AgentServersInTx lists the servers granted to an Agent, by name. A name two
// owners both used gets the server id's tail so each stays addressable.
func (s *Service) AgentServersInTx(ctx context.Context, tx pgx.Tx, agentActorID, tenantID string) ([]AgentServer, error) {
	rows, err := tx.Query(ctx, `
		SELECT server.id,server.name,server.url,server.tools,server.revision
		FROM custom_mcp_agent_grants grant_row
		JOIN custom_mcp_servers server ON server.id=grant_row.server_id
		JOIN actors grantor ON grantor.id=grant_row.granted_by_actor_id AND grantor.account_id=server.account_id
		WHERE grant_row.agent_actor_id=$1 AND grant_row.tenant_id=$2 AND grant_row.status='active'
		ORDER BY server.name,server.id
		LIMIT $3`, agentActorID, tenantID, MaxAgentServers)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	servers := make([]AgentServer, 0)
	used := map[string]bool{}
	for rows.Next() {
		var server AgentServer
		var encoded []byte
		if err := rows.Scan(&server.ID, &server.Name, &server.URL, &encoded, &server.Revision); err != nil {
			return nil, err
		}
		var tools []Tool
		if err := json.Unmarshal(encoded, &tools); err != nil {
			return nil, err
		}
		server.ToolNames = make([]string, 0, len(tools))
		for _, tool := range tools {
			server.ToolNames = append(server.ToolNames, tool.Name)
		}
		if used[server.Name] {
			server.Name = dedupedName(server.Name, server.ID)
		}
		used[server.Name] = true
		servers = append(servers, server)
	}
	return servers, rows.Err()
}

func dedupedName(name, id string) string {
	tail := id
	if len(tail) > 8 {
		tail = tail[len(tail)-8:]
	}
	if len(name) > 32-len(tail)-1 {
		name = name[:32-len(tail)-1]
	}
	return name + "-" + tail
}

// Credential rechecks an active grant and returns the headers for one relayed
// request. ErrNotFound means no active grant; ErrConflict means the server
// changed after the Run read its resources.
func (s *Service) Credential(ctx context.Context, agentActorID, tenantID, serverID string, revision int64) (map[string]string, error) {
	var sealed []byte
	var current int64
	err := s.pool.QueryRow(ctx, `
		SELECT server.sealed_bearer_token,server.revision
		FROM custom_mcp_agent_grants grant_row
		JOIN custom_mcp_servers server ON server.id=grant_row.server_id
		JOIN actors grantor ON grantor.id=grant_row.granted_by_actor_id AND grantor.account_id=server.account_id
		JOIN agent_registrations registration
		  ON registration.actor_id=grant_row.agent_actor_id AND registration.tenant_id=grant_row.tenant_id
		 AND registration.status='active'
		WHERE grant_row.server_id=$1 AND grant_row.agent_actor_id=$2 AND grant_row.tenant_id=$3
		  AND grant_row.status='active'`, serverID, agentActorID, tenantID).Scan(&sealed, &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	if current != revision {
		return nil, ErrConflict
	}
	token, err := s.open(sealed)
	if err != nil {
		return nil, err
	}
	headers := bearerHeaders(token)
	if headers == nil {
		headers = map[string]string{}
	}
	return headers, nil
}

func (s *Service) seal(token *string) ([]byte, error) {
	if token == nil {
		return nil, nil
	}
	if *token == "" || len(*token) > 4096 {
		return nil, ErrInvalid
	}
	if s.box == nil {
		return nil, ErrTokenStorageUnavailable
	}
	return s.box.Seal([]byte(*token))
}

func (s *Service) open(sealed []byte) (*string, error) {
	if sealed == nil {
		return nil, nil
	}
	if s.box == nil {
		return nil, ErrTokenStorageUnavailable
	}
	plaintext, err := s.box.Open(sealed)
	if err != nil {
		return nil, err
	}
	token := string(plaintext)
	return &token, nil
}

func bearerHeaders(token *string) map[string]string {
	if token == nil {
		return nil
	}
	return map[string]string{"Authorization": "Bearer " + *token}
}

func mapDatabaseError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.Code {
	case "23505":
		return ErrConflict
	case "23503":
		return ErrNotFound
	}
	return err
}
