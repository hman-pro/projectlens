# Agent Setup

How to wire ProjectLens into your AI coding assistant. This is the **end-user
guide** — you've already followed the [Quick Start](../README.md#quick-start)
and your MCP server is running on `http://localhost:8484`. Each repository
gets its own endpoint, `/<workspace>/<repo>/mcp` — see
[Connect Your Agent](#connect-your-agent).

If you're here to **contribute** to ProjectLens itself, see
[`CLAUDE.md`](../CLAUDE.md) instead. If you need the system map before
wiring an agent, see [`architecture.md`](architecture.md). For daily
server, CLI, TUI, Docker, and troubleshooting commands, see
[`operations.md`](operations.md).

---

## Table of Contents

- [Connect Your Agent](#connect-your-agent)
- [Install the Skills](#install-the-skills)
- [Install the Hooks](#install-the-hooks)
- [Let Your Agent Declare Python Import Roots](#let-your-agent-declare-python-import-roots)
- [Check, Repair, and Uninstall](#check-repair-and-uninstall)
- [Limitations](#limitations)
- [How It All Fits Together](#how-it-all-fits-together)
- [Verifying It Works](#verifying-it-works)
- [Troubleshooting](#troubleshooting)

---

## Connect Your Agent

ProjectLens works with any agent that supports the [Model Context
Protocol](https://modelcontextprotocol.io). Every repository ProjectLens
indexes is a member of a **workspace** (declared in
`configs/workspaces.yaml`; see [`operations.md#workspaces`](operations.md#workspaces)),
and the MCP URL names both:

| URL | Use |
|---|---|
| `http://localhost:8484/<workspace>/<repo>/mcp` | One repository. That repository is the session's home; tools search it by default and reach the other members through their `repo` argument. This is what `lens agent install` writes. |
| `http://localhost:8484/<workspace>/mcp` | The whole workspace, with no home. Tools search every member by default. |

The demo workspace is `projectlens/projectlens`:
`http://localhost:8484/projectlens/projectlens/mcp`.

`lens agent install` wires Claude Code or Codex into one repository for you
alone. Run it from inside a member repository. It needs a built `lens`
binary; see [`operations.md`](operations.md) for the Make targets.

The URL it writes comes from, in order:

1. `--url <url>`;
2. `--repo <slug>` (with `--workspace <slug>` unless it is the default or only
   workspace): that member's URL, and install targets that member's
   directory;
3. the workspace member whose path is this repository's git root (only
   within `--workspace` when given).

The port is `--port`, else `$PROJECTLENS_MCP_PORT`, else 8484. The registry
is found as described in [`operations.md#registry`](operations.md#registry)
(`--registry` overrides it).

If the repository belongs to no workspace, install stops:

```text
repository /src/foo is not a member of any workspace in .../configs/workspaces.yaml; add it to a workspace (root: or repos:) and run lens workspace sync, or pass --url
```

Add it under a workspace's `root:` or `repos:`, run `lens workspace sync`,
restart `lens-mcp` so it mounts the new endpoint, and install again.

### What install writes

Install is personal: nothing it writes shows up in `git status`.

| Agent | MCP entry | Skills | Hooks |
|---|---|---|---|
| Claude Code | `.mcp.json` (`mcpServers.projectlens`) | `.claude/skills/` | `.claude/settings.local.json` |
| Codex | `.codex/config.toml` (`mcp_servers.projectlens`) | `.agents/skills/` | none (Codex has no hooks) |

It also records what it owns in `.projectlens/agent-manifest.json`.

Example (Claude Code):

```text
$ lens agent install claude
  written   .mcp.json                          (mcpServers.projectlens)
  written   .claude/skills/capture-knowledge/
  written   .claude/skills/use-projectlens/
  written   .claude/settings.local.json        (4 hooks)
  written   .git/info/exclude                  (5 paths)
```

Add `--dry-run` to see what would change without writing anything. Re-running
install is safe: items that are already current are left alone and stale
ones are updated.

### Keeping the wiring out of git

- Every path install creates is listed in a marked block in your
  repository's `.git/info/exclude`, never in `.gitignore`. That file is
  local to your clone, so teammates see nothing.
- **Do not hand-edit the marked block.** It belongs to lens; lines you add
  inside it are dropped on the next run. Put your own excludes outside the
  block.
- A file git already tracks is never written. Install prints the entry for
  you to add by hand and reports the item as `manual`.
- If you already had an untracked `.mcp.json`, `.claude/settings.local.json`,
  or `.codex/config.toml`, install edits it in place. It keeps its own
  visibility in `git status` and all its other content. JSON files are
  re-serialized (2-space indent, sorted keys), so expect a formatting diff.
- A hand-written `mcp_servers.projectlens` definition in
  `.codex/config.toml` outside the managed block is never rewritten: the same
  URL counts as `current`, a different URL is `blocked`.
- Content you edited is never overwritten or removed without `--force`.
  `--force` still never writes a tracked file and never writes through a
  symlink.

### Linked worktrees

All worktrees of a repository share one `.git/info/exclude`. Each worktree
gets its own marked block, and install only wires the worktree you run it in.
Run `lens agent install` in every worktree you use. The exclude patterns
still apply to every worktree of the repository, so an untracked file with
the same name in another worktree (for example its own `.mcp.json`) is
hidden from `git status` there too.

### Claude Code

```bash
lens agent install claude
```

Then restart Claude Code in the repo, run `/mcp`, and approve the
`projectlens` server (Claude Code asks before using a project-scoped
server). Finish with `lens agent doctor claude`.

[`agent/claude/CLAUDE.md.snippet`](../agent/claude/CLAUDE.md.snippet) is
optional always-on prompt text you can paste into your `CLAUDE.md`. Install
does not write it.

To wire several repositories, run install in each one; each gets its own
`/<workspace>/<repo>/mcp` URL. An agent in one repository can still query
the others through the `repo` argument.

> **Changed in 0.1 (workspaces).** The old `/mcp` and `/<slug>/mcp` URLs are
> gone, `search_go_context` is now `search_code`, and both skills and the
> SessionStart and Stop hooks were updated for the `repo` argument and the
> new `index_status` shape. After upgrading, run `lens agent install
> <claude|codex>` again in each repository: it rewrites the MCP URL and
> refreshes the skills and hooks (`lens agent status` reports them `stale`
> until then).

### Cursor

Cursor is not covered by `lens agent`. Settings → MCP → **Add new MCP
server**. Fill in:

- **Name:** `projectlens` (or `projectlens-<repo>` when wiring several repositories)
- **Type:** `streamable-http`
- **URL:** `http://localhost:8484/<workspace>/<repo>/mcp`

Cursor will list the ProjectLens tools the next time you open the agent
panel.

### Codex

```bash
lens agent install codex
```

Then open Codex in the repo and **trust the project**: Codex ignores
`.codex/config.toml` in projects it does not trust. Finish with
`lens agent doctor codex`.

Codex has no hooks, so install prints an AGENTS.md snippet at the end. Paste
it into your repo's `AGENTS.md` for always-on guidance (the source is
[`agent/codex/AGENTS.md.snippet`](../agent/codex/AGENTS.md.snippet)). The
snippet tells Codex to pass `source: "codex"` to `save_knowledge` so the
audit trail distinguishes agents.

### Other MCP-compatible agents

These are manual steps; `lens agent` does not cover them. Any client that
supports Streamable HTTP MCP works (Cline, Continue, Windsurf, Zed, custom
agents built on the Anthropic / OpenAI SDKs, ...). Point it at
`http://localhost:8484/<workspace>/<repo>/mcp` (or `/<workspace>/mcp` for
the whole workspace) — that one URL is everything the agent needs. The agent loop can call the ProjectLens tools
like any function-calling tool.

---

## Install the Skills

Skills tell the agent **when** and **how** to use ProjectLens. Without them,
the agent has the tools but might not reach for them. Two skills ship with
ProjectLens:

| Skill | What it does |
|---|---|
| `use-projectlens` | **Mandatory.** Forces the agent to call ProjectLens BEFORE Read/Grep/Glob for any question about code structure, behavior, history, data flow, or impact. Bundles workflows for trace, debug-test, change-impact, and data-flow questions. |
| `capture-knowledge` | Detects durable lessons / conventions / decisions during a session and persists them via `save_knowledge`, so future sessions can search them. |

### Install

`lens agent install claude` or `lens agent install codex` installs both
skills (see [Connect Your Agent](#connect-your-agent) for where they go).
There are no manual copy or symlink steps.

### `use-projectlens` at a glance

The skill encodes one rule and four workflows:

**The rule.** Before opening files, grepping, or listing directories to
answer a question about what the code does, where it lives, who calls it,
what it touches in the database, how it has changed, or what depends on it
— call ProjectLens first.

**The workflows:**

| Question type | Tools, in order |
|---|---|
| "Where is X implemented?" / "How does Y work?" | `find_symbol` → `get_symbol_context` → `get_package_summary` |
| "Why is this test failing?" | `search_code` → `get_symbol_context` → read test + production file |
| "What breaks if I change X?" | `find_symbol` → `get_symbol_context` → `get_coupling` → `get_package_summary` (per affected pkg) |
| "Which code reads/writes table or container T?" | `get_data_context` (pass `database` when ambiguous; `list_data_containers` for an overview) → `get_symbol_context` on top writer |
| "Who calls this HTTP endpoint? What does service R call?" | `get_http_links` (`callers` before changing an endpoint; `dependencies`, `dependents`, `map` for service dependencies) → `get_symbol_context` on the handler |

The skill also tells the agent when to widen a query with `repo`: the home
repository by default, a member slug for a question about another service,
and `"*"` for "who else defines or uses X" across services. It reads
`scope.skipped` and `scope.truncated`, re-asks with `repo` on an
`ambiguous_repo` answer, and checks `index_status` with `repo: "*"` before
trusting a cross-repo answer.

Full details in [`agent/skills/use-projectlens/SKILL.md`](../agent/skills/use-projectlens/SKILL.md).

> **Changed with C# and Python indexing (2026-11-29).** The `use-projectlens`
> skill now covers Go, C#, and Python: the `language` filter, how to read
> `provenance: syntax` with `confidence_class` `inferred` / `ambiguous`, the
> new `bases` / `derived` fields, and what stays out of scope (test code,
> imports, cross-service calls; HTTP links came later, see below). The PreToolUse hook no longer says to ignore
> non-Go edits; it applies to exported Go, C#, and Python symbols. After
> upgrading ProjectLens, `lens agent status` reports these items as `stale`;
> run `lens agent install <claude|codex>` to update them. The tool changes
> themselves are listed in [`operations.md`](operations.md#mcp).

> **Changed with cross-service HTTP links (spec 009).** The `use-projectlens`
> skill now tells the agent to call `get_http_links` before changing an HTTP
> endpoint, how to read the `matched`, `model_linked`, `possible`,
> `unresolved` and `external` labels (unresolved callers are candidates to
> check), and that a member in `members_without_facts` is unknown rather than
> callerless. After upgrading, `lens agent status` reports the skill as
> `stale`; run `lens agent install <claude|codex>`. The links need a link run
> first (`lens index-links`, or any workspace index command): see
> [`operations.md`](operations.md#cross-service-http-links).

> **Changed with honest HTTP callers (spec 010).** The `use-projectlens`
> skill now tells the agent that a `get_http_links` callers answer is not
> closed while `not_ruled_out` is non-empty, how to follow `path_source` in
> the code and narrow with `unresolved_repo`, and what `measured` means.
> After upgrading, `lens agent status` reports the skill as `stale`; run
> `lens agent install <claude|codex>`. Run `lens migrate` (catalog migration
> `c003`) and re-index each member once so the answer has path facts; an
> optional host map narrows it further: see
> [`operations.md`](operations.md#cross-service-http-links).

> **Changed with caller value sets (spec 011).** The skill now explains
> `several` calls with `path_patterns`, `path_open_reason`, and the
> `not_fit` part (follow up with `not_fit_repo`). Run `lens agent install
> <claude|codex>` again, run `lens migrate` (catalog migration `c004`) and
> re-index each member once to get value sets.

### `capture-knowledge` at a glance

The skill defines **9 trigger signals** that mean "this is worth
remembering" — user corrections, revealed rules, domain-term clarifications,
non-obvious root causes, design decisions, and so on. When a signal fires,
the agent calls `save_knowledge` with a category, title, body (rule + Why +
How to apply), and an anchor (symbol / package / file / table / none).
Entries are scoped to the repository by default; a convention that holds
across the workspace is saved with `scope: "workspace"`, which is also
required when an anchor lives in another repository (`anchors[].repo`).

Saved entries flow through the normal embedding pipeline. The next time
someone asks about the same symbol or package, the entry surfaces
automatically inside `get_symbol_context`, `get_package_summary`, and
`search_code` — no extra call needed (workspace-scoped entries are found
through `search_knowledge`).

Full details in [`agent/skills/capture-knowledge/SKILL.md`](../agent/skills/capture-knowledge/SKILL.md).

---

## Install the Hooks

Hooks are shell commands the agent harness runs automatically at specific
moments. They turn the skills' guidance into **enforced** behavior. Four
hooks ship in [`agent/claude/settings-snippet.json`](../agent/claude/settings-snippet.json):

| Event | Matcher | What it does |
|---|---|---|
| `SessionStart` | (any) | Reminds the agent to call `index_status` before the first high-impact task this session (change-impact, refactor, data-flow audit, migration planning, deep debug). Quick lookups skip. |
| `PreToolUse` | `Edit \| Write \| MultiEdit` | Reminds the agent: if this edit touches an exported symbol, interface, migration, or shared data container, you must have called `get_symbol_context` / `get_data_context` / `get_coupling` first. STOP and run them if you skipped. |
| `Stop` | (any) | Scans the turn for capture-worthy lessons (the 9 signals). `search_knowledge` first to dedup, then `save_knowledge` (with `source` set) if no matching entry exists. Otherwise stops silently. |
| `Stop` | (any) | `use-projectlens` compliance audit. Flags turns that answered a structural question via Read/Grep/Glob without a prior ProjectLens call. Silent when compliance is clean. |

The hooks are **soft nudges** — they inject `<system-reminder>` blocks the
agent reads on its next step. They don't block tool calls. This is
deliberate: the agent self-corrects without breaking legitimate edits to
private code.

### Install

`lens agent install claude` merges the four hooks into
`.claude/settings.local.json`, keeping any other settings in that file.
Codex has no hooks. Each hook carries an ID prefix so lens can find, update,
and remove its own hooks without touching yours.

---

## Let Your Agent Declare Python Import Roots

Skip this when every Python service has a `pyproject.toml`, `setup.py`,
`setup.cfg` or Django `manage.py` at the directory its imports start from.
Otherwise most calls inside the service are missing from the answers until
its import roots are declared. The repository already states them; ask your
coding agent to copy them into the config:

```text
Declare the Python import roots of this repository for ProjectLens.
1. For each Python service, find the directories it is run with. Look for
   PYTHONPATH in Makefiles, Dockerfiles, CI workflows, .env files and agent
   instructions (CLAUDE.md, AGENTS.md); `pythonpath` in the pytest settings;
   `extraPaths` in the pyright settings; `pathex` in PyInstaller .spec files.
2. Check them against the code: take five imports of the service's own
   modules and name the root that holds each one.
3. Find this repository's config_path in ProjectLens's configs/workspaces.yaml
   and add python.projects to that file: one entry per service, import_roots
   in PYTHONPATH order. Add only roots you found stated or saw imports use.
   If other repositories share the file, give this one its own copy first.
   If there is no config_path, create a file and set it for this repository;
   keep the embedding model and size the workspace uses.
4. Run `lens reindex`, then ask get_symbol_context for a function that another
   module of the service imports, and check that the caller is listed.
Show me the block and where you found each root before you write it.
```

The key and its rules are in
[`operations.md`](operations.md#python-import-roots).

---

## Check, Repair, and Uninstall

### Status

```bash
lens agent status [claude|codex]   # add --json for scripts
```

`status` compares what is on disk with what install would write, and
changes nothing. With no argument it covers every agent you installed.

| State | Meaning | What to do |
|---|---|---|
| `current` | Matches what install would write. | Nothing. |
| `missing` | Not on disk. | `lens agent install <agent>`. |
| `stale` | Lens wrote it, and the canonical asset has since changed. | `lens agent install <agent>` updates it. |
| `modified` | You edited content lens wrote. | Keep it, or `install --force` to overwrite. |
| `unmanaged` | Something is at that path that lens did not write (including a symlinked skill directory). | `install --force` to take it over (a symlink is replaced by a copy), or leave it. |
| `manual` | The file is tracked by git, so lens will not write it. | Add the entry install printed, by hand. |
| `orphaned` | Lens recorded it, but it is no longer in the canonical assets (for example a renamed skill). | `lens agent install <agent>` removes it if you did not change it; `--force` otherwise. |
| `removed-locally` | You deleted a hook lens installed. | Install leaves it removed; `install --force` restores it. |
| `blocked` | A symlink, a foreign definition, or a scratch directory is in the way, and lens will not write through it. | Move the obstacle, then re-run install. |

### Exit codes

| Command | Exit |
|---|---|
| `status` | 0 when everything is `current`; 1 when anything is not, when nothing is installed, and when wiring is still on disk that no manifest owns (see [Limitations](#limitations)). |
| `doctor` | 0 when no check failed; 1 when a check failed, and also 1 when nothing is installed. |
| any | 2 for a usage error (unknown subcommand, bad flag, wrong arguments). |
| `install`, `uninstall` | 0, even when some items were skipped, blocked, or need a manual step. Run `lens agent status` to check the result. |

### Doctor

```bash
lens agent doctor [claude|codex]   # add --json, or --url to check another URL
```

`doctor` checks, in order: the canonical assets are found, the installed
items are current, the server answers at the configured URL, the server's
tool list matches, the installed URL matches the expected one, no
user-level config shadows the project entry, no ProjectLens hook is also
in `.claude/settings.json` (Claude Code only: the old manual setup put them
there, and they would fire twice; doctor names them and you delete them),
the agent will load the entry
(Claude Code approval, Codex trust), and `lens` is on your `PATH`. A
failure prints one next action. A check that cannot be read reliably (the
approval and trust steps) prints a manual instruction.

### Uninstall

```bash
lens agent uninstall <claude|codex|all> [--dry-run] [--force]
```

Uninstall removes only what the manifest says install created or edited:
skills, the lens hooks and MCP entry, and the exclude entries. Your other
settings in shared files stay. Anything you changed is kept unless you pass
`--force`, which still never touches a tracked file or a symlink. A config
file that install created and that is empty after removal is deleted.

---

## Limitations

- If `.projectlens/agent-manifest.json` is deleted, the next install
  recovers ownership from the marked block in `.git/info/exclude` of every
  item that still matches the canonical content. Until then,
  `lens agent status`, `lens agent doctor`, and
  `lens agent uninstall <agent|all>` list the paths the block still hides
  and print the `lens agent install <agent>` command to run, and `status`
  exits 1. With an agent named, `status <agent>` also lists its items
  (`--json`: unowned, `"owned": false`; the notice goes to stderr), and
  `doctor <agent>` reports each item `unmanaged` with the same command. An
  install recovers only the agent it names: until you install the other one
  too, `status` keeps listing that agent's paths and exits 1. An item whose
  content differs (for example, an MCP entry written with another `--url`)
  is skipped and stays `unmanaged`: re-run install with the original
  `--url`, or with `--force` to take it over. Uninstall after recovery may
  leave empty parent directories (`.claude/`, `.agents/`, `.codex/`).
- If you add your own content to a config file install created (Claude Code
  adds `permissions` to `.claude/settings.local.json` whenever you choose
  "always allow"), uninstall removes only the lens entries and keeps the
  file. It stays excluded from git, and `.projectlens/` stays, until you
  delete the file; then `lens agent uninstall all` removes the rest.
  `lens agent status` lists such files.
- If you commit a file install created, the manifest and exclude entry stay
  until you delete that file.
- If a directory of yours is named `.<skill>.lens-tmp` or
  `.<skill>.lens-old` beside an installed skill, that skill is reported
  `blocked` until you move it.
- A config file that install created and you leave empty is deleted on
  uninstall.
- A hard crash while writing a config file can leave a `.tmp-*` file in
  `projectlens-tmp/` inside the repository's git dir (`.git/`, or for a
  linked worktree its own dir under `.git/worktrees/`), where git never shows
  it; it is safe to delete. That directory is not recorded in the manifest
  and stays after uninstall; it is empty unless a write crashed.
  Only when the git dir is on another file system than the work tree does
  the temp file go beside the config file, where `git status` shows it:
  delete it and re-run install.

---

## How It All Fits Together

This section covers agent-side wiring. The full runtime architecture lives in
[`architecture.md`](architecture.md).

```
┌────────────────────────────────────────────────────────────┐
│                       Your IDE / Agent                     │
│                                                            │
│  ┌──────────────┐    ┌─────────────┐    ┌──────────────┐   │
│  │   Skills     │    │   Hooks     │    │  MCP Tools   │   │
│  │              │    │             │    │              │   │
│  │ use-         │    │ PreToolUse  │    │ find_symbol  │   │
│  │  projectlens │    │   on Edit   │    │ search_code  │   │
│  │ capture-     │    │ Stop x2     │    │ get_…        │   │
│  │   knowledge  │    │             │    │ save_…       │   │
│  └──────┬───────┘    └──────┬──────┘    └──────┬───────┘   │
│         │                   │                   │           │
│         │ guide             │ enforce           │ execute   │
│         └─────────┬─────────┴───────┬───────────┘           │
│                   │                 │                       │
│            ┌──────┴────────┐   ┌────┴──────┐                │
│            │ "Use          │   │ MCP call  │                │
│            │ ProjectLens   │   │ over HTTP │                │
│            └───────────────┘   └────┬──────┘                │
└─────────────────────────────────────┼───────────────────────┘
                                      │
                          ┌───────────▼────────────┐
                          │   ProjectLens server   │
                          │ :8484/<ws>/<repo>/mcp  │
                          └────────────────────────┘
```

**Skills** are documentation the agent reads. **Hooks** are runtime nudges
the harness injects. **MCP tools** are the actual function-calling
surface. All three layers point the agent at ProjectLens; remove any one
and the system still works, just less reliably.

---

## Verifying It Works

After `lens agent install` and `lens agent doctor`, test the loop end to
end:

1. **MCP connectivity.** Ask the agent: *"Call `index_status` and show me
   the result."* You should see a freshness summary with timestamps per
   stage.
2. **Skill activation.** Ask: *"Where is supplier funding approval
   implemented?"* The agent should call `find_symbol` (or
   `search_code`) first, **before** any Read/Grep. If it greps
   first, the skill isn't loaded — run `lens agent status`.
3. **Hook activation.** Ask the agent to make a small edit to an exported
   Go, C#, or Python function. Before the edit, the PreToolUse hook should trigger a
   `<system-reminder>` reminding the agent about impact-checking. (You
   won't see the reminder text directly — you'll see the agent reach for
   `get_symbol_context` instead of editing immediately.)
4. **Capture loop.** Have a session where you correct the agent on a
   convention (*"we don't import internal/foo from service/, please use
   the adapter"*). When the conversation ends, the agent should call
   `save_knowledge` with a `convention`-category entry.

---

## Troubleshooting

This section focuses on agent setup. General operational failures such as
database connection errors, provider failures, stale index state, writer-lock
busy errors, and missing TUI binaries are covered in
[`operations.md#troubleshooting`](operations.md#troubleshooting).

### The agent isn't using ProjectLens

- Run `lens agent doctor`. It checks the install, the server URL, the tool
  list, and the approval or trust step, and prints one next action per
  failure.
- To check by hand, confirm the MCP server is reachable:
  `curl http://localhost:8484/<workspace>/<repo>/mcp` should respond
  (probably with a 405 or upgrade hint — that's fine, it means the port is
  open and the server is alive). HTTP 503 means the workspace's catalog
  has not been migrated — run `lens migrate --workspace <workspace>`.
  HTTP 404 means no such endpoint: the URL is an old `/mcp` or
  `/<slug>/mcp` one (re-run `lens agent install`), the repository is not a
  member, or it was added after `lens-mcp` started (restart it).
- Confirm the agent sees the tools. In Claude Code, run `/mcp` and look
  for `projectlens` with its tools. If it is listed as pending, approve it.
  For Codex, check that the project is trusted.
- Confirm the skill is installed: `lens agent status`.
- Some agents need a session restart after adding MCP servers.

### Results look stale

- Call `index_status` (with `repo: "*"` for every member). If a member is
  `stale` or its `last_run` is days old, run `make reindex REPO=<slug>` (or
  `make index-all` for every member and stage) in the ProjectLens directory.
- The default history window is 12 months — older commits are excluded by
  design. Edit the member's index config (`config_path` in
  `configs/workspaces.yaml`; the demo uses `configs/index.yaml`,
  `history.window_months`) to widen it.

### Writer lock is stuck

If a `make reindex` or other mutating command exits with code 75 and
"another writer holds the lock":

```bash
# Auto-recovery normally handles crashed holders. If it doesn't:
./bin/lens unlock --force --repo <slug>
```

`unlock --force` kills the holder's DB session, which auto-releases the
advisory lock, then deletes the bookkeeping row. Use only when
auto-recovery has failed (e.g. a recycled client PID makes the row look
live).

### Hooks aren't firing

- Run `lens agent doctor claude`, then `lens agent status claude`. A hook
  reported `modified` or `removed-locally` is not what lens installed.
- Confirm `.claude/settings.local.json` parses: `python3 -m json.tool .claude/settings.local.json`.
- For Claude Code: run `/hooks` and check the PreToolUse and Stop entries
  are listed.
- The `<system-reminder>` blocks are intentionally invisible to the user
  — you'll only see the *effect* (agent course-correcting). To verify
  the hook fires at all, temporarily change `echo` to `echo "$(date) HOOK
  FIRED" >> /tmp/projectlens-hook.log` in the hook command (this makes the
  hook `modified`; `lens agent install claude --force` restores it).
