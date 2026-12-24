//go:build integration

package mcpserver

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// Dispatch through interfaces and abstract methods (spec 012), over small
// workspaces written here and indexed by the real indexer.

const (
	csCore = `namespace Shop.Core;
public interface IStore { void Save(object item); }
public interface IService { void Register(object item); }
`
	csStore = `using Records.Data;
using Shop.Core;
namespace Shop.Sql;
public class SqlStore : IStore
{
    public void Save(object item)
    {
        var records = new RecordsDb(null);
        records.Put("users", item);
    }
}
public class Logger { public void Save(object item) { } }
`
	csApp = `using Shop.Core;
namespace Shop.App;
public class Service : IService
{
    private readonly IStore _store;
    public Service(IStore store) { _store = store; }
    public void Register(object item) { _store.Save(item); }
}
public class Controller
{
    private readonly IService _service;
    public Controller(IService service) { _service = service; }
    public void Post(object item) { _service.Register(item); }
}
`
)

// dispatchWorkspace is a workspace whose members' repositories the test may
// change and index again.
type dispatchWorkspace struct {
	t     *testing.T
	opts  indexer.Options
	repos map[string]string
	dbs   map[string]*storage.DB
}

// newDispatchWorkspace writes the files ("member/path" -> content) and
// indexes the members in the given order. withData adds the fixture's data
// declaration and, beside each store, the declared access class.
func newDispatchWorkspace(t *testing.T, withData bool, files map[string]string, order ...string) *dispatchWorkspace {
	t.Helper()
	w := &dispatchWorkspace{t: t, repos: map[string]string{}, dbs: map[string]*storage.DB{}}
	if withData {
		w.opts, _ = dataIndexOptions(t, nil)
	}
	db, err := os.ReadFile(filepath.Join(dataFixture, "records-lib/Data/RecordsDb.cs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		w.write(p, files[p])
		if strings.HasSuffix(p, "SqlStore.cs") {
			w.write(filepath.Dir(p)+"/RecordsDb.cs", string(db))
		}
	}
	for _, m := range order {
		w.dbs[m] = testdb.Scratch(t, "dsp_"+m)
		w.index(m)
	}
	return w
}

func (w *dispatchWorkspace) write(path, content string) {
	w.t.Helper()
	member, rel, _ := strings.Cut(path, "/")
	if w.repos[member] == "" {
		w.repos[member] = w.t.TempDir()
	}
	p := filepath.Join(w.repos[member], rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *dispatchWorkspace) index(member string) {
	w.t.Helper()
	repo := w.repos[member]
	indexDataRepo(w.t, w.dbs[member], copyFixtureRepo(w.t, repo), w.opts)
}

func (w *dispatchWorkspace) serve(cap int) *Workspace {
	ws := dataWorkspace(w.dbs, slices.Sorted(maps.Keys(w.dbs))...)
	if cap > 0 {
		ws.ambiguityCap = cap
	}
	return ws
}

const csproj = "<Project Sdk=\"Microsoft.NET.Sdk\"/>"

// layouts are the three ways to spread interface, implementation and
// callers.
var layouts = map[string]map[string]string{
	"one project": {
		"one/One.csproj": csproj, "one/Core.cs": csCore, "one/SqlStore.cs": csStore, "one/App.cs": csApp,
	},
	"projects of one member": {
		"one/core/Core.csproj": csproj, "one/core/Core.cs": csCore,
		"one/sql/Sql.csproj": csproj, "one/sql/SqlStore.cs": csStore,
		"one/app/App.csproj": csproj, "one/app/App.cs": csApp,
	},
	"members": {
		"core/Core.csproj": csproj, "core/Core.cs": csCore,
		"sql/Sql.csproj": csproj, "sql/SqlStore.cs": csStore,
		"app/App.csproj": csproj, "app/App.cs": csApp,
	},
}

func memberNames(files map[string]string) []string {
	set := map[string]bool{}
	for p := range files {
		m, _, _ := strings.Cut(p, "/")
		set[m] = true
	}
	return slices.Sorted(maps.Keys(set))
}

func permutations(xs []string) [][]string {
	if len(xs) <= 1 {
		return [][]string{xs}
	}
	var out [][]string
	for i := range xs {
		rest := append(slices.Clone(xs[:i]), xs[i+1:]...)
		for _, p := range permutations(rest) {
			out = append(out, append([]string{xs[i]}, p...))
		}
	}
	return out
}

func usersLines(t *testing.T, ws *Workspace) (lines, unresolved []string, p DataContextPayload, text string) {
	t.Helper()
	p, text = wsCall[DataContextPayload](t, ws, "", "get_data_context", map[string]any{"name": "users", "database": "main"})
	for _, r := range p.Repos {
		for _, l := range r.Lines {
			lines = append(lines, fmt.Sprintf("%s %s %s via=%s through=%s hops=%d", l.Symbol, l.Direction, l.ConfidenceClass, l.Via, l.Through, l.Hops))
		}
	}
	for _, u := range p.UnresolvedCalls {
		unresolved = append(unresolved, fmt.Sprintf("%s %s candidates=%d through=%s", u.Symbol, u.Name, u.Candidates, u.Through))
	}
	sort.Strings(lines)
	sort.Strings(unresolved)
	return lines, unresolved, p, text
}

// TestDispatch_DataConsumers is US1 scenarios 1 to 3 and 5, and SC-002: a
// consumer behind one implementation is a writer in every layout and every
// indexing order, and so is its caller through a second interface.
func TestDispatch_DataConsumers(t *testing.T) {
	want := []string{
		"Controller.Post write inferred via=SqlStore.Save through=IService.Register hops=2",
		"Service.Register write inferred via=SqlStore.Save through=IStore.Save hops=1",
		"SqlStore.Save write extracted via= through= hops=0",
	}
	for name, files := range layouts {
		for _, order := range permutations(memberNames(files)) {
			t.Run(name+" "+strings.Join(order, ","), func(t *testing.T) {
				ws := newDispatchWorkspace(t, true, files, order...).serve(0)
				lines, open, p, text := usersLines(t, ws)
				if !reflect.DeepEqual(lines, want) || len(open) != 0 || len(p.ReindexNeeded) != 0 {
					t.Fatalf("lines %q, unresolved %q, reindex %v", lines, open, p.ReindexNeeded)
				}
				if !strings.Contains(text, "(via IStore.Save)") {
					t.Errorf("text lacks the interface method:\n%s", text)
				}
				list, _ := wsCall[DataListPayload](t, ws, "", "list_data_containers", map[string]any{})
				if c := list.Databases[0].Containers[0]; c.Name != "users" || c.Writers != 3 {
					t.Errorf("list_data_containers = %+v", list.Databases)
				}
				repo := order[0]
				if len(order) > 1 {
					repo = "app"
				}
				sc, _ := wsCall[SymbolContextPayload](t, ws, "", "get_symbol_context", map[string]any{"name": "Post", "repo": repo})
				if len(sc.DataAccess) != 1 || sc.DataAccess[0].Name != "users" || sc.DataAccess[0].Direction != "write" ||
					sc.DataAccess[0].Through != "IService.Register" || sc.DataAccess[0].Hops != 2 || sc.DataAccess[0].Via != "SqlStore.Save" {
					t.Errorf("Post data_access = %+v", sc.DataAccess)
				}
				// A repo-limited answer lists the same lines for its repo,
				// although the path leaves it.
				limited, _ := wsCall[DataContextPayload](t, ws, "", "get_data_context", map[string]any{"name": "users", "database": "main", "repo": repo})
				var n int
				for _, r := range limited.Repos {
					n += len(r.Lines)
				}
				if wantN := map[bool]int{true: 2, false: 3}[len(order) > 1]; n != wantN {
					t.Errorf("repo %s lists %d lines, want %d: %+v", repo, n, wantN, limited.Repos)
				}
			})
		}
	}
}

// TestDispatch_SecondImplementation is US1 scenario 4 and US3 scenario 2:
// only the member that gains the second implementation is indexed again.
func TestDispatch_SecondImplementation(t *testing.T) {
	w := newDispatchWorkspace(t, true, layouts["members"], "app", "core", "sql")
	ws := w.serve(0)
	if lines, _, _, _ := usersLines(t, ws); len(lines) != 3 {
		t.Fatalf("setup: lines = %q", lines)
	}
	w.write("core/MemStore.cs", "namespace Shop.Core;\npublic class MemStore : IStore { public void Save(object item) { } }\n")
	w.index("core")
	lines, open, _, text := usersLines(t, ws) // the same server: its cache must notice
	if want := []string{"SqlStore.Save write extracted via= through= hops=0"}; !reflect.DeepEqual(lines, want) {
		t.Errorf("lines = %q, want %q", lines, want)
	}
	if want := []string{"Service.Register Save candidates=2 through=IStore.Save"}; !reflect.DeepEqual(open, want) {
		t.Errorf("unresolved = %q, want %q", open, want)
	}
	if !strings.Contains(text, "2 candidates (via IStore.Save)") {
		t.Errorf("text:\n%s", text)
	}
	list, _ := wsCall[DataListPayload](t, ws, "", "list_data_containers", map[string]any{})
	if list.UnresolvedCallCount != 1 || list.Databases[0].Containers[0].Writers != 1 {
		t.Errorf("list = %+v", list)
	}
}

func hitText(hits []SymbolHit) []string {
	var out []string
	for _, h := range hits {
		s := fmt.Sprintf("%s:%s %s", h.Repo, h.Name, h.ConfidenceClass)
		if d := h.Dispatch; d != nil {
			s += fmt.Sprintf(" through %s:%s/%d", d.ThroughRepo, d.Through, d.Implementations)
		}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func symbolCtx(t *testing.T, ws *Workspace, repo, scipPart string) (SymbolContextPayload, string) {
	t.Helper()
	var scip string
	if err := ws.members[repo].db.Pool.QueryRow(context.Background(),
		`SELECT scip_symbol FROM symbols WHERE scip_symbol LIKE '%' || $1 || '%' AND kind IN ('method', 'func') ORDER BY length(scip_symbol) LIMIT 1`, scipPart).Scan(&scip); err != nil {
		var all []string
		_ = ws.members[repo].db.Pool.QueryRow(context.Background(), `SELECT array_agg(kind || ' ' || scip_symbol) FROM symbols`).Scan(&all)
		t.Fatalf("symbol %s: %v; the member has %q", scipPart, err, all)
	}
	return wsCall[SymbolContextPayload](t, ws, "", "get_symbol_context", map[string]any{"scip_symbol": scip, "repo": repo})
}

func checkHits(t *testing.T, what string, hits []SymbolHit, want ...string) {
	t.Helper()
	if got := hitText(hits); !reflect.DeepEqual(got, want) && len(got)+len(want) > 0 {
		t.Errorf("%s:\n  got  %q\n  want %q", what, got, want)
	}
}

// us2Files has callers of IStore.Save in its own project (Audit) and in
// another project of the member (Service, and Direct, which calls the
// implementation too), plus a member that also calls it.
var us2Files = map[string]string{
	"one/core/Core.csproj": csproj,
	"one/core/Core.cs":     csCore + "public class Audit { private readonly IStore _s; public void Trace() { _s.Save(1); } }\n",
	"one/sql/Sql.csproj":   csproj, "one/sql/SqlStore.cs": csStore,
	"one/sql/Direct.cs":  "using Shop.Core;\nnamespace Shop.Sql;\npublic class Direct { private readonly IStore _i; private readonly SqlStore _s; public void Both() { _i.Save(1); _s.Save(2); } }\n",
	"one/app/App.csproj": csproj, "one/app/App.cs": csApp,
	"far/Far.csproj": csproj,
	"far/Far.cs":     "using Shop.Core;\nnamespace Far;\npublic class Remote { private readonly IStore _s; public void Go() { _s.Save(1); } }\n",
}

// TestDispatch_SymbolContext is US2, with and without a data declaration.
func TestDispatch_SymbolContext(t *testing.T) {
	for _, withData := range []bool{false, true} {
		t.Run(fmt.Sprintf("data=%v", withData), func(t *testing.T) {
			ws := newDispatchWorkspace(t, withData, us2Files, "one", "far").serve(0)

			impl, text := symbolCtx(t, ws, "one", "SqlStore#Save(")
			checkHits(t, "SqlStore.Save callers", impl.Callers,
				"one:Both inferred",
				"one:Post inferred through one:IService.Register/1",
				"one:Register inferred through one:IStore.Save/1",
				"one:Trace inferred through one:IStore.Save/1")
			if !strings.Contains(text, "(via IStore.Save)") {
				t.Errorf("text:\n%s", text)
			}

			iface, _ := symbolCtx(t, ws, "one", "IStore#Save(")
			checkHits(t, "IStore.Save callers", iface.Callers,
				"one:Both inferred",
				"one:Post inferred through one:IService.Register/1",
				"one:Register inferred",
				"one:Trace inferred")

			caller, _ := symbolCtx(t, ws, "one", "Controller#Post(")
			checkHits(t, "Controller.Post callees", caller.Callees,
				"one:Register inferred",
				"one:Register inferred through one:IService.Register/1",
				"one:Save inferred",
				"one:Save inferred through one:IStore.Save/1")

			// The other member's caller sees across; nobody here sees it.
			remote, text := symbolCtx(t, ws, "far", "Remote#Go(")
			checkHits(t, "Remote.Go callees", remote.Callees,
				"one:Save inferred", "one:Save inferred through one:IStore.Save/1")
			if !strings.Contains(text, "[one] (via IStore.Save)") {
				t.Errorf("text:\n%s", text)
			}

			other, _ := symbolCtx(t, ws, "one", "Logger#Save(")
			checkHits(t, "Logger.Save callers", other.Callers)
			for _, p := range []SymbolContextPayload{impl, iface, caller, remote, other} {
				if len(p.ReindexNeeded)+len(p.DispatchOverCap) != 0 || p.Scope != nil {
					t.Errorf("unexpected extras: %+v", p)
				}
			}
		})
	}
}

// TestDispatch_Several is US3 scenarios 1, 3 and 5: two implementations are
// both ambiguous, above the cap none is listed, and an interface that
// inherits the method counts its own implementations only.
func TestDispatch_Several(t *testing.T) {
	files := maps.Clone(us2Files)
	files["one/core/Mem.cs"] = `namespace Shop.Core;
public class MemStore : IStore { public void Save(object item) { } }
public interface IUserStore : IStore { }
public class UserStore : IUserStore { public void Save(object item) { } }
public class Users { private readonly IUserStore _u; public void Add() { _u.Save(1); } }
`
	w := newDispatchWorkspace(t, true, files, "one", "far")
	ws := w.serve(0)
	impl, _ := symbolCtx(t, ws, "one", "SqlStore#Save(")
	checkHits(t, "SqlStore.Save callers", impl.Callers,
		"one:Both inferred",
		"one:Post inferred through one:IService.Register/1",
		"one:Register ambiguous through one:IStore.Save/3",
		"one:Trace ambiguous through one:IStore.Save/3")
	reg, _ := symbolCtx(t, ws, "one", "Service#Register(")
	checkHits(t, "Register callees", reg.Callees,
		"one:Put inferred", "one:RecordsDb inferred", // what SqlStore.Save calls itself
		"one:Save ambiguous through one:IStore.Save/3",
		"one:Save ambiguous through one:IStore.Save/3", "one:Save ambiguous through one:IStore.Save/3", "one:Save inferred")
	add, _ := symbolCtx(t, ws, "one", "Users#Add(")
	checkHits(t, "Users.Add callees", add.Callees, "one:Save inferred", "one:Save inferred through one:IStore.Save/1")

	capped := w.serve(2)
	reg, text := symbolCtx(t, capped, "one", "Service#Register(")
	checkHits(t, "Register callees above the cap", reg.Callees, "one:Save inferred")
	if len(reg.DispatchOverCap) != 1 || reg.DispatchOverCap[0].Through != "IStore.Save" || reg.DispatchOverCap[0].Implementations != 3 || reg.DispatchOverCap[0].ThroughScip == "" {
		t.Errorf("dispatch_over_cap = %+v", reg.DispatchOverCap)
	}
	if !strings.Contains(text, "IStore.Save has 3 implementations; none listed") {
		t.Errorf("text:\n%s", text)
	}
	impl, _ = symbolCtx(t, capped, "one", "SqlStore#Save(")
	checkHits(t, "SqlStore.Save callers above the cap", impl.Callers, "one:Both inferred")
	if len(impl.DispatchOverCap) != 1 {
		t.Errorf("dispatch_over_cap on the implementation = %+v", impl.DispatchOverCap)
	}
	// The data answer still counts them (FR-014).
	if _, open, _, _ := usersLines(t, capped); !slices.Contains(open, "Service.Register Save candidates=3 through=IStore.Save") {
		t.Errorf("unresolved above the cap = %q", open)
	}
}

// TestDispatch_UnseenImplementation is US3 scenario 4: a type that names the
// interface and takes its methods from a library base may be a second
// implementation.
func TestDispatch_UnseenImplementation(t *testing.T) {
	files := maps.Clone(layouts["members"])
	files["core/Odd.cs"] = "using Vendor.Lib;\nnamespace Shop.Core;\npublic class Odd : VendorBase, IStore { }\n"
	ws := newDispatchWorkspace(t, true, files, "app", "core", "sql").serve(0)
	reg, _ := symbolCtx(t, ws, "app", "Service#Register(")
	checkHits(t, "Register callees", reg.Callees, "core:Save inferred", "sql:Save ambiguous through core:IStore.Save/1")
	lines, open, _, _ := usersLines(t, ws)
	if len(lines) != 1 || !slices.Contains(open, "Service.Register Save candidates=2 through=IStore.Save") {
		t.Errorf("lines %q, unresolved %q", lines, open)
	}
}

// TestDispatch_MemberWithoutFacts is FR-019: a member indexed before spec
// 012 makes every dispatch uncertain and is named.
func TestDispatch_MemberWithoutFacts(t *testing.T) {
	w := newDispatchWorkspace(t, true, layouts["members"], "app", "core", "sql")
	ws := w.serve(0)
	usersLines(t, ws) // fill the cache first
	exec := func(member string, qs ...string) {
		for _, q := range qs {
			if _, err := w.dbs[member].Pool.Exec(context.Background(), q); err != nil {
				t.Fatal(err)
			}
		}
	}
	exec("core", `DELETE FROM dispatch_meta`, `DELETE FROM type_bases`, `DELETE FROM dispatch_calls`)
	lines, open, p, text := usersLines(t, ws)
	if len(lines) != 1 || !reflect.DeepEqual(open, []string{"Service.Register Save candidates=2 through=IStore.Save"}) {
		t.Errorf("lines %q, unresolved %q", lines, open)
	}
	if !reflect.DeepEqual(p.ReindexNeeded, []string{"core"}) || !strings.Contains(text, "Re-index needed for certain dispatch: core") {
		t.Errorf("reindex_needed = %v\n%s", p.ReindexNeeded, text)
	}
	reg, _ := symbolCtx(t, ws, "app", "Service#Register(")
	checkHits(t, "Register callees", reg.Callees, "core:Save inferred", "sql:Save ambiguous through core:IStore.Save/1")
	if !reflect.DeepEqual(reg.ReindexNeeded, []string{"core"}) {
		t.Errorf("symbol reindex_needed = %v", reg.ReindexNeeded)
	}
	// The asked member itself has no rows to notice it by.
	exec("app", `DELETE FROM dispatch_meta`, `DELETE FROM dispatch_calls`)
	reg, _ = symbolCtx(t, ws, "app", "Service#Register(")
	if !slices.Contains(reg.ReindexNeeded, "app") {
		t.Errorf("own member not named: %v", reg.ReindexNeeded)
	}
	// A plain index run, no file changed, repairs it.
	for _, m := range []string{"core", "app"} {
		if _, err := indexer.New(w.dbs[m], nil, nil, copyFixtureRepo(t, w.repos[m]), classifier.DefaultConfig(), w.opts).Run(context.Background(), false); err != nil {
			t.Fatal(err)
		}
	}
	if lines, _, p, _ := usersLines(t, ws); len(lines) != 3 || len(p.ReindexNeeded) != 0 {
		t.Errorf("after a plain index: %q, reindex %v", lines, p.ReindexNeeded)
	}
}

// TestDispatch_MemberNotMigrated is FR-019 for a member whose schema has not
// had migration 016 yet: a code run of one member migrates only that one.
func TestDispatch_MemberNotMigrated(t *testing.T) {
	w := newDispatchWorkspace(t, true, layouts["members"], "app", "core", "sql")
	ws := w.serve(0)
	unmigrate := func(member string) {
		for _, q := range []string{`DROP TABLE dispatch_meta, type_bases, dispatch_calls`, `ALTER TABLE symbols DROP COLUMN explicit_interface`} {
			if _, err := w.dbs[member].Pool.Exec(context.Background(), q); err != nil {
				t.Fatal(err)
			}
		}
	}
	unmigrate("sql")
	reg, _ := symbolCtx(t, ws, "app", "Service#Register(")
	if !reflect.DeepEqual(reg.ReindexNeeded, []string{"sql"}) || reg.Scope != nil {
		t.Errorf("reindex_needed = %v, scope %+v; want sql named and not skipped", reg.ReindexNeeded, reg.Scope)
	}
	for _, h := range reg.Callees {
		if h.Dispatch != nil && h.ConfidenceClass == "inferred" {
			t.Errorf("inferred dispatch to %s:%s", h.Repo, h.Name)
		}
	}
	if _, _, p, _ := usersLines(t, ws); !reflect.DeepEqual(p.ReindexNeeded, []string{"sql"}) || len(p.Repos) == 0 {
		t.Errorf("data answer: reindex %v repos %+v", p.ReindexNeeded, p.Repos)
	}
	// Its own stored edges are still answered.
	save, _ := symbolCtx(t, ws, "sql", "SqlStore#Save(")
	if len(save.Callees) == 0 || !slices.Contains(save.ReindexNeeded, "sql") {
		t.Errorf("SqlStore.Save callees %q, reindex %v", hitText(save.Callees), save.ReindexNeeded)
	}
}

// TestDispatch_InheritedFromAnotherProject: the called method is declared by
// a generic base interface in another project; a namesake on an unrelated
// interface of the caller's project is no target. A method no member defines
// keeps its name match (FR-005).
func TestDispatch_InheritedFromAnotherProject(t *testing.T) {
	files := map[string]string{
		"one/data/Data.csproj": csproj,
		"one/data/Data.cs":     "namespace Shop.Core;\npublic interface IRepo<T> { void Replace(T item); }\n",
		"one/core/Core.csproj": csproj,
		"one/core/Core.cs": `namespace Shop.Core;
public interface IUserRepo : IRepo<object> { void Find(); }
public interface IGroupRepo { void Replace(object item, int n); }
public class Users { private readonly IUserRepo _r; public void Rename(object o) { _r.Replace(o); } }
public interface IJob : IVendorJob { }
public class Job : IJob { public void Execute() { } }
public class Jobs { private readonly IJob _j; public void Go() { _j.Execute(); } }
`,
		"one/sql/Sql.csproj": csproj,
		"one/sql/Sql.cs":     "using Shop.Core;\nnamespace Shop.Sql;\npublic class Repo<T> : IRepo<T> { public void Replace(T item) { } }\npublic class UserRepo : Repo<object>, IUserRepo { public void Find() { } }\n",
	}
	ws := newDispatchWorkspace(t, false, files, "one").serve(0)
	rename, _ := symbolCtx(t, ws, "one", "Users#Rename(")
	checkHits(t, "Users.Rename callees", rename.Callees, "one:Replace inferred", "one:Replace inferred through one:IRepo.Replace/1")
	impl, _ := symbolCtx(t, ws, "one", "Repo`1#Replace(")
	checkHits(t, "Repo.Replace callers", impl.Callers, "one:Rename inferred through one:IRepo.Replace/1")
	group, _ := symbolCtx(t, ws, "one", "IGroupRepo#Replace(")
	checkHits(t, "IGroupRepo.Replace callers", group.Callers)
	jobs, _ := symbolCtx(t, ws, "one", "Jobs#Go(")
	checkHits(t, "Jobs.Go callees", jobs.Callees, "one:Execute inferred")
}

// TestDispatch_ThirdPartyAndConcrete keeps today's answers: an interface no
// member defines matches by name (FR-005); a concrete type another project
// defines never makes a local namesake an inferred callee (FR-004).
func TestDispatch_ThirdPartyAndConcrete(t *testing.T) {
	files := map[string]string{
		"one/lib/Lib.csproj": csproj,
		"one/lib/Lib.cs":     "namespace Lib;\npublic class Tool { public void Other() { } }\n",
		"one/app/App.csproj": csproj,
		"one/app/App.cs": `using Lib;
using Vendor;
namespace App;
public class Handler : IVendorHandler { public void Handle() { } }
public class Runner { private readonly IVendorHandler _h; public void Run() { _h.Handle(); } }
public class Local { public void Sharpen() { } }
public class UsesTool { private readonly Tool _t; public void Go() { _t.Sharpen(); } }
`,
	}
	ws := newDispatchWorkspace(t, false, files, "one").serve(0)
	run, _ := symbolCtx(t, ws, "one", "Runner#Run(")
	checkHits(t, "Runner.Run callees", run.Callees, "one:Handle inferred")
	handle, _ := symbolCtx(t, ws, "one", "Handler#Handle(")
	checkHits(t, "Handler.Handle callers", handle.Callers, "one:Run inferred")
	tool, _ := symbolCtx(t, ws, "one", "UsesTool#Go(")
	for _, h := range tool.Callees {
		if h.ConfidenceClass == "inferred" {
			t.Errorf("UsesTool.Go callee %s is inferred", h.Name)
		}
	}
}

// TestDispatch_Python: an abstract base class in one project, its only
// subclass in another, imported through a package re-export; a Protocol is
// never certain.
func TestDispatch_Python(t *testing.T) {
	files := map[string]string{
		"lib/pyproject.toml":        "[project]\nname = \"store-lib\"\n",
		"lib/store_lib/__init__.py": "from .base import Store, Loud\n",
		"lib/store_lib/base.py": "from abc import ABC, abstractmethod\nfrom typing import Protocol\n\n\nclass Store(ABC):\n    @abstractmethod\n    def save(self, item):\n        ...\n\n\n" +
			"class Loud(Protocol):\n    def shout(self):\n        ...\n",
		"svc/pyproject.toml":  "[project]\nname = \"svc\"\n",
		"svc/svc/__init__.py": "",
		"svc/svc/impl.py":     "from store_lib import Store, Loud\n\n\nclass SqlStore(Store):\n    def save(self, item):\n        return item\n\n\nclass Bell(Loud):\n    def shout(self):\n        return 1\n",
		"svc/svc/use.py":      "from store_lib import Store, Loud\n\n\ndef run(store: Store):\n    store.save(1)\n\n\ndef ring(l: Loud):\n    l.shout()\n",
	}
	ws := newDispatchWorkspace(t, false, files, "svc", "lib").serve(0)
	run, _ := symbolCtx(t, ws, "svc", "run(")
	checkHits(t, "run callees", run.Callees, "lib:save inferred", "svc:save inferred through lib:Store.save/1")
	impl, _ := symbolCtx(t, ws, "svc", "SqlStore#save(")
	checkHits(t, "SqlStore.save callers", impl.Callers, "svc:run inferred through lib:Store.save/1")
	ring, _ := symbolCtx(t, ws, "svc", "ring(")
	checkHits(t, "ring callees", ring.Callees, "lib:shout inferred", "svc:shout ambiguous through lib:Loud.shout/1")
}

// TestDispatch_OverloadsWithDifferentContainers: one implementation whose
// overloads touch different containers cannot be attributed (spec 004
// FR-005).
func TestDispatch_OverloadsWithDifferentContainers(t *testing.T) {
	files := map[string]string{
		"one/One.csproj": csproj,
		"one/Core.cs":    "namespace Shop.Core;\npublic interface IStore { void Save(string a); void Save(int a); }\n",
		"one/SqlStore.cs": `using Records.Data;
using Shop.Core;
namespace Shop.Sql;
public class SqlStore : IStore
{
    public void Save(string a) { var records = new RecordsDb(null); records.Put("users", a); }
    public void Save(int a) { var records = new RecordsDb(null); records.Put("invoices", a); }
}
public class Caller { private readonly IStore _s; public void Go() { _s.Save(1); } }
`,
	}
	ws := newDispatchWorkspace(t, true, files, "one").serve(0)
	lines, open, _, _ := usersLines(t, ws)
	if len(lines) != 1 || !reflect.DeepEqual(open, []string{"Caller.Go Save candidates=2 through=IStore.Save"}) {
		t.Errorf("lines %q, unresolved %q", lines, open)
	}
}
