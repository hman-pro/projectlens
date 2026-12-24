# `manage.py` Project Marker Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan
> task-by-task (two small tasks, the second depends on the first). Steps use checkbox (`- [ ]`) syntax.

**Goal:** A Django project in a subdirectory with only `manage.py` resolves its own imports and lists its tables.

**Architecture:** `internal/syntax/projects.go` decides which `manage.py` files are markers, using the
`readFile` function it already receives. The census reports `manage.py` as a marker and also keeps it as source.

**Tech Stack:** Go standard library; existing Postgres integration tests.

**Spec:** [2026-12-24-manage-py-project-marker-design.md](../specs/2026-12-24-manage-py-project-marker-design.md)

## Global Constraints

- `BuildProjectIndex(markers []string, readFile func(string) ([]byte, error)) *ProjectIndex` keeps its signature.
- Django strings, exact: `django.core.management`, `DJANGO_SETTINGS_MODULE`.
- No new dependency, cgo, config key or migration.
- Existing tests keep their expected values.
- Commit messages: one line, no trailer.

## Review Focus

1. `manage.py` that is a marker must still be in the index (Task 1, census test).
2. A root `pyproject.toml` above `backend/manage.py`: `backend/` still wins (Tasks 1 and 2).
3. `src/manage.py` with a packaging file above, and with none: nothing changes (Task 1).
4. An unreadable `manage.py`, or a nil `readFile`: not a marker, no panic (Task 1).
5. A member already indexed under the old names: `lens reindex` without `--full` ends equal to a full run (Task 2).

---

### Task 1: The rule and the census

**Files:**
- Modify: `internal/syntax/projects.go`, `internal/census/census.go`
- Test: `internal/syntax/projects_test.go`, `internal/census/census_test.go`

**Interfaces (produces):**
- `IsProjectMarker(relPath string) bool`: now also true for `manage.py`.
- `IsSourceMarker(relPath string) bool`: true only for `manage.py`, a marker file that is also indexed.

- [ ] **Step 1: Failing tests in `projects_test.go`.** `TestProjectFor_ManagePy`, one row per case.
  `dj` is a file whose content holds `from django.core.management import execute_from_command_line`.

| Case | Files (markers and `__init__.py`) | Path asked | Key | Module path |
|---|---|---|---|---|
| no other marker | `backend/manage.py`=dj | `backend/shop/models.py` | `backend` | `shop.models` |
| the file itself | same | `backend/manage.py` | `backend` | `manage` |
| code beside it | same | `tools/run.py` | `` | `tools.run` |
| settings string only | `backend/manage.py` holds `DJANGO_SETTINGS_MODULE` | `backend/shop/models.py` | `backend` | `shop.models` |
| packaging file above | `pyproject.toml`, `backend/manage.py`=dj | `backend/shop/models.py` | `backend` | `shop.models` |
| packaging file beside | `backend/setup.py`, `backend/manage.py`=dj | `backend/shop/models.py` | `backend` | `shop.models` |
| repository root | `manage.py`=dj | `shop/models.py` | `` | `shop.models` |
| not Django | `backend/manage.py`=`from flask_script import Manager` | `backend/shop/models.py` | `` | `backend.shop.models` |
| inside a package | `pkg/manage.py`=dj, `pkg/__init__.py` | `pkg/models.py` | `` | `pkg.models` |
| `src/`, no marker | `src/manage.py`=dj | `src/shop/models.py` | `` | `shop.models` |
| `src/` under a project | `svc/pyproject.toml`, `svc/src/manage.py`=dj | `svc/src/shop/models.py` | `svc` | `shop.models` |
| `src/` that is not an import root | `a/src/manage.py`=dj | `a/src/shop/models.py` | `a/src` | `shop.models` |
| unreadable | `backend/manage.py` listed, `readFile` returns an error | `backend/shop/models.py` | `` | `backend.shop.models` |
| nil `readFile` | `backend/manage.py` listed | `backend/shop/models.py` | `` | `backend.shop.models` |

  Add to `TestIsProjectMarker`: `a/manage.py` true, `a/manage.pyc` false, `a/my_manage.py` false.

- [ ] **Step 2: Failing census test.** `TestWalk_ManagePyIsMarkerAndSource`: `backend/manage.py` (dj) and
  `backend/shop/models.py`. Both are in `res.Files`; their `Project.Key` is `backend`; their `PackageName`s
  are `manage` and `shop.models`.

- [ ] **Step 3: Run them.** `go test ./internal/syntax/ ./internal/census/`. Expected: the new cases fail, the old ones pass.

- [ ] **Step 4: Implement.** In `BuildProjectIndex`, place the packaging markers first, then the `manage.py`
  files in sorted order (a parent sorts before its `src/`, which check 3 needs). Put the three checks in one
  unexported function with a comment naming the design's reason. In `census.Walk`, a marker returns early
  only when `IsSourceMarker` is false. Update the doc comments that list the marker files.

- [ ] **Step 5: Run again.** Same command, all pass; `make vet` and `make fmt` leave no diff.

- [ ] **Step 6: Commit.** `manage.py marks a Django project root in Python name resolution`

### Task 2: End-to-end proof and docs

**Files:**
- Test: `internal/indexer/modeltables_integration_test.go`
- Modify: `docs/operations.md`, `docs/internals.md`, `docs/tasks.md`,
  `specs/001-multi-language-indexing/data-model.md`

**Interfaces (consumes):** Task 1's rule; the test helpers `copyTree`, `ormEdgeRows`, `modelRows`,
`checkRows`, `runIndexerWith`, `assertMatchesFullRun`; the expected rows `shopEdges` and `shopModels`.

- [ ] **Step 1: `TestIndexer_ModelTables_ManagePySubdirectory`.** Copy `shop-svc/shop` to `backend/shop`, without
  its `pyproject.toml`, and add a Django `backend/manage.py`. Two subtests: no other marker, and a
  `pyproject.toml` at the repository root. After a full run, edges equal `shopEdges` and models equal
  `shopModels`, with `shop/` file paths changed to `backend/shop/`.

- [ ] **Step 2: `TestIndexer_ModelTables_ManagePyAdded`.** The same tree, first without `manage.py`: a full run,
  and `backend/shop/models.py` has package `backend.shop.models`. Add `manage.py`, commit, run with
  `full = false`: the package is `shop.models`, the edges equal Step 1's, and `assertMatchesFullRun` and
  `assertNoOrphanEdges` pass.

- [ ] **Step 3: Prove the tests bite.** Temporarily make the rule always answer no; both tests fail. Restore it; both pass.
  Run: `go test -tags integration -count=1 -run 'ModelTables' ./internal/indexer/`

- [ ] **Step 4: Docs.**
  - `docs/operations.md`: add the rule to "Project boundaries". In the Django limits, replace the
    `backend/manage.py` bullet with the new limit (code outside the directory is another project), and say
    that members indexed earlier need `lens reindex`, not `--full`, and that knowledge attached to a renamed symbol loses its link.
  - `docs/internals.md`: the census step, the work-list step and the "Project roots" row.
  - `specs/001-multi-language-indexing/data-model.md`: the Python bullet of "Project".
  - `docs/tasks.md`: move the row to Recently Done with its evidence.

- [ ] **Step 5: Full checks.** `make test`, `make vet`, `make test-int`. Expected: all pass.

- [ ] **Step 6: Move the design and this plan to `docs/history/superpowers/`, then commit.**
  `manage.py marker: end-to-end tests and docs`

After Task 2: one fresh whole-branch review, fix what it finds, push, open the PR and watch CI.
