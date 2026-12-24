# Quickstart: validating SQL tables through generic repositories used without a subclass

1. `make build test vet`, then `go vet -tags integration ./...` and `-tags smoke`.
2. Integration tests with a database (`PROJECTLENS_DATABASE_URL` set, or they skip):
   `go test -tags integration ./internal/storage ./internal/indexer ./internal/mcpserver
   ./internal/workspace ./cmd/lens`.
3. End to end on `testdata/efcore-workspace` (`desk-svc`): `get_data_context` lists the functions that use the
   open-generic repository, with `via`. Expected: [contracts/mcp-tools.md](contracts/mcp-tools.md).
4. Measure as [research.md](research.md) R9 says and record SC-001 to SC-007 here.

## Results on public code

Five public codebases, the reader of `main` against this branch; expected pairs written down from the source
before the reader changed.

| Criterion | Result |
|---|---|
| SC-001 expected pairs | 384 of 384 pairs of function and table in SimplCommerce, no other; every direction agrees. Two overloads of `ProductOptionApiController.Get` are one pair on the list: one reads, the other only hands the query on and is a `reference`. |
| SC-002 calls through a subclass | None of the 8 makes its caller a reader or writer. |
| SC-003 blind sample of 50 | 50 tables right. 48 directions as the judges had them; the other 2 follow rules of spec 014 the judges were not told (a query passed to a project method takes that method's direction; a filtered query is a read), so none is wrong. |
| SC-004 `generic_entity` | 4 to 0. |
| SC-005 existing accesses | 0 lost or changed on all five; 0 new on the four regression codebases. |
| SC-006 other fixtures | Unchanged. |
| SC-007 full code index | bitwarden-server -0.8% (17.50 s to 17.36 s, 3 runs each); SimplCommerce +9.4% (2.77 s to 3.03 s, 9 runs each). After the fixes below: +0.2% (17.99 s to 18.03 s, 3 runs) and +9.5% (2.81 s to 3.08 s, 7 runs; the version before the fixes took 3.10 s in the same session). |

SimplCommerce tables with at least one line: 9 to 69 of 85. 23 accesses are `unknown_model`: their entities
are in the Notifications module, which the solution and the snapshot leave out.

## Reviews after merging

The benchmark above scored perfectly while the code still had defects, so it only guards against regressions.
Five more rounds of review looked for wrong answers in code the five codebases do not contain; what they found
is fixed, with tests in `uses_review_test.go`, or listed in [docs/tasks.md](../../docs/tasks.md). The last
one wrote 64 realistic samples and the right answer for each function before running them: of 319 functions, 306
were exactly right, 13 lacked a read or a write or had a read as a `reference`, and none had a wrong table or
direction. The results on the five codebases did not change.
