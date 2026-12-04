package resolve_test

// End to end with the real extractors (I-1): a receiver whose bindings give
// it a known type that is not the library's (a literal, a builtin
// collection, the project's own class, a third-party client, a type bound
// in the project's own module) is never linked to a library method that
// merely shares the called name.

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/datalink"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/csharp"
	"github.com/hman-pro/projectlens/internal/syntax/python"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

type srcFile struct {
	rel, module, project, src string
}

// extractAll extracts inline sources as the indexer does (facts on).
func extractAll(t *testing.T, srcs []srcFile) []syntax.FileResult {
	t.Helper()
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
	for _, s := range srcs {
		var ex syntax.Extractor = cs
		lang := "csharp"
		if strings.HasSuffix(s.rel, ".py") {
			ex, lang = py, "python"
		}
		fr, err := ex.Extract(syntax.FileContext{RelPath: s.rel, Module: s.module, Project: syntax.Project{Language: lang, Key: s.project}, Facts: true}, []byte(s.src))
		if err != nil {
			t.Fatalf("extract %s: %v", s.rel, err)
		}
		out = append(out, fr)
	}
	return out
}

// consumerRows turns the resolver's outbound calls into stored rows.
func consumerRows(out []resolve.Outbound) []storage.OutboundCallRow {
	var rows []storage.OutboundCallRow
	for i, o := range out {
		rows = append(rows, storage.OutboundCallRow{
			OutboundCall: storage.OutboundCall{
				SourceType: "symbol", SourceID: int64(i + 1), Language: o.Language, Name: o.Name, Line: o.Line,
				Mode: o.Mode, Targets: o.Targets, LocalCandidates: o.LocalCandidates, BoundTypes: o.BoundTypes,
			},
			SymbolName: o.SourceScip, Scip: o.SourceScip, FilePath: o.File,
		})
	}
	return rows
}

func libDef(id int64, lang, pkg, recv, name, kind string) storage.DefinitionRow {
	return storage.DefinitionRow{ID: id, Scip: fmt.Sprintf("%s %s %s#%s", lang, pkg, recv, name), Name: name, Receiver: recv,
		Package: pkg, Kind: kind, FilePath: pkg + ".src", Exported: true, LineStart: 1}
}

func libHelper(repo, lang string, d storage.DefinitionRow, node, dir string) datalink.Helper {
	return datalink.Helper{Repo: repo, Language: lang, Package: d.Package, Receiver: d.Receiver, Name: d.Name, Scip: d.Scip,
		SymbolID: d.ID, NodeID: 100 + d.ID, Node: storage.DataNode{Kind: "cosmos", Database: "main", Name: node},
		Direction: dir, Class: "extracted"}
}

