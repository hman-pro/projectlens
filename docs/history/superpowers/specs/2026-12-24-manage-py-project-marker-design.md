# `manage.py` as a Python project marker

Task: `docs/tasks.md`, `P1` "`manage.py` as a Python project marker".

## Why

A Django project in a subdirectory (`backend/manage.py`) often has no packaging file beside it. Its
modules are then named from the repository root (`backend.shop.models`), so `from shop.models import
Order` does not resolve, and most table accesses are missing from the answer. Django itself puts the
directory of `manage.py` on the import path, so that directory is the real import root.

## Goal

A Django project in a subdirectory with only `manage.py` lists the same tables and accesses as one at
the repository root. Repositories that resolve correctly today keep their module names.

**Not goals:** resolving names across Python projects; reading `sys.path` edits or `PYTHONPATH`;
import roots of other frameworks.

## Approaches

| | Rule | Cost |
|---|---|---|
| 1. Always | `manage.py` counts like `setup.py` | Breaks a `manage.py` inside a package, and splits a `src/` layout |
| **2. Guarded (picked)** | It counts only when three checks pass | Three small checks and their tests |
| 3. Fallback | It counts only with no packaging file above it | A root `pyproject.toml` used for tool settings keeps `backend/` broken |

Picked by the user on 2026-12-24: names never resolve across projects, so a wrong marker breaks code
that works today.

## The rule

A `manage.py` marks its directory as a Python project root when all of these hold:

1. **It is Django's.** Its content contains `django.core.management` or `DJANGO_SETTINGS_MODULE`. A
   file that cannot be read does not count.
2. **It is not inside a package.** No `__init__.py` sits in the same directory.
3. **It is not in a `src/` directory that is already an import root**, meaning `<root>/src`, where
   `<root>` is the project root that owns the parent directory (the repository root when no marker is
   above). Module paths already leave out that `src/`.

From there it behaves like any marker: the nearest one wins, the project key is the directory, and one
at the repository root changes nothing.

`manage.py` also stays Python source. The census skips the other marker files, so it must record
`manage.py` as a marker **and** index it.

## Consequences

- Module names and symbol ids change in the directories the rule now covers. The next `lens reindex`
  re-stores those files, because the work list compares stored ids with fresh ones. `--full` is not
  needed; the task row and `docs/operations.md` say otherwise and are corrected.
- Saved knowledge attached to a symbol whose id changes loses its anchor (existing behavior).
- **New limit:** code outside the directory is another project. An `example/manage.py` project that
  imports a library from the repository root, or a `backend/` that imports a shared package beside it,
  loses its calls into that package; table accesses still resolve. Imports that name the directory
  (`backend.shop.models`) stop resolving. Documented in `docs/operations.md`. (Corrected after review.)
- No schema change, no change to the symbol id format, no new config key. So no Spec Kit spec.

## Calls made for you

- The Django check looks for the two exact strings rather than the word "django", so a comment in an
  unrelated script does not count.
- There is no config switch. A missed root is fixed by a packaging file in it, and a wrong one by an
  `__init__.py` beside `manage.py`. (Corrected after review.)
