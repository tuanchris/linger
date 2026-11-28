import { createServer, type Server } from "node:http";
import { once } from "node:events";

import { afterEach, describe, expect, it, vi } from "vitest";

import { LocalMcpRelay } from "../../../src/agent/runner-gateway/local-mcp-relay.js";
import { customMcpRelayServers } from "../../../src/agent/executor/local-backend.js";
import { parseAgentEffectiveResources } from "../../../src/agent/executor/teamhub-context-resolvers.js";
import type { AgentLogger } from "../../../src/agent/observability/agent-log.js";

const servers: Server[] = [];

afterEach(async () => {
  await Promise.all(
    servers
      .splice(0)
      .map(
        (server) =>
          new Promise<void>((resolve) => server.close(() => resolve())),
      ),
  );
  vi.restoreAllMocks();
});

const logger: AgentLogger = { log: vi.fn(), child: () => logger };

/** An upstream MCP server that records the Authorization header it gets. */
const startUpstream = async () => {
  const authorizations: (string | undefined)[] = [];
  const upstream = createServer((request, response) => {
    authorizations.push(request.headers.authorization);
    const chunks: Buffer[] = [];
    request.on("data", (chunk: Buffer) => chunks.push(chunk));
    request.on("end", () => {
      const payload = JSON.parse(Buffer.concat(chunks).toString("utf8")) as {
        readonly id?: number;
      };
      response.setHeader("content-type", "application/json");
      response.end(
        JSON.stringify({
          jsonrpc: "2.0",
          id: payload.id,
          result: { tools: [{ name: "lookup", inputSchema: {} }] },
        }),
      );
    });
  });
  upstream.listen(0, "127.0.0.1");
  await once(upstream, "listening");
  servers.push(upstream);
  const address = upstream.address();
  if (!address || typeof address === "string") throw new Error("No address");
  return { url: `http://127.0.0.1:${address.port}/mcp`, authorizations };
};

const run = {
  computerId: "computer-1",
  tenantId: "tenant-1",
  agentId: "agent-1",
  executionRunRef: "run-custom",
  workspaceGrantId: "workspace-1",
  runnerRevision: 1,
  executionContextKey: "context-1",
  runtimeInstanceId: "runtime-1",
  viewDigest: "a".repeat(64),
};

const relayRequest = (token: string, body: unknown): Request =>
  new Request("http://agent.test/v1/local-mcp-relay/relay", {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "x-linger-operation-id": "operation-1",
      "x-linger-execution-lease-id": "lease-1",
    },
    body: JSON.stringify(body),
  });

const newRelay = () =>
  new LocalMcpRelay({
    publicOrigin: "https://agent.test",
    authorizer: { authorizeLocalMcpRelay() {} },
    auditLog: logger,
  });

const call = (id: number) => ({
  jsonrpc: "2.0",
  id,
  method: "tools/call",
  params: { name: "lookup", arguments: {} },
});

