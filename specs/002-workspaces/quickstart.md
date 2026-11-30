# Quickstart: validate workspaces end to end

These are runnable checks that prove the feature works. The contracts are in [contracts/](contracts/)
and the decisions in [research.md](research.md).

## Prerequisites

- Docker, for Postgres only: `make docker-up`.
- Go toolchain; `make build`.
- For manual runs, Ollama with the configured embedding model. The smoke test uses a fake Ollama.

## 1. Automated (the gate)

```bash
make build test vet
go vet -tags integration ./... && go vet -tags smoke ./...
make test-int                    # needs the compose Postgres
make smoke                     # the three-repository workspace scenario (SC-001..SC-007)
PROJECTLENS_PERF=1 go test -tags integration -run TestWorkspacePerf ./internal/mcpserver/   # SC-008, local only
```

## 2. Manual: the demo workspace (SC-007, FR-029)

```bash
cp configs/workspaces.example.yaml configs/workspaces.yaml
./bin/lens migrate                     # catalog ws_projectlens + member ws_projectlens__projectlens
./bin/lens index-all                   # one member; summary line "projectlens: succeeded"
./bin/lens status --json               # members[0].state == "ready", stale == false
./bin/lens-mcp &                       # mounts /projectlens/projectlens/mcp and /projectlens/mcp
```

Expected: the `files`, `symbols`, `chunks` and `edges` counts match a pre-change index of the same
commit, which you can compare with `lens report --format json` (SC-007).

## 3. Manual: a three-repository workspace (US1–US5)

```bash
mkdir -p /tmp/ws && for r in alpha beta gamma; do git init -q /tmp/ws/$r; done
# add a source file and commit in each, then:
./bin/lens workspace init demo --root /tmp/ws
./bin/lens index-all --workspace demo  # three "succeeded" lines; exit 0
git -C /tmp/ws/beta commit --allow-empty -qm bump
./bin/lens status --workspace demo     # beta stale, alpha and gamma fresh (US3)
git init -q /tmp/ws/delta && rm -rf /tmp/ws/gamma
./bin/lens workspace sync --workspace demo --json   # added [delta], missing [gamma] (US5)
./bin/lens workspace prune gamma --workspace demo   # drops ws_demo__gamma
```

Agent checks, through an MCP client against `/demo/alpha/mcp`:

- `find_symbol {name: "Greeter"}` returns only alpha hits.
- `{repo: "*"}` returns alpha, beta and gamma hits, each tagged with its repository.
- `{repo: "beta"}` returns beta only.
- `{repo: "nope"}` returns an error listing the members.
- `save_knowledge {scope: "workspace"}` is found from `/demo/beta/mcp`. An entry saved for alpha
  is not found from beta with the default scope, and is found from beta with `repo: "alpha"`.

## 4. Breaking-change checks (US6, FR-027)

- With an old `configs/projects.yaml` and no `workspaces.yaml`, any `lens` command fails with the
  "old projects.yaml format" message.
- `lens agent install` inside `/tmp/ws/beta` writes `http://localhost:8484/demo/beta/mcp`.
  Inside a repository that belongs to no workspace, it fails with guidance.
