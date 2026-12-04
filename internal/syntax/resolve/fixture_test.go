package resolve_test

// Fixture check (spec 004 R11): every way in seeded in
// testdata/data-workspace produces an outbound call with the target the
// query-time join needs. This file parses with the real extractors, so it
// lives in the external test package: the resolve package itself imports
// no cgo.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/census"
	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/csharp"
	"github.com/hman-pro/projectlens/internal/syntax/python"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

const fixtureRoot = "../../../testdata/data-workspace"

// loadMember extracts a fixture member as the indexer does: census walk,
// handwritten non-test C#/Python files, facts on.
func loadMember(t *testing.T, name string) []syntax.FileResult {
	t.Helper()
	return loadTree(t, filepath.Join(fixtureRoot, name))
}

// loadTree is loadMember for any fixture root directory.
func loadTree(t *testing.T, root string) []syntax.FileResult {
	t.Helper()
	res, err := census.Walk(root, classifier.DefaultConfig())
	if err != nil {
		t.Fatalf("census %s: %v", root, err)
	}
	py, err := python.New()
	if err != nil {
		t.Fatal(err)
	}
	defer py.Close()
	cs, err := csharp.New()
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	var out []syntax.FileResult
	for _, f := range res.Files {
		if f.Classification.IsTest || f.Classification.IsGenerated {
			continue
		}
		var ex syntax.Extractor
		switch f.Language {
		case classifier.LangPython:
			ex = py
		case classifier.LangCSharp:
			ex = cs
		default:
			continue
		}
		rel := filepath.ToSlash(f.RelPath)
		fc := syntax.FileContext{RelPath: rel, Project: f.Project, Facts: true}
		if f.Language == classifier.LangPython {
			fc.Module = res.Projects.PythonModulePath(rel)
		}
		src, err := os.ReadFile(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		fr, err := ex.Extract(fc, src)
		if err != nil {
			t.Fatalf("extract %s: %v", rel, err)
		}
		out = append(out, fr)
	}
	return out
}

// lineOf finds the one line of a member file whose trimmed text starts with
// prefix.
func lineOf(t *testing.T, member, rel, prefix string) int {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(fixtureRoot, member, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for i, l := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), prefix) {
			if found != 0 {
				t.Fatalf("%s: %q matches lines %d and %d", rel, prefix, found, i+1)
			}
			found = i + 1
		}
	}
	if found == 0 {
		t.Fatalf("%s: no line starts with %q", rel, prefix)
	}
	return found
}

type wayIn struct {
	line   string // trimmed line prefix of the call
	name   string // called name ("" = no outbound call expected)
	mode   string
	target string // one target the row must list
	local  int
}

func checkWays(t *testing.T, member, rel string, ways []wayIn) {
	t.Helper()
	_, out, _, _ := resolve.ResolveLinks(loadMember(t, member), resolve.DefaultCap)
	for _, w := range ways {
		line := lineOf(t, member, rel, w.line)
		var at []resolve.Outbound
		for _, o := range out {
			if o.File == rel && o.Line == line {
				at = append(at, o)
			}
		}
		if w.name == "" {
			if len(at) != 0 {
				t.Errorf("%s:%d %q: got outbound %+v, want none", rel, line, w.line, at)
			}
			continue
		}
		// A Python receiver bound by an import may give a qualified row and
		// its member-mode fallback (T026 I-1): check the row of w.mode.
		var of []resolve.Outbound
		for _, o := range at {
			if o.Mode == w.mode {
				of = append(of, o)
			}
		}
		if len(of) != 1 || len(at) > 2 {
			t.Errorf("%s:%d %q: got outbound calls %+v, want one %s row", rel, line, w.line, at, w.mode)
			continue
		}
		o := of[0]
		if o.Name != w.name || o.Mode != w.mode || o.LocalCandidates != w.local || !slices.Contains(o.Targets, w.target) {
			t.Errorf("%s:%d %q: got %s %s local=%d %v, want %s %s local=%d with %s",
				rel, line, w.line, o.Name, o.Mode, o.LocalCandidates, o.Targets, w.name, w.mode, w.local, w.target)
		}
		if o.SourceScip == "" {
			t.Errorf("%s:%d: no source symbol", rel, line)
		}
	}
}