describe("custom MCP servers on the Local MCP Relay", () => {
  it("asks TeamHub for the headers before each request and stops once access is revoked", async () => {
    const upstream = await startUpstream();
    let granted = true;
    const credentialRequests: { url: string; body: string }[] = [];
    const teamhubFetch = vi.fn(
      async (url: string | URL | Request, init?: RequestInit) => {
        credentialRequests.push({
          url: url instanceof Request ? url.url : url.toString(),
          body: typeof init?.body === "string" ? init.body : "",
        });
        return granted
          ? Response.json({
              headers: { Authorization: "Bearer upstream-secret" },
            })
          : new Response(null, { status: 404 });
      },
    );
    const relayServers = customMcpRelayServers(
      "agent-management-1",
      [
        {
          mcpId: "custom_mcp_server_1",
          name: "lookup",
          url: upstream.url,
          toolNames: ["lookup"],
          revision: 3,
        },
      ],
      { baseUrl: "https://teamhub.test", serviceToken: "service-token" },
      logger,
      teamhubFetch,
    );
    const relay = newRelay();
    const [descriptor] = relay.register({
      run,
      expiresAt: new Date(Date.now() + 60_000).toISOString(),
      servers: relayServers,
    });
    if (!descriptor) throw new Error("No descriptor");
    const relayId = new URL(descriptor.relay_url).pathname.split("/").at(-1)!;

    const first = await relay.handle(
      relayId,
      relayRequest(descriptor.relay_token, call(1)),
    );
    expect(first.status).toBe(200);
    await first.text();
    expect(upstream.authorizations).toEqual(["Bearer upstream-secret"]);
    expect(credentialRequests).toEqual([
      {
        url: "https://teamhub.test/v0/agents/agent-management-1/custom-mcp-servers/custom_mcp_server_1/credentials",
        body: JSON.stringify({ revision: 3 }),
      },
    ]);

    granted = false;
    const revoked = await relay.handle(
      relayId,
      relayRequest(descriptor.relay_token, call(2)),
    );
    expect(revoked.status).toBe(403);
    expect(upstream.authorizations).toHaveLength(1);
    await relay.close();
  });

  it("answers the catalog of an unreachable server with no tools but still fails its tool calls", async () => {
    const relay = newRelay();
    const [descriptor] = relay.register({
      run,
      expiresAt: new Date(Date.now() + 60_000).toISOString(),
      servers: [
        {
          name: "down",
          url: "http://127.0.0.1:9/mcp",
          toolNames: ["lookup"],
          emptyCatalogWhenUnavailable: true,
        },
      ],
    });
    if (!descriptor) throw new Error("No descriptor");
    const relayId = new URL(descriptor.relay_url).pathname.split("/").at(-1)!;

    const initialize = await relay.handle(
      relayId,
      relayRequest(descriptor.relay_token, {
        jsonrpc: "2.0",
        id: 1,
        method: "initialize",
        params: { protocolVersion: "2025-03-26" },
      }),
    );
    expect(initialize.status).toBe(200);
    expect(await initialize.json()).toMatchObject({
      id: 1,
      result: { protocolVersion: "2025-03-26", capabilities: { tools: {} } },
    });
    const list = await relay.handle(
      relayId,
      relayRequest(descriptor.relay_token, {
        jsonrpc: "2.0",
        id: "list",
        method: "tools/list",
      }),
    );
    expect(await list.json()).toEqual({
      jsonrpc: "2.0",
      id: "list",
      result: { tools: [] },
    });
    const toolCall = await relay.handle(
      relayId,
      relayRequest(descriptor.relay_token, call(3)),
    );
    expect(toolCall.status).toBe(502);
    await relay.close();
  });

  it("refuses a handshake whose Run was revoked while TeamHub was asked", async () => {
    const relay = newRelay();
    let release: (() => void) | undefined;
    const [descriptor] = relay.register({
      run,
      expiresAt: new Date(Date.now() + 60_000).toISOString(),
      servers: [
        {
          name: "slow",
          url: "http://127.0.0.1:9/mcp",
          toolNames: ["lookup"],
          emptyCatalogWhenUnavailable: true,
          resolveHeaders: (signal) =>
            new Promise((_, reject) => {
              release = () => reject(new Error("unreachable"));
              signal.addEventListener("abort", () => reject(signal.reason));
            }),
        },
      ],
    });
    if (!descriptor) throw new Error("No descriptor");
    const relayId = new URL(descriptor.relay_url).pathname.split("/").at(-1)!;
    const pending = relay.handle(
      relayId,
      relayRequest(descriptor.relay_token, {
        jsonrpc: "2.0",
        id: 1,
        method: "tools/list",
      }),
    );
    await vi.waitFor(() => expect(release).toBeDefined());
    relay.revoke(run);
    release?.();
    expect((await pending).status).toBe(403);
    await relay.close();
  });

  it("relays nothing without TeamHub configuration", () => {
    expect(
      customMcpRelayServers(
        "agent-1",
        [
          {
            mcpId: "m1",
            name: "lookup",
            url: "http://x.test/mcp",
            toolNames: [],
            revision: 1,
          },
        ],
        undefined,
        logger,
      ),
    ).toEqual([]);
  });

  it("parses granted servers and treats an omitted field as none", () => {
    const base = {
      effective_sha256: "a".repeat(64),
      skills: [],
      connected_apps: false,
      connected_app_keys: [],
      connectable_app_keys: [],
    };
    expect(parseAgentEffectiveResources(base).customMcpServers).toEqual([]);
    expect(
      parseAgentEffectiveResources({
        ...base,
        custom_mcp_servers: [
          {
            mcp_id: "m1",
            name: "lookup",
            url: "http://localhost:8080/mcp",
            tool_names: ["a"],
            revision: 2,
          },
        ],
      }).customMcpServers,
    ).toEqual([
      {
        mcpId: "m1",
        name: "lookup",
        url: "http://localhost:8080/mcp",
        toolNames: ["a"],
        revision: 2,
      },
    ]);
    expect(() =>
      parseAgentEffectiveResources({
        ...base,
        custom_mcp_servers: [
          {
            mcp_id: "m1",
            name: "Bad Name",
            url: "ftp://x",
            tool_names: [],
            revision: 0,
          },
        ],
      }),
    ).toThrow(TypeError);
  });
});
