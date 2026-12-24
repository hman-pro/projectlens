package efcore

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
)

// Tables reached through a generic base class (spec 015).

// repo is an abstract generic base whose one function deletes, and more.
func repo(more string) sources {
	return shop(`abstract class Repo<T>(ShopContext db) where T : class {
 protected ShopContext Db { get; } = db; protected DbSet<T> Table => Db.Set<T>();
 public virtual void Delete(T x) { Table.Remove(x); } }
` + more)
}

type genericCase struct {
	code string
	want []string
	miss map[string]int
}

func checkGeneric(t *testing.T, cases map[string]genericCase, src func(string) sources) {
	t.Helper()
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			res, in := recognise(t, src(tt.code))
			diffLines(t, "accesses", accessLines(res, in), tt.want)
			if !maps.Equal(res.Unattached, tt.miss) {
				t.Errorf("unattached = %v, want %v", res.Unattached, tt.miss)
			}
		})
	}
}

// US1: functions of the subclass that use the set they inherit.
func TestInheritedSets(t *testing.T) {
	const r, w = "M shop_orders read inferred", "M shop_orders write inferred"
	checkGeneric(t, map[string]genericCase{
		"field set by the constructor": {code: `abstract class R<T> { protected DbSet<T> Table; protected R(ShopContext db) { Table = db.Set<T>(); } }
class O(ShopContext db) : R<Order>(db) { void M() { Table.Where(o => o.Id > 1).ToList(); } }`, want: []string{r}},
		"getter": {code: `abstract class R<T>(ShopContext db) { protected DbSet<T> Table => db.Set<T>(); }
class O(ShopContext db) : R<Order>(db) { void M() { this.Table.ToList(); base.Table.ToList(); } }`, want: []string{r}},
		"lazy getter": {code: `abstract class R<T>(ShopContext db) { DbSet<T> _t; protected DbSet<T> Table { get { if (_t == null) _t = db.Set<T>(); return _t; } } protected DbSet<T> Short => _t ??= db.Set<T>(); }
class O(ShopContext db) : R<Order>(db) { void M() { Table.ToList(); Short.Add(null); } }`, want: []string{r, w}},
		"method": {code: `abstract class R<T>(ShopContext db) { protected DbSet<T> Table() { return db.Set<T>(); } }
class O(ShopContext db) : R<Order>(db) { void M() { Table().Add(null); } }`, want: []string{w, "Table shop_orders reference inferred for O"}},
		"delegate": {code: `abstract class R<T> { protected R(Func<ShopContext, DbSet<T>> get) { Get = get; } protected Func<ShopContext, DbSet<T>> Get { get; } }
class O : R<Order> { O() : base(db => db.Orders) { } void M(ShopContext db) { Get(db).ToList(); Get.Invoke(db).Add(null); } }`, want: []string{r, w}},
		"set handed to the base": {code: `abstract class R<T>(DbSet<T> set) { protected DbSet<T> Table = set; }
class O(ShopContext db) : R<Order>(db.Orders) { void M() { Table.ToList(); } }`, want: []string{r}},
		"changed row": {code: `abstract class R<T>(ShopContext db) { protected DbSet<T> Table => db.Set<T>(); }
class O(ShopContext db) : R<Order>(db) { async Task M() { var o = await Table.FirstAsync(); o.Status = "x"; } }`, want: []string{r, w}},
		"class in between": {code: `abstract class R<T>(ShopContext db) { protected DbSet<T> Table => db.Set<T>(); } abstract class A<T>(ShopContext db) : R<T>(db) { }
class O(ShopContext db) : A<Order>(db) { void M() { Table.ToList(); } }`, want: []string{r}},
		"derived from the closing class": {code: `abstract class R<T>(ShopContext db) { protected DbSet<T> Table => db.Set<T>(); } class O(ShopContext db) : R<Order>(db) { }
class P(ShopContext db) : O(db) { void M() { Table.ToList(); } }`, want: []string{r}},
		"several parameters": {code: `abstract class R<TDto, TKey, T>(ShopContext db) { protected DbSet<T> Table => db.Set<T>(); }
class O(ShopContext db) : R<Customer, int, Order>(db) { void M() { Table.ToList(); } }`, want: []string{r}},
		"the entity first, the context later": {code: `abstract class R<T, TDb>(TDb db) where TDb : DbContext { protected DbSet<T> Table => db.Set<T>(); }
abstract class O<TDb>(TDb db) : R<Order, TDb>(db) where TDb : DbContext { void M() { Table.ToList(); } }`, want: []string{r}},
		"another project": {code: `class O(ShopContext db) : Lib.R<Order>(db) { void M() { Table.ToList(); } }`, want: []string{r}},
		// only calls (FR-004)
		"a base function called": {code: `class O(ShopContext db) : Lib.R<Order>(db) { void M() { Clear(); base.Clear(); this.Clear(); } }`,
			want: []string{"Clear shop_orders write inferred for O"}},
		// code outside the chain (FR-009)
		"another object's set": {code: `class O(ShopContext db) : Lib.R<Order>(db) { void M(O other, Lib.R<Order> any) { other.Open.ToList(); any.Open.ToList(); } } class S { void N(O o) { o.Open.ToList(); } }`,
			// spec 016: `any` names the entity, `other` and `o` only the subclass
			want: []string{"Clear shop_orders write inferred for O", "M shop_orders read inferred via R.Open"}, miss: map[string]int{"generic_entity": 2}},
		"handed-out query": {code: `abstract class R<T>(ShopContext db) { protected IQueryable<T> Query() => db.Set<T>(); }
class O(ShopContext db) : R<Order>(db) { void M() { Query().ToList(); } }`, want: []string{"Query shop_orders reference inferred for O"}},
	}, func(code string) sources {
		s := shop(code)
		if strings.Contains(code, "Lib.R") {
			s["lib/R.cs"] = `using Shop; using Microsoft.EntityFrameworkCore; namespace Lib;
public abstract class R<T>(ShopContext db) where T : class { protected DbSet<T> Table => db.Set<T>(); public DbSet<T> Open => db.Set<T>(); public void Clear() { Table.ExecuteDelete(); } }`
			if !strings.Contains(code, "Clear()") && !strings.Contains(code, "Open") {
				s["lib/R.cs"] = strings.Replace(s["lib/R.cs"], "public void Clear() { Table.ExecuteDelete(); }", "", 1)
			}
		}
		return s
	})
}

