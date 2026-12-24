package efcore

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Tables reached through a generic repository that no subclass closes (spec 016).

// store is one generic repository behind one interface, registered for every
// entity, and more. Its own accesses are 4 in Keyed and 4 in Repo.
func store(more string) sources {
	s := shop(more)
	s["Repo.cs"] = `using Shop; using System.Linq; using Microsoft.EntityFrameworkCore; namespace App;
public interface IKeyed<T, TKey> { IQueryable<T> Query(); void Add(T x); void AddRange(IEnumerable<T> xs); void Remove(T x); void SaveChanges(); }
public interface IRepo<T> : IKeyed<T, long> { IQueryable<T> Table { get; } T this[int id] { get; } Task<T> GetAsync(int id); T Peek(int id); void DeleteById(int id); void Hide(T x); }
public class Keyed<T, TKey> : IKeyed<T, TKey> where T : class {
 public Keyed(ShopContext db) { Db = db; Set = db.Set<T>(); }
 protected DbContext Db { get; } protected DbSet<T> Set { get; }
 public IQueryable<T> Query() { return Set; } public void Add(T x) { Set.Add(x); } public void AddRange(IEnumerable<T> xs) { Set.AddRange(xs); }
 public virtual void Remove(T x) { Set.Remove(x); } public void SaveChanges() { Db.SaveChanges(); } }
public class Repo<T> : Keyed<T, long>, IRepo<T> where T : class {
 private readonly ShopContext _shop; public Repo(ShopContext db) : base(db) { _shop = db; }
 public DbSet<T> Open => _shop.Set<T>(); public IQueryable<T> Table => Set.Where(x => x != null); public T this[int id] { get { return Set.Find(id); } }
 public async Task<T> GetAsync(int id) => await Set.FindAsync(id); public T Peek(int id) => Set.AsNoTracking().FirstOrDefault();
 public async void DeleteById(int id) { var e = await GetAsync(id); Remove(e); } public void Hide(T x) { x.Status = "hidden"; } }`
	s["Program.cs"] = `using App; services.AddTransient(typeof(IRepo<>), typeof(Repo<>)); services.AddTransient(typeof(IKeyed<,>), typeof(Keyed<,>));`
	return s
}

// gaps is what is counted of the store when no use of it is listed, and when
// only Keyed is used.
var gaps, repoGaps = map[string]int{"generic_entity": 8}, map[string]int{"generic_entity": 4}

// user is a function M of a class that holds a repository of orders.
func user(body string) string {
	return "class S(IRepo<Order> r, IRepo<Customer> cs, ShopContext db, IServiceProvider p) { async Task M(Order o, int id) {\n" + body + "\n} }"
}

// US1: the function that names the entity is the writer.
func TestWritersThroughARepository(t *testing.T) {
	const w = "M shop_orders write inferred via Keyed.Remove"
	checkGeneric(t, map[string]genericCase{
		"primary constructor": {code: user(`r.Remove(o);`), want: []string{w}},
		"field":               {code: `class S { readonly IRepo<Order> _r; S(IRepo<Order> r) { _r = r; } void M(Order o) { _r.Remove(o); this._r?.Remove(o); } }`, want: []string{w}},
		"parameter":           {code: `class S { void M(IRepo<Order> r, Order o) => r.Remove(o); }`, want: []string{w}},
		"lambda parameter":    {code: `class S { void M(App a) { a.MapDelete("/", (IRepo<Order> r, Order o) => r.Remove(o)); } }`, want: []string{w}},
		"construction":        {code: user(`new Repo<Order>(db).Remove(o); var x = new Repo<Order>(db); x.Remove(o); Repo<Order> y = new(db); y.Remove(o);`), want: []string{w}},
		"service provider":    {code: user(`var x = p.GetRequiredService<IRepo<Order>>(); x.Remove(o);`), want: []string{w}},
		"unit of work":        {code: `interface IUow { IRepo<T> Of<T>() where T : class; } class S(IUow u) { void M(Order o) { u.Of<Order>().Remove(o); } }`, want: []string{w}},
		"another's property":  {code: `class Uow { public IRepo<Order> Orders { get; } } class S(Uow u) { void M(Order o) { u.Orders.Remove(o); } }`, want: []string{w}},
		"the wider interface": {code: `class S(IKeyed<Order, long> r) { void M(Order o) { r.Remove(o); } }`, want: []string{w}, miss: repoGaps},
		"another key":         {code: `class S(IKeyed<Order, string> r) { void M(Order o) { r.Remove(o); } }`, want: []string{w}, miss: repoGaps},
		"two entities":        {code: user(`r.Remove(o); cs.Add(null);`), want: []string{w, "M crm.Customers write inferred via Keyed.Add"}},
		"a list":              {code: user(`r.AddRange(new List<Order> { o });`), want: []string{"M shop_orders write inferred via Keyed.AddRange"}},
		"through its own functions": {code: user(`r.DeleteById(id);`),
			want: []string{"M shop_orders write inferred via Repo.DeleteById", "M shop_orders read inferred via Repo.DeleteById"}},
		"only saves":  {code: user(`r.SaveChanges();`), miss: gaps},
		"only stores": {code: `class S { IRepo<Order> _r; S(IRepo<Order> r) { _r = r; Use(r); } void Use(IRepo<Order> r) { } }`, miss: gaps},
		"beside the context": {code: user(`r.Remove(o); db.Orders.Any();`),
			want: []string{w, "M shop_orders read extracted"}},
	}, store)
	checkGeneric(t, map[string]genericCase{
		"unmapped": {code: `class Dto { } class S(IRepo<Dto> r) { void M() { r.Remove(null); r.DeleteById(1); } }`, miss: map[string]int{"unknown_model": 2, "generic_entity": 8}},
		"a fixed table is the repository's": {code: `class Audit<T>(ShopContext db) where T : class { public void Put(T x) { db.Set<T>().Add(x); db.Customers.Add(null); } public void Note() { db.Customers.Add(null); } }
class S(Audit<Order> a) { void M() { a.Put(null); a.Note(); } void N() { a.Note(); } }`,
			want: []string{"Put crm.Customers write extracted", "Note crm.Customers write extracted", "M shop_orders write inferred via Audit.Put"}, miss: gaps},
	}, store)
}

