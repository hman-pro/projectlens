# Quickstart: Cross-Repository Data Consumers

Validation scenarios for spec 004. Commands are in [`docs/operations.md`](../../docs/operations.md);
payload fields are in [contracts/mcp-tools.md](contracts/mcp-tools.md).

## Prerequisites

- Postgres running (`make docker-up`), migrations applied (`make migrate`), binaries built
  (`make build`).
- The fixture workspace `testdata/data-workspace` registered (the smoke test does this itself).

## 1. Unit and integration tests

```bash
make test                                   # resolver outbound/re-export facts, datalink rules
make test-int                               # storage, indexer, MCP join on scratch schemas
```

Expected: every `expect:` line of the fixture matches; unresolved calls appear only under
`unresolved_calls`.

## 2. Smoke test

```bash
make smoke
```

Expected: the cross-repository scenario passes — `get_data_context` for `users` lists the
`orders-svc` and `billing-svc` consumers with `via`, `via_repo` and `hops`.

## 3. Re-index one member (SC-002)

1. Index the fixture workspace (`lens index-all --workspace <ws>`).
2. In a temp copy of the fixture, change one shop-lib helper to read `invoices` instead of
   `users`; re-index only shop-lib.
3. Ask `get_data_context` for `invoices`: the helper's consumers are listed without re-indexing
   them. Ask for `users`: they are gone.

The integration test `TestDataLinks_ReindexLibraryOnly` automates this.

## 4. Index order (SC-003)

Index the members in two different orders into two workspaces; the `get_data_context` and
`list_data_containers` payloads (minus `scope` timings) are identical. Automated by
`TestDataLinks_IndexOrder`.

## 5. Speed (SC-004, SC-005)

```bash
go test -tags 'integration perf' -run TestDataLinksPerf ./internal/indexer/
```

Expected: index time growth ≤ 10%, `get_data_context` < 1 s on the generated workspace.
