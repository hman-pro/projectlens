# Quickstart: validate shared data containers end to end

Contracts: [contracts/config.md](contracts/config.md), [contracts/mcp-tools.md](contracts/mcp-tools.md).
Decisions: [research.md](research.md). Storage: [data-model.md](data-model.md).

## Prerequisites

- Docker for Postgres (`make docker-up`), Go toolchain, `make build`.
- The smoke test uses the fake Ollama; manual runs need Ollama with the embedding model.

## 1. Automated (the gate)

```bash
make build test vet
go vet -tags integration ./... && go vet -tags smoke ./...
CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui
make test-int      # migration 011, storage, recogniser + indexer integration
make smoke         # TestSmoke_DataWorkspace: the three-member fixture (SC-001, SC-002, SC-004, SC-006, SC-007)
go test -bench Recognise -run '^$' ./internal/dataaccess   # SC-005 recogniser cost
```

## 2. The fixture workspace

`testdata/data-workspace/` holds three synthetic repositories and a workspace config:

| Member | Language | What it has |
|---|---|---|
| `shop-lib` | Python | Catalog `Containers` (`users`, `invoices`, `groups`) with a partition-key dict; access class `MainDb` (database `main`) with `query` (arg 0, read), `upsert` (arg 1, write), `merge` (readwrite), `partition_key` (none), `self.containers[...]` helpers, a helper that calls another helper; inner `archive: ArchiveDb` (database `archive`, holds `groups`); an excluded `LocalCache` using the same names; a literal `get_container_client("users")` outside any access class. |
| `orders-svc` | Python | Imports `Containers` and `MainDb`; a direct reader through `db.query(Containers.users)` and a container-object reader through a local alias; a second-kind (`docstore`) access through a declared-only SDK method. |
| `billing-svc` | C# | `ContainerNames` constants class; a read repository calling `QueryAsync(ContainerNames.Users, ...)`; writes through a `containers(ContainerNames.Users).UpsertItemAsync(...)` delegate in a declared access class. |

## 3. Manual run

```bash
cp -r testdata/data-workspace /tmp/dw && for r in shop-lib orders-svc billing-svc; do (cd /tmp/dw/$r && git init -q && git add . && git commit -qm init); done
# registry entry: workspace "dw", root /tmp/dw, config_path /tmp/dw/index.yaml
./bin/lens migrate && ./bin/lens index-all
./bin/lens-mcp &
# any MCP client; e.g. a curl helper:
bash mcp.sh /dw/mcp get_data_context '{"name":"users","database":"main"}'
```

Expected (SC-001): lines for the `MainDb` helpers (direct `extracted`, helper-of-helper
`inferred` with `via`), `orders-svc` direct reader (access method and container object), the
`billing-svc` reader and writer. The literal `get_container_client("users")` line appears as
`ambiguous` with candidate databases `main`, `archive`.

- `{"name":"groups"}` alone → `ambiguous` with candidates `cosmos/main` and `cosmos/archive`
  (SC-002).
- `list_data_containers` → `main` and `archive` listed apart; `LocalCache` and the
  partition-key dict contribute nothing.
- `get_symbol_context` on the `billing-svc` writer → `data_access` with the write.
- `get_data_context {"name":"edges"}` on the demo workspace → the same SQL readers/writers that
  `get_table_context` gave before the change (SC-006).

## 4. Re-index one member (SC-004)

Change `users = "users"` to `users = "app-users"` in `shop-lib`, commit, run
`lens reindex --repo shop-lib` only (check `lens reindex --help` for the member flag). `get_data_context {"name":"app-users","database":"main"}`
lists the `orders-svc` lines with no re-index of `orders-svc`. `billing-svc` uses its own C#
constants and stays under `users`.

## 5. Performance (SC-005)

Index the fixture twice with and without `datastore.data`; compare the `code` stage
`elapsed` in `lens status --json`. Without a declaration the recognition step logs
`data access: no declaration, skipped`.

## 6. Private check (not committed)

Run against the maintainer's private multi-repo workspace locally; results go to the
maintainer only.