func TestTopLevelUse(t *testing.T) {
	s := store("")
	s["Program.cs"] += `var r = app.Services.GetRequiredService<IRepo<Shop.Order>>(); foreach (var o in r.Query()) { }`
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{"- shop_orders read inferred via Keyed.Query"})
}

// The line is the use's, and a place counts once.
func TestUsePlaces(t *testing.T) {
	res, _ := recognise(t, store("class S(IRepo<Order> r) { void M(Order o) {\n r\n  .Remove(o);\n for (;;) r.Add(o);\n} }"))
	var got []string
	for _, a := range res.Accesses {
		got = append(got, fmt.Sprintf("%s:%d %s %v", a.File, a.Line, a.Via, a.ViaScip != ""))
	}
	diffLines(t, "places", got, []string{"Use.cs:5 Keyed.Remove true", "Use.cs:6 Keyed.Add true"})
}

// US2: what the repository hands back.
func TestReadersThroughARepository(t *testing.T) {
	const r, w, ref = "M shop_orders read inferred via Keyed.Query", "M shop_orders write inferred", "M shop_orders reference inferred via Keyed.Query"
	const got = "M shop_orders read inferred via Repo.GetAsync"
	checkGeneric(t, map[string]genericCase{
		"filter":          {code: user(`var x = await r.Query().Where(o => o.Id > 1).ToListAsync();`), want: []string{r}},
		"count":           {code: user(`r.Query().Count();`), want: []string{r}},
		"variable":        {code: user(`var q = r.Query(); if (id > 1) q = q.Where(o => o.Id == id); q.ToList();`), want: []string{r}},
		"projection":      {code: user(`r.Query().Select(o => new { o.Id }).ToList();`), want: []string{r}},
		"loop":            {code: user(`foreach (var x in r.Query()) { x.Status = "x"; }`), want: []string{r, w}},
		"query syntax":    {code: user(`var q = from o in r.Query() join c in cs.Query() on o.Id equals c.Id select o; q.ToList();`), want: []string{r, "M crm.Customers read inferred via Keyed.Query"}},
		"changed":         {code: user(`var x = await r.Query().Include(o => o.Customer).FirstOrDefaultAsync(o => o.Id == id); x.Status = "x"; r.SaveChanges();`), want: []string{r, w}},
		"entity method":   {code: user(`var x = r.Query().First(); x.Cancel();`), want: []string{r, w + " via Order.Cancel"}},
		"not tracked":     {code: user(`var x = r.Query().AsNoTracking().First(); x.Status = "x";`), want: []string{r}},
		"returned":        {code: `class S(IRepo<Order> r) { IQueryable<Order> M() { return r.Query(); } }`, want: []string{ref}},
		"passed on":       {code: user(`Page(r.Query());`), want: []string{ref}},
		"extension":       {code: user(`r.Query().Paged();`) + ` static class E { public static List<T> Paged<T>(this IQueryable<T> q) => q.Skip(1).ToList(); }`, want: []string{r}},
		"deleted by":      {code: user(`await r.Query().Where(o => o.Id > 1).ExecuteDeleteAsync();`), want: []string{r[:len("M shop_orders ")] + "write inferred via Keyed.Query"}},
		"a loaded row":    {code: user(`var x = await r.GetAsync(id); x.Status = "x";`), want: []string{got, w}},
		"a row only read": {code: user(`var x = r.Peek(id); x.Status = "x";`), want: []string{"M shop_orders read inferred via Repo.Peek"}},
		"passed in":       {code: user(`var x = await r.GetAsync(id); r.Hide(x);`), want: []string{got, w + " via Repo.Hide"}},
		"a new one in":    {code: user(`r.Hide(new Order()); r.Hide(o);`), miss: gaps},
		"property":        {code: user(`r.Table.ToList();`), want: []string{"M shop_orders read inferred via Repo.Table"}},
		"indexer":         {code: user(`var x = r[3]; x.Status = "x";`), want: []string{"M shop_orders read inferred via Repo.this[]", w}},
		"public set":      {code: `class S(Repo<Order> r) { void M() { r.Open.Add(null); } }`, want: []string{"M shop_orders write inferred via Repo.Open"}},
		"local function":  {code: user(`List<Order> All() => r.Query().ToList(); All();`), want: []string{r}},
	}, store)
}

