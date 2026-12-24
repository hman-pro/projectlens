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

## Results on public code

Measured on 2026-12-24 against `main` at `7143644`: bitwarden-server `9d80643f`, eShop `f75cb1d7`,
eShopSupport `1a772ff8`, Aspire samples `e8166de7`.

| Criterion | Bar | Result |
|---|---|---|
| SC-001 tables of the snapshots | all, no other | bitwarden 73 of 73, eShop 18 of 18, Aspire 8 of 8, no other; exceptions below |
| SC-002 names with the snapshots hidden | none wrong, at least 95% | none wrong; 106 of 107 (bitwarden 80 of 81, eShop 17 of 17, Aspire 9 of 9) |
| SC-003 written uses of a set attached | at least 90%; at most 10% unknown direction | bitwarden 994 of 1,062 text matches, the other 68 left out by rule or false matches; eShop 31 of 31, eShopSupport 12 of 12, Aspire 60 of 60; about 1% unknown |
| SC-004 blind sample of 100 | 0 wrong tables, at most 2 wrong directions | 0 wrong tables, 0 wrong directions; 4 of 100 differ in form, below |
| SC-005 functions that change a loaded row | at least 70%, 0 wrong tables | 90% (65 of 72), 0 wrong |
| SC-006 earlier fixtures | unchanged answers | unchanged |
| SC-007 index time of bitwarden, median of 3 | at most +10% | +3.1% (18.33 s to 18.90 s); the model step takes 0.9 s |

- **SC-001**: contexts without a snapshot add tables from their mapping code: 5 in eShopSupport and 9
  in the Aspire samples (7 of ASP.NET Identity, `Images`, `ServiceRequests`).
- **SC-002**: the one miss is `ProjectSecret` in bitwarden, a many-to-many join table that no code names.
- **SC-003**: the 68 are constructor arguments of the generic base repositories, names such as
  `currentContext` that the text search matched, `Set<T>()` in a generic base, and one raw SQL query.
  Bitwarden's `unattached` counts: `generic_entity` 67, `unknown_model` 18, `raw_sql` 1.
- **SC-004**: two judges read the source and saw only file, line and function. 96 answers are the
  tool's, two of them in other words (`unknown` for a
  reference, `both` for a read and write). In the other 4 the
  judge gave one combined direction where the tool lists two accesses: `RemoveRange(set.Where(...))` as
  a read and a write (2), a row loaded at one line and changed at a later one (1), and an `Attach`
  (unknown direction) followed by the changes (write) (1). Checked against the source afterwards by the
  author: each function is listed as a writer of that table. The sample is drawn from what was found, so
  it says nothing about misses.
- **SC-005**: the 7 misses all reach the set through a member of the generic base repository, which is
  the next spec.
- **SC-006**: one earlier assertion now ignores the new internal `snapshots` metric and one compares the
  facts version with the constant instead of `"1"`; no expected answer changed.
- **SC-007**: full code index without embeddings, summaries or link model, runs alternating with
  `main`.
- **Robustness**: 14 rounds with about 70% of bitwarden's files cut or garbled gave no panic.
