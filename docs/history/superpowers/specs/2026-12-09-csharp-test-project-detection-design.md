# Design: C# test-project detection by exact ids

Task: `docs/tasks.md` P0 row "C# test-project detection matches package names by substring".
Rule being replaced: spec 001 [research R10](../../../../specs/001-multi-language-indexing/research.md#r10-test-project-detection-for-c).

## Problem

`isTestCsproj` (`internal/syntax/projects.go`) marks a `.csproj` as a test project when its lower-cased
text contains `xunit`, `nunit`, `mstest` or `microsoft.net.test.sdk` anywhere. A production project that
references a test logger package (`XunitXml.TestLogger`), or merely mentions one in a comment or path,
is classified as test, and the code stage drops every one of its files. The decision run lost one
service's 259 files and all its endpoints this way.

## Principle

The two errors are not symmetric. Calling a production project "test" silently removes real code from
the index, and nothing downstream can recover it. Calling a test project "production" adds noise (test
calls appear as callers). So say "test" only on explicit evidence, and default to production.

## Rule

A `.csproj` is a test project when, in order:

1. Its file name ends in `.Tests` or `.Test` (case-insensitive). Unchanged from R10.
2. Otherwise, if it sets `<IsTestProject>` to `true` or `false`, that value decides (MSBuild's own switch;
   an explicit `false` overrides any reference below). The last value in the file wins; `Condition`
   attributes are ignored (best effort, no MSBuild evaluation).
3. Otherwise it is a test project when it declares any of:
   - a `PackageReference` or `Reference` whose `Include` id is exactly (case-insensitive) one of
     `xunit`, `xunit.core`, `xunit.v3`, `xunit.v3.core`, `nunit`, `nunit.framework`, `mstest`,
     `mstest.testframework`, `microsoft.visualstudio.qualitytools.unittestframework`,
     `microsoft.visualstudio.testplatform.testframework`, `microsoft.net.test.sdk`, `tunit`,
     `tunit.core`. For `Reference`, the id is the text before the first comma
     (`nunit.framework, Version=2.6.4, ...`). An `Include` holding `a;b` is split on `;`.
   - the test SDK `MSTest.Sdk`: in the `Project` element's `Sdk` attribute (split on `;`, a
     `/version` suffix stripped), an `<Sdk Name="...">` element, or an `Import`'s `Sdk` attribute.
4. Otherwise it is production. An unreadable or malformed file is production for whatever was not
   parsed before the error (same as today's read-error rule).

Parsing uses `encoding/xml`'s token decoder on local element names (so old-style files with the
MSBuild `xmlns` work), compared case-insensitively. Comments and text outside `IsTestProject` are never
matched, which removes the "mentioned somewhere" false positives.

Left out on purpose: assertion-only packages (`xunit.assert`, `FluentAssertions`, `Moq`). A library that
uses them is test-support code at most, and the cheap error is to index it.

## Consequences

- An incremental `lens index` picks the fix up without `--full`: wrongly excluded files were never stored,
  so they come in as new; a project that flips to test leaves the candidate set and its rows are deleted
  as stale (`workList` → `DeleteStaleFiles`).
- A test project that uses a framework not on the list is indexed as production until the list grows.
- Docs that state the old rule change in the same PR: R10 and `data-model.md` in spec 001, and the
  "Test code is skipped" line in `docs/operations.md`.
