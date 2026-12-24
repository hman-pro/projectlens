# Quickstart: validating SQL tables through EF Core models

1. `make build test vet`, then `go vet -tags integration ./...` and `-tags smoke`.
2. Integration tests with a database (`PROJECTLENS_DATABASE_URL` set, or they skip):
   `go test -tags integration ./internal/storage ./internal/indexer ./internal/mcpserver
   ./internal/workspace ./cmd/lens`.
3. End to end on `testdata/efcore-workspace`: `lens migrate`, `lens reindex --full`, then
   `get_data_context` for a table the snapshot names, one the mapping code names and one with EF Core's
   default name. Expected answers: [contracts/mcp-tools.md](contracts/mcp-tools.md).
4. Change only the snapshot, run `lens reindex`: the table has its new name.
5. Measure as [research.md](research.md) R9 says and record SC-001 to SC-005 and SC-007 here.