// US2: the functions of the base, one line per table.
func TestBaseFunctions(t *testing.T) {
	const del = "Delete shop_orders write inferred for O"
	checkGeneric(t, map[string]genericCase{
		"empty closing classes": {code: `class O(ShopContext db) : Repo<Order>(db) { } class C(ShopContext db) : Repo<Customer>(db) { }`,
			want: []string{del, "Delete crm.Customers write inferred for C"}},
		"two for one entity": {code: `class O(ShopContext db) : Repo<Order>(db) { } class Archive(ShopContext db) : Repo<Order>(db) { }`,
			want: []string{"Delete shop_orders write inferred for Archive, O"}},
		"a derived class adds nothing": {code: `class O(ShopContext db) : Repo<Order>(db) { } class P(ShopContext db) : O(db) { }`, want: []string{del}},
		"an abstract closing class":    {code: `abstract class O(ShopContext db) : Repo<Order>(db) { }`, want: []string{del}},
		"a class in between": {code: `abstract class A<T>(ShopContext db) : Repo<T>(db) where T : class { public void All() { Table.ToList(); } }
class O(ShopContext db) : A<Order>(db) { }`, want: []string{del, "All shop_orders read inferred for O"}},
		"the class in between closes": {code: `abstract class A<TKey>(ShopContext db) : Repo<Order>(db) { public void All() { Table.ToList(); } }
class O(ShopContext db) : A<int>(db) { }`, want: []string{"Delete shop_orders write inferred for A<>", "All shop_orders read inferred"}},
		"nested":  {code: `class Outer { class O(ShopContext db) : Repo<Order>(db) { } }`, want: []string{"Delete shop_orders write inferred for Outer.O"}},
		"partial": {code: `partial class O { } partial class O : Repo<Order> { public O(ShopContext db) : base(db) { } }`, want: []string{del}},
		"callers are no writers": {code: `class O(ShopContext db) : Repo<Order>(db), IO { } interface IO { void Delete(Order o); } class S(O o, IO i) { void M(Order x) { o.Delete(x); i.Delete(x); } }`,
			want: []string{del}},
		"a type no context maps": {code: `class Dto { } class O(ShopContext db) : Repo<Dto>(db) { } class P(ShopContext db) : Repo<Dto>(db) { }`, miss: map[string]int{"unknown_model": 1}},
	}, repo)

	const cls = "\nclass O(ShopContext db) : R<Order>(db) { }"
	checkGeneric(t, map[string]genericCase{
		"rows and entries": {code: `abstract class R<T>(ShopContext db) where T : class {
 async Task Replace(T x, int id) { var e = await db.Set<T>().FindAsync(id); db.Entry(e).CurrentValues.SetValues(x); }
 void Create(Order dto) { var e = Mapper.Map<T>(dto); db.Add(e); }
 void Remove(T x) { db.Remove(x); }
 async Task Many(List<T> xs) { await db.Set<T>().AddRangeAsync(xs); }
 async Task Cancel(int id) { var e = await db.Set<T>().FindAsync(id); e.Cancel(); } }` + cls, want: []string{
			"Replace shop_orders read inferred for O", "Replace shop_orders write inferred for O", "Create shop_orders write inferred for O",
			"Remove shop_orders write inferred for O", "Many shop_orders write inferred for O",
			"Cancel shop_orders read inferred for O", "Cancel shop_orders write inferred via Order.Cancel for O"}},
		"a fixed table beside it": {code: `abstract class R<T>(ShopContext db) where T : class { void Delete(T x) { db.Set<T>().Remove(x); db.Customers.Add(null); } }` + cls,
			want: []string{"Delete shop_orders write inferred for O", "Delete crm.Customers write extracted"}},
		"the fixed table is the same": {code: `abstract class R<T>(ShopContext db) where T : class { void Delete(T x) { db.Set<T>().Remove(x); db.Orders.Any(); } }` + cls,
			want: []string{"Delete shop_orders write inferred for O", "Delete shop_orders read extracted"}},
		// FR-005: storing the set is no access
		"stored sets": {code: `abstract class R<T> where T : class { DbSet<T> _a; readonly DbSet<T> _b; DbSet<T> C { get; } Func<DbSet<T>> _d;
 protected R(ShopContext db) { _a = db.Set<T>(); this._b = db.Set<T>(); C = db.Set<T>(); _d = () => db.Set<T>(); } }
abstract class Q<T>(ShopContext db) where T : class { DbSet<T> _a = db.Set<T>(); DbSet<T> B { get; } = db.Set<T>(); }
class O : R<Order> { public O(ShopContext db) : base(db) { } } class P(ShopContext db) : Q<Order>(db) { }`},
		"stored and used": {code: `abstract class R<T> where T : class { DbSet<T> _a; protected R(ShopContext db) { _a = db.Set<T>(); var b = db.Set<T>(); b.Load(); (_a = db.Set<T>()).Add(null); } }
class O : R<Order> { public O(ShopContext db) : base(db) { } }`, want: []string{"R shop_orders read inferred for O", "R shop_orders write inferred for O"}},
		"raw SQL": {code: `abstract class R<T>(ShopContext db) where T : class { void Raw() { db.Set<T>().FromSqlRaw("x").ToList(); } }
class O(ShopContext db) : R<Order>(db) { } class C(ShopContext db) : R<Customer>(db) { }`, miss: map[string]int{"raw_sql": 1}},
		"private members of the closing class": {code: `abstract class R<T>(ShopContext db) where T : class { DbSet<T> Table => db.Set<T>(); void All() { Table.ToList(); } }
class O(ShopContext db) : R<Order>(db) { string Table; }`, want: []string{"All shop_orders read inferred for O"}},
		"the set comes from the closing class": {code: `abstract class R<T> where T : class { protected abstract DbSet<T> Table { get; } void All() { Table.ToList(); } }
class O(ShopContext db) : R<Order> { protected override DbSet<Order> Table => db.Orders; }`, want: []string{"All shop_orders read inferred for O"}},
		"a private function of its own": {code: `abstract class R<T>(ShopContext db) where T : class { void All() { Help(); } void Help() { db.Set<T>().ToList(); } }` + cls,
			want: []string{"Help shop_orders read inferred for O"}},
		"two entities": {code: `abstract class R<A, B>(ShopContext db) where A : class where B : class { void Both() { db.Set<A>().ToList(); db.Set<B>().Add(null); } }
class O(ShopContext db) : R<Order, Customer>(db) { }`, want: []string{"Both shop_orders read inferred for O", "Both crm.Customers write inferred for O"}},
		"two entities, closed one by one": {code: `abstract class R<A, B>(ShopContext db) where A : class where B : class { void Both() { db.Set<A>().ToList(); db.Set<B>().Add(null); } }
abstract class H<B>(ShopContext db) : R<Order, B>(db) where B : class { } class O(ShopContext db) : H<Customer>(db) { }`,
			want: []string{"Both shop_orders read inferred for H<>", "Both crm.Customers write inferred for O"}},
	}, shop)
}

