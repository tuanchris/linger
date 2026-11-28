package agentregistry

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	teamhubinternal "github.com/simplexai-labs/linger/contracts-go/teamhubinternal"
)

// EffectiveResourcesDigest folds the connected app capability and the apps the
// Agent may query into the Skill digest, so saving a Composio key or
// connecting an app changes it and the Agent Service rebuilds the next Run's
// instructions. With connected apps and no app account it stays the Skill
// digest.
func EffectiveResourcesDigest(skillDigest string, connectedApps bool, appKeys []string) string {
	if connectedApps && len(appKeys) == 0 {
		return skillDigest
	}
	text := skillDigest + "\nconnected_apps=false"
	if connectedApps {
		text = skillDigest + "\nconnected_app_keys=" + strings.Join(appKeys, ",")
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// CustomMcpServersDigest folds the granted custom MCP servers' ids and
// revisions into the digest, so granting, revoking or changing one gives the
// next Run new resources. Without servers it stays the same digest.
func CustomMcpServersDigest(digest string, servers []teamhubinternal.AgentCustomMcpServer) string {
	if len(servers) == 0 {
		return digest
	}
	var text strings.Builder
	text.WriteString(digest + "\ncustom_mcp_servers=")
	for _, server := range servers {
		text.WriteString(server.McpId + ":" + server.Name + ":" + strconv.FormatInt(server.Revision, 10) + ",")
	}
	sum := sha256.Sum256([]byte(text.String()))
	return hex.EncodeToString(sum[:])
}