// US3: the use names the entity, or a subclass does.
func TestCallsThroughASubclass(t *testing.T) {
	const sub = `interface IOrders : IRepo<Order> { } class Orders(ShopContext db) : Repo<Order>(db), IOrders { `
	base := func(ms ...string) []string {
		var out []string
		for _, m := range ms {
			out = append(out, m+" for Orders")
		}
		return out
	}
	all := base("Query shop_orders reference inferred", "Add shop_orders write inferred", "AddRange shop_orders write inferred", "Remove shop_orders write inferred",
		"Table shop_orders read inferred", "Repo shop_orders read inferred", "GetAsync shop_orders read inferred", "Peek shop_orders read inferred")
	const w = "M shop_orders write inferred via Keyed.Remove"
	with := func(more ...string) []string { return append(append([]string{}, all...), more...) }
	checkGeneric(t, map[string]genericCase{
		"the class":            {code: sub + `} class S(Orders r) { void M(Order o) { r.Remove(o); r.Query().ToList(); r.Table.ToList(); } }`, want: all, miss: gaps},
		"its interface":        {code: sub + `} class S(IOrders r) { void M(Order o) { r.Remove(o); r.Query().ToList(); } }`, want: all, miss: gaps},
		"its own function":     {code: sub + `void M(Order o) { Remove(o); this.Remove(o); base.Remove(o); Query().ToList(); } }`, want: all, miss: gaps},
		"both styles":          {code: sub + `} class S(IRepo<Order> r) { void M(Order o) { r.Remove(o); } }`, want: with(w)},
		"the written type":     {code: sub + `} class S(ShopContext db) { void M(Order o) { IRepo<Order> r = new Orders(db); r.Remove(o); r = new Orders(db); r.Remove(o); } }`, want: with(w)},
		"var":                  {code: sub + `} class S(ShopContext db) { void M(Order o) { var r = new Orders(db); r.Remove(o); } }`, want: all, miss: gaps},
		"its public set":       {code: sub + `} class S(Orders r) { void M() { r.Open.ToList(); } }`, want: all, miss: map[string]int{"generic_entity": 9}},
		"registered, inherits": {code: sub + `} class S(IRepo<Order> r) { void M(Order o) { r.Remove(o); } static void Reg(Svc s) { s.AddScoped<IRepo<Order>, Orders>(); } }`, want: with(w)},
		"registered, overrides": {code: sub + `public override void Remove(Order x) { x.Status = "gone"; } } class S(IRepo<Order> r) { void M(Order o) { r.Remove(o); } static void Reg(Svc s) { s.AddScoped<IRepo<Order>, Orders>(); } }`,
			want: append(append([]string{}, all[:3]...), all[4:]...), miss: gaps},
		"a class of its own": {code: `class Own(ShopContext db) : IRepo<Order> { public void Remove(Order o) { db.Orders.Remove(o); } } class S(IRepo<Order> r) { void M(Order o) { r.Remove(o); } static void Reg(Svc s) { s.AddScoped<IRepo<Order>, Own>(); } }`,
			want: []string{"Remove shop_orders write extracted"}, miss: gaps},
	}, store)
}