// Several tables for one entity, and several closing classes (FR-007, FR-008).
func TestBaseFunctionsAndAmbiguity(t *testing.T) {
	code := `using Microsoft.EntityFrameworkCore; namespace N;
public class Order { } public class A : DbContext { public DbSet<Order> Orders { get; set; } protected override void OnModelCreating(ModelBuilder b) { b.Entity<Order>().ToTable("a"); } }
public class B : DbContext { public DbSet<Order> Orders { get; set; } protected override void OnModelCreating(ModelBuilder b) { b.Entity<Order>().ToTable("b"); } }
abstract class R<T, TDb>(TDb db) where T : class where TDb : DbContext { public void All() { db.Set<T>().ToList(); } }
class OnA(A db) : R<Order, A>(db) { } abstract class Any<TDb>(TDb db) : R<Order, TDb>(db) where TDb : DbContext { }`
	res, in := recognise(t, sources{"All.cs": code})
	diffLines(t, "accesses", accessLines(res, in), []string{"All a read inferred for OnA", "All a read ambiguous 1/2 for Any<>", "All b read ambiguous 1/2 for Any<>"})

	many := "abstract class R<T>(ShopContext db) where T : class { void All() { db.Set<T>().ToList(); } }\n"
	var names []string
	for i := range 12 { // over the cap of candidate tables
		many += fmt.Sprintf("class O%02d(ShopContext db) : R<Order>(db) { }\n", i)
		names = append(names, fmt.Sprintf("O%02d", i))
	}
	res, in = recognise(t, shop(many))
	diffLines(t, "accesses", accessLines(res, in), []string{"All shop_orders read inferred for " + strings.Join(names, ", ")})
}

