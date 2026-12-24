# Quickstart: validating SQL tables through Django models

1. `make build test vet`, then `go vet -tags integration ./...` and `-tags smoke`.
2. Integration tests with a database: `go test -tags integration ./internal/storage ./internal/indexer
   ./internal/mcpserver ./internal/workspace`.
3. End to end on the synthetic project of `testdata/django-workspace`:
   `lens migrate`, `lens reindex --full`, `lens index-datastore`, then `get_data_context` for
   `shop_orders` (explicit name), `billing_invoice` (default name) and the table that a `.sql`
   migration also creates. Expected answers: [contracts/mcp-tools.md](contracts/mcp-tools.md).
4. Run the two index commands in the other order: the same answers (SC-005).
5. Measure Sentry as [research.md](research.md) R9 says and record SC-001 to SC-004 and SC-007 here.
