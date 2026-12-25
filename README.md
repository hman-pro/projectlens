# ProjectLens

> [!NOTE]
> **This project is paused and archived (December 2026).** In a first test of 10 questions on a private, medium-sized codebase, a strong coding agent found the same facts with and without ProjectLens, and using ProjectLens cost slightly more. The test was small: one model, one run per question. The code stays here for reference and is not maintained.

**Local-first codebase intelligence for AI coding agents.**

ProjectLens indexes your Go, C#, and Python code, database schemas, git history, package summaries, embeddings, and captured project knowledge into Postgres, then serves it over [MCP](https://modelcontextprotocol.io). Claude, Codex, Cursor, and any other MCP-capable agent can ask grounded questions about the repo instead of re-reading files and rebuilding context every session.

ProjectLens works on a **workspace**: a named group of repositories, such as the services of one product. Each repository is indexed into its own Postgres schema, and an agent working in one repository can also ask about the others — "who else defines this type?", "how does the billing service handle refunds?". A single repository is simply a one-member workspace. You declare workspaces in `configs/workspaces.yaml`, by listing repositories or by pointing at a directory to discover them in.

Source stays on your machine. Agents talk to the ProjectLens MCP server, and the server answers from a local index. Public alpha ships no remote provider integrations — embeddings run on a local Ollama endpoint and package summarization is disabled by default.

## Install

| Binary | Install |
|---|---|
| CLI | `go install github.com/hman-pro/projectlens/cmd/lens@latest` |
| MCP server | `go install github.com/hman-pro/projectlens/cmd/lens-mcp@latest` |
| TUI | `go install github.com/hman-pro/projectlens/cmd/lens-tui@latest` |

The quick start below uses a local clone plus `make build` to get all three binaries consistently.

## Quick start

Requires Ollama, Postgres-capable Docker, Go 1.26+, and a C compiler (for the tree-sitter parsers in `lens`).

```bash
ollama pull qwen3-embedding:0.6b
make docker-up                                        # Postgres only
cp configs/workspaces.example.yaml configs/workspaces.yaml
make build
./bin/lens migrate
./bin/lens index-all
./bin/lens-mcp
```

The example registry declares one workspace, `projectlens`, whose only member is this checkout, so the commands above index ProjectLens itself. `lens-mcp` then serves it at `http://localhost:8484/projectlens/projectlens/mcp`.

To wire an agent, run this inside a member repository (here, the checkout):

```bash
./bin/lens agent install claude                       # or codex
```

To index your own repositories, add a workspace to `configs/workspaces.yaml` (or run `./bin/lens workspace init <name> --root <dir>`), then `./bin/lens index-all --workspace <name>`. Registry format, commands, and the MCP endpoints: [`docs/operations.md#workspaces`](docs/operations.md#workspaces).

Summarization is disabled by default. To enable it, edit `configs/index.yaml` (the index config the demo workspace uses):

```yaml
summarization:
  enabled: true
  provider: ollama
  model: qwen3-coder:30b
  endpoint: http://localhost:11434
```

This downloads ~19 GB and requires a strong machine.

## Start Here

| Need | Read |
|---|---|
| Set it up quickly | [Quick start](#quick-start) |
| Wire an agent into a target repo | [`docs/AGENT_SETUP.md`](docs/AGENT_SETUP.md) |
| Understand the architecture | [`docs/architecture.md`](docs/architecture.md) |
| Declare workspaces; run CLI, TUI, Docker, reports, or troubleshooting | [`docs/operations.md`](docs/operations.md) |
| Work on ProjectLens internals | [`CLAUDE.md`](CLAUDE.md), then [`docs/internals.md`](docs/internals.md) |

## Why it exists

AI assistants forget. Every new chat starts cold, so the agent has to grep, re-open files, infer call paths, and guess which conventions matter. On a large monorepo, that is slow, expensive, and easy to get wrong.

ProjectLens does the reading once and keeps the result queryable:

- Find symbols, packages, callers, callees, and interface implementations — in one repository or across a workspace.
- Trace which Go code reads or writes a database table.
- Search code semantically when the exact symbol name is unknown.
- Check index freshness before trusting an answer.
- Look up recent git history and files that tend to change together.
- Capture durable lessons during a session and surface them later.

## Status

Public alpha. APIs and on-disk schemas may break between tagged releases. `v0.1.0-alpha` introduced workspaces and broke the old project registry, CLI flags, and MCP URLs on purpose; see [`docs/operations.md#workspaces`](docs/operations.md#workspaces) to convert.
