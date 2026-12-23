# Data Model: Interface and Abstract-Base Dispatch

## Migration 016 (member schema): `016_interface_dispatch`

### `dispatch_meta`

| Column | Type | Meaning |
|---|---|---|
| `id` | SMALLINT PK, CHECK (id = 1) | single row |
| `version` | TEXT NOT NULL | fact version, `"1"` |
| `token` | BIGINT NOT NULL | new value on every write; the server's cache key |

### `type_bases`: one row per base reference of a C#/Python type

| Column | Type | Meaning |
|---|---|---|
| `id` | BIGSERIAL PK | |
| `source_id` | BIGINT NOT NULL | the type's symbol |
| `language` | TEXT NOT NULL | `csharp` or `python` |
| `name` | TEXT NOT NULL | the base's simple name |
| `base_ids` | BIGINT[] NOT NULL | the project's candidate types, those above the ambiguity cap included |
| `targets` | TEXT[] NOT NULL | `"<module or namespace>:<type chain>"` where the base may be outside the project |
| `guessed` | BOOLEAN NOT NULL | `base_ids` came from the project-wide step or has several members |

### `dispatch_calls`: one row per call reference (research R3)

| Column | Type | Meaning |
|---|---|---|
| `id` | BIGSERIAL PK | |
| `source_type`, `source_id` | TEXT CHECK (`symbol`, `file`), BIGINT | the caller |
| `language`, `name`, `line` | TEXT, TEXT, INT | the call |
| `type_ids` | BIGINT[] NOT NULL | declared types in the project |
| `targets` | TEXT[] NOT NULL | declared types outside the project |
| `types` | INT NOT NULL | number of effective types |
| `name_candidates` | BIGINT[] NOT NULL | today's name match (research R5) |

Indexes: `(language, name)`; `(source_type, source_id)`; GIN on `name_candidates`.

### `symbols.explicit_interface`

TEXT NULL: simple name of the interface a C# member implements explicitly.

`edges` needs no new provenance: calls to abstract methods stay `syntax` / `inferred`. Dispatch is
computed, never stored.

## Lifecycle

The code stage replaces `type_bases`, `dispatch_calls`, `dispatch_meta` and, without a data
declaration, `python_reexports` in one transaction right after the syntax edges and before the HTTP
facts step. A SCIP id that several files declare, or that has no symbol row, is skipped and counted,
as for edges. A member with no supported source file gets empty facts.

## In memory

- `resolve.Resolution` gains `Bases []BaseFact` and `AbstractCalls []AbstractCall`, keyed by SCIP id.
- `dispatch.Hierarchy`: types of every member by `(repo, id)`, resolved base links with certainty,
  children, and per type whether it has an unresolved base.
- `dispatch.Result`: abstract methods, implementation groups, `Certain`, count.