func TestFixturePythonWaysIn(t *testing.T) {
	const q, m = resolve.ModeQualified, resolve.ModeMember
	checkWays(t, "orders-svc", "src/orders_svc/consumers.py", []wayIn{
		{"return find_user_by_email(email)", "find_user_by_email", q, "shop_lib.db:", 0},
		{"return email_lookup(request)", "", "", "", 0}, // in-project caller
		{"return shop_db.find_user_by_email(email)", "find_user_by_email", q, "shop_lib.db:", 0},
		{"db.save_user(user)", "save_user", q, "shop_lib.db:MainDb", 0},
		{"return db.merge_user(user)", "merge_user", q, "shop_lib:MainDb", 0}, // through the package re-export
		{"return lookup_by_email(email)", "find_user_by_email", q, "shop_lib:", 0},
		{"repo.save_user(user)", "", "", "", 0}, // an untyped parameter (FR-009)
		{"return db.load_profile(user_id)", "load_profile", q, "shop_lib.db:MainDb", 0},
		{"return profile_for(user_id)", "", "", "", 0},
		{"return db.load_account(user_id)", "load_account", q, "shop_lib.db:MainDb", 0},
		{"return db.load_summary(user_id)", "load_summary", q, "shop_lib.db:MainDb", 0},
		{"return db.find_user(user_id)", "find_user", q, "shop_lib.db:MainDb", 0},
		{"return read_user_raw(client, user_id)", "read_user_raw", q, "shop_lib.admin:", 0},
		{"return db.describe(name)", "describe", q, "shop_lib.db:MainDb", 0},
		{"return store.group_count()", "", "", "", 0},    // a parameter
		{"return source.list_invoices()", "", "", "", 0}, // a parameter
		{"return db.query(Containers.users, user_id)", "query", q, "shop_lib.db:MainDb", 0},
		{"return db.flush()", "flush", q, "shop_lib.db:MainDb", 0},
		{"return json.dumps(user)", "dumps", q, "json:", 0},
		{"groups = shop.list_archived_groups()", "list_archived_groups", q, "shop_lib.db:MainDb", 0}, // story 2: a read ...
		{"shop.save_user(profile)", "save_user", q, "shop_lib.db:MainDb", 0},                         // ... and a write
		{"return shop.list_groups()", "list_groups", q, "shop_lib.db:MainDb", 0},                     // story 3: link-only container
		{"self.store.save_user(user)", "save_user", m, "shop_lib.db:*", 0},                           // way 5: self.x
		{"shared_store.save_user(user)  # expect: write", "save_user", m, "shop_lib.db:*", 0},        // way 5: a module-level name
		{"built.save_user(user)", "", "", "", 0},                                                     // an untyped function-local name (FR-009)
		{"return self.store.group_count()", "group_count", m, "shop_lib.groups:*", 0},
		{"return main_db.find_user(user_id)", "find_user", m, "shop_lib.db:*", 0},  // T026 a: a name of the project's own module
		{"return main_db.list_invoices()", "list_invoices", m, "shop_lib.db:*", 1}, // ... counting orders_svc.cache's own (FR-003)
		{"return db.list_invoices()", "list_invoices", q, "shop_lib.db:MainDb", 0}, // T026 b: qualified, no local candidate
		{"return shop_db.Missing.run()", "run", q, "shop_lib.db:Missing", 0},       // T026 e: recorded, not counted
		{"return shop_db.Missing.run()", "run", m, "shop_lib.db.Missing:*", 0},     // ... with its object fallback (I-1)
		{"return default_db.find_user(user_id)", "find_user", m, "shop_lib:*", 0},  // T026 I-1: a library object
		{"return default_db.find_user(user_id)", "find_user", q, "shop_lib:default_db", 0},
		{"return default_groups.group_count()", "group_count", m, "shop_lib.groups:*", 0},
		{"shared_store.save_user(user)  # expect: none", "", "", "", 0}, // T026 I-2: a parameter shadows the module-level name
		// T027: one target per type the receiver is bound to.
		{"return either.group_count()", "group_count", q, "shop_lib.groups:ArchivedGroupStore", 0},
		{"return either.group_count()", "group_count", q, "shop_lib.groups:GroupStore", 0},
		{"return reassigned.group_count()", "group_count", q, "shop_lib.groups:ArchivedGroupStore", 0},
		{"return reassigned.group_count()", "group_count", q, "shop_lib.groups:GroupStore", 0},
		{"return annotated.group_count()", "group_count", q, "shop_lib.groups:ArchivedGroupStore", 0},
		{"return annotated.group_count()", "group_count", q, "shop_lib.groups:GroupStore", 0},
		{"return either_db.find_user(user_id)", "find_user", q, "shop_lib.db:ArchiveDb", 0},
		{"return either_db.find_user(user_id)", "find_user", q, "shop_lib.db:MainDb", 0},
		{"fresh_db.save_user(user)", "save_user", q, "shop_lib.db:MainDb", 0}, // None binds no type
		{"given_db.save_user(user)", "", "", "", 0},                           // an untyped parameter (FR-009)
	})
}

