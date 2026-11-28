import { PlugSocketIcon, PlusSignIcon } from "@hugeicons/core-free-icons";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useId, useState } from "react";

import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Icon } from "@/components/ui/icon";
import { ModalDialog } from "@/components/ui/modal-dialog";
import { Spinner } from "@/components/ui/spinner";
import { cn } from "@/lib/cn";
import { useTeamHubRuntime } from "@/features/teamhub/teamhub-runtime";
import type { TeamHubCustomMcpServer } from "@/features/teamhub/teamhub-types";
import { commonMessages } from "@/i18n/common.messages";
import { useT } from "@/i18n/use-translation";

import {
  customMcpAgentAccessQueryOptions,
  customMcpServersQueryKey,
  customMcpServersQueryOptions,
} from "./connected-apps-queries";
import { connectorMessages as m } from "./connectors.messages";

const GRID_CLASS = "grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3";
const HEADING_ID = "connector-group-custom-mcp";

interface CustomMcpSectionProps {
  className?: string;
}

/**
 * The Account's own Streamable HTTP MCP servers. TeamHub checks a server
 * and lists its tools when it is saved; an Agent uses it only once granted.
 */
export function CustomMcpSection({
  className,
}: CustomMcpSectionProps): React.JSX.Element {
  const { client } = useTeamHubRuntime();
  const t = useT();
  const servers = useQuery(customMcpServersQueryOptions(client));
  // "new" opens the add dialog; a server opens its manage dialog.
  const [open, setOpen] = useState<TeamHubCustomMcpServer | "new" | null>(null);
  const list = servers.data?.servers ?? [];

  return (
    <section aria-labelledby={HEADING_ID} className={className}>
      <div className="mb-2.5 flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h2
            className="text-[14px] font-medium text-muted-foreground"
            id={HEADING_ID}
          >
            {t(m.customMcpHeading)}
          </h2>
          <p className="mt-0.5 text-xs text-muted-foreground">
            {t(m.customMcpDescription)}
          </p>
        </div>
        <Button
          className="shrink-0 px-2.5"
          disabled={!servers.data}
          onClick={() => setOpen("new")}
          size="compact"
        >
          <Icon icon={PlusSignIcon} size={14} />
          {t(m.customMcpAdd)}
        </Button>
      </div>
      {servers.isPending ? (
        <p className="py-4 text-sm text-muted-foreground" role="status">
          <Spinner size={14} />
        </p>
      ) : servers.error ? (
        <p className="py-4 text-sm text-app-danger" role="alert">
          {servers.error.message}
        </p>
      ) : list.length === 0 ? (
        <p className="py-4 text-sm text-muted-foreground">
          {t(m.customMcpEmpty)}
        </p>
      ) : (
        <div className={GRID_CLASS}>
          {list.map((server) => (
            <button
              aria-label={t(m.customMcpManage, { name: server.name })}
              className="flex min-w-0 items-center gap-3 rounded-xl px-4 py-3 text-left transition-colors duration-150 hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring motion-reduce:transition-none"
              key={server.id}
              onClick={() => setOpen(server)}
              type="button"
            >
              <span className="flex size-10 shrink-0 items-center justify-center text-foreground">
                <Icon icon={PlugSocketIcon} size={20} />
              </span>
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm font-medium text-foreground">
                  {server.name}
                </span>
                <span
                  className="mt-0.5 block truncate text-xs text-muted-foreground"
                  title={server.url}
                >
                  {t(m.customMcpToolCount, { count: server.tools.length })}
                  {server.has_bearer_token
                    ? ` · ${t(m.customMcpTokenSaved)}`
                    : ""}
                </span>
              </span>
            </button>
          ))}
        </div>
      )}
      {open && servers.data ? (
        <CustomMcpDialog
          onClose={() => setOpen(null)}
          server={open === "new" ? undefined : open}
          tokenStorageAvailable={servers.data.token_storage_available}
        />
      ) : null}
    </section>
  );
}

interface CustomMcpDialogProps {
  onClose: () => void;
  server?: TeamHubCustomMcpServer;
  tokenStorageAvailable: boolean;
}

