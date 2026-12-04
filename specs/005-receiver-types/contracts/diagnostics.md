# Contract: Resolution Diagnostics Log

Spec 005 adds no agent-facing field (FR-010): MCP payloads, `lens --json` output and edge
properties are unchanged. The only new output is an operator-facing log line (FR-013), which is
diagnostic and may change without notice.

One line per language and project with C#/Python symbols, at info level, from `lens index` /
`lens index-all` during the code stage:

```text
syntax resolution  language=python project=<key> typed=<n> typed_outside=<n> kept=<n> by_name=<n> no_edge=<n>
```

| Field | Meaning |
|---|---|
| `typed` | calls resolved through the receiver's type (declaration or constructor) |
| `typed_outside` | typed calls with no edge because the type is outside the project |
| `kept` | typed calls that kept today's answer: interface or abstract type, or an outside type a project type derives from (FR-008) |
| `by_name` | calls on an untyped receiver resolved by the name-based steps |
| `no_edge` | calls on an untyped receiver with no candidate, or more than the ambiguity cap |

Each call reference with a source symbol counts in exactly one field. Documented in
`docs/operations.md` (logs).