// A library helper reached through a plain module's re-export
// (shop_lib.reporting imported it from shop_lib.reports_db).
func TestFixturePythonPlainModuleReexport(t *testing.T) {
	checkWays(t, "orders-svc", "src/orders_svc/reports_consumer.py", []wayIn{
		{"return group_report()", "group_report", resolve.ModeQualified, "shop_lib.reporting:", 0},
	})
}

func TestFixtureCSharpWaysIn(t *testing.T) {
	const q, m = resolve.ModeQualified, resolve.ModeMember
	checkWays(t, "billing-svc", "Users/StoreConsumer.cs", []wayIn{
		{"UserStore.FindByEmail(email);", "FindByEmail", q, "Records.Users:UserStore", 0},
		{"LookupByEmail(email);", "", "", "", 0},
		{"FindByEmail(email);", "FindByEmail", q, "Records.Users:UserStore", 0},                                    // using static
		{"InvoiceLedger.FindInvoice(id);", "FindInvoice", q, "Records.Invoices:InvoiceLedger", 0},                  // global using
		{"Records.Invoices.InvoiceLedger.FindInvoice(id);", "FindInvoice", q, "Records.Invoices:InvoiceLedger", 0}, // fully qualified
		{"Ledger.ArchiveInvoice(invoice);", "ArchiveInvoice", q, "Records.Invoices:InvoiceLedger", 0},
		{"store.SaveUser(user);", "SaveUser", q, "Records.Users:UserStore", 0},
		{"return store.FindUser(email);", "FindUser", q, "Records.Users:UserStore", 0}, // target-typed new()
		{"return store.FindRecord(id);", "FindRecord", q, "Records.Users:UserStore", 0},
		{"users.SaveUser(user); // expect: write", "SaveUser", m, "Records.Users:*", 0},
		{"store.SaveCopy(user);", "SaveCopy", q, "Records.Users:UserStore", 0}, // a typed parameter: a Declared row (spec 005 R7)
		{"users.SaveCopy(user);", "SaveCopy", m, "Records.Users:*", 0},         // extension method on a field
		{"found.SaveUser(user);", "", "", "", 0},                               // a local without a constructor
		{"users.SaveUser(item);", "SaveUser", q, "Records.Users:UserStore", 0}, // T026 I-2: a typed parameter shadows the field (spec 005 R7)
		{"Console.WriteLine(email);", "WriteLine", q, "Records.Users:Console", 0},
		// T027: one target per type the receiver is bound to.
		{"return either.CountAll();", "CountAll", q, "Records.Invoices:InvoiceArchive", 0},
		{"return either.CountAll();", "CountAll", q, "Records.Users:UserStore", 0},
		{"return reassigned.CountAll();", "CountAll", q, "Records.Invoices:InvoiceArchive", 0},
		{"return reassigned.CountAll();", "CountAll", q, "Records.Users:UserStore", 0},
		{"fresh.SaveUser(user);", "SaveUser", q, "Records.Users:UserStore", 0}, // null binds no type
	})
}

// (spec 005 R7) A typed parameter's row is typed by its declaration
// (Declared), with no way-5 row beside it.
func TestFixtureCSharpDeclaredRows(t *testing.T) {
	const rel = "Users/StoreConsumer.cs"
	_, out, _, _ := resolve.ResolveLinks(loadMember(t, "billing-svc"), resolve.DefaultCap)
	for _, prefix := range []string{"store.SaveCopy(user);", "users.SaveUser(item);"} {
		line := lineOf(t, "billing-svc", rel, prefix)
		var at []resolve.Outbound
		for _, o := range out {
			if o.File == rel && o.Line == line {
				at = append(at, o)
			}
		}
		if len(at) != 1 || !at[0].Declared {
			t.Errorf("%s:%d %q: got %+v, want one Declared row", rel, line, prefix, at)
		}
	}
}

// rowAt is one outbound row a call site must carry: its mode, Declared flag,
// a target it lists and its local candidate count.
type rowAt struct {
	mode     string
	declared bool
	target   string
	local    int
}

