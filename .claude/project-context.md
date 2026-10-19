# Project Context

Use this file to give Claude Code and OpenCode the same repo-specific connection map.

## Read First

- List the first docs or files to inspect before making assumptions.

## Application Topology

- State the primary app components.
- State the main database type: MySQL, PostgreSQL, Supabase, Redis, etc.
- State the default local or deployment host/port names if known.

## Secrets And Connection Discovery

- State whether app secrets live in `.env.local`, Vault, or both.
- If Vault is used, list the relevant paths.
- If shared infrastructure Vault paths are relevant, point to them explicitly.

## Connection Rules

- Call out any traps, such as:
  - local compose uses MySQL but generic `.env.example` mentions Postgres
  - app-level `.env.example` files are more accurate than the repo root one
  - Supabase staging/production are selected by app-specific env vars

## Useful Files

- Add the specific docs, compose files, and env templates that explain the real topology.

## Detected By cfactory

- Project: msgtui
- Language: Go
- Package manager: go modules
- Install: `go mod download`
- Test: `go test ./...`
- Build: `go build ./...`
- Lint: `go vet ./...`

<!-- cfactory:knowledge:begin -->
## Knowledge Tools (managed by cfactory, do not edit between the markers)

Both Claude Code and OpenCode should use these before reading files blindly.

- **Orient first:** `kx brief <project>` (live summary: repos, read-first files, entry points, deps, deploys) and `kx where <path>` (repo, project, knowledge file, graph edges).
- **Search with kx, not grep, across `~/Sites`:** `kx search "<text>"`, `kx sym <Name>`, `kx refs <identifier>`, `kx file <path>` (outline), `kx deps <repo>`, `kx uses <library>`. Hits carry provenance labels; treat model-generated documents as hints, never as source.
- **Symbol-level work inside this repo:** the Serena MCP server (find_symbol, find_referencing_symbols, get_symbols_overview, replace_symbol_body, rename_symbol). Prefer it over whole-file reads for code navigation and refactors.
- **Before changing an API, schema, shared chart or event:** `/impact <change>` (or the `impact-analysis` skill). A graph edge is a candidate, not a confirmed impact.
- **Why something is built this way:** `~/.claude/knowledge/decisions/` and this repo's `docs/adr/`. Project facts: `~/.claude/knowledge/projects/<id>.md` (if present).
- **Pipeline agents** (analyst, architect, developer, reviewer, tester, researcher, reader, reporter) and the commands `/project`, `/impact`, `/deploy-trace`, `/learn`, `/adr` are available in Claude Code from `~/.claude`; in OpenCode after `cfactory sync-global`.
- **After real work:** run `/learn` so non-obvious facts, pitfalls and decisions are recorded once, tagged FACT / DECISION / ASSUMPTION, instead of being re-derived next session.
- **Environment state:** `cfactory status` (what is installed), `cfactory verify` (what is proven), `cfactory plan update --json` (what an update would change).
<!-- cfactory:knowledge:end -->
