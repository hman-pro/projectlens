# Privacy, Egress, and Redaction Lessons From pnphive

Date: 2026-05-21
Status: lessons and future-spec guidance
Source: pnphive comparison notes (original comparison doc since removed from this repo)

## Purpose

Capture pnphive's privacy and egress lessons before ProjectLens expands into broader document and business-context ingestion.

This document defines future guardrails. It is not an implementation plan.

## Decision

ProjectLens should make privacy, egress, and redaction explicit before adding broad business-source ingestion.

pnphive's README is clear about the boundary: the corpus and embeddings stay local; only top-K chunks leave the machine when asking Claude to answer. ProjectLens needs a similarly explicit posture before adding PR comments, Jira, Confluence, or other human-authored sources.

## Why This Matters

Typed code indexing has a narrower privacy surface than broad business-source ingestion.

PR comments, Jira issues, Confluence pages, and comments can contain:

- customer-specific details,
- incident details,
- credentials or token fragments,
- private URLs,
- commercial or rollout details,
- personal data,
- internal decision context that should not be exported casually.

If ProjectLens ingests these sources, it must define what is stored, embedded, summarized, reported, exported, and sent to external providers.

## pnphive Lessons To Reuse

### 1. State The Egress Boundary Clearly

pnphive explicitly says storage and retrieval are local, while top-K chunks can leave the laptop when Claude answer mode is used.

ProjectLens should document each data path:

- local parsing,
- local storage,
- local embeddings,
- external summarization if configured,
- external answering if added later,
- generated reports,
- graph exports,
- MCP responses.

Users should not have to infer which content can leave the machine.

### 2. Redact Before Embedding

pnphive scrubs chunks before embedding. That ordering is important.

ProjectLens should require redaction before:

- embedding,
- summarization,
- report excerpt generation,
- graph/document export,
- any external model call.

Once a secret is embedded or sent to a provider, redacting the stored text later is too late.

### 3. Track Redaction Counters

pnphive records scrub statistics in run metadata.

ProjectLens should store redaction counters in run observability:

- private-key chunks dropped,
- JWT-like tokens redacted,
- high-entropy environment values redacted,
- source-specific redactions,
- chunks skipped due to sensitivity.

Reports should show counts without exposing redacted content.

### 4. Scope By Allow-List

pnphive scopes Jira projects and Confluence spaces deliberately.

ProjectLens should require explicit allow-lists for broad sources:

- GitHub repositories,
- Jira projects,
- Confluence spaces,
- optional page/project exclusions,
- optional date windows.

Do not ingest everything an auth token can access.

### 5. Reports and Exports Are Egress Surfaces

ProjectLens's planned report/export work creates artifacts that can be copied, attached, or committed.

That means report/export must avoid accidental leakage:

- default reports should prefer counts, metadata, and links over long raw excerpts,
- graph export should make evidence blobs opt-in,
- sensitive source types should have redaction status,
- output files should identify when they include raw document content.

### 6. Author Metadata Needs A Policy

pnphive retains author metadata where useful.

ProjectLens should decide per source whether to retain:

- author names,
- emails,
- account IDs,
- avatars or profile URLs,
- timestamps.

This should be a documented policy, not incidental behavior.

## Proposed Data Handling Rules

### Operator-Chosen Models (supersedes "local-only by default", 2026-12-10)

Storage, retrieval and the index stay local. Model stages may run by default, under this egress rule:

- Code may go to an open-weight model on an endpoint the operator configures (Ollama on localhost by default, or a host the operator borrows), or to a coding agent the operator already uses on that code.
- Secrets are stripped before anything leaves the process.
- Nothing else receives code, and the public build ships no hosted provider enabled by default.

Model calls stay visible in status/report output.

#### The HTTP link step (spec 009)

The first feature that sends code during indexing. For each HTTP call the rules did not settle (not external, no rule match, at least one candidate endpoint), the link step asks the configured decider (`http_links.decider`, default `nimble:9b` on `http://localhost:11434`, `PROJECTLENS_HTTP_DECIDER_ENDPOINT` overrides the host) which of up to 20 listed endpoints the call reaches. The prompt holds:

- the caller's redacted excerpt and URL expression, and the wrapper function's excerpt when the call goes through one;
- the config values that bear on the call's base URL (only URL-like keys from files git tracks; `.env*`, untracked files and symlinks never; a key that looks like a secret is dropped);
- the candidate endpoints (redacted route and handler, resolved path).

Calls the rules or the external-host rule settled send nothing. Redaction runs before the prompt is built: URL userinfo and query tokens are stripped, and credential-shaped text in excerpts is masked (counts are reported as `redaction` in the link summary). The same redacted text is what MCP answers and `lens` output show as `evidence`. The operator turns the step off with `http_links.decider.enabled: false`, after which no model is contacted; a coding-agent decider is a follow-up in [`tasks.md`](tasks.md). Egress to the decider is visible: the summary, `lens status` and `index_status` name the model and whether it was reachable.

Accepted redaction residuals (shapes that stay unmasked or are masked unevenly) are listed in the [`tasks.md`](tasks.md) row "Excerpt redaction residuals (spec 006)"; they matter more here than in `lens eval-http` because the link step runs on every index. The endpoint is the operator's own choice, which is why the residuals are accepted rather than blocked.

### Scrub Before Derived Storage

For document-like sources:

1. Fetch raw content.
2. Normalize content.
3. Redact/drop sensitive content.
4. Store scrubbed content.
5. Embed scrubbed content.
6. Summarize only scrubbed content if summarization is enabled.

Raw fetched content should not be persisted unless there is a clear, protected cache design.

### Minimize Report Excerpts

Default report output should not include large raw chunks from Jira/Confluence/PR comments.

Good default:

- counts,
- freshness,
- source coverage,
- top linked entities,
- recent titles/IDs,
- URLs,
- redaction counters.

Raw excerpts should require an explicit flag or separate query surface.

### Make Egress Visible

Status/report output should identify provider configuration:

- embedding provider,
- summarization provider,
- whether provider is local or remote,
- model name,
- configured/reachable/error state.

Do not hide remote provider use behind a generic "healthy" flag.

## Minimum Future Acceptance Criteria

Before broad business-source ingestion ships:

- Redaction runs before embedding.
- Redaction behavior has unit tests.
- Every broad source has explicit allow-list config.
- Run records include redaction counters.
- Report output includes redaction/source coverage summaries.
- External provider use is visible in status/report.
- Graph/document exports do not include raw evidence blobs by default.
- Error messages and config snapshots are scrubbed before storage.

## Risks

- Redaction false negatives can leak sensitive content.
- Redaction false positives can remove useful technical evidence.
- External provider config can be misunderstood by users.
- Reports and exports can become uncontrolled copies of sensitive content.
- API errors can include sensitive URLs or request details.

## Non-Goals

- Perfect secret detection.
- Full DLP classification.
- Legal/compliance policy replacement.
- Ingesting customer-specific systems by default.
- Automatically sending broad Jira/Confluence context to external LLMs.

## Recommendation

Adopt pnphive's clear privacy posture before broad source expansion:

1. Keep local retrieval local by default.
2. Redact before embedding or summarization.
3. Track redaction counters in run observability.
4. Require allow-lists for broad sources.
5. Treat reports and exports as potential egress surfaces.
6. Make remote provider use visible in status and reports.

