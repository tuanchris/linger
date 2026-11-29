-- Fork-only schema, applied after the goose migrations on every Up. It
-- stays outside goose's version sequence so an upstream migration can never
-- share its number and be skipped as already applied (see FORK.md); every
-- statement is idempotent for that reason.
--
-- Streamable HTTP MCP servers an Account adds on the Connectors page, and the
-- Agents its Human grants them to. The Bearer token is sealed with
-- TEAMHUB_SECRET_ENCRYPTION_KEY and never leaves TeamHub except as a header
-- Agent Service adds to one relayed request.
CREATE TABLE IF NOT EXISTS public.custom_mcp_servers (
    id text PRIMARY KEY,
    account_id text NOT NULL REFERENCES public.accounts(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9_-]{0,31}$'),
    url text NOT NULL CHECK (url ~ '^https?://' AND length(url) <= 2048),
    sealed_bearer_token bytea,
    tools jsonb NOT NULL CHECK (jsonb_typeof(tools) = 'array'),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision >= 1),
    checked_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    UNIQUE (account_id, name)
);

CREATE TABLE IF NOT EXISTS public.custom_mcp_agent_grants (
    server_id text NOT NULL REFERENCES public.custom_mcp_servers(id) ON DELETE CASCADE,
    agent_actor_id text NOT NULL REFERENCES public.actors(id) ON DELETE CASCADE,
    tenant_id text NOT NULL,
    granted_by_actor_id text NOT NULL REFERENCES public.actors(id) ON DELETE CASCADE,
    status text NOT NULL CHECK (status IN ('active', 'revoked')),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision >= 1),
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (server_id, agent_actor_id)
);

CREATE INDEX IF NOT EXISTS custom_mcp_agent_grants_active_agent_idx
    ON public.custom_mcp_agent_grants (agent_actor_id, tenant_id)
    WHERE status = 'active';