func TestClosingClassNames(t *testing.T) {
	s := shop(`public abstract class R<T>(ShopContext db) where T : class { public void All() { db.Set<T>().ToList(); } }
class Lone(ShopContext db) : R<Order>(db) { }`)
	s["A.cs"] = `namespace Sales; class Orders(Shop.ShopContext db) : App.R<Shop.Order>(db) { }`
	s["B.cs"] = `namespace Stock; class Orders(Shop.ShopContext db) : App.R<Shop.Order>(db) { }`
	s["x/C.cs"] = `namespace Same; class Two(Shop.ShopContext db) : App.R<Shop.Order>(db) { }`
	s["y/C.cs"] = `namespace Same; class Two(Shop.ShopContext db) : App.R<Shop.Order>(db) { }`
	res, _ := recognise(t, s)
	if len(res.Accesses) != 1 {
		t.Fatalf("accesses = %+v", res.Accesses)
	}
	if got := strings.Join(res.Accesses[0].For, "|"); got != "Lone|Sales.Orders|Same.Two (x)|Same.Two (y)|Stock.Orders" {
		t.Errorf("for = %s", got)
	}
}

// FR-006: an override replaces the base function unless something calls it.
func TestOverriddenBaseFunctions(t *testing.T) {
	const del = "Delete shop_orders write inferred for O"
	one := func(body string) string { return "class O(ShopContext db) : Repo<Order>(db) { " + body + " }" }
	checkGeneric(t, map[string]genericCase{
		"replaced":                {code: one(`public override void Delete(Order x) { }`)},
		"calls it":                {code: one(`public override void Delete(Order x) { base.Delete(x); }`), want: []string{del}},
		"called from elsewhere":   {code: one(`public override void Delete(Order x) { } void Purge(Order x) { base.Delete(x); }`), want: []string{del}},
		"called in a lambda":      {code: one(`public override void Delete(Order x) { } void Purge(Order x) { Run(() => base.Delete(x)); }`), want: []string{del}},
		"called in the ctor":      {code: `class O : Repo<Order> { public override void Delete(Order x) { } O(ShopContext db) : base(db) { base.Delete(null); } }`, want: []string{del}},
		"handed on":               {code: one(`public override void Delete(Order x) { Run(base.Delete); }`), want: []string{del}},
		"through this":            {code: one(`public override void Delete(Order x) { } void Purge(Order x) { this.Delete(x); }`)},
		"hidden":                  {code: one(`public new void Delete(Order x) { }`), want: []string{del}},
		"another overload":        {code: one(`public override void Delete(int id) { } `), want: []string{del}},
		"below the closing class": {code: `class O(ShopContext db) : Repo<Order>(db) { } class P(ShopContext db) : O(db) { public override void Delete(Order x) { } }`, want: []string{del}},
		"in between": {code: `abstract class A<T>(ShopContext db) : Repo<T>(db) where T : class { public override void Delete(T x) { } }
class O(ShopContext db) : A<Order>(db) { }`},
		"in between, called by the closing class": {code: `abstract class A<T>(ShopContext db) : Repo<T>(db) where T : class { public override void Delete(T x) { Table.Any(); } }
class O(ShopContext db) : A<Order>(db) { void Purge(Order x) { base.Delete(x); } }`, want: []string{"Delete shop_orders read inferred for O"}},
		"replaced twice, the middle calls": {code: `abstract class A<T>(ShopContext db) : Repo<T>(db) where T : class { public override void Delete(T x) { base.Delete(x); } }
class O(ShopContext db) : A<Order>(db) { public override void Delete(Order x) { } }`},
		"replaced twice, both call": {code: `abstract class A<T>(ShopContext db) : Repo<T>(db) where T : class { public override void Delete(T x) { base.Delete(x); } }
class O(ShopContext db) : A<Order>(db) { public override void Delete(Order x) { base.Delete(x); } }`, want: []string{del}},
		"hidden, then overridden": {code: `abstract class A<T>(ShopContext db) : Repo<T>(db) where T : class { public new virtual void Delete(T x) { } }
class O(ShopContext db) : A<Order>(db) { public override void Delete(Order x) { } }`, want: []string{del}},
		"an explicit implementation first": {code: one(`void IR<Order>.Delete(Order x) { } public override void Delete(Order x) { }`)},
		"only an explicit implementation":  {code: one(`void IR<Order>.Delete(Order x) { }`), want: []string{del}},
		"each closing class alone":         {code: one(`public override void Delete(Order x) { }`) + ` class Q(ShopContext db) : Repo<Order>(db) { }`, want: []string{"Delete shop_orders write inferred for Q"}},
	}, repo)

	const base = `abstract class R<T>(ShopContext db) where T : class { public virtual int Count => db.Set<T>().Count();
 public virtual void Get(T x) { db.Set<T>().Attach(x); } public virtual void Get(string s) { db.Set<T>().Any(); } public virtual void Get(List<T> l) { db.Set<T>().AddRange(l); } }
class O(ShopContext db) : R<Order>(db) { `
	const count, byT, byS, byL = "Count shop_orders read inferred for O", "Get shop_orders reference inferred for O", "Get shop_orders read inferred for O", "Get shop_orders write inferred for O"
	checkGeneric(t, map[string]genericCase{
		"property":           {code: base + `public override int Count => 1; }`, want: []string{byT, byS, byL}},
		"property called":    {code: base + `public override int Count => base.Count + 1; }`, want: []string{count, byT, byS, byL}},
		"overload by type":   {code: base + `public override void Get(String s) { } }`, want: []string{count, byT, byL}},
		"overload by entity": {code: base + `public override void Get(Order o) { } }`, want: []string{count, byS, byL}},
		"overload of a list": {code: base + `public override void Get(List<Order> o) { } }`, want: []string{count, byT, byS}},
		"overload by alias":  {code: strings.Replace(base, "Get(string s)", "Get(System.Guid s)", 1) + `public override void Get(Key s) { } }`, want: []string{count, byT, byL}},
		"overload by nullable": {code: strings.Replace(strings.Replace(base, "Get(string s)", "Get(int s)", 1), "Get(List<T> l)", "Get(int? l)", 1) +
			`public override void Get(int? l) { } }`, want: []string{count, byT, byS}},
		"nullable references": {code: base + `public override void Get(Order? o) { } public override void Get(string? s) { } }`, want: []string{count, byL}},
		"overload by ref":     {code: strings.Replace(base, "Get(string s)", "Get(ref T s)", 1) + `public override void Get(Order o) { } }`, want: []string{count, byS, byL}},
		"by id calls by id": {code: strings.Replace(base, "Get(string s)", "Get(int s)", 1) + `public override void Get(Order o) { } public override void Get(int id) { base.Get(id); } }`,
			want: []string{count, byS, byL}},
		"by id calls with a number": {code: strings.Replace(base, "Get(string s)", "Get(int s)", 1) + `public override void Get(Order o) { } public override void Get(int id) { base.Get(5); } }`,
			want: []string{count, byS, byL}},
		"another one called": {code: base + `public override void Get(Order o) { base.Get("x"); } public override void Get(string s) { base.Get("x"); } }`, want: []string{count, byS, byL}},
	}, func(code string) sources {
		s := shop(code)
		for f, src := range s {
			s[f] = "using Key = System.Guid;\n" + src
		}
		return s
	})

	const at = `abstract class R<T>(ShopContext db) where T : class { public virtual T this[int i] { get { return db.Set<T>().Find(i); } } }
class O(ShopContext db) : R<Order>(db) { `
	const item = "R shop_orders read inferred for O"
	checkGeneric(t, map[string]genericCase{
		"indexer":          {code: at + `}`, want: []string{item}},
		"indexer replaced": {code: at + `public override Order this[int i] { get { return null; } } }`},
		"indexer called":   {code: at + `public override Order this[int i] { get { return base[i]; } } }`, want: []string{item}},
	}, shop)
}

