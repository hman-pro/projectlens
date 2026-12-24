package datalink

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

var (
	users    = storage.DataNode{Kind: "sql", Database: "main", Name: "users"}
	invoices = storage.DataNode{Kind: "sql", Database: "main", Name: "invoices"}
	groups   = storage.DataNode{Kind: "sql", Database: "main", Name: "groups"}
)

// helper is an extracted read of node by the definition (repo, id).
func helper(repo, lang string, id int64, pkg, recv, name string, node storage.DataNode, dir string) Helper {
	return Helper{
		Repo: repo, Language: lang, Package: pkg, Receiver: recv, Name: name,
		Scip: scipOf(pkg, recv, name), SymbolID: id, NodeID: 100 + id,
		Node: node, Direction: dir, Class: classExtracted,
	}
}

// inferredHelper is an inferred access of the definition through via.
func inferredHelper(h Helper, hops int, via, viaScip string) Helper {
	h.Class, h.Hops, h.Via, h.ViaScip = classInferred, hops, via, viaScip
	return h
}

func scipOf(pkg, recv, name string) string {
	if recv != "" {
		return "scip " + pkg + "/" + recv + "#" + name
	}
	return "scip " + pkg + "/" + name
}

func def(id int64, pkg, recv, name string) storage.DefinitionRow {
	return storage.DefinitionRow{
		ID: id, Scip: scipOf(pkg, recv, name), Name: name, Receiver: recv, Package: pkg,
		Kind: "method", FilePath: strings.ReplaceAll(pkg, ".", "/") + ".py", Exported: true, LineStart: 1,
	}
}

func excluded(d storage.DefinitionRow) storage.DefinitionRow { d.Excluded = true; return d }

// typeDef is a type definition (a class) named name in pkg.
func typeDef(id int64, pkg, name string) storage.DefinitionRow {
	d := def(id, pkg, "", name)
	d.Kind = "class"
	return d
}
func hidden(d storage.DefinitionRow) storage.DefinitionRow { d.Exported = false; return d }

// call is an outbound call of the consumer symbol src ("Recv.name" display
// split on the dot) at line.
func call(src int64, symbol string, line int, lang, name, mode string, local int, targets ...string) storage.OutboundCallRow {
	recv, sym, ok := strings.Cut(symbol, ".")
	if !ok {
		recv, sym = "", symbol
	}
	return storage.OutboundCallRow{
		OutboundCall: storage.OutboundCall{
			SourceType: "symbol", SourceID: src, Language: lang, Name: name, Line: line,
			Mode: mode, Targets: targets, LocalCandidates: local,
		},
		SymbolName: sym, SymbolKind: "function", Receiver: recv, Scip: "scip consumer " + symbol,
		Package: "svc", FilePath: "src/svc.py",
	}
}

func py(defs ...storage.DefinitionRow) map[string][]storage.DefinitionRow {
	return map[string][]storage.DefinitionRow{"python": defs}
}

func cs(defs ...storage.DefinitionRow) map[string][]storage.DefinitionRow {
	return map[string][]storage.DefinitionRow{"csharp": defs}
}

func pkgs(lang string, ps ...string) map[string][]string { return map[string][]string{lang: ps} }

func re(module, name, tmodule, tname string) storage.PythonReexport {
	return storage.PythonReexport{Module: module, Name: name, TargetModule: tmodule, TargetName: tname, FilePath: "x.py", Line: 1}
}

// summarise renders a result as sorted, comparable lines.
func summarise(r Result) []string {
	var out []string
	for _, l := range r.Lines {
		out = append(out, linkedString(l))
	}
	for _, u := range r.Unresolved {
		var ns []string
		for _, n := range u.Nodes {
			ns = append(ns, n.Name)
		}
		out = append(out, fmt.Sprintf("unresolved %s %s@%d %s candidates=%d nodes=%s", u.Repo, u.Symbol, u.Line, u.Name, u.Candidates, strings.Join(ns, ",")))
	}
	if r.Unmatched > 0 {
		out = append(out, fmt.Sprintf("unmatched=%d", r.Unmatched))
	}
	sort.Strings(out)
	return out
}

func linkedString(l Linked) string {
	sym := l.SymbolName
	if l.Receiver != "" {
		sym = l.Receiver + "." + sym
	}
	s := fmt.Sprintf("%s %s@%d %s %s hops=%d via=%s", l.Repo, sym, l.Line, l.Direction, l.Node.Name, l.Hops, l.Via)
	if l.Calls != "" {
		s += " calls=" + l.Calls
	}
	return s + " repo=" + l.ViaRepo
}

// shopLib is a Python library: MainDb.find_user reads users, MainDb.save
// writes users, find_user_by_email (module level) reads users.
func shopLib(extra ...storage.DefinitionRow) Member {
	defs := append([]storage.DefinitionRow{
		def(1, "shop_lib.db", "MainDb", "find_user"),
		def(2, "shop_lib.db", "MainDb", "save"),
		def(3, "shop_lib.db", "", "find_user_by_email"),
	}, extra...)
	return Member{Definitions: py(defs...), Packages: pkgs("python", "shop_lib", "shop_lib.api", "shop_lib.db")}
}

func shopHelpers() []Helper {
	return []Helper{
		helper("shop-lib", "python", 1, "shop_lib.db", "MainDb", "find_user", users, "read"),
		helper("shop-lib", "python", 2, "shop_lib.db", "MainDb", "save", users, "write"),
		helper("shop-lib", "python", 3, "shop_lib.db", "", "find_user_by_email", users, "read"),
	}
}

func orders(calls ...storage.OutboundCallRow) Member {
	return Member{Outbound: calls, Packages: pkgs("python", "orders_svc")}
}

