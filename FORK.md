# This fork

A personal fork of [simplexai-labs/linger](https://github.com/simplexai-labs/linger)
that adds two MCP features. It is built and installed on its owner's Mac; it is
not released.

## What it adds

- **Custom MCP servers.** An Account adds its own Streamable HTTP MCP servers
  (`http://` or `https://`) on the Connectors page and grants each to Agents.
  TeamHub checks a server and lists its tools before saving it, seals its
  Bearer token, and rechecks the grant before every call Agent Service relays.
  See `apps/teamhub/AGENTS.md` and `apps/node-services/src/agent/AGENTS.md`.
- **MCP pass-through.** `linger-computer mcp allow|revoke|show|list` lets an
  Agent's Claude and Codex Runs use the Computer user's own MCP servers and
  claude.ai connectors. It is off by default and only someone at the machine
  can change it. See the Personal instructions section of
  `apps/computer/local-daemon/README.md`.

## Fork-only behavior

- The custom MCP tables are idempotent DDL in
  `apps/teamhub/internal/platform/migrations/fork_schema.sql`, applied after
  goose on every `migrations.Up`. They never take a goose version, so an
  upstream migration can never share a number with the fork's and be skipped
  as already applied. Add further fork tables there, never under
  `apps/teamhub/migrations/`.
- The desktop updater's default feed is this fork's GitHub Releases, which
  publish no signed manifest, so an installed fork build never replaces itself
  with an upstream release.

## Syncing upstream

Rebase onto the newest upstream desktop release tag, then run the fast checks
for every app the rebase touched (see `AGENTS.md`):

```sh
git fetch origin --tags
git rebase desktop-v<x.y.z>
git push --force-with-lease fork feat/custom-mcp-connectors
```

## Building and installing the app

From the repository root, with Node 26.5, pnpm 11.7 and Go 1.26
(`GOTOOLCHAIN=go1.26.5` when the installed Go is newer). The build needs the
pinned native archives that `apps/desktop/distribution/darwin-arm64.json`
names in `~/.cache/linger-desktop`; an installed Linger.app carries them under
`Contents/Resources/app/dist/installer/native/`.

```sh
DESKTOP_VERSION=<x.y.z>-fork.<n> bash scripts/ci/desktop-release.sh compile darwin-arm64
cd apps/desktop
python3 packaging/mac/build_local_app.py --version <x.y.z>-fork.<n> \
  --identity "Developer ID Application: <name> (<team>)"
```

`build_local_app.py` writes `apps/desktop/out/Linger.app`, signed with the
keychain identity and no DMG or notarization. To install it:

1. Back up the database (`pg_dump` while Linger runs), then quit Linger and
   stop its local server with the installed app's
   `Contents/Resources/app/dist/installer/installer.js --stop --instance desktop --home ~/.simplexai`.
2. Copy `~/.simplexai/instances/desktop` and
   `~/Library/Application Support/Linger` while everything is stopped.
3. Replace `/Applications/Linger.app` with the build and open it. On first
   launch it upgrades the local server to the fork's source and migrates the
   database.

A build signed by a different team than the one installed loses its macOS
privacy grants once: Screen Recording, Accessibility and file access to
removable volumes have to be granted to the new build. Until file access is
granted, the app's login-shell probe can hang on a read and keep the Computer
offline.

To go back to upstream, restore the two folders and the database backup and
reinstall the official app; the fork's tables are harmless to it but the
upgrade already ran upstream's newer migrations.