// FR-005: a use of a class's own type parameter is a base function's.
func TestUseInAGenericClass(t *testing.T) {
	const svc = `class Svc<T>(IRepo<T> repo) where T : class { protected IRepo<T> Repo => repo; public void Purge(T x) { repo.Remove(x); } } `
	const w = "M shop_orders write inferred via Svc.Purge"
	checkGeneric(t, map[string]genericCase{
		"used by name":     {code: svc + `class S(Svc<Order> s) { void M(Order o) { s.Purge(o); } }`, want: []string{w}},
		"closed":           {code: svc + `class Orders(IRepo<Order> r) : Svc<Order>(r) { }`, want: []string{"Purge shop_orders write inferred via Keyed.Remove for Orders"}, miss: map[string]int{"generic_entity": 1}},
		"closed, abstract": {code: "abstract " + svc + `class Orders(IRepo<Order> r) : Svc<Order>(r) { void M(Order o) { Repo.Add(o); } }`, want: []string{"Purge shop_orders write inferred via Keyed.Remove for Orders", "M shop_orders write inferred via Keyed.Add"}},
		"nobody uses it":   {code: svc, miss: map[string]int{"generic_entity": 9}},
		"a method's own":   {code: `class S { void Clear<T>(IRepo<T> r) where T : class { r.DeleteById(1); } void M(IRepo<Order> r) { r.Add(null); } }`, want: []string{"M shop_orders write inferred via Keyed.Add"}, miss: map[string]int{"generic_entity": 1}},
	}, store)
}

// US4: which class is behind the interface.
func TestImplementations(t *testing.T) {
	const i = `interface I<T> { void Remove(T x); IQueryable<T> Query(); T Get(int id); } `
	const hard = `class Hard<T>(ShopContext db) : I<T> where T : class { public void Remove(T x) { db.Set<T>().Remove(x); } public IQueryable<T> Query() => db.Set<T>(); public T Get(int id) => db.Set<T>().Find(id); } `
	const soft = `class Soft<T>(ShopContext db) : I<T> where T : class { public void Remove(T x) { var e = db.Set<T>().Find(1); e.Status = "x"; db.Update(e); } public IQueryable<T> Query() => db.Set<T>().AsNoTracking(); public T Get(int id) { db.Set<T>().Add(null); return null; } } `
	const memory = `class Memory<T> : I<T> where T : class { List<T> _all; public void Remove(T x) { _all.Remove(x); } public IQueryable<T> Query() => _all.AsQueryable(); public T Get(int id) => _all[id]; } `
	const cached = `class Cached<T>(I<T> inner) : I<T> where T : class { public void Remove(T x) { inner.Remove(x); } public IQueryable<T> Query() => inner.Query(); public T Get(int id) => inner.Get(id); } `
	const s = `class S(I<Order> r) { void M(Order o) { r.Remove(o); } } `
	reg := func(call string) string { return `static class Reg { static void Add(Svc s) { ` + call + ` } } ` }
	const w, rd = "M shop_orders write inferred via Hard.Remove", "M shop_orders read inferred via Soft.Remove"
	softW := "M shop_orders write inferred via Soft.Remove"
	check := func(name, code string, want ...string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			res, in := recognise(t, shop(code))
			var got []string
			for _, l := range accessLines(res, in) {
				if strings.HasPrefix(l, "M ") {
					got = append(got, l)
				}
			}
			diffLines(t, "accesses", got, want)
		})
	}
	check("one, no registration", i+hard+s, w)
	check("one is registered", i+hard+soft+s+reg(`s.AddScoped(typeof(I<>), typeof(Soft<>));`), softW, rd)
	check("in a chain", `interface J<T> { } `+i+strings.Replace(hard, ": I<T>", ": I<T>, J<T>", 1)+soft+s+reg(`s.AddScoped(typeof(I<>), typeof(Soft<>)).AddScoped(typeof(J<>), typeof(Hard<>));`), softW, rd)
	check("a descriptor", i+hard+soft+s+reg(`s.Add(new ServiceDescriptor(typeof(I<>), typeof(Soft<>), Life.Scoped)); `), softW, rd)
	check("Autofac", i+hard+soft+s+reg(`s.RegisterGeneric(typeof(Soft<>)).InstancePerLifetimeScope().As(typeof(I<>));`), softW, rd)
	check("for the entity", i+hard+soft+s+reg(`s.AddScoped(typeof(I<>), typeof(Soft<>)); s.AddScoped<I<Order>, Hard<Order>>(); s.AddScoped<I<Customer>, Soft<Customer>>();`), w)
	check("two, both write", i+hard+soft+s, w)
	check("two, one is no repository", i+hard+memory+s, w)
	check("decorator", i+cached+hard+s, "M shop_orders write inferred via Cached.Remove")
	check("decorator, registered alone", i+hard+cached+s+reg(`s.AddScoped(typeof(I<>), typeof(Cached<>));`), "M shop_orders write inferred via Cached.Remove")
	check("nothing in common", i+hard+soft+`class S(I<Order> r) { void M() { r.Get(1); } }`, "M shop_orders reference inferred via Hard.Get")
	check("two queries, one tracks", i+hard+soft+`class S(I<Order> r) { void M() { var o = r.Query().First(); o.Status = "x"; } }`,
		"M shop_orders read inferred via Hard.Query", "M shop_orders write inferred")
	check("two queries, passed on", i+hard+soft+`class S(I<Order> r) { IQueryable<Order> M() => r.Query(); }`, "M shop_orders reference inferred via Hard.Query")
	check("only a subclass", i+`abstract `+hard+`class Orders(ShopContext db) : Hard<Order>(db) { } class Customers(ShopContext db) : Hard<Customer>(db) { } `+s, w)
	check("an abstract class", `abstract class B<T> { public abstract void Remove(T x); } class D<T>(ShopContext db) : B<T> where T : class { public override void Remove(T x) { db.Set<T>().Remove(x); } } class S(B<Order> r) { void M() { r.Remove(null); } }`,
		"M shop_orders write inferred via D.Remove")
	check("other arguments", `interface K<T, TKey> { void Remove(T x); } class A<T>(ShopContext db) : K<T, long> where T : class { public void Remove(T x) { db.Set<T>().Remove(x); } }
class S(K<Order, string> r) { void M() { r.Remove(null); } } class U(K<Order, Int64> r) { void N() { r.Remove(null); } }`)
	check("arguments in another order", `interface K<TKey, T> { void Remove(T x); } class A<T, TKey>(ShopContext db) : K<TKey, T> where T : class { public void Remove(T x) { db.Set<T>().Remove(x); } }
class S(K<int, Order> r) { void M() { r.Remove(null); } }`, "M shop_orders write inferred via A.Remove")
	check("explicit", i+`class E<T>(ShopContext db) : I<T> where T : class { void I<T>.Remove(T x) { db.Set<T>().Remove(x); } public void Remove(T x) { db.Set<T>().Any(); } } `+s, "M shop_orders write inferred via E.Remove")
	check("explicit, on the class", i+`class E<T>(ShopContext db) : I<T> where T : class { void I<T>.Remove(T x) { db.Set<T>().Remove(x); } public void Remove(T x) { db.Set<T>().Any(); } } class S(E<Order> r) { void M() { r.Remove(null); } }`,
		"M shop_orders read inferred via E.Remove")
	check("overloads", `class R<T>(ShopContext db) where T : class { public void Remove(T x) { db.Set<T>().Remove(x); } public void Remove(string s) { db.Set<T>().Any(); } } class S(R<Order> r) { void M(Order o) { r.Remove("x"); } void N(Order o) { r.Remove(o); } }`,
		"M shop_orders read inferred via R.Remove")
	check("nobody implements it", i+s)
}

