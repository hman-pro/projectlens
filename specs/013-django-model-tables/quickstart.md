# Quickstart: validating SQL tables through Django models

1. `make build test vet`, then `go vet -tags integration ./...` and `-tags smoke`.
2. Integration tests with a database: `go test -tags integration ./internal/storage ./internal/indexer
   ./internal/mcpserver ./internal/workspace`.
3. End to end on the synthetic project of `testdata/django-workspace`:
   `lens migrate`, `lens reindex --full`, `lens index-datastore`, then `get_data_context` for
   `shop_orders` (explicit name), `billing_invoice` (default name) and the table that a `.sql`
   migration also creates. Expected answers: [contracts/mcp-tools.md](contracts/mcp-tools.md).
4. Run the two index commands in the other order: the same table and Python lines (SC-005). Go lines
   need `index-datastore` to run after the code stage.
5. Measure Sentry as [research.md](research.md) R9 says and record SC-001 to SC-004 and SC-007 here.

## Results on Sentry

Sentry at `cb8ec966`, 5,255 Python files, measured on 2026-12-24 against `main` at `781b353`: 379
models and 6,286 accesses. The timing ran on `3ec7158`; the access list of `e4b20aa` is byte for
byte the same.

| Criterion | Bar | Result |
|---|---|---|
| SC-001 table names | all right, no other | 337 of 337 under `src/`; exceptions below |
| SC-002 chains attached | at least 90% | 97.4% (5,226 of 5,364) |
| SC-003 blind sample of 100 | 0 wrong tables, at most 2 wrong directions | 0 and 0 |
| SC-004 blind sample of 50 `save`/`delete` calls | at least 70%, 0 wrong tables | 72% (36 of 50), 0 wrong |
| SC-007 index time, median of 3 | at most +10% | +1.0% (31.34 s to 31.65 s) |

- **SC-001**: the exceptions are 41 models of test apps under `fixtures/safe_migrations_apps` and the
  built-in `django_content_type`, which the code uses.
- **SC-002**: 93.3% match by line. The rest of the 97.4% are query sets that a later line continues,
  matched by file, function and table. The 138 chains not attached have no single model in the
  source: a parameter (44), an expression (27), `cls` or `self` of an abstract model (23), a loop
  over models (19), other variables, attributes and a mixin (25).
- **SC-003**: a judge read the source and saw only file and line. Two of the 100 are calls to a
  method that only clears a cache; they are listed with unknown direction (FR-010), and the judge
  noted that they reach no table. The sample is drawn from what was found, so it says nothing about
  misses.
- **SC-004**: one case above the bar. The 14 misses are rows that a project function returns (10),
  loops over a sequence parameter (2), a foreign key (1) and a comprehension over `list(...)` (1).
  The rule for rows returned by a project manager method (R5) was missing from the first
  implementation and was restored after the sample's categories, not its cases, were known to the
  coordinator; the implementers never saw the sample.
- **SC-006**: no expectation or fixture that existed before the branch was changed or removed. Four
  earlier test files only gained lines: new tests, and in the graph export test a mapped table seeded
  to show that the export leaves it out. All 51 unit and 52 integration packages pass.
- **SC-007**: full code index without embeddings or summaries, runs alternating with `main`. The
  model step takes 0.4 s; peak memory stays within the spread between runs (about 2.5 GB).