// checkRows asserts that each call line (by trimmed prefix) carries exactly
// the rows given: none for an empty list.
func checkRows(t *testing.T, member, rel string, want map[string][]rowAt) {
	t.Helper()
	_, out, _, _ := resolve.ResolveLinks(loadMember(t, member), resolve.DefaultCap)
	for prefix, rows := range want {
		line := lineOf(t, member, rel, prefix)
		var at []resolve.Outbound
		for _, o := range out {
			if o.File == rel && o.Line == line {
				at = append(at, o)
			}
		}
		matched := len(at) == len(rows)
		for _, r := range rows {
			if !slices.ContainsFunc(at, func(o resolve.Outbound) bool {
				return o.Mode == r.mode && o.Declared == r.declared && o.LocalCandidates == r.local &&
					slices.Contains(o.Targets, r.target) && o.SourceScip != ""
			}) {
				matched = false
			}
		}
		if !matched {
			t.Errorf("%s:%d %q: got %+v, want %+v", rel, line, prefix, at, rows)
		}
	}
}

// SC-003 (spec 005 User Story 3, research R7): a receiver typed by its
// declaration gets a Declared qualified row; a field or module-level name
// keeps today's way-5 row beside it, a parameter or local gets none; an
// untyped parameter gets no row (FR-009).
func TestFixtureDeclaredWaysIn(t *testing.T) {
	const q, m = resolve.ModeQualified, resolve.ModeMember
	checkRows(t, "orders-svc", "src/orders_svc/typed_consumers.py", map[string][]rowAt{
		"return store.find_user(user_id)  # expect: read": {{q, true, "shop_lib.db:MainDb", 0}}, // a typed parameter
		"db.save_user(user)":                              {{q, true, "shop_lib.db:MainDb", 0}}, // an annotated local
		"return typed_db.list_invoices()": { // an annotated module-level name
			{q, true, "shop_lib.db:MainDb", 0},
			{m, false, "shop_lib.db:*", 1}, // way 5 counts orders_svc.cache's own list_invoices
		},
		"return store.find_user(user_id)  # expect: none": nil, // an untyped parameter
	})
	checkRows(t, "orders-svc", "src/orders_svc/consumers.py", map[string][]rowAt{
		"self.db.save_user(user)": { // a field assigned a parameter annotated MainDb (FR-001)
			{q, true, "shop_lib.db:MainDb", 0},
			{m, false, "shop_lib.db:*", 0},
		},
	})
	checkRows(t, "billing-svc", "Users/TypedConsumers.cs", map[string][]rowAt{
		"_store.FindUser(email);": {{q, true, "Records.Users:UserStore", 0}, {m, false, "Records.Users:*", 0}}, // a declared field
		"_store.CountAll();":      {{q, true, "Records.Users:UserStore", 0}, {m, false, "Records.Users:*", 0}},
		"store.FindUser(id);":     {{q, true, "Records.Users:UserStore", 0}},                                        // a typed parameter
		"_counter.CountAll();":    {{q, true, "Records.Users:IRecordCounter", 0}, {m, false, "Records.Users:*", 0}}, // an interface field
	})
	checkRows(t, "billing-svc", "Users/StoreConsumer.cs", map[string][]rowAt{
		"users.SaveUser(user); // expect: write": {{q, true, "Records.Users:UserStore", 0}, {m, false, "Records.Users:*", 0}}, // a declared field
	})
}

func TestFixtureReexports(t *testing.T) {
	_, _, re, _ := resolve.ResolveLinks(loadMember(t, "shop-lib"), resolve.DefaultCap)
	for _, want := range [][4]string{
		{"shop_lib", "find_user_by_email", "shop_lib.api", "find_user_by_email"},
		{"shop_lib", "MainDb", "shop_lib.db", "MainDb"},
		{"shop_lib.api", "*", "shop_lib.db", "*"},
		{"shop_lib.admin", "MainDb", "shop_lib.db", "MainDb"}, // a plain module
		{"shop_lib.reporting", "group_report", "shop_lib.reports_db", "group_report"},
		{"shop_lib.db", "Containers", "shop_lib.catalog", "Containers"}, // what reports_db reads Containers through
	} {
		if !slices.ContainsFunc(re, func(r resolve.Reexport) bool {
			return [4]string{r.Module, r.Name, r.TargetModule, r.TargetName} == want
		}) {
			t.Errorf("missing re-export %v in %+v", want, re)
		}
	}
}

// boundAt is the BoundTypes one call's row of mode must carry (T027).
type boundAt struct {
	line, mode string
	bound      int
}

