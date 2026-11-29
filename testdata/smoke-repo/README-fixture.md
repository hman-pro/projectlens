# Smoke fixture

`internal/smoketest` copies this directory into a temporary git repository and
indexes it. It holds one Go module plus the C# and Python projects used to check
multi-language indexing (see `specs/001-multi-language-indexing/quickstart.md` §3).

| Path | Exercises |
|---|---|
| `main.go`, `widget/`, `migrations/` | Go symbols, call graph, datastore references |
| `services/billing/` | C# project `Acme.Billing`: interface + 2 implementations, base/derived class, `Charge` overloads, partial `Ledger` over 2 files, unique `ComputeTax`, `Render` on 2 classes (ambiguous), `Notify` on 6 classes (over the cap), `Broken.cs` syntax error |
| `services/reports/` | Python project: `BaseReport` subclasses, `self._format()`, `__all__`, `_private_helper`, unique `build_rows`, `save` imported from `reports.util` |
| `services/notify/` | Second Python project that also defines `save` and `build_rows`; calls must never cross projects |

## Must-be-excluded files

Committed here, and must never be indexed:

- `services/billing/Api.g.cs` (generated)
- `services/reports/reports/api_pb2.py` (generated)
- `services/reports/tests/test_service.py` (Python test)
- `services/billing.Tests/` (C# test project)

Not committed, because `.gitignore` ignores `bin/` and build output does not
belong in git. The smoke and integration helpers must create these in the
temporary copy before indexing:

- `services/billing/bin/Debug/Gen.cs`
- `services/billing/obj/X.cs`
- `services/reports/.venv/lib/x.py`