// A nearer type with the base's simple name does not hide the base.
func TestClosingClassNamedAsItsBase(t *testing.T) {
	const base = `using Shop; using Microsoft.EntityFrameworkCore; namespace App.Data;
public abstract class Repository<T>(ShopContext db) where T : class { public void Delete(T x) { db.Set<T>().Remove(x); } }`
	const using = "using Shop; using App.Data; namespace App.Data.Orders;\n"
	for name, tt := range map[string]struct{ code, want string }{
		"itself":            {using + `class Repository(ShopContext db) : Repository<Order>(db) { }`, "Repository"},
		"one beside it":     {using + `class Repository { } class O(ShopContext db) : Repository<Order>(db) { }`, "O"},
		"another project's": {"using Shop; namespace App.Data; class Repository { } class O(ShopContext db) : Repository<Order>(db) { }", "O"},
	} {
		t.Run(name, func(t *testing.T) {
			s := shop("")
			s["lib/Base.cs"], s["api/O.cs"] = base, tt.code
			res, in := recognise(t, s)
			diffLines(t, "accesses", accessLines(res, in), []string{"Delete shop_orders write inferred for " + tt.want})
		})
	}
}

// US4: what is still counted (FR-009).
func TestGenericGaps(t *testing.T) {
	const base = "abstract class R<T>(ShopContext db) where T : class { public void All() { db.Set<T>().ToList(); } }\n"
	open := strings.Replace(base, "abstract ", "", 1)
	const all = "All shop_orders read inferred for O"
	gap := map[string]int{"generic_entity": 1}
	checkGeneric(t, map[string]genericCase{
		"nothing closes it":                    {code: base, miss: gap},
		"closed":                               {code: base + `class O(ShopContext db) : R<Order>(db) { }`, want: []string{all}},
		"not abstract":                         {code: open + `class O(ShopContext db) : R<Order>(db) { }`, want: []string{all}, miss: gap},
		"a class in between is not abstract":   {code: base + `class A<T>(ShopContext db) : R<T>(db) where T : class { } class O(ShopContext db) : A<Order>(db) { }`, want: []string{all}, miss: gap},
		"a class that closes it is not either": {code: base + `class A<TKey>(ShopContext db) : R<Order>(db) { }`, want: []string{"All shop_orders read inferred for A<>"}},
		"closed over a collection":             {code: base + `class O(ShopContext db) : R<Dictionary<string, object>>(db) { }`, miss: map[string]int{"unknown_model": 1}},
		"closed over a collection, a set":      {code: `abstract class R<T>(ShopContext db) where T : class { protected DbSet<T> Table; public void All() { Table.ToList(); } } class O(ShopContext db) : R<List<Order>>(db) { }`, miss: map[string]int{"unknown_model": 1}},
		"a method's type parameter":            {code: `class O(ShopContext db) { void M<T>() { db.Set<T>().ToList(); } }`, miss: gap},
		"a method's, in a closed base":         {code: `abstract class R<T>(ShopContext db) where T : class { void M<U>() { db.Set<U>().ToList(); } } class O(ShopContext db) : R<Order>(db) { }`, miss: gap},
		"a generic context":                    {code: `abstract class Tenant<T> : DbContext where T : class { public DbSet<T> Items { get; set; } } class Mine : Tenant<Order> { void M() { Items.ToList(); } }`, miss: gap},
	}, shop)
}

