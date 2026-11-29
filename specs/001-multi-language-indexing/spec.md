# Feature Specification: C# and Python Code Indexing

**Feature Branch**: `001-multi-language-indexing`

**Created**: 2026-11-29

**Status**: Draft

**Input**: User description: "Add C# and Python code indexing to ProjectLens, alongside Go." (Full description, including the why, the resolution rules, scope, and success criteria, was provided with the `/speckit-specify` call and is reflected below.)

## Context

The primary user works in C# and Python codebases. ProjectLens indexes only Go today, so
agents working in those repositories get no structural context and rediscover the
architecture every session. Worse, pointing ProjectLens at a C#/Python-only repository
today reports success with an empty index.

The target repositories are mixed: one repository holds several C# and Python projects in
separate folders. This feature covers understanding code **within** each language.
Dependencies **between** services across the network (HTTP, gRPC, queues, generated
clients) are a separate, later feature that builds on this one.

## Clarifications

### Session 2026-11-29

Answered by the orchestrating agent under the owner's standing instruction to adopt the recommended option.

- Q: Should an unqualified call resolve to a same-file/same-module/same-namespace definition before considering imports? → A: Yes. Narrowing order: enclosing class and its known bases, then same file, then same module (Python) or namespace (C#), then import/using statements, then project boundary.
- Q: Is a C# partial class one type symbol or one per part? → A: One type symbol, located at the part whose file path sorts first; members of every part attach to it.
- Q: Should the index run record per-language results? → A: Yes. Per-language file, symbol, and relationship counts and any degraded reason, visible in run records, index status, and the report (additive fields).
- Q: Is "~3,000 files in under 5 minutes, excluding embeddings" the performance target? → A: Yes, confirmed.
- Q: Are Jupyter notebooks (.ipynb) and .pyi stub files in scope? → A: No, both out of scope for this feature.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Index a mixed repository and find its C# and Python code (Priority: P1)

A developer points ProjectLens at a repository containing a C# project and a Python project
(optionally with Go code too) and runs one index. Their coding agent can then find C# and
Python symbols by name and kind, search them by meaning and by keyword, ask for a C#
namespace or Python module and get its exported symbols, and see which language each result
belongs to, filtering by language when it wants to.

**Why this priority**: Without symbols in the index nothing else works. This alone already
stops agents from re-reading the codebase to find where things live, and it fixes today's
silent "empty index" outcome.

**Independent Test**: Index a fixture repository with one C# project and one Python project
and no Go code; ask for known symbols by name, kind, and language; run a semantic and a
keyword search; ask for a namespace's and a module's exported symbols.

**Acceptance Scenarios**:

1. **Given** a repository with only C# and Python code, **When** the user runs a full index,
   **Then** the run completes successfully and reports a non-zero count of files and symbols
   for each language.
2. **Given** an indexed mixed repository, **When** an agent asks for a C# class by name,
   **Then** the result includes its location, kind, signature, namespace, and language "csharp".
3. **Given** an indexed mixed repository, **When** an agent asks for symbols named `run`
   filtered to Python, **Then** only Python symbols are returned.
4. **Given** an indexed mixed repository, **When** an agent asks for a Python module's
   exported symbols, **Then** names with a leading underscore are excluded, and if the module
   defines `__all__` only the names listed there are returned.
5. **Given** a repository containing `bin/`, `obj/`, `.venv/`, and generated files such as
   `*.g.cs` and `*_pb2.py`, **When** it is indexed with default settings, **Then** none of
   those files appear in the index.
6. **Given** a repository where one C# file has a syntax error, **When** it is indexed,
   **Then** the run still succeeds, the other files are fully indexed, and the broken file
   contributes whatever symbols could be recovered.

---

### User Story 2 - See callers and callees, with an honest trust label (Priority: P2)

An agent looking at a C# or Python method asks who calls it and what it calls. It gets the
relationships ProjectLens could resolve from source text, each labelled with how far to
trust it: "inferred" when exactly one candidate matched, "ambiguous" when several did. It
never gets a relationship silently attached to an arbitrary match, and it can tell these
source-text relationships apart from Go's call-graph relationships.

**Why this priority**: Call structure is what lets agents answer "what breaks if I change
this?" It depends on Story 1's symbols, and its value hinges on agents being able to trust
the labels.

**Independent Test**: In the fixture, define a uniquely named method and call it; define a
method name shared by two classes and call it without enough information to pick one; define
a name shared by more candidates than the cap; define the same name in two different projects.
Check the stored relationships for each case.

**Acceptance Scenarios**:

1. **Given** a call whose target, after narrowing, matches exactly one symbol, **When** an
   agent asks for the callee's callers, **Then** the caller appears, marked "inferred" and
   labelled as source-text-derived.
2. **Given** a call whose target matches two candidates after narrowing, **When** an agent
   asks for that call site's callees, **Then** both candidates appear, each marked "ambiguous".
3. **Given** a call whose target matches more candidates than the cap after narrowing,
   **When** the repository is indexed, **Then** no relationship is stored for that call.
4. **Given** a Python project and a C# project that both define a method named `Save`/`save`,
   and a separate pair of Python projects that both define `save`, **When** code in one project
   calls it, **Then** the call never resolves to a symbol in another project or another language.
5. **Given** a `self.helper()` call in Python or `this.Helper()` call in C#, **When** the
   enclosing class (or one of its known base classes) defines that method, **Then** the call
   resolves to that class's method as "inferred", even if other classes define the same name.
6. **Given** a file that imports a specific module or namespace, **When** a called name exists
   in that imported module and also elsewhere, **Then** the imported one is chosen as "inferred".

---

### User Story 3 - See type hierarchies (Priority: P3)

An agent looking at a C# or Python type asks what it derives from and what derives from or
implements it, for example "which classes implement `IRepository`?" or "which classes extend
`BaseHandler`?".

**Why this priority**: Hierarchies explain where behaviour comes from and which
implementations a change affects. They are valuable but less frequently needed than calls.

**Independent Test**: In the fixture, define a C# interface with two implementing classes, a
C# base class with a derived class, and a Python base class with two subclasses; ask for each
type's bases, derived types, and implementors.

**Acceptance Scenarios**:

1. **Given** a C# interface implemented by two classes, **When** an agent asks for the
   interface's context, **Then** both classes are listed as implementors.
2. **Given** a C# or Python base class with subclasses, **When** an agent asks for the base
   class's context, **Then** the subclasses are listed as derived types.
3. **Given** a class, **When** an agent asks for its context, **Then** its base types are
   listed, each with a trust label resolved by the same rules as calls.

---

### User Story 4 - History, coupling, and knowledge for C# and Python (Priority: P3)

An agent asks for the change history of a C# or Python file or symbol, which files tend to
change together with it, and saves or searches knowledge anchored to a C# or Python symbol,
exactly as it can for Go today.

**Why this priority**: These capabilities already work for any file once it is indexed. This
story mostly confirms that the existing behaviour extends to the new languages.

**Independent Test**: Index the fixture (which has a short commit history touching C# and
Python files), ask for file history, symbol evolution, and co-change coupling, then save and
retrieve a knowledge entry anchored to a C# symbol and to a Python symbol.

**Acceptance Scenarios**:

1. **Given** an indexed repository whose history changes a Python file in several commits,
   **When** an agent asks for that file's change history, **Then** those commits are returned.
2. **Given** two C# files that repeatedly change in the same commits, **When** an agent asks
   for coupling of one, **Then** the other is returned.
3. **Given** a knowledge entry anchored to a C# method, **When** an agent searches knowledge
   for that method, **Then** the entry is returned and its anchor resolves to the method.

---

### Edge Cases

- **Syntax errors**: a file that does not fully parse still contributes recoverable symbols
  and never aborts the run.
- **C# overloads**: two methods with the same name and different parameters get distinct,
  stable identifiers.
- **C# partial classes**: a class split across several files is one type symbol, located at
  the part whose file path sorts first; members of every part get distinct identifiers and
  attach to that type.
- **Nested types and functions**: nested C# types and nested Python functions and classes get
  identifiers that include their enclosing scope and do not collide with top-level names.
- **Multiple namespaces in one file** (C#, including file-scoped namespaces): each symbol gets
  the namespace that encloses it.
- **Files outside any project**: a C# file not under any project file, or a Python file not
  under any project root, belongs to an implicit repository-level project for that language.
- **Dynamic `__all__`**: when `__all__` cannot be read as a literal list, the leading
  underscore rule decides what is exported.
- **Inherited methods via `self`/`this`**: a call to a method defined on a base class
  resolves through known base classes; if the base class cannot be found, normal narrowing
  applies.
- **Go stage failure**: a Go package that fails to load does not stop C# and Python indexing.
  The run reports the Go stage as degraded with the reason.
- **No supported files**: a repository with no Go, C#, or Python files completes and clearly
  reports that no supported source files were found, rather than reporting a silent success.
- **Non-UTF-8 or binary files with a source extension**: they are skipped with a warning.
- **Very large source files**: they are indexed without breaking the bounded chunk size that
  Go chunks already respect.

## Requirements *(mandatory)*

### Functional Requirements

**Indexing coverage**

- **FR-001**: The system MUST index C#, Python, and Go source files from a single repository
  in one index run, detecting each file's language from its file type.
- **FR-002**: The system MUST complete indexing for a repository that contains no Go code.
- **FR-003**: A failure in one language's processing MUST NOT abort indexing of the other
  languages; the failure MUST be visible in the run's recorded status.
- **FR-004**: The system MUST NOT require the target repository to be restored, built, or
  compiled, and MUST NOT require any language toolchain or runtime on the indexing machine
  beyond ProjectLens itself.
- **FR-005**: A file that fails to parse cleanly MUST still contribute the symbols that can be
  recovered from it, and MUST NOT abort the run.
- **FR-006**: By default the system MUST exclude build-output, dependency, and
  virtual-environment directories (at least `bin/`, `obj/`, `.venv/`, `venv/`,
  `__pycache__/`, `site-packages/`, `node_modules/`) and generated files (at least `*.g.cs`,
  `*.Designer.cs`, `*_pb2.py`, `*_pb2_grpc.py`).
- **FR-007**: Users MUST be able to adjust the include and exclude patterns per project
  through the index configuration, and those patterns MUST take effect for every language.
- **FR-008**: The system MUST skip C# and Python test code, consistent with Go: at least
  `test_*.py`, `*_test.py`, `conftest.py`, files under `tests/` folders, and C# test projects
  (projects whose name ends in `.Tests` or `.Test`, or that reference a test framework).

**Symbols**

- **FR-009**: The system MUST record C# symbols for types (classes, structs, records,
  interfaces, enums, delegates) and members (methods, constructors, properties, fields, events).
  It MUST record Python symbols for classes, functions, methods (including async), and
  module-level variables.
- **FR-010**: Each symbol MUST record its language, kind, location, signature as written,
  documentation comment or docstring when present, and "package": the enclosing namespace for
  C#, and the dotted module path for Python.
- **FR-011**: Each symbol MUST carry an identifier that is unique within the repository and
  identical across full re-indexes of unchanged source. This includes C# overloads, partial
  classes, nested types, and Python nested functions and classes.
- **FR-012**: "Exported" MUST mean `public` for C#. For Python it MUST mean no leading
  underscore, or membership in `__all__` when the module defines `__all__` as a literal list.

**Relationships**

- **FR-013**: The system MUST record call relationships and inheritance/implementation
  relationships between C# symbols, and between Python symbols, derived from source text alone.
- **FR-014**: Relationships derived from C#/Python source text MUST be labelled with a source
  distinct from Go's call-graph and type-checker sources, so agents can tell them apart.
- **FR-015**: Before matching a referenced name, the system MUST narrow the candidates using,
  in this order: the enclosing class and its known base classes (for `self.`/`this.` and
  unqualified member calls), then definitions in the same file, then the same Python module
  or C# namespace, then the file's import/using statements, and finally the project the file
  belongs to (C# project file or Python project root). The first step that yields at least
  one candidate decides the candidate set.
- **FR-016**: When exactly one candidate remains, the system MUST store one relationship
  marked "inferred". When between two and the cap remain, it MUST store one relationship per
  candidate, each marked "ambiguous". When none remain or more than the cap remain, it MUST
  store nothing. The default cap is 5, and it MUST be configurable.
- **FR-017**: Relationships MUST never cross languages or projects, and MUST never be attached
  to an arbitrarily chosen candidate. This rule applies to Go relationship lookups as well:
  a Go relationship MUST never resolve to a C# or Python symbol.
- **FR-018**: Module/namespace import relationships are NOT recorded by this feature.

**Agent-facing surfaces**

- **FR-019**: Symbol lookup and code search MUST return C# and Python symbols, MUST include
  each result's language, and MUST accept an optional language filter.
- **FR-020**: Symbol context MUST include, for C# and Python symbols, callers, callees, base
  types, derived types, and implementors (for interfaces and base classes), each with its
  trust label and source.
- **FR-021**: Package lookup MUST accept a C# namespace or Python module and return its
  exported symbols.
- **FR-022**: Change history, co-change coupling, symbol evolution, and knowledge anchoring
  MUST work for C# and Python files and symbols as they do for Go.
- **FR-023**: All agent-facing contracts (tool names, input parameters, output fields, CLI
  JSON output, agent skills and hooks) MUST change backward compatibly. Existing names keep
  working; new fields, kinds, and filter values are additive.
- **FR-024**: Agent skill and hook guidance that describes non-Go code as out of scope MUST be
  updated to describe the supported languages and the trust labels.

**Safety and compatibility**

- **FR-025**: Indexing MUST remain read-only on the target repository, and MUST NOT send any
  source content off the machine.
- **FR-026**: Indexing a Go-only repository MUST produce the same files, symbols, and
  relationships as before this feature. Go's existing resolution quirks are fixed in separate
  work, except that lookups are scoped to the Go language (FR-017).
- **FR-027**: Incremental re-indexing MUST keep relationships consistent. When symbols are
  removed or added, relationships that pointed at removed symbols are removed, and affected
  relationships are re-resolved under FR-015 and FR-016.
- **FR-028**: Each index run MUST record, per language, the number of files, symbols, and
  relationships indexed and any degraded or failed status with its reason. Index status and
  the report MUST show these per-language results as additive fields.

### Key Entities

- **Source file**: a file in the target repository, with its language (go, csharp, python),
  its project, and its test and generated classification.
- **Project**: a unit that bounds name resolution. For C# it is a project file and the files
  beneath it; for Python it is a project root (a directory with project metadata) and the
  files beneath it. Files outside any project form an implicit repository-level project per
  language.
- **Symbol**: a named code element, with its language, kind, package (namespace or module),
  signature, documentation, location, exported flag, and stable identifier.
- **Relationship**: a typed link between two symbols (calls, inherits, implements), with its
  source (Go call graph, Go type checker, or source text), its trust label (inferred or
  ambiguous for source-text links), and a confidence score.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On a mixed fixture repository with one C# project and one Python project, one
  index run records files, symbols, searchable chunks, history, calls, and inheritance for
  both languages, with zero manual configuration beyond pointing at the repository.
- **SC-002**: For C# and Python symbols, every agent-facing capability listed in FR-019 to
  FR-022 returns correct structured results, and the end-to-end smoke check covers each one.
  Table context still lists tables found in migrations but is not expected to show C#/Python
  code references.
- **SC-003**: In the fixture's resolution cases, 100% of single-candidate calls are marked
  "inferred", 100% of within-cap multi-candidate calls appear once per candidate marked
  "ambiguous", 0 relationships are stored for over-cap names, and 0 relationships cross a
  project or language boundary.
- **SC-004**: Two consecutive full re-indexes of an unchanged repository produce identical
  symbol identifiers (100% match).
- **SC-005**: Indexing ProjectLens itself produces the same Go files, Go symbols, and Go
  relationships before and after this feature (zero differences). Its few Python helper
  scripts are newly indexed, which is expected.
- **SC-006**: Code-stage indexing of a mixed C#/Python repository of about 3,000 source files
  completes in under 5 minutes on a typical developer laptop, excluding embedding generation
  (target confirmed in clarification).
- **SC-007**: An agent can answer "who calls X?" and "what implements Y?" for a C# or Python
  symbol with one query each, instead of reading source files.

## Assumptions

- Target users run ProjectLens locally against repositories they own. Mixed repositories
  hold C# and Python projects in separate folders.
- Per-file language detection by file type is sufficient: `.cs` for C#, `.py` for Python, and
  `.go` for Go. `.pyi` stub files and Jupyter notebooks (`.ipynb`) are not indexed.
- A Python project root is the nearest ancestor directory containing `pyproject.toml`,
  `setup.py`, or `setup.cfg`. Python module paths are relative to that root, or to its `src/`
  directory when one exists. Without one, they are relative to the repository root.
- Embedding and summarization providers stay as they are; LLM summaries for namespaces and
  modules follow the existing opt-in summarization setting, and exported-symbol listings work
  without it.
- Database reads/writes from SQL or ORMs inside C#/Python code are out of scope;
  migration-file schema parsing already works for any language.
- Out of scope (later work): cross-service dependency relationships (REST, gRPC/.proto,
  queues, generated clients), module/namespace imports, indexing test code for any language,
  compiler-precise resolution for C#/Python, Go modules not at the repository root, and
  languages beyond C#, Python, and Go.