function CustomMcpDialog({
  onClose,
  server,
  tokenStorageAvailable,
}: CustomMcpDialogProps): React.JSX.Element {
  const { client } = useTeamHubRuntime();
  const queryClient = useQueryClient();
  const t = useT();
  const formId = useId();
  const [name, setName] = useState(server?.name ?? "");
  const [url, setUrl] = useState(server?.url ?? "");
  const [token, setToken] = useState("");
  const [clearToken, setClearToken] = useState(false);
  // Only the list: a deleted server's grants must not be read again.
  const refresh = () =>
    queryClient.invalidateQueries({
      exact: true,
      queryKey: customMcpServersQueryKey(),
    });
  const save = useMutation({
    mutationFn: () => {
      const bearer = token.trim() ? token.trim() : undefined;
      if (!server)
        return client.createCustomMcpServer({
          name: name.trim(),
          url: url.trim(),
          ...(bearer ? { bearer_token: bearer } : {}),
        });
      return client.updateCustomMcpServer(server.id, {
        expected_revision: server.revision,
        ...(name.trim() !== server.name ? { name: name.trim() } : {}),
        ...(url.trim() !== server.url ? { url: url.trim() } : {}),
        ...(bearer ? { bearer_token: bearer } : {}),
        ...(clearToken && !bearer ? { clear_bearer_token: true } : {}),
      });
    },
    onSuccess: async () => {
      await refresh();
      onClose();
    },
  });
  const remove = useMutation({
    mutationFn: () => client.deleteCustomMcpServer(server?.id ?? ""),
    onSuccess: async () => {
      await refresh();
      onClose();
    },
  });
  const sendsTokenInClear =
    url.trim().startsWith("http://") &&
    (token.trim() !== "" || (Boolean(server?.has_bearer_token) && !clearToken));

  return (
    <ModalDialog
      footer={
        <>
          {server ? (
            <Button
              className="mr-auto"
              data-voice-risk="never"
              disabled={remove.isPending || save.isPending}
              onClick={() => remove.mutate()}
              tone="danger"
            >
              {t(m.customMcpDelete)}
            </Button>
          ) : null}
          <Button onClick={onClose}>{t(commonMessages.cancel)}</Button>
          <Button
            disabled={!name.trim() || !url.trim() || save.isPending}
            form={formId}
            tone="primary"
            type="submit"
          >
            {save.isPending ? t(m.customMcpSaving) : t(m.customMcpSave)}
          </Button>
        </>
      }
      onClose={onClose}
      size="md"
      title={server ? t(m.customMcpEditTitle) : t(m.customMcpAddTitle)}
    >
      <div className="px-5 py-4">
        <form
          className="flex flex-col gap-4"
          id={formId}
          onSubmit={(event) => {
            event.preventDefault();
            if (!save.isPending) save.mutate();
          }}
        >
          <Field
            autoComplete="off"
            data-autofocus=""
            hint={t(m.customMcpNameHint)}
            label={t(m.customMcpName)}
            maxLength={32}
            onChange={(event) => setName(event.target.value.toLowerCase())}
            pattern="[a-z0-9][a-z0-9_\-]*"
            spellCheck={false}
            value={name}
          />
          <Field
            autoComplete="off"
            hint={t(m.customMcpUrlHint)}
            inputClassName="font-mono"
            label={t(m.customMcpUrl)}
            onChange={(event) => setUrl(event.target.value)}
            placeholder="https://mcp.example.com/mcp"
            spellCheck={false}
            type="url"
            value={url}
          />
          {tokenStorageAvailable ? (
            <Field
              autoComplete="off"
              hint={
                server?.has_bearer_token ? t(m.customMcpTokenKeep) : undefined
              }
              inputClassName="font-mono"
              label={t(m.customMcpToken)}
              onChange={(event) => setToken(event.target.value)}
              spellCheck={false}
              type="password"
              value={token}
            />
          ) : (
            <p className="text-xs text-muted-foreground">
              {t(m.customMcpTokenStorageUnavailable)}
            </p>
          )}
          {server?.has_bearer_token && !token.trim() ? (
            <label className="flex items-center gap-2 text-sm text-foreground">
              <input
                checked={clearToken}
                className="size-4 accent-[var(--primary)] focus-visible:ring-2 focus-visible:ring-ring"
                onChange={(event) => setClearToken(event.target.checked)}
                type="checkbox"
              />
              {t(m.customMcpRemoveToken)}
            </label>
          ) : null}
          {sendsTokenInClear ? (
            <p className="text-xs text-app-danger" role="alert">
              {t(m.customMcpHttpWarning)}
            </p>
          ) : null}
          {save.error || remove.error ? (
            <p className="text-sm text-app-danger" role="alert">
              {(save.error ?? remove.error)?.message ??
                t(save.error ? m.customMcpSaveFailed : m.customMcpDeleteFailed)}
            </p>
          ) : null}
        </form>
        {server ? (
          <>
            <h3 className="mt-6 mb-2 text-sm font-medium text-foreground">
              {t(m.customMcpTools)}
            </h3>
            <ul className="flex flex-col gap-1.5">
              {server.tools.map((tool) => (
                <li className="text-xs" key={tool.name}>
                  <span className="font-mono text-foreground">{tool.name}</span>
                  {tool.description ? (
                    <span className="text-muted-foreground">
                      {" "}
                      · {tool.description}
                    </span>
                  ) : null}
                </li>
              ))}
            </ul>
            <CustomMcpAgentAccess server={server} />
          </>
        ) : null}
      </div>
    </ModalDialog>
  );
}