func TestImplementationsOnTwoContexts(t *testing.T) {
	res, in := recognise(t, sources{"All.cs": `using Microsoft.EntityFrameworkCore; namespace N;
public class Order { } public class A : DbContext { public DbSet<Order> Orders { get; set; } protected override void OnModelCreating(ModelBuilder b) { b.Entity<Order>().ToTable("a"); } }
public class B : DbContext { public DbSet<Order> Orders { get; set; } protected override void OnModelCreating(ModelBuilder b) { b.Entity<Order>().ToTable("b"); } }
interface I<T> { void Remove(T x); } class OnA<T>(A db) : I<T> where T : class { public void Remove(T x) { db.Set<T>().Remove(x); } } class OnB<T>(B db) : I<T> where T : class { public void Remove(T x) { db.Set<T>().Remove(x); } }
class S(I<Order> r, OnA<Order> a) { void M() { r.Remove(null); } void N() { a.Remove(null); } }`})
	diffLines(t, "accesses", accessLines(res, in), []string{"M a write ambiguous via OnA.Remove 1/2", "M b write ambiguous via OnA.Remove 1/2", "N a write inferred via OnA.Remove"})
}

// Many uses and implementations, and functions that call each other, stay cheap.
func TestUsesAreCheap(t *testing.T) {
	code := "interface I<T> { void F0(T x); }\n"
	for i := range 40 {
		code += fmt.Sprintf("class R%d<T>(ShopContext db, I<T> inner) : I<T> where T : class {\n", i)
		for j := range 12 {
			code += fmt.Sprintf("public void F%d(T x) { inner.F0(x); F%d(x); F%d(x); db.Set<T>().Add(x); }\n", j, (j+1)%12, (j+5)%12)
		}
		code += "}\n"
	}
	for i := range 300 {
		code += fmt.Sprintf("class S%d(I<Order> r) { void M(Order o) { r.F0(o); r.F0(o); } }\n", i)
	}
	in := shop(code).input(t)
	start := time.Now()
	res := Recognise(in)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
	if got := accessLines(res, in); len(got) != 1 || len(res.Accesses) < 600 { // M, in 300 classes
		t.Errorf("%d accesses, %v", len(res.Accesses), got)
	}
}

