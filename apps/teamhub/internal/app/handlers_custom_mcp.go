package app

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/agentregistry"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/custommcp"
	teamhubinternal "github.com/simplexai-labs/linger/contracts-go/teamhubinternal"
	httpapi "github.com/simplexai-labs/linger/contracts-go/teamhubpublic"
)

func (a *App) listCustomMcpServers(c *gin.Context) {
	if a.customMcpUnavailable(c) {
		return
	}
	servers, err := a.customMCP.List(c.Request.Context(), currentPrincipal(c).Session.AccountID)
	if a.writeCustomMcpError(c, "list custom MCP servers", err) {
		return
	}
	response := httpapi.CustomMcpServerList{
		Servers:               make([]httpapi.CustomMcpServer, 0, len(servers)),
		TokenStorageAvailable: a.customMCP.TokenStorageAvailable(),
	}
	for _, server := range servers {
		response.Servers = append(response.Servers, customMcpServerModel(server))
	}
	c.JSON(http.StatusOK, response)
}

func (a *App) createCustomMcpServer(c *gin.Context) {
	if a.customMcpUnavailable(c) {
		return
	}
	var request httpapi.CreateCustomMcpServerRequest
	if decodeJSON(c, &request) != nil {
		a.writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "Custom MCP server request is invalid")
		return
	}
	server, err := a.customMCP.Create(c.Request.Context(), currentPrincipal(c).Session.AccountID,
		request.Name, request.Url, request.BearerToken)
	if a.writeCustomMcpError(c, "create custom MCP server", err) {
		return
	}
	c.JSON(http.StatusCreated, customMcpServerModel(server))
}

func (a *App) updateCustomMcpServer(c *gin.Context) {
	if a.customMcpUnavailable(c) {
		return
	}
	var request httpapi.UpdateCustomMcpServerRequest
	if decodeJSON(c, &request) != nil {
		a.writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "Custom MCP server request is invalid")
		return
	}
	server, err := a.customMCP.Update(c.Request.Context(), currentPrincipal(c).Session.AccountID,
		c.Param("customMcpServerId"), request.ExpectedRevision, request.Name, request.Url,
		request.BearerToken, request.ClearBearerToken != nil && *request.ClearBearerToken)
	if a.writeCustomMcpError(c, "update custom MCP server", err) {
		return
	}
	c.JSON(http.StatusOK, customMcpServerModel(server))
}

func (a *App) deleteCustomMcpServer(c *gin.Context) {
	if a.customMcpUnavailable(c) {
		return
	}
	err := a.customMCP.Delete(c.Request.Context(), currentPrincipal(c).Session.AccountID, c.Param("customMcpServerId"))
	if a.writeCustomMcpError(c, "delete custom MCP server", err) {
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *App) listCustomMcpServerAgentAccess(c *gin.Context) {
	if a.customMcpUnavailable(c) {
		return
	}
	access, err := a.customMCP.ListAgentAccess(c.Request.Context(), currentPrincipal(c).Session.AccountID, c.Param("customMcpServerId"))
	if a.writeCustomMcpError(c, "list custom MCP server Agent grants", err) {
		return
	}
	response := httpapi.ExternalConnectionAgentAccessList{Agents: make([]httpapi.ExternalConnectionAgentAccess, 0, len(access))}
	for _, item := range access {
		response.Agents = append(response.Agents, customMcpAgentAccessModel(item))
	}
	c.JSON(http.StatusOK, response)
}

func (a *App) setCustomMcpServerAgentAccess(c *gin.Context) {
	if a.customMcpUnavailable(c) {
		return
	}
	var request httpapi.SetExternalConnectionAgentAccessRequest
	if decodeJSON(c, &request) != nil {
		a.writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "Custom MCP server Agent grant request is invalid")
		return
	}
	access, err := a.customMCP.SetAgentAccess(c.Request.Context(), currentPrincipal(c).Session.AccountID,
		c.Param("customMcpServerId"), c.Param("agentActorId"), request.Granted)
	if a.writeCustomMcpError(c, "set custom MCP server Agent grant", err) {
		return
	}
	c.JSON(http.StatusOK, customMcpAgentAccessModel(access))
}

