# Plan: C# test-project detection by exact ids

Design: [2026-12-09-csharp-test-project-detection-design.md](../specs/2026-12-09-csharp-test-project-detection-design.md).

## Global constraints

- Only `internal/syntax/projects.go` and its tests change in code; `BuildProjectIndex`'s signature and
  `Project.IsTest` stay as they are.
- Standard library only (`encoding/xml`); no new dependency, no cgo.
- Fixtures are synthetic; no real project or company names.
- Commit messages: one line, no trailer.

## Task 1: exact-id detection (TDD)

1. In `internal/syntax/projects_test.go`, extend `TestProjectFor_CSharpTestProjectDetection` (keep every
   existing case and its expected value) with these, and watch the new ones fail first:
   - `XunitXml.TestLogger` package only → production (the reported bug)
   - `XunitXml.TestLogger` plus `xunit` → test
   - a comment `<!-- run with xunit -->` and nothing else → production
   - `Microsoft.NET.Test.Sdk` plus `<IsTestProject>false</IsTestProject>` → production
   - `<IsTestProject>true</IsTestProject>` alone → test
   - `<Project Sdk="MSTest.Sdk/3.6.0">` → test; `<Sdk Name="MSTest.Sdk" />` → test
   - old-style file with the MSBuild `xmlns` and `<Reference Include="nunit.framework, Version=2.6.4.14350, Culture=neutral" />` → test
   - a multi-line `<PackageReference\n  Include="xunit.v3"\n  Version="1.0.0" />` → test
   - malformed XML after a production reference (`<Project><ItemGroup><PackageReference Include="Serilog" />`, unclosed) → production
   - `Foo.Tests.csproj` still → test by name (unchanged rule 1)
2. Replace the substring loop in `isTestCsproj` with the decoder-based rule from the design: name rule,
   then explicit `IsTestProject`, then exact package/reference ids and `MSTest.Sdk`. Delete
   `testProjectRefs`; put the id set in a `map[string]bool` with a comment pointing at research R10.
3. `go test ./internal/syntax/...` passes; `make vet` and `make fmt` are clean.

**Done when**: every case above passes, the old cases keep their expected values, and the package's
other tests are unchanged and green.

## Task 2: docs that state the rule

- `specs/001-multi-language-indexing/research.md` R10: replace the substring decision with the design's
  rule (short; link the design for the id list), and add a line on why (the logger-package case).
- `specs/001-multi-language-indexing/data-model.md:71`: the same rule in one sentence.
- `docs/operations.md:404` ("Test code is skipped"): C# test project = name ends in `.Tests`/`.Test`,
  `IsTestProject`, or an exact test-framework or test-SDK reference.
- `docs/tasks.md`: move the P0 row to Recently Done with evidence (function, test name).
- Move the design and this plan to `docs/history/superpowers/{specs,plans}/` (no live doc cites them
  once R10 carries the rule).

**Done when**: `rg -n -i "xunit" docs specs/001-multi-language-indexing` shows only the new wording.

## Task 3: verify and ship

- `make build && make test` green.
- Final review of the whole diff against the design.
- Push, open the PR, watch CI.