// Type arguments that double from base to base are shared, so they cost no
// memory; walking them would never end.
func TestDoublingTypeArguments(t *testing.T) {
	code := "class P<A, B> { }\nclass D40<T, E>(IRepo<T> big, IRepo<E> r) where E : class { public void Purge(E x) { big.Remove(default); r.Remove(x); } }\n"
	for i := 39; i >= 0; i-- {
		code += fmt.Sprintf("class D%d<T, E>(IRepo<E> r) : D%d<P<T, T>, E>(null, r) where E : class { }\n", i, i+1)
	}
	code += "class S(D0<Order, Order> d) { void M() { d.Purge(null); } }"
	in := store(code).input(t)
	done := make(chan []string, 1)
	go func() { done <- accessLines(Recognise(in), in) }()
	select {
	case got := <-done:
		diffLines(t, "accesses", got, []string{"M shop_orders write inferred via D40.Purge"})
	case <-time.After(10 * time.Second):
		t.Fatal("still running")
	}
}

// What the independent review of spec 016 found.
func TestUsesReviewed(t *testing.T) {
	const i = `interface I<T> { void Remove(T x); IQueryable<T> Query(); } `
	const s = ` class S(I<Order> r) { void M(Order o) { r.Remove(o); } } `
	const a = `class A<T>(ShopContext db) where T : class { protected DbSet<T> Set => db.Set<T>(); public void Remove(T x) { Set.Remove(x); } public T Get(int id) => Set.Find(id); } `
	const load = "M shop_orders read inferred via A.Get"
	check := func(name, code string, want ...string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			res, in := recognise(t, shop(code))
			var got []string
			for _, l := range accessLines(res, in) {
				if strings.HasPrefix(l, "M ") || strings.HasPrefix(l, "N ") || strings.HasPrefix(l, "Go ") {
					got = append(got, l)
				}
			}
			diffLines(t, "accesses", got, want)
		})
	}
	const w = "M shop_orders write inferred via A.Remove"
	check("a row held as its generic base", `class Base<K> { public K Key { get; set; } } class Item : Base<long> { public string Name { get; set; } }
class ItemContext : DbContext { public DbSet<Item> Items { get; set; } } class R<T>(ItemContext db) where T : class { DbSet<T> S => db.Set<T>(); }
class S(ItemContext db) { void M() { Base<long> e = db.Items.First(); e.Key = 1; } void N() { Base<long> e = null; e = db.Items.First(); e.Key = 1; } void Go() { Base<long> e = new Item(); db.Add(e); } }`,
		"M Items read inferred", "M Items write inferred", "N Items read inferred", "N Items write inferred", "Go Items write inferred")
	check("two classes up", i+a+`class B<T>(ShopContext db) : A<T>(db) where T : class { } class C<T>(ShopContext db) : B<T>(db), I<T> where T : class { }`+s, w)
	check("an overload added below", a+`class C<T>(ShopContext db) : A<T>(db) where T : class { public void Remove(int id) { Set.Any(); } } class S(C<Order> r) { void M(Order o) { r.Remove(o); } void N(int id) { r.Remove(id); } }`,
		w, "N shop_orders read inferred via C.Remove")
	check("explicit for another interface", i+`interface J<T> { void Remove(T x); } class A<T>(ShopContext db) : I<T>, J<T> where T : class { void J<T>.Remove(T x) { db.Set<T>().Any(); } public void Remove(T x) { db.Set<T>().Remove(x); } }`+s, w)
	const l = `interface L<A, B> { void Both(A a); } `
	two := func(n string) string {
		return `class ` + n + `<A, B>(ShopContext db) : L<A, B> where A : class where B : class { public void Both(A a) { db.Set<A>().Add(a); db.Set<B>().Any(); } } `
	}
	check("two entities, two classes", l+two("X")+two("Y")+`class S(L<Order, Customer> l) { void M(Order o) { l.Both(o); } }`,
		"M shop_orders write inferred via X.Both", "M crm.Customers read inferred via X.Both")
	check("one entity open", l+two("X")+`abstract class V<T>(L<Order, T> l) where T : class { public void Go() { l.Both(null); } } class VC(L<Order, Customer> l) : V<Customer>(l) { }`,
		"Go shop_orders write inferred via X.Both", "Go crm.Customers read inferred via X.Both for VC")
	const over = `class A<T>(ShopContext db) where T : class { DbSet<T> Set => db.Set<T>(); public void Delete(T x) { Set.Remove(x); } public void Delete(int id) { var e = Set.Find(id); Set.Remove(e); }
 public T Get(int id) => Set.Find(id); public IQueryable<T> Get(Expression<Func<T, bool>> f) => Set.Where(f); } `
	const both = "M shop_orders read inferred via A.Delete"
	for name, arg := range map[string]string{"literal": "5", "parameter": "id", "local": "k", "member": "o.Id"} {
		check("by id, "+name, over+`class S(A<Order> r) { void M(Order o, int id) { int k = id; r.Delete(`+arg+`); } }`, both, "M shop_orders write inferred via A.Delete")
	}
	check("by row", over+`class S(A<Order> r) { void M(Order o) { r.Delete(o); } void N(int id) { r.Delete(id); } }`,
		"M shop_orders write inferred via A.Delete", "N shop_orders read inferred via A.Delete", "N shop_orders write inferred via A.Delete")
	check("by id or lambda", over+`class S(A<Order> r) { void M(int id) { var x = r.Get(id); x.Status = "s"; } void N() { r.Get(o => o.Id > 1).ToList(); } }`,
		load, "M shop_orders write inferred", "N shop_orders read inferred via A.Get")
	check("lazy set", `class A<T>(ShopContext db) where T : class { DbSet<T> _s; public IQueryable<T> Query() => _s ??= db.Set<T>(); public DbSet<T> Table => _s ??= db.Set<T>(); }
class S(A<Order> r) { void M() { r.Query().ToList(); } void N() { r.Table.ToList(); } }`, "M shop_orders read inferred via A.Query", "N shop_orders read inferred via A.Table")
	check("constraint", i+`interface ISoft { } class A<T>(ShopContext db) : I<T> where T : class { public void Remove(T x) { db.Set<T>().Remove(x); } }
class Soft<T>(ShopContext db) : I<T> where T : class, ISoft { public void Remove(T x) { db.Set<T>().Any(); } }`+s, w)
	check("cast", i+strings.Replace(a, "(ShopContext db) where", "(ShopContext db) : I<T> where", 1)+`class O(ShopContext db) : A<Order>(db) { }
class S(O r) { void M(Order o) { var k = (I<Order>)r; k.Remove(o); } void N(Order o) { ((I<Order>)r).Remove(o); (r as I<Order>).Remove(o); } void Go(Order o) { r.Remove(o); } }`,
		w, "N shop_orders write inferred via A.Remove")
	const hide = `class R<T>(ShopContext db) : A<T>(db) where T : class { public void Hide(string why, T x) { x.Status = why; } public void All(params T[] xs) { foreach (var x in xs) { x.Status = "s"; } }
 public void Touch(Order x) { x.Status = "s"; } public void Any<U>(U x) where U : T { x.Status = "s"; } } `
	for call, fn := range map[string]string{`r.Hide(x: a, why: "b")`: "Hide", `r.Hide("b", a)`: "Hide", `r.All(a)`: "All", `r.All(null, a)`: "All", `r.Touch(a)`: "Touch", `r.Any(a)`: "Any"} {
		check(call, a+hide+`class S(R<Order> r) { void M(int id) { var a = r.Get(id); `+call+`; } }`, load, "M shop_orders write inferred via R."+fn)
	}
	const store = `interface IStore<K> { DbSet<Order> Orders { get; } } class Store<K>(ShopContext db) : IStore<K> { public DbSet<Order> Orders => db.Orders; } `
	check("no entity named", store+`class S(ShopContext db, Store<int> x) { void M() { IStore<int> s = new Store<int>(db); s.Orders.ToList(); } void N() { var s = (IStore<int>)new Store<int>(db); s.Orders.ToList(); } void Go() { ((IStore<int>)x).Orders.ToList(); } }`,
		"M shop_orders read extracted", "N shop_orders read extracted", "Go shop_orders read extracted")
	check("the interface's parameter names", `interface I<T> { void Hide(string why, T item); T Get(int id); } class A<T>(ShopContext db) : I<T> where T : class { public void Hide(string y, T x) { x.Status = y; } public T Get(int id) => db.Set<T>().Find(id); }
class S(I<Order> r) { void M() { var o = r.Get(1); r.Hide(item: o, why: "b"); } }`, load, "M shop_orders write inferred via A.Hide")
	check("a constraint by another arity", i+`namespace Core { public abstract class Entity { } } namespace Sales { using Core; using App; using Shop; using Microsoft.EntityFrameworkCore; public class Entity<T> : Entity { } public class Item : Entity { }
class SalesContext : DbContext { public DbSet<Item> Items { get; set; } } class A<T>(SalesContext db) : I<T> where T : Core.Entity { public void Remove(T x) { db.Set<T>().Remove(x); } } class S(I<Item> r) { void M(Item o) { r.Remove(o); } } }`,
		"M Items write inferred via A.Remove")
	const takes = `class R<T>(ShopContext db) : A<T>(db) where T : class { public void Note(Customer c) { db.Remove(c); } public void Touch(IHas x) { x.Status = "s"; } } interface IHas { string Status { get; set; } } `
	check("a fixed table by its row", a+takes+`class S(R<Order> r, ShopContext db) { void M() { var c = db.Customers.First(); r.Note(c); } }`, "M crm.Customers read extracted")
	check("a row as an interface", a+takes+`class S(R<Order> r) { void M() { var o = r.Get(1); r.Touch(o); } }`, load, "M shop_orders write inferred via R.Touch")
	for name, body := range map[string]string{
		"typed loop": `foreach (int k in ks) r.Delete(k);`, "loop": `foreach (var k in ks) r.Delete(k);`, "var": `var k = 5; r.Delete(k);`,
		"field": `r.Delete(_id);`, "constructor": `r.Delete(cid);`, "parsed": `r.Delete(int.Parse("5"));`} {
		check("id from "+name, over+`class S(A<Order> r, int cid) { int _id; void M(List<int> ks) { `+body+` } }`, both, "M shop_orders write inferred via A.Delete")
	}
	const below = `class A<T>(ShopContext db) : I<T> where T : class { %s Remove(T x) { db.Set<T>().Remove(x); } } class C<T>(ShopContext db) : A<T>(db) where T : class { public %s void Remove(T x) { db.Set<T>().Any(); } } static class Reg { static void Add(Svc s) { s.AddScoped(typeof(I<>), typeof(C<>)); } }`
	check("explicit in the base", i+strings.Replace(fmt.Sprintf(below, "void I<T>.", ""), "I<T>. Remove", "I<T>.Remove", 1)+s, w)
	check("hidden below", i+fmt.Sprintf(below, "public void", "new")+s, w)
	check("overridden below", i+fmt.Sprintf(below, "public virtual void", "override")+s, "M shop_orders read inferred via C.Remove")
	check("raw SQL", i+`class X<T>(ShopContext db) : I<T> where T : class { public IQueryable<T> Query() => db.Set<T>().FromSqlRaw("x"); } class Y<T>(ShopContext db) : I<T> where T : class { public IQueryable<T> Query() => db.Set<T>().FromSqlRaw("y"); }
class S(I<Order> r) { void M() { r.Query().ToList(); } }`)
}

