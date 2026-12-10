# ProjectLens Constitution

These are the gates a Spec Kit plan must pass. The detail and history behind each rule live in
[`AGENTS.md`](../../AGENTS.md); when the two disagree, this file is fixed to match `AGENTS.md`.

## Core Principles

### I. Read-Only Target Repository

- Indexers MUST only read the target repository and MUST write only to ProjectLens storage.
- The one exception is `lens agent`, which MAY write agent wiring into the target repo, and that
  wiring MUST stay personal and invisible to git (excluded, never tracked).

Rationale: users point ProjectLens at codebases they own; a tool that edits them loses that trust.

### II. Operator-Chosen Models, Injected Providers

- Model stages (embeddings, summarization, HTTP link decisions) MAY run by default. Defaults MUST
  point at the operator's own model service (Ollama on `localhost`), and the public build MUST NOT
  ship a hosted, third-party provider integration enabled by default.
- Code and documents MAY be sent only to an open-weight model on an endpoint the operator
  configures (local, or a host the operator controls), or to a coding agent the operator already
  uses on that code. Nothing else may receive them.
- Before anything is sent, secrets MUST be stripped: secret-looking configuration values dropped,
  URL credentials and query strings removed, token-like strings masked
  (`docs/2026-05-21-privacy-egress-and-redaction-lessons.md`). Only files tracked by version
  control are read for configuration.
- Embedding, summarization and decider providers MUST be config-driven and constructor-injected,
  so tests can replace them; each endpoint MUST be configurable on its own.
- A feature that adds a new kind of egress MUST extend the privacy design doc in the same PR.
- Credentials MUST NOT be stored in plaintext: not in config files, the repo, or settings files.
  They MUST live in the OS keyring (macOS Keychain; gnome-keyring via `secret-tool` on Linux),
  be referenced indirectly, and be exposed only to the process that needs them.

Rationale: models are how this project earns its keep, so model stages run by default; indexed
code and documents are still sensitive, and leaks happen through defaults and stray tokens, so
egress is limited to endpoints the operator chose, after redaction.

### III. Typed Graph, Not Flat RAG

- Code, history, knowledge, and documents MUST be typed nodes and edges. An edge produced by a
  member's own index run MUST live in that member's polymorphic `edges` table.
- A link produced by a workspace step, which reads every member's stored facts (cross-member links,
  and a member's links to itself found by the same step), MUST live in a typed table in that
  workspace's catalog. It MUST name each end by a stable identity (member plus symbol or route),
  never by a row id, and MUST be derived from facts stored in the members, never from a fresh read
  of a member's checkout.
- Every edge, in a member or in the catalog, MUST carry `provenance` and `confidence_class`; a new
  producer MUST extend their CHECK constraints in the same migration.
- New sources MUST enrich the graph through typed links and MUST NOT replace it with a flat
  text-chunk store.

Rationale: typed structure is what lets agents answer impact and data-flow questions that
similarity search cannot. Members are indexed, re-indexed, and removed one at a time, so no member
can own an edge whose other end belongs to another member; the catalog can. A workspace step
writes its whole link set at once, so its links to the same member stay with the rest of that set.

### IV. Test-First

- Behavior changes MUST start with a failing test, then the code that makes it pass.
- A bug fix MUST include a test that fails without the fix.
- Integration tests MUST use `//go:build integration`; live provider tests MUST skip when their
  environment variables are unset.
- Integration tests get their database from `internal/testdb` (a scratch schema per test, dropped at
  the end); never the `public` schema or a hardcoded DSN.

Rationale: a test written after the code tends to confirm the code rather than the requirement.

### V. Append-Only, Safe Storage

- Schema migrations MUST be append-only history, unless a migration is still local and is being
  revised on purpose.
- Storage schema names MUST pass `projects.ValidateStorageSchema` and be quoted with
  `pgx.Identifier{}.Sanitize()`; an unvetted name MUST NOT be spliced into SQL.
- Batch inserts MUST respect Postgres parameter limits.

Rationale: rewriting applied migrations breaks existing databases, and schema names are an
injection surface.

### VI. One Canonical Home Per Topic

- Each user-visible change MUST update its owning doc (the Documentation Layout table in
  `AGENTS.md`) in the same PR.
- Other docs SHOULD link to the owning doc rather than copy its content.

Rationale: duplicated docs drift apart, and readers cannot tell which copy is right.

### VII. Simplicity

- Code MUST live in internal packages; the repo exposes no public Go API.
- Code MUST NOT use global state; dependencies MUST be passed explicitly.
- Errors MUST be wrapped with context (`fmt.Errorf("context: %w", err)`).
- The TUI MUST launch CLI jobs rather than duplicate indexer behavior.
- Complexity beyond these rules MUST be justified in the plan's Complexity Tracking table.

Rationale: a small team maintains this; every extra layer costs more than it first appears to.

### VIII. Agent-Facing Contracts

- These are contracts: MCP tool names and payloads (`internal/mcpserver/tools.go`), `lens` CLI
  `--json` keys and exit codes, and the agent skills under `agent/skills/`.
- A change to a contract MUST be backward compatible, or be a deliberate break that updates
  `docs/operations.md`, `agent/skills/use-projectlens/SKILL.md`, and (where it applies)
  `docs/AGENT_SETUP.md` in the same PR.
- A contract change SHOULD come with a test that pins the new shape (for example, a key-set test).

Rationale: agents and scripts fail silently when a contract drifts; nobody reads a changelog
mid-session.

## Quality Gates

A change is done only when `make build`, `make test`, and `make vet` pass, `go vet` passes with
the `integration` and `smoke` tags, CI is green, and the owning docs are updated.

## Workflow

- `docs/tasks.md` is the cross-feature priority queue. A task worked through Spec Kit links to
  its `specs/NNN-*/` directory, which owns that feature's spec, plan, and tasks.
- Each feature runs on its own branch (`/speckit-specify` creates `NNN-slug` from the current
  HEAD) and lands as one squash-merged PR.
- Commit messages are a single line with no attribution trailer.

## Governance

**When a spec is required** (Planning Boundary in `docs/tasks.md`). A change that touches schema,
auth, API pagination, privacy, storage, retrieval, or an agent-facing contract (principle VIII)
MUST go through Spec Kit: spec, plan, and tasks. Small follow-ups and fixes MAY use a lighter flow
(a short design and a plan). Rationale: Spec Kit's overhead pays off where design mistakes are
expensive to undo.

**Compliance.** `/speckit-plan` MUST pass the Constitution Check before research and again after
design; `/speckit-analyze` reports conflicts with this file. A plan that violates a principle MUST
record the justification in Complexity Tracking, or change the design.

**Amendments.** Amend by PR, together with the matching `AGENTS.md` change. Versioning: MAJOR for
removing or redefining a principle, MINOR for adding a principle or materially expanding one,
PATCH for wording.

**Version**: 2.1.0 | **Ratified**: 2026-11-28 | **Last Amended**: 2026-12-10