func TestLink(t *testing.T) {
	cases := []struct {
		name string
		in   Input
		want []string
	}{
		{
			name: "one candidate links (way 1, imported module function)",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user_by_email", "qualified", 0, "shop_lib.db:")),
				},
			},
			want: []string{"orders-svc load@12 read users hops=1 via=find_user_by_email repo=shop-lib"},
		},
		{
			name: "method of a constructed local (way 3) writes",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(51, "Api.store", 20, "python", "save", "qualified", 0, "shop_lib.db:MainDb")),
				},
			},
			want: []string{"orders-svc Api.store@20 write users hops=1 via=MainDb.save repo=shop-lib"},
		},
		{
			name: "two members define one qualified name: unresolved",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"fork-lib":   {Definitions: py(def(9, "shop_lib.db", "MainDb", "find_user")), Packages: pkgs("python", "shop_lib.db")},
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib.db:MainDb")),
				},
			},
			want: []string{"unresolved orders-svc load@12 find_user candidates=2 nodes=users"},
		},
		{
			name: "excluded (vendored) copy is ignored",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib": shopLib(),
					"orders-svc": {
						Outbound:    []storage.OutboundCallRow{call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib.db:MainDb")},
						Definitions: py(excluded(def(60, "shop_lib.db", "MainDb", "find_user"))),
						Packages:    pkgs("python", "orders_svc", "shop_lib.db"),
					},
				},
			},
			want: []string{"orders-svc load@12 read users hops=1 via=MainDb.find_user repo=shop-lib"},
		},
		{
			name: "one qualified name defined in two projects of one repo: unresolved",
			in: Input{
				Helpers: append(shopHelpers(), helper("shop-lib", "python", 8, "shop_lib.db", "MainDb", "find_user", users, "read")),
				Members: map[string]Member{
					"shop-lib": shopLib(func() storage.DefinitionRow {
						d := def(8, "shop_lib.db", "MainDb", "find_user")
						d.FilePath = "legacy/shop_lib/db.py"
						return d
					}()),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib.db:MainDb")),
				},
			},
			want: []string{"unresolved orders-svc load@12 find_user candidates=2 nodes=users"},
		},
		{
			name: "local candidates make a single library match unresolved",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "member", 1, "shop_lib.db:*")),
				},
			},
			want: []string{"unresolved orders-svc load@12 find_user candidates=2 nodes=users"},
		},
		{
			name: "a qualified call never counts local candidates (T026 b)",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(51, "Api.store", 20, "python", "save", "qualified", 1, "shop_lib.db:MainDb")),
				},
			},
			want: []string{"orders-svc Api.store@20 write users hops=1 via=MainDb.save repo=shop-lib"},
		},
		{
			name: "member mode matches any type of the module",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "member", 0, "json:*", "shop_lib.db:*")),
				},
			},
			want: []string{"orders-svc load@12 read users hops=1 via=MainDb.find_user repo=shop-lib"},
		},
		{
			name: "member mode never matches a module-level function",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user_by_email", "member", 0, "shop_lib.db:*")),
				},
			},
		},
		{
			name: "member mode with two matching types: unresolved",
			in: Input{
				Helpers: append(shopHelpers(), helper("shop-lib", "python", 4, "shop_lib.db", "ArchiveDb", "find_user", invoices, "read")),
				Members: map[string]Member{
					"shop-lib":   shopLib(def(4, "shop_lib.db", "ArchiveDb", "find_user")),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "member", 0, "shop_lib.db:*")),
				},
			},
			want: []string{"unresolved orders-svc load@12 find_user candidates=2 nodes=invoices,users"},
		},
		{
			name: "member mode zero match is never counted",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "member", 0, "shop_lib.api:*")),
				},
			},
		},
		{
			name: "qualified zero match into a defined module counts for the overview only",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib.db:")),
				},
			},
			want: []string{"unmatched=1"},
		},
		{
			name: "qualified zero match on a type the workspace defines counts (T026 e)",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(typeDef(20, "shop_lib.db", "MainDb")),
					"orders-svc": orders(call(50, "flush", 12, "python", "flush", "qualified", 0, "shop_lib.db:MainDb")),
				},
			},
			want: []string{"unmatched=1"},
		},
		{
			name: "qualified zero match on a re-exported type the workspace defines counts (T026 e)",
			in: Input{
				Helpers:   shopHelpers(),
				Reexports: []storage.PythonReexport{re("shop_lib", "MainDb", "shop_lib.db", "MainDb")},
				Members: map[string]Member{
					"shop-lib":   shopLib(typeDef(20, "shop_lib.db", "MainDb")),
					"orders-svc": orders(call(50, "flush", 12, "python", "flush", "qualified", 0, "shop_lib:MainDb")),
				},
			},
			want: []string{"unmatched=1"},
		},
		{
			name: "qualified zero match on a type of a defined module the workspace does not define is not counted (T026 e)",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "flush", 12, "python", "flush", "qualified", 0, "shop_lib.db:Console")),
				},
			},
		},
		{
			name: "C# static call on an outside type in a file using a workspace namespace is not counted (T026 e)",
			in: Input{
				Helpers: recordsHelpers(),
				Members: map[string]Member{
					"records-lib": func() Member {
						m := recordsLib()
						m.Definitions["csharp"] = append(m.Definitions["csharp"], typeDef(30, "Records.Users", "UserStore"))
						return m
					}(),
					"billing-svc": billing(call(70, "Consumer.Run", 30, "csharp", "WriteLine", "qualified", 0, "Records.Users:Console", "System:Console")),
				},
			},
		},
		{
			name: "qualified call into a module nobody defines is not counted",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "json:")),
				},
			},
		},
		{
			name: "several candidates none of which reaches a container in scope: not listed",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(def(7, "shop_lib.db", "ArchiveDb", "find_user")),
					"fork-lib":   {Definitions: py(def(8, "shop_lib.db", "ArchiveDb", "find_user")), Packages: pkgs("python", "shop_lib.db")},
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib.db:ArchiveDb")),
				},
			},
		},
		{
			name: "a matched definition that is no helper passes nothing",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib":   shopLib(def(7, "shop_lib.db", "ArchiveDb", "find_user")),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib.db:ArchiveDb")),
				},
			},
		},
		{
			name: "file source (module-level call) links",
			in: Input{
				Helpers: shopHelpers(),
				Members: map[string]Member{
					"shop-lib": shopLib(),
					"orders-svc": orders(func() storage.OutboundCallRow {
						c := call(0, "", 3, "python", "find_user_by_email", "qualified", 0, "shop_lib.db:")
						c.SourceType, c.SourceID, c.SymbolName, c.SymbolKind, c.Scip = "file", 77, "", "", ""
						return c
					}()),
				},
			},
			want: []string{"orders-svc @3 read users hops=1 via=find_user_by_email repo=shop-lib"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := summarise(Link(tc.in))
			if !reflect.DeepEqual(got, tc.want) && (len(got) != 0 || len(tc.want) != 0) {
				t.Fatalf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}

// recordsLib is a C# library: UserStore.FindUser(string)/(int) both read
// users; UserStore.Load(string) reads users and Load(int) reads invoices.
func recordsLib() Member {
	return Member{
		Definitions: cs(
			def(11, "Records.Users", "UserStore", "FindUser"),
			def(12, "Records.Users", "UserStore", "FindUser"),
			def(13, "Records.Users", "UserStore", "Load"),
			def(14, "Records.Users", "UserStore", "Load"),
		),
		Packages: pkgs("csharp", "Records.Users"),
	}
}

func recordsHelpers() []Helper {
	return []Helper{
		helper("records-lib", "csharp", 11, "Records.Users", "UserStore", "FindUser", users, "read"),
		inferredHelper(helper("records-lib", "csharp", 12, "Records.Users", "UserStore", "FindUser", users, "read"), 1, "UserStore.FindUser", "scip Records.Users/UserStore#FindUser"),
		helper("records-lib", "csharp", 13, "Records.Users", "UserStore", "Load", users, "read"),
		helper("records-lib", "csharp", 14, "Records.Users", "UserStore", "Load", invoices, "read"),
	}
}

func billing(calls ...storage.OutboundCallRow) Member {
	return Member{Outbound: calls, Packages: pkgs("csharp", "Billing")}
}

func TestLinkOverloads(t *testing.T) {
	cases := []struct {
		name string
		in   Input
		want []string
	}{
		{
			name: "overloads reaching the same set link once, through the fewest hops",
			in: Input{
				Helpers: recordsHelpers(),
				Members: map[string]Member{
					"records-lib": recordsLib(),
					"billing-svc": billing(call(70, "Consumer.Run", 30, "csharp", "FindUser", "qualified", 0, "Records.Users:UserStore", "System:UserStore")),
				},
			},
			want: []string{"billing-svc Consumer.Run@30 read users hops=1 via=UserStore.FindUser repo=records-lib"},
		},
		{
			name: "overloads reaching different sets: unresolved, one candidate per overload",
			in: Input{
				Helpers: recordsHelpers(),
				Members: map[string]Member{
					"records-lib": recordsLib(),
					"billing-svc": billing(call(70, "Consumer.Run", 31, "csharp", "Load", "qualified", 0, "Records.Users:UserStore")),
				},
			},
			want: []string{"unresolved billing-svc Consumer.Run@31 Load candidates=2 nodes=invoices,users"},
		},
		{
			name: "out-of-scope reach decides the comparison",
			in: Input{
				// The answer is about users only; Reach says overload 12 also writes groups.
				Helpers: recordsHelpers()[:2],
				Reach:   []Helper{helper("records-lib", "csharp", 12, "Records.Users", "UserStore", "FindUser", groups, "write")},
				Members: map[string]Member{
					"records-lib": recordsLib(),
					"billing-svc": billing(call(70, "Consumer.Run", 30, "csharp", "FindUser", "qualified", 0, "Records.Users:UserStore")),
				},
			},
			want: []string{"unresolved billing-svc Consumer.Run@30 FindUser candidates=2 nodes=users"},
		},
		{
			name: "one qualified name in two files of one repo (two projects, or partial-class parts): unresolved",
			in: Input{
				Helpers: recordsHelpers(),
				Members: map[string]Member{
					"records-lib": func() Member {
						m := recordsLib()
						d := m.Definitions["csharp"]
						d[1].FilePath = "Other/Records.Users.cs" // FindUser 12 lives in another file
						return m
					}(),
					"billing-svc": billing(call(70, "Consumer.Run", 30, "csharp", "FindUser", "qualified", 0, "Records.Users:UserStore")),
				},
			},
			want: []string{"unresolved billing-svc Consumer.Run@30 FindUser candidates=2 nodes=users"},
		},
		{
			name: "C# member mode is the namespace's types only",
			in: Input{
				Helpers: recordsHelpers(),
				Members: map[string]Member{
					"records-lib": recordsLib(),
					"billing-svc": billing(call(70, "Consumer.Run", 32, "csharp", "FindUser", "member", 0, "Records:*")),
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := summarise(Link(tc.in))
			if !reflect.DeepEqual(got, tc.want) && (len(got) != 0 || len(tc.want) != 0) {
				t.Fatalf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}

func TestLinkReexports(t *testing.T) {
	chain := func(n int) []storage.PythonReexport {
		// p0 re-exports MainDb from p1, ..., p(n-1) from shop_lib.db.
		var out []storage.PythonReexport
		for i := 0; i < n; i++ {
			to := fmt.Sprintf("p%d", i+1)
			if i == n-1 {
				to = "shop_lib.db"
			}
			out = append(out, re(fmt.Sprintf("p%d", i), "MainDb", to, "MainDb"))
		}
		return out
	}
	withPkgs := func(m Member, ps ...string) Member {
		m.Packages = map[string][]string{"python": append(append([]string{}, m.Packages["python"]...), ps...)}
		return m
	}
	cases := []struct {
		name string
		in   Input
		want []string
	}{
		{
			name: "package re-export of a class (way 4)",
			in: Input{
				Helpers:   shopHelpers(),
				Reexports: []storage.PythonReexport{re("shop_lib", "MainDb", "shop_lib.db", "MainDb")},
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib:MainDb")),
				},
			},
			want: []string{"orders-svc load@12 read users hops=1 via=MainDb.find_user repo=shop-lib"},
		},
		{
			name: "renamed function through a nested package, then a wildcard",
			in: Input{
				Helpers: shopHelpers(),
				Reexports: []storage.PythonReexport{
					re("shop_lib", "lookup", "shop_lib.api", "lookup"),
					re("shop_lib.api", "lookup", "shop_lib.api.impl", "find_user_by_email"),
					re("shop_lib.api.impl", "*", "shop_lib.db", "*"),
				},
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "lookup", "qualified", 0, "shop_lib:")),
				},
			},
			want: []string{"orders-svc load@12 read users hops=1 via=find_user_by_email repo=shop-lib"},
		},
		{
			name: "submodule re-export: from . import db",
			in: Input{
				Helpers:   shopHelpers(),
				Reexports: []storage.PythonReexport{re("shop_lib", "storage", "shop_lib", "db")},
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user_by_email", "qualified", 0, "shop_lib:storage")),
				},
			},
			want: []string{"orders-svc load@12 read users hops=1 via=find_user_by_email repo=shop-lib"},
		},
		{
			name: "wildcard limited by __all__: a name the module does not export is no match",
			in: Input{
				Helpers:   shopHelpers(),
				Reexports: []storage.PythonReexport{re("shop_lib.api", "*", "shop_lib.db", "*")},
				Members: map[string]Member{
					"shop-lib": {
						Definitions: py(def(1, "shop_lib.db", "MainDb", "find_user"), hidden(def(3, "shop_lib.db", "", "find_user_by_email"))),
						Packages:    pkgs("python", "shop_lib", "shop_lib.api", "shop_lib.db"),
					},
					"orders-svc": orders(
						call(50, "load", 12, "python", "find_user_by_email", "qualified", 0, "shop_lib.api:"),
						call(50, "load", 13, "python", "find_user", "qualified", 0, "shop_lib.api:MainDb"),
					),
				},
			},
			want: []string{"orders-svc load@13 read users hops=1 via=MainDb.find_user repo=shop-lib", "unmatched=1"},
		},
		{
			name: "member mode through re-exported names",
			in: Input{
				Helpers:   shopHelpers(),
				Reexports: []storage.PythonReexport{re("shop_lib", "MainDb", "shop_lib.db", "MainDb")},
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "save", "member", 0, "shop_lib:*")),
				},
			},
			want: []string{"orders-svc load@12 write users hops=1 via=MainDb.save repo=shop-lib"},
		},
		{
			name: "member mode through a wildcard",
			in: Input{
				Helpers:   shopHelpers(),
				Reexports: []storage.PythonReexport{re("shop_lib", "*", "shop_lib.db", "*")},
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "save", "member", 0, "shop_lib:*")),
				},
			},
			want: []string{"orders-svc load@12 write users hops=1 via=MainDb.save repo=shop-lib"},
		},
		{
			name: "a re-export cycle terminates",
			in: Input{
				Helpers: shopHelpers(),
				Reexports: []storage.PythonReexport{
					re("shop_lib", "MainDb", "shop_lib.api", "MainDb"),
					re("shop_lib.api", "MainDb", "shop_lib", "MainDb"),
					re("shop_lib.api", "*", "shop_lib", "*"),
					re("shop_lib", "*", "shop_lib.api", "*"),
				},
				Members: map[string]Member{
					"shop-lib":   shopLib(),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib:MainDb")),
				},
			},
			// No member defines shop_lib.MainDb or shop_lib.api.MainDb: not even counted (T026 e).
		},
		{
			name: "a chain of 8 re-exports resolves",
			in: Input{
				Helpers:   shopHelpers(),
				Reexports: chain(8),
				Members: map[string]Member{
					"shop-lib":   withPkgs(shopLib(), "p0"),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "p0:MainDb")),
				},
			},
			want: []string{"orders-svc load@12 read users hops=1 via=MainDb.find_user repo=shop-lib"},
		},
		{
			name: "a chain of 9 re-exports is past the depth cap",
			in: Input{
				Helpers:   shopHelpers(),
				Reexports: chain(9),
				Members: map[string]Member{
					"shop-lib":   withPkgs(shopLib(), "p0"),
					"orders-svc": orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "p0:MainDb")),
				},
			},
			// shop_lib.db.MainDb is past the cap and p0..p8 define no MainDb:
			// neither linked nor counted (T026 e).
		},
		{
			name: "re-exports never apply to C#",
			in: Input{
				Helpers:   recordsHelpers(),
				Reexports: []storage.PythonReexport{re("Records", "UserStore", "Records.Users", "UserStore")},
				Members: map[string]Member{
					"records-lib": recordsLib(),
					"billing-svc": billing(call(70, "Consumer.Run", 30, "csharp", "FindUser", "qualified", 0, "Records:UserStore")),
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := summarise(Link(tc.in))
			if !reflect.DeepEqual(got, tc.want) && (len(got) != 0 || len(tc.want) != 0) {
				t.Fatalf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}

func TestLinkViaAndCalls(t *testing.T) {
	// load_profile is a library function that calls find_user: its stored
	// line is inferred, 1 hop, via MainDb.find_user.
	profile := inferredHelper(helper("shop-lib", "python", 5, "shop_lib.db", "MainDb", "load_profile", users, "read"),
		1, "MainDb.find_user", scipOf("shop_lib.db", "MainDb", "find_user"))
	deep := inferredHelper(helper("shop-lib", "python", 6, "shop_lib.db", "MainDb", "audit", users, "read"),
		2, "MainDb.find_user", scipOf("shop_lib.db", "MainDb", "find_user"))
	in := Input{
		Helpers: append(shopHelpers(), profile, deep),
		Members: map[string]Member{
			"shop-lib": shopLib(def(5, "shop_lib.db", "MainDb", "load_profile"), def(6, "shop_lib.db", "MainDb", "audit")),
			"orders-svc": orders(
				call(50, "load", 12, "python", "load_profile", "qualified", 0, "shop_lib.db:MainDb"),
				call(50, "load", 14, "python", "find_user", "qualified", 0, "shop_lib.db:MainDb"),
				call(52, "deep", 40, "python", "audit", "qualified", 0, "shop_lib.db:MainDb"),
			),
		},
	}
	r := Link(in)
	want := []string{
		"orders-svc deep@40 read users hops=3 via=MainDb.find_user calls=MainDb.audit repo=shop-lib",
		"orders-svc load@12 read users hops=2 via=MainDb.find_user calls=MainDb.load_profile repo=shop-lib",
		"orders-svc load@14 read users hops=1 via=MainDb.find_user repo=shop-lib",
	}
	if got := summarise(r); !reflect.DeepEqual(got, want) {
		t.Fatalf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	for _, l := range r.Lines {
		if l.ViaScip != scipOf("shop_lib.db", "MainDb", "find_user") {
			t.Errorf("%s: via_scip = %q", linkedString(l), l.ViaScip)
		}
		if l.NodeID != 101 && l.NodeID != 105 && l.NodeID != 106 {
			t.Errorf("%s: node id = %d, want the helper line's", linkedString(l), l.NodeID)
		}
		if l.SourceType != "symbol" || l.FilePath != "src/svc.py" || l.Scip == "" || l.SymbolKind != "function" {
			t.Errorf("display fields not carried: %+v", l)
		}
	}
}

func TestHelpers(t *testing.T) {
	base := storage.DataAccessLine{
		NodeID: 7, Node: users, EdgeType: "reads_table", Provenance: "data_access", ConfidenceClass: "extracted",
		SourceType: "symbol", SourceID: 1, SymbolName: "find_user", Receiver: "MainDb", Scip: "s1",
		Package: "shop_lib.db", Language: "python", Line: 9,
	}
	with := func(f func(*storage.DataAccessLine)) storage.DataAccessLine { l := base; f(&l); return l }
	lines := []storage.DataAccessLine{
		base, // passes
		with(func(l *storage.DataAccessLine) {
			l.SourceID, l.EdgeType, l.ConfidenceClass = 2, "writes_table", "inferred"
			l.Properties = map[string]any{"hops": float64(2), "via": "MainDb.save_raw", "via_scip": "s9", "line": float64(4)}
		}), // passes, inferred 2 hops
		with(func(l *storage.DataAccessLine) { l.SourceID, l.ConfidenceClass = 3, "ambiguous" }),       // FR-008
		with(func(l *storage.DataAccessLine) { l.SourceID, l.EdgeType = 4, "references_table" }),       // FR-008
		with(func(l *storage.DataAccessLine) { l.SourceID, l.SourceType, l.Language = 5, "file", "" }), // no symbol
		with(func(l *storage.DataAccessLine) { l.SourceID, l.Language = 6, "go" }),                     // no outbound calls
		with(func(l *storage.DataAccessLine) {
			l.SourceID, l.ConfidenceClass = 8, "inferred"
			l.Properties = map[string]any{"hops": 3}
		}), // budget spent
	}
	got := Helpers("shop-lib", lines)
	want := []Helper{
		{Repo: "shop-lib", Language: "python", Package: "shop_lib.db", Receiver: "MainDb", Name: "find_user", Scip: "s1",
			SymbolID: 1, NodeID: 7, Node: users, Direction: "read", Class: "extracted"},
		{Repo: "shop-lib", Language: "python", Package: "shop_lib.db", Receiver: "MainDb", Name: "find_user", Scip: "s1",
			SymbolID: 2, NodeID: 7, Node: users, Direction: "write", Class: "inferred", Hops: 2, Via: "MainDb.save_raw", ViaScip: "s9"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Helpers =\n%+v\nwant\n%+v", got, want)
	}
}

func TestNames(t *testing.T) {
	helpers := append(shopHelpers(), recordsHelpers()...)
	got := Names(helpers, []storage.PythonReexport{
		re("shop_lib", "lookup", "shop_lib.api", "lookup"),
		re("shop_lib.api", "lookup", "shop_lib.db", "find_user_by_email"),
		re("shop_lib", "MainDb", "shop_lib.db", "MainDb"),
		re("shop_lib", "*", "shop_lib.db", "*"),
		re("other", "unrelated", "other.x", "thing"),
	})
	want := map[string][]string{
		"csharp": {"FindUser", "Load"},
		"python": {"find_user", "find_user_by_email", "lookup", "save"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Names = %v, want %v", got, want)
	}
}

// TestCallNames: the unmatched count fetches definitions for the calls'
// names and for their targets' type names (T026 e), closed over the
// re-exports.
func TestCallNames(t *testing.T) {
	got := CallNames([]storage.OutboundCallRow{
		call(50, "a", 1, "python", "flush", "qualified", 0, "shop_lib:Db", "shop_lib.Db:"),
		call(51, "b", 2, "python", "dumps", "qualified", 0, "json:"),
		call(52, "c", 3, "python", "save", "member", 0, "shop_lib:*"),
		call(70, "C.Run", 4, "csharp", "WriteLine", "qualified", 0, "Records.Users:Console", "Records:Users.Outer.Inner"),
	}, []storage.PythonReexport{re("shop_lib", "Db", "shop_lib.db", "MainDb")})
	want := map[string][]string{
		"csharp": {"Console", "Inner", "WriteLine"},
		"python": {"Db", "MainDb", "dumps", "flush", "save"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CallNames = %v, want %v", got, want)
	}
}

func TestMatch(t *testing.T) {
	in := Input{
		Helpers: recordsHelpers(),
		Members: map[string]Member{
			"records-lib": recordsLib(),
			"shop-lib":    shopLib(),
			"billing-svc": billing(call(70, "Consumer.Run", 30, "csharp", "FindUser", "qualified", 0, "Records.Users:UserStore")),
			"orders-svc":  orders(call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib.db:MainDb")),
		},
	}
	m := Match(in)
	if want := map[string][]int64{"records-lib": {11, 12}, "shop-lib": {1}}; !reflect.DeepEqual(m.All, want) {
		t.Errorf("All = %v, want %v", m.All, want)
	}
	if want := map[string][]int64{"records-lib": {11, 12}}; !reflect.DeepEqual(m.Overloaded, want) {
		t.Errorf("Overloaded = %v, want %v", m.Overloaded, want)
	}
}

// fakeCalls serves call edges: edges[repo][callee] are the callers (or,
// for Forward, edges[repo][caller] are the callees).
type fakeCalls struct {
	edges map[string]map[int64][]storage.CallEdgeRow
	asked []string
}

func (f *fakeCalls) fetch(ids map[string][]int64) (map[string][]storage.CallEdgeRow, error) {
	out := map[string][]storage.CallEdgeRow{}
	var repos []string
	for r := range ids {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	for _, repo := range repos {
		f.asked = append(f.asked, fmt.Sprintf("%s:%v", repo, ids[repo]))
		for _, id := range ids[repo] {
			out[repo] = append(out[repo], f.edges[repo][id]...)
		}
	}
	return out, nil
}

func edge(caller, callee int64, line int, name string) storage.CallEdgeRow {
	return storage.CallEdgeRow{SourceID: caller, TargetID: callee, Line: line,
		Other: storage.DefinitionRow{ID: caller, Name: name, Kind: "function", Scip: "scip " + name, FilePath: "src/routes.py", LineStart: 100 + int(caller)}}
}

func TestCallers(t *testing.T) {
	// handler(60) -> load(50) -> library; route(61) -> handler; app(62) -> route.
	// skipme(63, excluded) -> load; recursive(64) -> recursive and -> load.
	exc := edge(63, 50, 5, "skipme")
	exc.Other.Excluded = true
	f := &fakeCalls{edges: map[string]map[int64][]storage.CallEdgeRow{"orders-svc": {
		50: {edge(60, 50, 21, "handler"), exc, edge(64, 50, 0, "recursive")},
		60: {edge(61, 60, 31, "route")},
		61: {edge(62, 61, 41, "app")},
		63: {edge(65, 63, 9, "behind_excluded")},
		64: {edge(64, 64, 3, "recursive")},
	}}}
	level0 := Link(Input{
		Helpers: append(shopHelpers(),
			inferredHelper(helper("shop-lib", "python", 5, "shop_lib.db", "MainDb", "load_profile", invoices, "read"), 2, "MainDb.find_all", "scip fa")),
		Members: map[string]Member{
			"shop-lib": shopLib(def(5, "shop_lib.db", "MainDb", "load_profile")),
			"orders-svc": orders(
				call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib.db:MainDb"),
				call(50, "load", 13, "python", "load_profile", "qualified", 0, "shop_lib.db:MainDb"),
			),
		},
	}).Lines
	got, _, err := Callers(level0, nil, f.fetch, nil)
	if err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, l := range got {
		s = append(s, linkedString(l))
	}
	want := []string{
		"orders-svc handler@21 read users hops=2 via=MainDb.find_user repo=shop-lib",
		"orders-svc load@12 read users hops=1 via=MainDb.find_user repo=shop-lib",
		"orders-svc load@13 read invoices hops=3 via=MainDb.find_all calls=MainDb.load_profile repo=shop-lib",
		"orders-svc recursive@164 read users hops=2 via=MainDb.find_user repo=shop-lib",
		"orders-svc route@31 read users hops=3 via=MainDb.find_user repo=shop-lib",
	}
	sort.Strings(s)
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("got\n  %s\nwant\n  %s", strings.Join(s, "\n  "), strings.Join(want, "\n  "))
	}
	// Two levels of budget, one fetch per level, never a symbol twice.
	if want := []string{"orders-svc:[50]", "orders-svc:[60 64]"}; !reflect.DeepEqual(f.asked, want) {
		t.Errorf("fetches = %v, want %v", f.asked, want)
	}
}

func TestCallersKeepsPreferredLine(t *testing.T) {
	// load calls two helpers reading users: line 12 at 1 hop, line 10 at 3
	// hops. load keeps line 10 (smallest line), and its caller still gets
	// the 1-hop path.
	f := &fakeCalls{edges: map[string]map[int64][]storage.CallEdgeRow{"orders-svc": {
		50: {edge(60, 50, 21, "handler")},
	}}}
	deep := inferredHelper(helper("shop-lib", "python", 6, "shop_lib.db", "MainDb", "audit", users, "read"), 2, "MainDb.find_user", "scip fu")
	level0 := Link(Input{
		Helpers: append(shopHelpers(), deep),
		Members: map[string]Member{
			"shop-lib": shopLib(def(6, "shop_lib.db", "MainDb", "audit")),
			"orders-svc": orders(
				call(50, "load", 12, "python", "find_user", "qualified", 0, "shop_lib.db:MainDb"),
				call(50, "load", 10, "python", "audit", "qualified", 0, "shop_lib.db:MainDb"),
			),
		},
	}).Lines
	got, _, err := Callers(level0, nil, f.fetch, nil)
	if err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, l := range got {
		s = append(s, linkedString(l))
	}
	want := []string{
		"orders-svc handler@21 read users hops=2 via=MainDb.find_user repo=shop-lib",
		"orders-svc load@10 read users hops=3 via=MainDb.find_user calls=MainDb.audit repo=shop-lib",
	}
	sort.Strings(s)
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("got\n  %s\nwant\n  %s", strings.Join(s, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestCallersError(t *testing.T) {
	level0 := []Linked{{Repo: "r", SourceType: "symbol", SourceID: 1, Hops: 1}}
	_, _, err := Callers(level0, nil, func(map[string][]int64) (map[string][]storage.CallEdgeRow, error) {
		return nil, fmt.Errorf("boom")
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestForwardAndAttribute(t *testing.T) {
	// api(40) calls svc(50) at line 7 and helper_local(51) at line 8;
	// svc calls deep(52) at 0 (no line stored); deep calls deeper(53);
	// vendored(54) is excluded.
	f := &fakeCalls{edges: map[string]map[int64][]storage.CallEdgeRow{"orders-svc": {
		40: {callee(40, 50, 7, "svc"), callee(40, 51, 8, "helper_local"), func() storage.CallEdgeRow {
			c := callee(40, 54, 9, "vendored") // excluded: passes nothing on
			c.Other.Excluded = true
			return c
		}()},
		54: {callee(54, 55, 1, "behind_vendored")},
		50: {callee(50, 52, 0, "deep")},
		52: {callee(52, 53, 2, "deeper")},
	}}}
	reached, err := Forward("orders-svc", 40, 5, f.fetch, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []Reached{{Repo: "orders-svc", ID: 40}, {Repo: "orders-svc", ID: 50, Depth: 1, Line: 7}, {Repo: "orders-svc", ID: 51, Depth: 1, Line: 8}, {Repo: "orders-svc", ID: 52, Depth: 2, Line: 7}}
	if !reflect.DeepEqual(reached, want) {
		t.Fatalf("Forward = %+v, want %+v", reached, want)
	}
	lines := []Linked{
		{Repo: "orders-svc", SourceType: "symbol", SourceID: 40, Line: 3, Node: users, Direction: "write", Hops: 1, Via: "MainDb.save", ViaRepo: "shop-lib"},
		{Repo: "orders-svc", SourceType: "symbol", SourceID: 50, Line: 20, Node: users, Direction: "read", Hops: 1, Via: "MainDb.find_user", ViaRepo: "shop-lib"},
		{Repo: "orders-svc", SourceType: "symbol", SourceID: 52, Line: 30, Node: invoices, Direction: "read", Hops: 1, Via: "find_all", ViaRepo: "shop-lib"},
		{Repo: "orders-svc", SourceType: "symbol", SourceID: 52, Line: 31, Node: groups, Direction: "read", Hops: 2, Via: "g", ViaRepo: "shop-lib"}, // 2 + 2 > 3
	}
	got := Attribute("orders-svc", 40, reached, lines)
	var s []string
	for _, l := range got {
		if l.SourceID != 40 || l.SourceType != "symbol" {
			t.Errorf("attributed to %s %d", l.SourceType, l.SourceID)
		}
		s = append(s, fmt.Sprintf("%s@%d %s hops=%d via=%s", l.Node.Name, l.Line, l.Direction, l.Hops, l.Via))
	}
	wantS := []string{"invoices@7 read hops=3 via=find_all", "users@3 write hops=1 via=MainDb.save", "users@7 read hops=2 via=MainDb.find_user"}
	sort.Strings(s)
	if !reflect.DeepEqual(s, wantS) {
		t.Fatalf("Attribute = %v, want %v", s, wantS)
	}
}

func callee(caller, callee int64, line int, name string) storage.CallEdgeRow {
	return storage.CallEdgeRow{SourceID: caller, TargetID: callee, Line: line,
		Other: storage.DefinitionRow{ID: callee, Name: name, Kind: "function", LineStart: 1}}
}

// TestLinkObjectFallback: a Python receiver bound by `from m import x` is
// recorded twice at one call site (T026 I-1): qualified (x a module or a
// type) and member mode over m (x an object m binds). The member row is
// used only when the qualified one is not pinned: it matches no definition
// and names no module or type a member defines.
func TestLinkObjectFallback(t *testing.T) {
	archive := storage.DataNode{Kind: "sql", Database: "archive", Name: "users"}
	q := func(name string, targets ...string) storage.OutboundCallRow {
		return call(50, "load", 12, "python", name, "qualified", 0, targets...)
	}
	m := func(name string, local int, targets ...string) storage.OutboundCallRow {
		return call(50, "load", 12, "python", name, "member", local, targets...)
	}
	archiveHelpers := append(shopHelpers(),
		helper("shop-lib", "python", 4, "shop_lib.db", "ArchiveDb", "find_user", archive, "read"),
		helper("shop-lib", "python", 6, "shop_lib.db", "ArchiveDb", "purge", users, "write"))
	cases := []struct {
		name string
		in   Input
		want []string
	}{
		{
			name: "a type the qualified row matches pins the call: the fallback is unused",
			in: Input{
				Helpers: archiveHelpers,
				Members: map[string]Member{
					"shop-lib": shopLib(def(4, "shop_lib.db", "ArchiveDb", "find_user")),
					"orders-svc": orders(
						m("find_user", 0, "shop_lib.db.MainDb:*", "shop_lib.db:*"),
						q("find_user", "shop_lib.db.MainDb:", "shop_lib.db:MainDb")),
				},
			},
			want: []string{"orders-svc load@12 read users hops=1 via=MainDb.find_user repo=shop-lib"},
		},
		{
			name: "a defined type without the method pins the call: counted, never linked to another type",
			in: Input{
				Helpers: archiveHelpers,
				Members: map[string]Member{
					"shop-lib": shopLib(typeDef(5, "shop_lib.db", "MainDb"), def(6, "shop_lib.db", "ArchiveDb", "purge")),
					"orders-svc": orders(
						m("purge", 0, "shop_lib.db.MainDb:*", "shop_lib.db:*"),
						q("purge", "shop_lib.db.MainDb:", "shop_lib.db:MainDb")),
				},
			},
			want: []string{"unmatched=1"},
		},
		{
			name: "an imported object with one candidate links through the fallback",
			in: Input{
				Helpers:   archiveHelpers,
				Reexports: []storage.PythonReexport{re("shop_lib", "MainDb", "shop_lib.db", "MainDb")},
				Members: map[string]Member{
					"shop-lib": shopLib(def(4, "shop_lib.db", "ArchiveDb", "find_user")),
					"orders-svc": orders(
						m("find_user", 0, "shop_lib.default_db:*", "shop_lib:*"),
						q("find_user", "shop_lib.default_db:", "shop_lib:default_db")),
				},
			},
			want: []string{"orders-svc load@12 read users hops=1 via=MainDb.find_user repo=shop-lib"},
		},
		{
			name: "an imported object whose method two types define is unresolved",
			in: Input{
				Helpers: archiveHelpers,
				Reexports: []storage.PythonReexport{
					re("shop_lib", "MainDb", "shop_lib.db", "MainDb"),
					re("shop_lib", "ArchiveDb", "shop_lib.db", "ArchiveDb"),
				},
				Members: map[string]Member{
					"shop-lib": shopLib(def(4, "shop_lib.db", "ArchiveDb", "find_user")),
					"orders-svc": orders(
						m("find_user", 0, "shop_lib.default_db:*", "shop_lib:*"),
						q("find_user", "shop_lib.default_db:", "shop_lib:default_db")),
				},
			},
			want: []string{"unresolved orders-svc load@12 find_user candidates=2 nodes=users,users"},
		},
		{
			name: "the fallback counts the caller's own same-named methods (FR-003)",
			in: Input{
				Helpers:   archiveHelpers,
				Reexports: []storage.PythonReexport{re("shop_lib", "MainDb", "shop_lib.db", "MainDb")},
				Members: map[string]Member{
					"shop-lib": shopLib(),
					"orders-svc": orders(
						m("find_user", 1, "shop_lib.default_db:*", "shop_lib:*"),
						q("find_user", "shop_lib.default_db:", "shop_lib:default_db")),
				},
			},
			want: []string{"unresolved orders-svc load@12 find_user candidates=2 nodes=users"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := summarise(Link(tc.in)); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Link:\n got  %v\n want %v", got, tc.want)
			}
		})
	}

	// Match skips a pinned call's fallback too: ArchiveDb.find_user is no
	// definition the call may land on.
	got := Match(cases[0].in).All
	if want := map[string][]int64{"shop-lib": {1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Match.All = %v, want %v", got, want)
	}
}

// TestPinNames: Link needs the type definitions a fallback's qualified row
// names to tell whether it pins the call; only calls with a fallback ask.
func TestPinNames(t *testing.T) {
	got := PinNames([]storage.OutboundCallRow{
		call(50, "a", 1, "python", "find_user", "member", 0, "shop_lib.db.Store:*", "shop_lib.db:*"),
		call(50, "a", 1, "python", "find_user", "qualified", 0, "shop_lib.db.Store:", "shop_lib.db:Store"),
		call(51, "b", 2, "python", "flush", "qualified", 0, "shop_lib:Db"),
		call(52, "c", 3, "python", "save", "member", 0, "shop_lib:*"),
	}, []storage.PythonReexport{re("shop_lib.db", "Store", "shop_lib.store", "MainStore")})
	want := map[string][]string{"python": {"MainStore", "Store", "find_user"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PinNames = %v, want %v", got, want)
	}
}

// boundCall is call with the receiver's BoundTypes (T027).
func boundCall(c storage.OutboundCallRow, n int) storage.OutboundCallRow {
	c.BoundTypes = n
	return c
}

// T027 fix round 1 (I-1): every type a receiver is bound to is a
// candidate. When one bound type does not itself define the method (it
// inherits it, or the type lies outside the workspace), only one group
// matches, yet the call is unresolved with the bound type count; it links
// to nothing. One bound type links as before; no group at all keeps the
// unmatched rule.
func TestLinkBoundTypes(t *testing.T) {
	archive := typeDef(20, "shop_lib.db", "ArchiveDb")
	main := typeDef(21, "shop_lib.db", "MainDb")
	both := []string{"shop_lib.db:ArchiveDb", "shop_lib.db:MainDb"}
	in := Input{
		Helpers: shopHelpers(),
		Members: map[string]Member{
			"shop-lib": shopLib(archive, main),
			"orders-svc": orders(
				boundCall(call(50, "either", 12, "python", "find_user", "qualified", 0, both...), 2),
				call(51, "one", 13, "python", "find_user", "qualified", 0, "shop_lib.db:MainDb"),
				boundCall(call(52, "field", 14, "python", "save", "member", 0, "shop_lib.db:*"), 2),
				boundCall(call(53, "none", 15, "python", "flush", "qualified", 0, both...), 2),
			),
		},
	}
	got := summarise(Link(in))
	want := []string{
		"orders-svc one@13 read users hops=1 via=MainDb.find_user repo=shop-lib",
		"unmatched=1",
		"unresolved orders-svc either@12 find_user candidates=2 nodes=users",
		"unresolved orders-svc field@14 save candidates=2 nodes=users",
	}
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestLinkDeclared(t *testing.T) {
	declared := func(c storage.OutboundCallRow) storage.OutboundCallRow { c.Declared = true; return c }
	abstract := func(d storage.DefinitionRow) storage.DefinitionRow { d.Abstract = true; return d }
	q := func(name string, targets ...string) storage.OutboundCallRow {
		return call(50, "load", 12, "python", name, "qualified", 0, targets...)
	}
	m := func(name string, targets ...string) storage.OutboundCallRow {
		return call(50, "load", 12, "python", name, "member", 0, targets...)
	}
	lib := func(defs ...storage.DefinitionRow) Member {
		return Member{Definitions: py(defs...), Packages: pkgs("python", "shop_lib.api", "shop_lib.db")}
	}
	repoType := typeDef(10, "shop_lib.api", "Repo")
	mainRead := helper("shop-lib", "python", 1, "shop_lib.db", "MainDb", "find_user", users, "read")
	repoRead := helper("shop-lib", "python", 11, "shop_lib.api", "Repo", "find_user", invoices, "read")
	repoDef := def(11, "shop_lib.api", "Repo", "find_user")
	mainDef := def(1, "shop_lib.db", "MainDb", "find_user")
	declTargets := []string{"shop_lib.api:Repo"}
	cases := []struct {
		name string
		in   Input
		want []string
	}{
		{
			name: "abstract declared row dropped, field fallback links",
			in: Input{Helpers: []Helper{mainRead}, Members: map[string]Member{
				"shop-lib": lib(repoType, abstract(repoDef), mainDef),
				"orders-svc": orders(declared(q("find_user", declTargets...)),
					m("find_user", "shop_lib.db:*")),
			}},
			want: []string{"orders-svc load@12 read users hops=1 via=MainDb.find_user repo=shop-lib"},
		},
		{
			name: "abstract declared row without fallback: nothing linked or counted",
			in: Input{Helpers: []Helper{mainRead}, Members: map[string]Member{
				"shop-lib":   lib(repoType, abstract(repoDef), mainDef),
				"orders-svc": orders(declared(q("find_user", declTargets...))),
			}},
			want: nil,
		},
		{
			name: "concrete declared row links and pins the fallback",
			in: Input{Helpers: []Helper{mainRead, repoRead}, Members: map[string]Member{
				"shop-lib": lib(repoType, repoDef, mainDef),
				"orders-svc": orders(declared(q("find_user", declTargets...)),
					m("find_user", "shop_lib.db:*")),
			}},
			want: []string{"orders-svc load@12 read invoices hops=1 via=Repo.find_user repo=shop-lib"},
		},
		{
			name: "declared row, type defined, method missing: fallback links, no unmatched",
			in: Input{Helpers: []Helper{mainRead}, Members: map[string]Member{
				"shop-lib": lib(repoType, mainDef),
				"orders-svc": orders(declared(q("find_user", declTargets...)),
					m("find_user", "shop_lib.db:*")),
			}},
			want: []string{"orders-svc load@12 read users hops=1 via=MainDb.find_user repo=shop-lib"},
		},
		{
			name: "declared row, type defined, method missing, no fallback: unmatched",
			in: Input{Helpers: []Helper{mainRead}, Members: map[string]Member{
				"shop-lib":   lib(repoType, mainDef),
				"orders-svc": orders(declared(q("find_user", declTargets...))),
			}},
			want: []string{"unmatched=1"},
		},
		{
			name: "mixed abstract and concrete match links as today",
			in: Input{Helpers: []Helper{repoRead}, Members: map[string]Member{
				"shop-lib": lib(repoType, repoDef, abstract(func() storage.DefinitionRow {
					d := def(12, "shop_lib.api", "Repo", "find_user")
					d.FilePath = "other.py"
					return d
				}())),
				"orders-svc": orders(declared(q("find_user", declTargets...))),
			}},
			want: []string{"unresolved orders-svc load@12 find_user candidates=2 nodes=invoices"},
		},
		{
			name: "non-declared row over abstract definition unchanged",
			in: Input{Helpers: []Helper{repoRead}, Members: map[string]Member{
				"shop-lib":   lib(repoType, abstract(repoDef)),
				"orders-svc": orders(q("find_user", declTargets...)),
			}},
			want: []string{"orders-svc load@12 read invoices hops=1 via=Repo.find_user repo=shop-lib"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := summarise(Link(tc.in))
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}