func TestWay5NeverLinksAKnownNonLibraryType(t *testing.T) {
	files := extractAll(t, []srcFile{
		{"src/orders_svc/cache.py", "orders_svc.cache", "orders", `class LocalCache:
    def put(self, key, value):
        pass
`},
		{"src/orders_svc/deps.py", "orders_svc.deps", "orders", `from shop_lib.db import MainDb

main_db = MainDb()
`},
		{"src/orders_svc/handler.py", "orders_svc.handler", "orders", `import requests

from shop_lib.groups import GroupStore
from shop_lib.users import UserStore

from .cache import LocalCache
from .deps import main_db

SETTINGS = {}


class Handler:
    def __init__(self):
        self.cache = {}
        self.items = []
        self.counts = dict()
        self.own = LocalCache()
        self.http = requests.Session()

    def handle(self, uid):
        self.cache.get(uid)
        self.items.get(uid)
        self.counts.get(uid)
        SETTINGS.get(uid)
        self.own.get(uid)
        self.http.get(uid)
        main_db.group_count()

    def control(self, uid):
        store = UserStore()
        return store.get(uid)
`},
		{"Billing/Handler.cs", "", "billing", `using System.Collections.Generic;
using System.Net.Http;
using Records.Users;

namespace Billing;

public class Handler
{
    private readonly Dictionary<string, int> cache = new Dictionary<string, int>();
    private readonly List<string> items = new();
    private readonly HttpClient http = new HttpClient();
    private readonly int[] ids = { 1, 2 };

    public void Handle(string id)
    {
        cache.Remove(id);
        items.Remove(id);
        http.Remove(id);
        ids.Remove(id);
    }
}
`},
	})
	_, out, _, _ := resolve.ResolveLinks(files, resolve.DefaultCap)

	userGet := libDef(1, "python", "shop_lib.users", "UserStore", "get", "method")
	groupCount := libDef(2, "python", "shop_lib.groups", "GroupStore", "group_count", "method")
	remove := libDef(3, "csharp", "Records.Users", "UserStore", "Remove", "method")
	in := datalink.Input{
		Helpers: []datalink.Helper{
			libHelper("shop-lib", "python", userGet, "users", "read"),
			libHelper("shop-lib", "python", groupCount, "groups", "read"),
			libHelper("records-lib", "csharp", remove, "users", "write"),
		},
		Members: map[string]datalink.Member{
			"shop-lib": {Definitions: map[string][]storage.DefinitionRow{"python": {
				userGet, groupCount,
				libDef(10, "python", "shop_lib.users", "", "UserStore", "class"),
				libDef(11, "python", "shop_lib.groups", "", "GroupStore", "class"),
				libDef(12, "python", "shop_lib.db", "", "MainDb", "class"),
			}}, Packages: map[string][]string{"python": {"shop_lib.users", "shop_lib.groups", "shop_lib.db"}}},
			"records-lib": {Definitions: map[string][]storage.DefinitionRow{"csharp": {
				remove, libDef(13, "csharp", "Records.Users", "", "UserStore", "class"),
			}}, Packages: map[string][]string{"csharp": {"Records.Users"}}},
			"svc": {Outbound: consumerRows(out)},
		},
	}
	res := datalink.Link(in)
	var got []string
	for _, l := range res.Lines {
		got = append(got, fmt.Sprintf("%s:%d %s %s via=%s", l.FilePath, l.Line, l.Direction, l.Node.Name, l.Via))
	}
	for _, u := range res.Unresolved {
		got = append(got, fmt.Sprintf("unresolved %s %s", u.Name, u.Repo))
	}
	sort.Strings(got)
	// The control: a local built by the library's constructor links.
	want := []string{"src/orders_svc/handler.py:31 read users via=UserStore.get"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("links:\n got  %s\n want %s (a receiver of a known non-library type must not link by method name)",
			strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
}

// (M-1) A namespace the consumer project shares with a library stays a
// member-mode target: the library's same-named method there is a second
// candidate, so the call is unresolved instead of linked to the other one.
func TestWay5KeepsSharedNamespaceCandidates(t *testing.T) {
	files := extractAll(t, []srcFile{
		{"Billing/Local.cs", "", "billing", `namespace Shared.Common;

public class LocalNote { }
`},
		{"Billing/Handler.cs", "", "billing", `using Records.Users;
using Shared.Common;

namespace Billing;

public class Handler
{
    private readonly object store;

    public Handler(object store) { this.store = store; }

    public void Handle(object user) => store.SaveUser(user);
}
`},
	})
	_, out, _, _ := resolve.ResolveLinks(files, resolve.DefaultCap)
	save := libDef(1, "csharp", "Records.Users", "UserStore", "SaveUser", "method")
	shared := libDef(2, "csharp", "Shared.Common", "Recorder", "SaveUser", "method")
	in := datalink.Input{
		Helpers: []datalink.Helper{
			libHelper("records-lib", "csharp", save, "users", "write"),
			libHelper("records-lib", "csharp", shared, "users", "write"),
		},
		Members: map[string]datalink.Member{
			"records-lib": {Definitions: map[string][]storage.DefinitionRow{"csharp": {save, shared}},
				Packages: map[string][]string{"csharp": {"Records.Users", "Shared.Common"}}},
			"svc": {Outbound: consumerRows(out)},
		},
	}
	res := datalink.Link(in)
	if len(res.Lines) != 0 || len(res.Unresolved) != 1 || res.Unresolved[0].Candidates != 2 {
		t.Errorf("got lines %+v, unresolved %+v; want no line and one call unresolved over 2 candidates", res.Lines, res.Unresolved)
	}
}