// One use tells nothing about the next.
func TestUsesAreSeparate(t *testing.T) {
	per := func(code string) map[string]int {
		res, in := recognise(t, shop(code))
		out := map[string]int{}
		for _, l := range accessLines(res, in) {
			out[strings.Fields(l)[0]]++
		}
		return out
	}
	const r = `class R<T>(ShopContext db) where T : class { public void Track(object x) { db.Attach(x); } public void Add(T x) { db.Set<T>().Add(x); } public T Get() => db.Set<T>().First(); public void Hide(T x) { x.Status = "s"; } } `
	if got := per(r + `class S(R<Order> r) { void M(Order o) { r.Track(o); o.Status = "s"; } } class U(R<Order> r) { void N(Order o) { r.Track(o); o.Status = "s"; } }`); got["M"] != got["N"] {
		t.Errorf("the second of two equal functions differs: %v", got)
	}
	if got := per(r + `class S(R<Order> r) { void M() { var x = r.Get(); ` + strings.Repeat("r.Hide(x); ", 4000) + `r.Add(null); } } class U(R<Order> r) { void N() { r.Add(null); } }`); got["N"] != 1 {
		t.Errorf("a function without budget left takes another's access: %v", got)
	}
}

// Calls and assignments that nest are evaluated once, however deep: the
// arguments of a call on a name that keeps its written type, and what is
// assigned to.
func TestNestedCodeIsCheap(t *testing.T) {
	call, item := "o", "1"
	for range 40 {
		call, item = "s.Same("+call+")", "a["+item+"] = 1"
	}
	in := shop(`interface IStore<K> { Order Same(Order o); } class Store<K> : IStore<K> { public Order Same(Order o) => o; } class Bag { public int this[int i] { get => i; set { } } } class S(ShopContext db) { void M(Order o, Bag a) { db.Set<Order>(); IStore<Order> s = new Store<Order>(); ` + call + "; " + item + `; } }`).input(t)
	done := make(chan bool, 1)
	go func() { Recognise(in); done <- true }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still running")
	}
}
