# Quickstart: validating interface dispatch

Prerequisites: Postgres (`make docker-up`), `make build`.

1. **Unit and integration**: `make test`, then the integration tests with `-tags integration` for
   `internal/storage`, `internal/indexer` and `internal/mcpserver`.
2. **Three layouts** (SC-002): the integration test indexes the synthetic consumer, interface and
   implementation in one project, two projects and three members, in every order, and expects the
   consumer as an `inferred` writer.
3. **Public codebases** (SC-001, SC-003, SC-004): re-index the eShop and Bitwarden workspaces, then
   ask `get_symbol_context` for a repository implementation and for one of its callers. Expect the
   Core callers with `dispatch.through`, and both implementations as `ambiguous`.
4. **HTTP** (SC-005): run `bench/eval-http-oss` on `main` and on the branch and compare coverage and
   wrong matches.
5. **Latency** (SC-006): time symbol context for the same 100 symbols on `main` and on the branch.
