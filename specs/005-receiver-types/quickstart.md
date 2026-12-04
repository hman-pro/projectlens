# Quickstart: Validating Receiver Types from Declarations

Prerequisites: Go toolchain, the dev Postgres (`make docker-up`, or your usual DSN in
`PROJECTLENS_DATABASE_URL`) for integration tests and smoke.

## 1. Unit tests (no database)

```bash
go test ./internal/syntax/... ./internal/datalink/...
```

Expected: extractor tests show `Local.Type` / `Field.Type` for every declaration form of
FR-001/FR-002 and the FR-003 normalisations; resolver tests show one-type edges, no edge for
outside types, today's answer for interface/abstract receivers (FR-008), constructor types
preferred over declarations (FR-004); the join test drops a declared row that lands on an
abstract method and uses its fallback.

## 2. Receiver-types fixture (SC-001, SC-002)

```bash
go test ./internal/syntax/resolve/ -run TestReceiverTypesFixture -v
```

Expected: every `// edge:` comment in `internal/syntax/resolve/testdata/receiver-types/` has
its edge, every `// no-edge:` comment has none, and no edge goes to a same-named method of
another project type.

## 3. Data-workspace smoke (SC-003)

```bash
make smoke
```

Expected: the new typed-parameter, typed-local, declared-field and module-level consumers in
`testdata/data-workspace` appear with the container, direction and helper of their `expect:`
lines; the untyped-parameter consumer does not.

## 4. Unchanged answers (SC-004)

```bash
make test && make test-int
```

Expected: all pass; any expectation changed by this feature is listed in the PR description with
its reason.

## 5. Speed (SC-005)

```bash
go test ./internal/syntax/ -run '^$' -bench 'ExtractAndResolve3000' -count 5
go test -tags 'integration perf' -count=1 -timeout 30m -run TestDataLinksPerf -v ./internal/indexer/
```

Expected: within 10% of the same commands on `main`.

## 6. Diagnostic log (FR-013)

```bash
make build && ./bin/lens index-all 2>&1 | grep 'syntax resolution'
```

Expected: one line per language and project with the five counts of
[contracts/diagnostics.md](contracts/diagnostics.md).
