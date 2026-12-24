# Quickstart: validating SQL tables through generic repositories used without a subclass

1. `make build test vet`, then `go vet -tags integration ./...` and `-tags smoke`.
2. Integration tests with a database (`PROJECTLENS_DATABASE_URL` set, or they skip):
   `go test -tags integration ./internal/storage ./internal/indexer ./internal/mcpserver
   ./internal/workspace ./cmd/lens`.
3. End to end on `testdata/efcore-workspace` (`desk-svc`): `get_data_context` lists the functions that use the
   open-generic repository, with `via`. Expected: [contracts/mcp-tools.md](contracts/mcp-tools.md).
4. Measure as [research.md](research.md) R9 says and record SC-001 to SC-007 here.
