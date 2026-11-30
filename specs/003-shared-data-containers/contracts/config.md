# Contract: Data Declaration (`datastore.data` in the workspace config)

The declaration lives under `datastore.data` in the index config named by the **workspace's**
`config_path` (`configs/workspaces.yaml`). It applies to every member, including members with
their own `config_path` (their file supplies every other setting). A member's own
`config_path` must not contain `datastore.data`: registry validation fails with
`member <m> of workspace <w>: datastore.data belongs in the workspace config_path`.

The shipped `configs/index.yaml` carries no declaration. Without one, indexing behaves exactly
as before (FR-010).

## Shape (generic example)

```yaml
datastore:
  data:
    stores:                         # optional; per store kind
      - kind: cosmos                # free value; "cosmos" has built-in defaults
        databases: [main, archive]  # optional; candidates for ambiguous answers (else: all
                                    # databases named by access classes of this kind)
      - kind: docstore              # a kind without built-in defaults
        sdk_methods:
          read: [find, find_one]
          write: [insert_one, update_one, delete_one]
        container_getters:
          - { call: collection, arg: 0 }

    catalogs:
      - { language: python, class: shop_lib.catalog.Containers, kind: cosmos }
      - { language: csharp, class: Orders.Data.ContainerNames, kind: cosmos }

    access_classes:
      - language: python
        class: shop_lib.db.MainDb
        kind: cosmos
        database: main
        inner: { archive: shop_lib.db.ArchiveDb }   # attribute → access class
        methods:
          - { name: query,         container_arg: 0, direction: read }
          - { name: upsert,        container_arg: 1, direction: write }
          - { name: merge,         container_arg: 0, direction: readwrite }
          - { name: partition_key, container_arg: 0, direction: none }
        container_getters:
          - { subscript: containers }               # self.containers[X]
      - language: csharp
        class: Orders.Data.SharedRecords
        kind: cosmos
        database: main
        container_getters:
          - { call: containers, arg: 0 }            # delegate containers(X)

    exclude:
      classes: [shop_lib.local.LocalCache]
      modules: [shop_lib.migrations]               # Python module or C# namespace prefix
      paths: ["**/vendored/**"]
```

## Keys

| Key | Required | Meaning |
|---|---|---|
| `stores[].kind` | yes | Store kind, free text `[a-z0-9_]+`. |
| `stores[].databases` | no | Databases of that kind, for ambiguous candidates. |
| `stores[].sdk_methods.read` / `.write` | no | Method names that read or write when called on a container object. A declared name replaces its built-in direction; a name in both lists is `readwrite`. |
| `stores[].sdk_methods.ignore` | no | Built-in names to drop for this kind. |
| `stores[].container_getters` | no | Ways to get a container object anywhere (merged over defaults). |
| `catalogs[].language` | yes | `python` or `csharp`. |
| `catalogs[].class` | yes | Qualified class: Python `module.Class`, C# `Namespace.Class` (nested: `Namespace.Outer.Inner`). |
| `catalogs[].kind` | yes | Store kind of its containers. |
| `access_classes[].language`, `.class`, `.kind` | yes | As for catalogs. |
| `access_classes[].database` | yes | The database every instance uses. |
| `access_classes[].inner` | no | Map of attribute name → qualified access class. |
| `access_classes[].methods[].name` | yes | Method name. |
| `access_classes[].methods[].container_arg` | yes | Argument position (int ≥ 0) or keyword name (string). |
| `access_classes[].methods[].direction` | yes | `read`, `write`, `readwrite` or `none`. |
| `access_classes[].container_getters` | no | Getters that apply inside this class and on its instances. |
| `container_getters[]` | — | Exactly one of `call: <name>` (method, function or delegate call; `arg` default 0) or `subscript: <attribute or name>`. |
| `exclude.classes` | no | Qualified classes whose bodies contribute nothing. |
| `exclude.modules` | no | Python module or C# namespace prefixes (dotted); everything under them contributes nothing. |
| `exclude.paths` | no | doublestar globs on repo-relative paths, matched in every member. |

## Built-in defaults for kind `cosmos`

Listed in [research.md § R11](../research.md#r11-built-in-sdk-defaults). A declaration may add
names, change a default's direction, or drop it with `ignore`.

## Validation (FR-019)

`config.Load` does not validate this subtree, so `lens-mcp`, `lens-tui` and `lens status` start
with a bad declaration. `DataDeclaration.Validate()` runs in `reindex`, `bootstrap`,
`index-all` and `index-datastore` before any stage; an error stops the command with a non-zero
exit.

- YAML decodes strictly: unknown keys are errors (`datastore.data.catalogs[1]: unknown key "kinds"`).
- Required keys present and non-empty; `language` and `direction` in their sets; `kind` matches
  `[a-z0-9_]+`; `container_arg` is an int ≥ 0 or a non-empty string; each getter has exactly one
  of `call`/`subscript`.
- Catalog and access-class qualified names are unique; `inner` targets are declared access
  classes; an access class's `kind` has a store entry or built-in defaults, or declares methods.

Errors name the path of the offending key. Declarations that match nothing are not errors:
they are reported by `index_status` (see [mcp-tools.md](mcp-tools.md)).