// issueAgentCustomMcpCredential serves Agent Service before each request it
// relays, so a revoked grant or deleted server stops the next call. The
// headers are never logged.
func (a *App) issueAgentCustomMcpCredential(c *gin.Context) {
	if a.customMcpUnavailable(c) {
		return
	}
	var request teamhubinternal.AgentCustomMcpCredentialRequest
	if decodeJSON(c, &request) != nil || request.Revision < 1 {
		a.writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "Custom MCP credential request is invalid")
		return
	}
	ctx := c.Request.Context()
	actorID, tenantID, err := a.agents.ResourceIdentity(ctx, c.Param("agentId"))
	switch {
	case errors.Is(err, agentregistry.ErrAgentResourceForbidden):
		a.writeError(c, http.StatusForbidden, "FORBIDDEN", "Agent resource identity is invalid")
		return
	case a.notFoundOrError(c, "resolve active Agent resource identity", err):
		return
	}
	headers, err := a.customMCP.Credential(ctx, actorID, tenantID, c.Param("customMcpServerId"), request.Revision)
	if a.writeCustomMcpError(c, "issue custom MCP credential", err) {
		return
	}
	c.JSON(http.StatusOK, teamhubinternal.AgentCustomMcpCredential{Headers: headers})
}

func (a *App) customMcpUnavailable(c *gin.Context) bool {
	if a.customMCP != nil {
		return false
	}
	a.writeError(c, http.StatusServiceUnavailable, "CUSTOM_MCP_UNAVAILABLE", "Custom MCP servers are unavailable")
	return true
}

func (a *App) writeCustomMcpError(c *gin.Context, action string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, custommcp.ErrInvalid):
		a.writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "Custom MCP server name or URL is invalid")
	case errors.Is(err, custommcp.ErrUnreachable):
		a.writeError(c, http.StatusBadRequest, "CUSTOM_MCP_UNREACHABLE", "The server did not answer as a Streamable HTTP MCP server with tools: "+err.Error())
	case errors.Is(err, custommcp.ErrNotFound):
		a.writeError(c, http.StatusNotFound, "NOT_FOUND", "resource was not found")
	case errors.Is(err, custommcp.ErrAgentServerLimit):
		a.writeError(c, http.StatusConflict, "CUSTOM_MCP_AGENT_LIMIT", fmt.Sprintf("An Agent can use at most %d custom MCP servers", custommcp.MaxAgentServers))
	case errors.Is(err, custommcp.ErrConflict):
		a.writeError(c, http.StatusConflict, "CONFLICT", "The name is taken or the server changed; reload and try again")
	case errors.Is(err, custommcp.ErrTokenStorageUnavailable):
		a.writeError(c, http.StatusServiceUnavailable, "TOKEN_STORAGE_UNAVAILABLE", "This deployment cannot store a token; set TEAMHUB_SECRET_ENCRYPTION_KEY")
	default:
		a.internalError(c, action, err)
	}
	return true
}

func customMcpServerModel(server custommcp.Server) httpapi.CustomMcpServer {
	tools := make([]httpapi.CustomMcpTool, 0, len(server.Tools))
	for _, tool := range server.Tools {
		tools = append(tools, httpapi.CustomMcpTool{Name: tool.Name, Description: tool.Description})
	}
	return httpapi.CustomMcpServer{
		Id: server.ID, Name: server.Name, Url: server.URL, HasBearerToken: server.HasBearerToken,
		Tools: tools, Revision: server.Revision, CheckedAt: server.CheckedAt, CreatedAt: server.CreatedAt,
	}
}

func customMcpAgentAccessModel(access custommcp.AgentAccess) httpapi.ExternalConnectionAgentAccess {
	return httpapi.ExternalConnectionAgentAccess{
		AgentActorId: access.AgentActorID, AgentManagementId: access.AgentManagementID,
		AgentDisplayName: access.AgentDisplayName, TenantId: access.TenantID,
		Granted: access.Granted, Revision: access.Revision,
	}
}