func checkBound(t *testing.T, member, rel string, want []boundAt) {
	t.Helper()
	_, out, _, _ := resolve.ResolveLinks(loadMember(t, member), resolve.DefaultCap)
	for _, w := range want {
		line := lineOf(t, member, rel, w.line)
		found := false
		for _, o := range out {
			if o.File == rel && o.Line == line && o.Mode == w.mode {
				found = true
				if o.BoundTypes != w.bound {
					t.Errorf("%s:%d %q: bound types %d, want %d (%+v)", rel, line, w.line, o.BoundTypes, w.bound, o)
				}
			}
		}
		if !found {
			t.Errorf("%s:%d %q: no %s row", rel, line, w.line, w.mode)
		}
	}
}

// T027: every type a receiver is bound to is a candidate.
func TestFixtureBoundTypes(t *testing.T) {
	const q, m = resolve.ModeQualified, resolve.ModeMember
	checkBound(t, "orders-svc", "src/orders_svc/consumers.py", []boundAt{
		{"return either.group_count()", q, 2},
		{"return reassigned.group_count()", q, 2},
		{"return annotated.group_count()", q, 2},
		{"return either_db.find_user(user_id)", q, 2},
		{"return own_or_lib.find_user(user_id)", q, 2},
		{"return module_db.find_user(user_id)", q, 2},
		{"return mixed_db.find_user(user_id)", m, 2},
		{"return self.db.find_user(user_id)", q, 2}, // a union annotation: typed (I-1)
		{"return self.store.find_user(user_id)", q, 2},
		{"fresh_db.save_user(user)", q, 0},
		{"self.store.save_user(user)", m, 0}, // a field holding a parameter
		{"return self.param_db.find_user(user_id)", q, 2},
		{"self.db.save_user(user)", m, 0}, // way-5 row beside the Declared one (TestFixtureDeclaredWaysIn)
		{"return self.reader_db.find_user(user_id)", q, 2},
		{"return self.held_db.find_user(user_id)", m, 2},
	})
	checkBound(t, "billing-svc", "Users/StoreConsumer.cs", []boundAt{
		{"return either.CountAll();", q, 2},
		{"return reassigned.CountAll();", q, 2},
		{"recordStore.SaveUser(user);", q, 2},
		{"fresh.SaveUser(user);", q, 0},
		{"users.SaveUser(user); // expect: write", m, 0},
		{"heldStore.SaveUser(user);", q, 2},
		{"keptStore.SaveUser(user);", m, 2},
		{"writerStore.SaveUser(user);", q, 2},
		{"slotStore.SaveUser(user);", q, 2},
	})
}

// I-1 and I-4: a receiver whose bindings give it a known type that is not
// the library helper's type has no member-mode row (it is pinned to that
// type, or has no row at all), and a parameter shadows an imported name on
// a bare call.
func TestFixtureKnownTypesArePinned(t *testing.T) {
	const q = resolve.ModeQualified
	checkWays(t, "orders-svc", "src/orders_svc/holders.py", []wayIn{
		{"self.by_id.save_user(user)", "", "", "", 0},
		{"self.queue.save_user(user)", "", "", "", 0},
		{"self.counts.save_user(user)", "", "", "", 0},
		{"self.cache.save_user(user)", "", "", "", 0}, // the service's own class
		{"self.http.save_user(user)", "save_user", q, "requests:Session", 0},
		{"PENDING.save_user(user)", "", "", "", 0},
		{"invoice_cache.save_user(user)", "", "", "", 0},
		{"self.db.save_user(user)", "save_user", q, "shop_lib.db:MainDb", 0},
		{"archive_db.save_user(user)", "save_user", q, "shop_lib.db:ArchiveDb", 0}, // typed in deps.py
		{"return find_user_by_email(email)", "", "", "", 0},                        // a parameter
	})
	checkWays(t, "billing-svc", "Users/PendingRecords.cs", []wayIn{
		{"byId.SaveUser(user);", "SaveUser", q, "System.Collections.Generic:Dictionary", 0},
		{"queue.SaveUser(user);", "SaveUser", q, "System.Collections.Generic:List", 0}, // target-typed new()
		{"slots.SaveUser(user);", "", "", "", 0},
		{"http.SaveUser(user);", "SaveUser", q, "System.Net.Http:HttpClient", 0},
		{"drafts.SaveUser(user);", "", "", "", 0}, // the service's own class
		{"store.SaveUser(user); // expect: write", "SaveUser", q, "Records.Users:UserStore", 0},
		{"FindByEmail(email); // expect: none", "", "", "", 0}, // a parameter
	})
}
