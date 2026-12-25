# Python import roots declared in the config

Task: `docs/tasks.md`, `P1` "Python import roots declared in the config".

## Why

ProjectLens names a Python module from its project root, the nearest `pyproject.toml`, `setup.py`,
`setup.cfg` or Django `manage.py`. A service without such a file is named from the repository root, and
one that runs with `PYTHONPATH=./:./app` has two import roots, so `from app.db import x` and
`from db import x` both work for Python and neither does for ProjectLens. Measured on three services of
one private repository: 62 of their 875 imports of their own code match a module today. With
`pixi.toml` as one more marker file, 298 would; with declared roots, about 860.

## Goal

The imports of a declared service resolve as Python resolves them. A repository that declares nothing
keeps its results, except that `import a.b as a` now binds `a.b` and not `a`.

**Not goals:** links between Python projects (the next `P1`); finding undeclared roots (a `P2` row);
roots for C# or Go.

## Approaches

| | Rule | Cost |
|---|---|---|
| 1. Marker | `pixi.toml` counts like `setup.py` | One root per service: about a third of the imports |
| **2. Declared (picked)** | The config names each service and its roots | The operator, or their coding agent, writes a few lines |
| 3. Inferred | An import is also tried in the file's own folder and those above | Wrong links: in Sentry's source it matches 79 library imports (`pytest`, `requests`) to local files |

Picked by the user on 2026-12-25. The project states its roots, so ProjectLens reads them instead of
guessing.

## The rule

```yaml
python:
  projects:
    - path: services/api          # relative to the repository; "." is its root
      import_roots: [".", "app"]  # relative to path, in PYTHONPATH order
```

1. `path` is a Python project root. The nearest root wins, as with marker files. A declaration wins over a
   marker in the same directory or in one of its import roots; a marker anywhere else inside still starts
   its own project.
2. An absolute import is looked up as Python does it: segment by segment through the import roots in
   order, where a module file or a package with `__init__.py` wins over plain folders, and plain folders of
   one name in several roots are searched together. It wins even when the index does not hold it (vendored,
   linked, another project's). Modules Python finds before any root (`time`, `io`, `os`) are never looked up.
3. A file's module name is the longest name an import reaches it by: `services/api/app/db.py` is `app.db`,
   whatever the order of the roots. A file no import reaches is named by its path behind `/.`
   (`/.scripts.run`), so nothing links to it by mistake. The built-in `src/` rule does not apply.
4. A relative import starts at the package its file is imported as, else at the file's directory.
5. An import is recorded under the module's name from rule 3 (`from db import x` as `app.db`), with what the
   bound name stands for beside it (`import core.auth` binds `app.core`). One that reaches no module of the
   project stays as written.

The first draft named every file from its outermost root and took relative imports as written. Two reviews
showed wrong links from that, so rules 2 to 5 were checked against Python itself on random projects.

## Errors

Loading the config fails for: a missing or repeated `path`, empty or repeated `import_roots`, an absolute
path, or one that leaves its base with `..`. Indexing fails when a `path` or an import root is not a
directory of the repository, or when none of a project's roots holds a Python file of it (one such root is
a warning); the message for a missing directory says to put `python.projects` in the config of the member it
belongs to, since a workspace config is shared by every member without its own.

## A changed declaration takes effect

The next `lens reindex` stores the files whose names changed, as with a marker file. Adding a nested root
changes no name, only which imports resolve, and an unindexed file can hide a module, so each code run
records the declaration and a digest of what the roots offer in its metrics, and a run that finds another
value resolves again instead of stopping at "nothing to do". No schema change.

## Consequences

- Symbol ids change in a declared service, so knowledge saved on its symbols and package summaries under
  the old names stay behind (existing behavior, documented for `manage.py`).
- A declared service is its own project: calls between it and a package beside it are no longer recorded.
- `docs/AGENT_SETUP.md` tells a coding agent where a repository states its roots and how to declare them.
- No schema change and no change to MCP payloads, so no Spec Kit spec. `lens status --json` passes run
  metrics through: a member that declares projects shows one more metric, `python_projects`.