func TestManyClosingClassesAreCheap(t *testing.T) {
	code := "abstract class R<T>(ShopContext db) where T : class {\n"
	for i := range 40 {
		code += fmt.Sprintf("public virtual void F%d(T x) { db.Set<T>().Add(x); }\n", i)
	}
	code += "}\n"
	for i := range 1500 {
		code += fmt.Sprintf("class O%d(ShopContext db) : R<Order>(db) { public override void F1(Order x) { base.F1(x); } }\n", i)
	}
	in := shop(code).input(t)
	start := time.Now()
	res := Recognise(in)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
	if len(res.Accesses) != 40 || len(res.Accesses[1].For) != 1500 {
		t.Errorf("%d accesses", len(res.Accesses))
	}
}

// Work stays bounded when each of many levels calls every overridden function
// of the one below, and when the type arguments of a parameter nest.
func TestOverridesAreCheap(t *testing.T) {
	code := "abstract class L0<T>(ShopContext db) where T : class { public virtual void D(T x) { db.Set<T>().Add(x); } public virtual void E(T x) { db.Set<T>().Add(x); } }\n"
	for i := 1; i <= 60; i++ {
		code += fmt.Sprintf("abstract class L%d<T>(ShopContext db) : L%d<T>(db) where T : class { public override void D(T x) { base.D(x); base.E(x); } public override void E(T x) { base.D(x); base.E(x); } }\n", i, i-1)
	}
	code += "class O(ShopContext db) : L60<Order>(db) { public override void D(Order x) { } public override void E(Order x) { } }\n"
	wide := "int"
	for range 4 {
		wide = "D<" + strings.TrimSuffix(strings.Repeat(wide+",", 10), ",") + ">"
	}
	code += "abstract class W<T>(ShopContext db) where T : class { public virtual void F(" + wide + " x) { db.Set<T>().Any(); } }\n"
	code += "class P(ShopContext db) : W<Order>(db) { public override void F(" + wide + " x) { } }\n"
	in := shop(code).input(t)
	start := time.Now()
	res := Recognise(in)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
	if len(res.Accesses) != 0 {
		t.Errorf("replaced functions are listed: %+v", res.Accesses)
	}
}
