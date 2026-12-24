# Quickstart: validating SQL tables through generic base classes

1. `make build test vet`, then `go vet -tags integration ./...` and `-tags smoke`.
2. Integration tests with a database (`PROJECTLENS_DATABASE_URL` set, or they skip):
   `go test -tags integration ./internal/storage ./internal/indexer ./internal/mcpserver
   ./internal/workspace ./cmd/lens`.
3. End to end on `testdata/efcore-workspace` (`desk-svc`): `get_data_context` for `desk_tickets` lists the
   functions of the subclass and the base functions with `for_classes`; `get_symbol_context` of a base
   function lists each table with its class. Expected: [contracts/mcp-tools.md](contracts/mcp-tools.md).
4. Measure as [research.md](research.md) R9 says and record SC-001 to SC-007 here.

## Results on public code

Measured on bitwarden-server and SimplCommerce, and against `main` also on the other codebases of spec 014.
The lists of pairs were read from the source by a script before the reader changed.

| Criterion | Target | Result |
|---|---|---|
| SC-001 `generic_entity` | 0 in bitwarden's repositories; SimplCommerce's base still counts | 0, from 62 (bitwarden in all: 67 to 5); SimplCommerce 10 to 4, all in its base |
| SC-002 pairs of base function and closing class | all, and none an override replaces | bitwarden 250 of 250, SimplCommerce 20 of 20; no other pair, every direction right |
| SC-003 blind sample of 50 | 0 wrong tables, at most 1 wrong direction | 0 and 0 |
| SC-004 loaded-row functions spec 014 missed | 7 of 7 | 7 of 7 |
| SC-005 accesses of `main` | none missing or changed | none, in all five codebases; bitwarden's 1,030 stored edges are unchanged and 359 are new |
| SC-006 earlier fixtures | unchanged answers | unchanged |
| SC-007 index time of bitwarden, median of 3 | at most +5% | +0.9% (18.46 s to 18.63 s) |

- **SC-001**: the 5 left in bitwarden are type parameters of methods, in a helper and in the test data
  seeder. SimplCommerce's generic class in between is not abstract, so its base can be used without a
  subclass.
- **SC-002**: the script counts 53 closing classes in bitwarden; the spec said 52.
- **SC-003**: 25 places from subclasses and 25 from bases. Two judges read the source and saw only file,
  line, function and closing class. For three places they also named a table the line reaches through a
  relation, which spec 014 leaves out.
