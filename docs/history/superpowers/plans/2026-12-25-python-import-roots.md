# Python import roots Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The imports of a Python service declared in the config resolve as Python resolves them.

**Architecture:** The config lists projects and import roots. `syntax.ProjectIndex` holds them and answers
two questions: a file's module name, and the module name an absolute import stands for. The Python
extractor asks the second one while it reads imports, so every later stage sees one name per module.

**Tech Stack:** Go, tree-sitter (existing), Postgres for the integration tests.

**Spec:** `docs/history/superpowers/specs/2026-12-25-python-import-roots-design.md`

**As built:** two reviews changed the lookup, the names and the signatures below; the design holds the final rules.

## Global Constraints

- A repository without `python.projects` keeps every module name, SCIP id and edge.
- No migration, no change to MCP payloads or `--json` output.
- Generic names only in code, tests and docs; no private repository names.
- One-line commit messages, no attribution.

## Review Focus

- A nested root added to an already indexed declaration: the next plain run must resolve again (Task 3).
- A local module named like a library in no declared root: the import stays the library's (Task 1).
- `import a.b` under a nested root, then `a.b.f()`: must reach `f` (Task 2).
- A relative import whose name also exists in a declared root: must stay relative (Task 2).
- A shared workspace config whose `path` another member lacks: a clear error, not silence (Task 3).

---

### Task 1: Declared projects in the config and the project index

**Files:** `internal/config/python.go` (new), `internal/config/config.go`, `internal/syntax/roots.go` (new),
`internal/syntax/projects.go`; tests beside them.

**Interfaces — produces:**
- `config.PythonConfig{Projects []PythonProject}` (`yaml:"python"`), `config.PythonProject{Path string; ImportRoots []string}`, validated and cleaned by `Load`
- `(*syntax.ProjectIndex).DeclarePython(projects []config.PythonProject, pyFiles []string)`
- `(*syntax.ProjectIndex).PythonImport(relPath, module string) string`

- [x] Failing tests: each config error of the spec; module names and imports for roots `[".", "app"]`, `["app", "."]`, `["code"]`, `["src"]` and `path: "."`; regular package before plain folder; a file of a nested project does not count; a library import is unchanged; an undeclared project is unchanged
- [x] Run `go test ./internal/config ./internal/syntax`: FAIL
- [x] Implement
- [x] Run again: PASS, and commit

### Task 2: The extractor records the module an import stands for

**Files:** `internal/syntax/syntax.go`, `internal/syntax/python/extractor.go`; tests in `internal/syntax/python`.

**Interfaces — produces:** `syntax.FileContext.Import func(module string) string` (nil: as written)

- [x] Failing tests: `from db import x`, `import db`, `import db as d`, `import pkg.mod` (binds `pkg`), `from db import *`, a relative import never passed to `Import`
- [x] Run `go test ./internal/syntax/...`: FAIL
- [x] Implement in `importStatement` and `importFrom`
- [x] Run again: PASS, and commit

### Task 3: Index with the declaration

**Files:** `internal/census/census.go`, `internal/indexer/indexer.go`, `cmd/lens/main.go`; tests in
`internal/census`, `internal/indexer/pythonroots_integration_test.go` (new).

**Interfaces — produces:** `census.WalkProjects(repoPath string, cfg classifier.Config, python []config.PythonProject) (*Result, error)`
(`Walk` calls it with none), `indexer.Options.Python []config.PythonProject`, code-run metric `python_projects`

- [x] Failing tests: a missing `path` or root fails and names it; a two-root service has the call edges of both import styles; adding a nested root to an indexed member adds the edges on a plain run, equal to a fresh full run; an unchanged declaration still ends at "nothing to do"
- [x] Run `go test -tags integration -run PythonRoots ./internal/indexer`: FAIL
- [x] Implement, passing `cfg.Python` at every `indexer.New` and census call in `cmd/lens`
- [x] Run again: PASS, and commit

### Task 4: Docs and agent guidance

**Files:** `docs/operations.md`, `docs/internals.md`, `docs/AGENT_SETUP.md`, `configs/index.yaml` (comment), `docs/tasks.md`

- [x] Config key, errors and limits in operations; naming rule in internals; in AGENT_SETUP, where to look (`PYTHONPATH` in Makefiles, Dockerfiles, CI and agent files; `pythonpath` of pytest; `extraPaths` of pyright; `pathex` of PyInstaller) and how to check the result
- [x] Full checks: `make vet`, `make test`, `make test-int`, `make smoke`; private pilot counts before and after
- [x] Adversarial review until a round has no serious finding; commit, push, open the PR, watch CI
