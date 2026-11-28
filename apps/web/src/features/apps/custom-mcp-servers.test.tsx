import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { TeamHubRuntimeProvider } from "@/features/teamhub/teamhub-runtime";
import type { TeamHubCustomMcpServer } from "@/features/teamhub/teamhub-types";
import { createTestTeamHubRuntime } from "@/test/teamhub-test-runtime";

import { CustomMcpSection } from "./custom-mcp-servers";

const server: TeamHubCustomMcpServer = {
  id: "custom-mcp-1",
  name: "lookup",
  url: "http://192.168.1.20:8080/mcp",
  has_bearer_token: true,
  tools: [{ name: "find", description: "Find a thing" }],
  revision: 3,
  checked_at: "2026-11-28T10:00:00Z",
  created_at: "2026-11-28T10:00:00Z",
};

function mount(runtime: ReturnType<typeof createTestTeamHubRuntime>) {
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <TeamHubRuntimeProvider runtime={runtime}>
        <CustomMcpSection />
      </TeamHubRuntimeProvider>
    </QueryClientProvider>,
  );
}

describe("Custom MCP servers", () => {
  it("adds a server with a token and shows the error TeamHub returns", async () => {
    const runtime = createTestTeamHubRuntime();
    const create = vi
      .spyOn(runtime.client, "createCustomMcpServer")
      .mockRejectedValueOnce(new Error("The server did not answer"))
      .mockResolvedValueOnce(server);
    mount(runtime);
    await screen.findByText("No custom MCP servers yet.");
    fireEvent.click(screen.getByRole("button", { name: "Add server" }));
    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: "Lookup" },
    });
    fireEvent.change(screen.getByLabelText("Server URL"), {
      target: { value: "http://192.168.1.20:8080/mcp" },
    });
    fireEvent.change(screen.getByLabelText("Bearer token (optional)"), {
      target: { value: "secret" },
    });
    expect(screen.getByRole("alert")).toHaveTextContent(
      "the token is sent unencrypted",
    );
    fireEvent.click(screen.getByRole("button", { name: "Check and save" }));
    expect(await screen.findByText("The server did not answer")).toBeVisible();
    expect(create).toHaveBeenLastCalledWith({
      name: "lookup",
      url: "http://192.168.1.20:8080/mcp",
      bearer_token: "secret",
    });
    fireEvent.click(screen.getByRole("button", { name: "Check and save" }));
    await waitFor(() => expect(create).toHaveBeenCalledTimes(2));
    await waitFor(() =>
      expect(
        screen.queryByRole("button", { name: "Check and save" }),
      ).not.toBeInTheDocument(),
    );
  });

  it("lists a server, grants an Agent and removes the saved token", async () => {
    const runtime = createTestTeamHubRuntime();
    vi.spyOn(runtime.client, "listCustomMcpServers").mockResolvedValue({
      servers: [server],
      token_storage_available: true,
    });
    const agent = {
      agent_actor_id: "actor-anotherme-jenny",
      agent_management_id: "management-jenny",
      agent_display_name: "Jenny's AnotherMe",
      tenant_id: "tenant-northstar",
      granted: false,
      revision: 0,
    };
    vi.spyOn(
      runtime.client,
      "listCustomMcpServerAgentAccess",
    ).mockResolvedValue({ agents: [agent] });
    const grant = vi
      .spyOn(runtime.client, "setCustomMcpServerAgentAccess")
      .mockResolvedValue({ ...agent, granted: true, revision: 1 });
    const update = vi
      .spyOn(runtime.client, "updateCustomMcpServer")
      .mockResolvedValue({ ...server, has_bearer_token: false, revision: 4 });
    mount(runtime);
    fireEvent.click(
      await screen.findByRole("button", { name: "Manage lookup" }),
    );
    expect(screen.getByText("find")).toBeVisible();
    fireEvent.click(
      await screen.findByRole("switch", {
        name: "Let Jenny's AnotherMe use lookup",
      }),
    );
    await waitFor(() =>
      expect(grant).toHaveBeenCalledWith(
        "custom-mcp-1",
        "actor-anotherme-jenny",
        true,
      ),
    );
    fireEvent.click(screen.getByLabelText("Remove the saved token"));
    fireEvent.click(screen.getByRole("button", { name: "Check and save" }));
    await waitFor(() =>
      expect(update).toHaveBeenCalledWith("custom-mcp-1", {
        expected_revision: 3,
        clear_bearer_token: true,
      }),
    );
  });
});