interface CustomMcpAgentAccessProps {
  server: TeamHubCustomMcpServer;
}

function CustomMcpAgentAccess({
  server,
}: CustomMcpAgentAccessProps): React.JSX.Element {
  const { client } = useTeamHubRuntime();
  const queryClient = useQueryClient();
  const t = useT();
  const options = customMcpAgentAccessQueryOptions(client, server.id);
  const access = useQuery(options);
  const update = useMutation({
    mutationFn: (input: { agentActorId: string; granted: boolean }) =>
      client.setCustomMcpServerAgentAccess(
        server.id,
        input.agentActorId,
        input.granted,
      ),
    onSettled: () =>
      queryClient.invalidateQueries({ queryKey: options.queryKey }),
  });

  return (
    <>
      <h3 className="mt-6 mb-2 text-sm font-medium text-foreground">
        {t(m.customMcpAgents)}
      </h3>
      {access.isPending ? (
        <Spinner size={14} />
      ) : access.error ? (
        <p className="text-xs text-app-danger" role="alert">
          {t(m.customMcpAgentsUnavailable)}
        </p>
      ) : access.data.agents.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          {t(m.customMcpNoAgents)}
        </p>
      ) : (
        <ul className="flex flex-col gap-1">
          {access.data.agents.map((agent) => {
            const pending =
              update.isPending &&
              update.variables.agentActorId === agent.agent_actor_id;
            const granted = pending ? update.variables.granted : agent.granted;
            return (
              <li key={agent.agent_actor_id}>
                <label
                  className={cn(
                    "flex min-h-8 items-center justify-between gap-3 text-sm text-foreground",
                    pending && "opacity-70",
                  )}
                >
                  <span className="min-w-0 truncate">
                    {agent.agent_display_name}
                  </span>
                  <input
                    aria-label={t(m.customMcpAgentAccessFor, {
                      agent: agent.agent_display_name,
                      name: server.name,
                    })}
                    checked={granted}
                    className="agent-connector-switch"
                    disabled={pending}
                    onChange={(event) =>
                      update.mutate({
                        agentActorId: agent.agent_actor_id,
                        granted: event.target.checked,
                      })
                    }
                    role="switch"
                    type="checkbox"
                  />
                </label>
              </li>
            );
          })}
        </ul>
      )}
      {update.error ? (
        <p className="mt-1 text-xs text-app-danger" role="alert">
          {update.error.message}
        </p>
      ) : null}
    </>
  );
}
