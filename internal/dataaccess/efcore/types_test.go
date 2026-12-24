package efcore

import (
	"strings"
	"testing"
)

// denotes resolves name as written in the first type of the file at path.
func denotes(t *testing.T, s sources, path, name string, arity int) string {
	t.Helper()
	c := newCode(s.input(t))
	f := c.files[path]
	if f == nil {
		t.Fatalf("no file %s", path)
	}
	sc := scope{f: f}
	if len(f.types) > 0 {
		sc = f.types[0].scopeIn(f)
	}
	var out []string
	for _, typ := range c.find(name, arity, sc) {
		out = append(out, typ.project+":"+typ.full)
	}
	return strings.Join(out, " ")
}

func TestNamesFollowCSharpOrder(t *testing.T) {
	s := sources{
		"a/Order.cs":   "namespace Shop.Domain; public class Order { public class Line {} }",
		"a/Order2.cs":  "namespace Shop.Data; public class Order {} public class Box<T> {} public class Box {}",
		"b/Order.cs":   "namespace Shop.Domain; public class Order {} public class Other {}",
		"a/Globals.cs": "global using Shop.Domain; global using G = Shop.Data.Order;",
		"a/InData.cs":  "namespace Shop.Data.Queries; class Q {}",
		"a/Using.cs":   "using Shop.Data; namespace App; class Q {}",
		"a/Alias.cs":   "using O = Shop.Data.Order; using D = Shop.Domain; namespace App; class Q {}",
		"a/None.cs":    "namespace App; class Q { class Order {} }",
		"a/Global.cs":  "namespace App2; class Q {}",
		"b/Far.cs":     "using Shop.Data; namespace Far; class Q {}",
	}
	for _, tt := range []struct {
		path, name string
		arity      int
		want       string
	}{
		{"a/InData.cs", "Order", 0, "a:Shop.Data.Order"},    // an enclosing namespace before usings
		{"a/None.cs", "Order", 0, "a:App.Q.Order"},          // a nested type first
		{"a/Alias.cs", "O", 0, "a:Shop.Data.Order"},         // an alias of a type
		{"a/Alias.cs", "D.Order", 0, "a:Shop.Domain.Order"}, // an alias of a namespace, own project first
		{"a/Global.cs", "Order", 0, "a:Shop.Domain.Order"},  // a global using
		{"a/Global.cs", "G", 0, "a:Shop.Data.Order"},        // a global alias
		{"a/Global.cs", "Other", 0, "b:Shop.Domain.Other"},  // another project of the member
		{"b/Far.cs", "Order", 0, "a:Shop.Data.Order"},       // global usings are the project's own
		{"a/Global.cs", "Order.Line", 0, "a:Shop.Domain.Order.Line"},
		{"a/InData.cs", "Box", 1, "a:Shop.Data.Box"},
		{"a/InData.cs", "global::Shop.Domain.Order", 0, "a:Shop.Domain.Order"},
		{"a/InData.cs", "Queries.Q", 0, "a:Shop.Data.Queries.Q"}, // relative to an enclosing namespace
		{"a/Global.cs", "Missing", 0, ""},
	} {
		if got := denotes(t, s, tt.path, tt.name, tt.arity); got != tt.want {
			t.Errorf("%s in %s = %q, want %q", tt.name, tt.path, got, tt.want)
		}
	}
}

func TestPartialTypesAreOne(t *testing.T) {
	c := newCode(sources{
		"a/A.cs": "namespace N; public partial class C { public int A; }",
		"a/B.cs": "namespace N; public partial class C : D { public int B; } class D { public string S; }",
	}.input(t))
	got := c.byFull["N.C"]
	if len(got) != 1 || len(got[0].parts) != 2 {
		t.Fatalf("N.C = %+v", got)
	}
	in := c.instance(got[0])
	for _, name := range []string{"A", "B", "S"} {
		if m, _ := c.member(in, name); m == nil {
			t.Errorf("member %s not found", name)
		}
	}
}

func TestInheritedMembersBindTypeArguments(t *testing.T) {
	c := newCode(sources{"a/A.cs": `namespace N;
class Order {} class Db {}
abstract class Repo<TDb, T> where TDb : Db { protected TDb Ctx; protected T One() => default; }
class Orders : Repo<Db, Order> {}`}.input(t))
	m, in := c.member(c.instance(c.byFull["N.Orders"][0]), "Ctx")
	if m == nil {
		t.Fatal("Ctx not found")
	}
	r := c.ref(m.typeNode, c.memberScope(m, in))
	if len(r.typs) != 1 || r.typs[0].full != "N.Db" || !r.outside {
		t.Errorf("Ctx is %+v", r)
	}
	// Seen from inside the class, the parameter is inherited.
	self := c.instance(c.byFull["N.Orders"][0])
	self.self = true
	m, in = c.member(self, "One")
	if r = c.ref(m.typeNode, c.memberScope(m, in)); r.full != "Order" || r.outside || r.bind != bindInherited {
		t.Errorf("One, from inside, is %+v", r)
	}
	// In the base itself the parameter is open and keeps its constraint.
	m, in = c.member(c.instance(c.byFull["N.Repo"][0]), "Ctx")
	r = c.ref(m.typeNode, c.memberScope(m, in))
	if r.param != "TDb" || len(r.bounds) != 1 || r.bounds[0].name != "Db" {
		t.Errorf("open Ctx is %+v", r)
	}
}
