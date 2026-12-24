package efcore

import "testing"

// What the third review of spec 016 found, a case for each finding, and the
// rules that came up while fixing them.
func TestUsesReviewedAgain(t *testing.T) {
	const ir = `interface IR<T> { void Add(T x); void Remove(T x); T Find(int id); } class Rp<T>(ShopContext db) : IR<T> where T : class { public void Add(T x) => db.Set<T>().Add(x); public void Remove(T x) => db.Set<T>().Remove(x); public T Find(int id) => db.Set<T>().Find(id); } `
	const over = `interface IO<T> { void Delete(T x); void Delete(int id); T Get(int id); List<T> Get(Expression<Func<T, bool>> f); } class Ro<T>(ShopContext db) : IO<T> where T : class { protected ShopContext Db => db; public virtual void Delete(T x) => db.Set<T>().Remove(x); public virtual void Delete(int id) { var e = db.Set<T>().Find(id); Delete(e); } public virtual T Get(int id) => db.Set<T>().Find(id); public virtual List<T> Get(Expression<Func<T, bool>> f) => db.Set<T>().Where(f).ToList(); }
static class Reg { static void Add(Svc s) { s.AddScoped(typeof(IO<>), typeof(Below<>)); } } `
	const r, w = "M shop_orders read inferred", "M shop_orders write inferred"
	for name, tt := range map[string]struct {
		code string
		want []string // of M
	}{
		"1 an override of another overload, that writes": {over + `class Below<T>(ShopContext db) : Ro<T>(db) where T : class { public override T Get(int id) { var e = Db.Set<T>().Find(id); Db.Set<T>().Update(e); return e; } } class S(IO<Order> r) { void M() { r.Get(x => x.Id > 1); } }`,
			[]string{r + " via Ro.Get"}},
		"1 an override of the function it calls": {over + `class Below<T>(ShopContext db) : Ro<T>(db) where T : class { public override void Delete(T x) { x.Status = "deleted"; } } class S(IO<Order> r) { void M(int id) { r.Delete(id); } }`,
			[]string{r + " via Ro.Delete", w + " via Ro.Delete"}},
		"1 an override of another overload, that does not track": {over + `class Below<T>(ShopContext db) : Ro<T>(db) where T : class { public override List<T> Get(Expression<Func<T, bool>> f) => Db.Set<T>().AsNoTracking().Where(f).ToList(); } class S(IO<Order> r) { void M(int id) { var o = r.Get(id); o.Status = "s"; } }`,
			[]string{r + " via Ro.Get", w}},
		"2 a repository of a fixed entity in a generic service": {ir + `class Crud<T>(IR<T> r, IR<Customer> audit) where T : class { public void Delete(T x) { r.Remove(x); audit.Add(null); } } class S(Crud<Order> c) { void M(Order o) { c.Delete(o); } }`,
			[]string{w + " via Crud.Delete"}},
		"2 only a fixed entity": {ir + `class Note<T>(IR<Customer> audit) { public void Put() { audit.Add(null); } } class S(Note<Order> n) { void M() { n.Put(); } }`, nil},
		"3 decorator of one entity": {ir + `class Cached(IR<Order> inner) : IR<Order> { public void M(Order o) { inner.Remove(o); } } static class Reg { static void Add(Svc s) { s.AddScoped(typeof(IR<>), typeof(Rp<>)); s.Decorate<IR<Order>, Cached>(); } }`,
			[]string{w + " via Rp.Remove"}},
		"6 a repository that returns itself": {`interface IF<T> { IF<T> Add(T x); T Find(int i); } class F<T>(ShopContext db) : IF<T> where T : class { public IF<T> Add(T x) { db.Set<T>().Add(x); return this; } public T Find(int i) => db.Set<T>().Find(i); } class S(IF<Order> r) { void M() { r.Add(null).Find(1); } }`,
			[]string{w + " via F.Add", r + " via F.Find"}},
		"7 a tuple with names": {`class P<T>(ShopContext db) where T : class { public (List<T> Items, int Total) Page() { var l = db.Set<T>().ToList(); return (l, 1); } } class S(P<Order> r) { void M() { var p = r.Page(); p.Items[0].Status = "s"; } }`,
			[]string{r + " via P.Page", w}},
		"5 no entity named": {`class Stamper<K> { public void Stamp(Order o) { o.Status = "x"; } } class S(ShopContext db, Stamper<int> s) { void M() { var o = db.Orders.First(); s.Stamp(o); } }`,
			[]string{"M shop_orders read extracted"}},
		"4 a getter written as a block gives the context's own set": {`class H(ShopContext db) { public DbSet<Order> Orders { get { return db.Orders; } } } class S(H h) { void M() { h.Orders.Add(null); } }`, []string{"M shop_orders write extracted"}},
		"8 override as a candidate": {`class A<T>(ShopContext db) where T : class { protected ShopContext Db => db; public virtual void Delete(object id) { var e = db.Set<T>().Find(id); Delete(e); } public virtual void Delete(T x) => db.Set<T>().Remove(x); } class B<T>(ShopContext db) : A<T>(db) where T : class { public override void Delete(object id) { var e = Db.Set<T>().Find(id); e.Status = "gone"; } } class S(B<Order> r) { void M(Order o) { r.Delete(o); } }`,
			[]string{w + " via A.Delete"}},
		"10 a member that an interface hides": {`interface IRead<T> { IQueryable<T> Query(); } interface IBoth<T> : IRead<T> { new IQueryable<T> Query(); } class Q<T>(ShopContext db) : IBoth<T> where T : class { IQueryable<T> IRead<T>.Query() => db.Set<T>().AsNoTracking(); public IQueryable<T> Query() => db.Set<T>(); } class S(IBoth<Order> r) { void M() { r.Query().First().Status = "s"; } }`,
			[]string{r + " via Q.Query", w}},
		"10 an explicit implementation beside another interface": {`interface IA<T> { void Remove(T x); } interface IB { } class Q<T>(ShopContext db) : IB, IA<T> where T : class { void IA<T>.Remove(T x) { db.Set<T>().Find(1); } public void Remove(T x) { db.Set<T>().Remove(x); } } class S(Q<Order> q) { void M(Order o) { q.Remove(o); } }`,
			[]string{w + " via Q.Remove"}},
		"11 an indexer that is set": {`class I<T>(ShopContext db) where T : class { public T this[int i] { get { return db.Set<T>().Find(i); } set { db.Set<T>().Update(value); } } } class S(I<Order> r) { void M(Order o) { r[1] = o; } }`,
			[]string{w + " via I.this[]"}},
		"9 an id behind Value": {`class A<T>(ShopContext db) where T : class { public void Delete(int id) { var e = db.Set<T>().Find(id); Delete(e); } public void Delete(T x) => db.Set<T>().Remove(x); } class S(A<Order> r) { void M(int? id) { r.Delete(id.Value); } }`,
			[]string{r + " via A.Delete", w + " via A.Delete"}},
		"2 a row of a fixed entity handed back": {ir + `class Last<T>(IR<Customer> audit) { public Customer Get() => audit.Find(1); } class S(Last<Order> l) { void M() { l.Get().Name = "x"; } }`, nil},
		"2 a row passed on to an inner repository": {`interface IR<T> { void Hide(T x); } class Rp<T>(ShopContext db) : IR<T> where T : class { public void Hide(T x) { x.Status = "h"; } } class Crud<T>(IR<T> r) where T : class { public void Hide(T x) { r.Hide(x); } } class S(ShopContext db, Crud<Order> c) { void M() { var o = db.Orders.First(); c.Hide(o); } }`,
			[]string{"M shop_orders read extracted", w + " via Crud.Hide"}},
		"5 an argument that is no entity": {`class Msg { } class Bus<K> { public void Send(K m, Order o) { o.Status = "x"; } } class S(ShopContext db, Bus<Msg> b) { void M() { var o = db.Orders.First(); b.Send(null, o); } }`,
			[]string{"M shop_orders read extracted"}},
		"8 an overload below the declared type": {`abstract class B<T> { public abstract void Remove(T x); } class D<T>(ShopContext db) : B<T> where T : class { public override void Remove(T x) { db.Set<T>().Remove(x); } public void Remove(object id) { db.Set<T>().Find(id); } } class S(B<Order> b) { void M(Order o) { b.Remove(o); } }`,
			[]string{w + " via D.Remove"}},
		"8 an override of a library's function": {`class D<T>(ShopContext db) : Lib.Store<T> where T : class { public override void Remove(T x) { db.Set<T>().Remove(x); } public void Remove(int id) { db.Set<T>().Find(id); } } class S(D<Order> d) { void M(Order o) { d.Remove(o); } }`,
			[]string{w + " via D.Remove"}},
		"9 a cast id and a new one": {`class A<T>(ShopContext db) where T : class { public void Delete(Guid id) { var e = db.Set<T>().Find(id); Delete(e); } public void Delete(T x) => db.Set<T>().Remove(x); } class S(A<Order> r) { void M() { r.Delete(Guid.NewGuid()); } }`,
			[]string{r + " via A.Delete", w + " via A.Delete"}},
		"12 a base type that names no entity": {`class Wrap<K> { } class Sub : Wrap<int> { } class H(ShopContext db) { public DbSet<Order> F(Wrap<int> w) => db.Orders; public DbSet<Customer> F(Sub w) => db.Customers; } class S(H h) { void M() { Wrap<int> w = new Sub(); h.F(w).ToList(); } }`,
			[]string{"M crm.Customers read inferred"}},
	} {
		t.Run(name, func(t *testing.T) { checkM(t, tt.code, tt.want) })
	}
}

// What the fourth review found, in the fixes of the third.
func TestUsesReviewedOnceMore(t *testing.T) {
	const ir = `interface IR<T> { void Add(T x); void Remove(T x); IQueryable<T> Query(); void Drain(IR<T> o); } class Rp<T>(ShopContext db) : IR<T> where T : class { public void Add(T x) => db.Set<T>().Add(x); public void Remove(T x) => db.Set<T>().Remove(x); public IQueryable<T> Query() => db.Set<T>(); public void Drain(IR<T> o) { o.Query().ExecuteDelete(); } } `
	const reg = ` static class Reg { static void Add(Svc s) { s.AddScoped(typeof(IR<>), typeof(Rp<>)); `
	const r, w = "M shop_orders read inferred", "M shop_orders write inferred"
	for name, tt := range map[string]struct {
		code string
		want []string // of M
	}{
		"1 another object of its own class": {`class Rp<T>(ShopContext db) where T : class { public void Add(T x) => db.Set<T>().Add(x); public void M(T x, ShopContext c) { var s = new Rp<T>(c); s.Add(x); } } class OrderRepo(ShopContext db) : Rp<Order>(db) { }`,
			[]string{w + " via Rp.Add for OrderRepo"}},
		"2 a default value of the interface": {`interface IG<T> { Task<T> GetAsync(int id, CancellationToken ct = default); } class G<T>(ShopContext db) : IG<T> where T : class { public async Task<T> GetAsync(int id, CancellationToken ct) => await db.Set<T>().FindAsync(id, ct); } class S(IG<Order> r) { async Task M(int id) { var o = await r.GetAsync(id); o.Status = "s"; } }`,
			[]string{r + " via G.GetAsync", w}},
		"2 a row passed without the default value": {`interface IG<T> { void Hide(T x, bool save = true); } class G<T>(ShopContext db) : IG<T> where T : class { void IG<T>.Hide(T x, bool save) { x.Status = "h"; } } class S(ShopContext db, IG<Order> r) { void M() { var o = db.Orders.First(); r.Hide(o); } }`,
			[]string{"M shop_orders read extracted", w + " via G.Hide"}},
		"2 an overload that only the class has": {`interface IG<T> { void Del(T x, bool save = true); T Get(object id); } class G<T>(ShopContext db) : IG<T> where T : class { public void Del(T x, bool save) => db.Set<T>().Remove(x); public void Del(object any) { db.Set<T>().Any(); } public T Get(object id) => null; public T Get(int id) { db.Set<T>().ExecuteDelete(); return null; } } class S(IG<Order> r) { void M(Order o) { r.Del(o); r.Get(5); } }`,
			[]string{w + " via G.Del"}},
		"2 an override below what implements the interface": {`interface IG<T> { void Del(T x); } abstract class A<T> : IG<T> { public abstract void Del(T x); } class G<T>(ShopContext db) : A<T> where T : class { public override void Del(T x) => db.Set<T>().Remove(x); public void Del(object o) { db.Set<T>().Any(); } } class S(IG<Order> r) { void M(Order o) { r.Del(o); } }`,
			[]string{w + " via G.Del"}},
		"3 a decorator with a base class": {ir + `abstract class Dec<T>(IR<T> inner) : IR<T> { public virtual void M(T x) => inner.Remove(x); } class OD(IR<Order> i) : Dec<Order>(i) { }` + reg + `s.AddScoped<IR<Order>, OD>(); } }`,
			[]string{w + " via Rp.Remove for OD"}},
		"3 two decorators": {ir + `class D1(IR<Order> i) : IR<Order> { public void M(Order x) => i.Remove(x); } class D2(IR<Order> i) : IR<Order> { public void Remove(Order x) => i.Remove(x); }` + reg + `s.Decorate<IR<Order>, D1>(); s.Decorate<IR<Order>, D2>(); } }`,
			[]string{w + " via Rp.Remove"}},
		"3 a class for the entity that is no decorator": {ir + `class D1(IR<Order> i) : IR<Order> { public void M(Order x) => i.Remove(x); } class Store : IR<Order> { public void Remove(Order x) { } }` + reg + `s.AddScoped<IR<Order>, Store>(); s.Decorate<IR<Order>, D1>(); } }`, nil},
		"4 another object in a walked function": {ir + `class S(IR<Order> a, IR<Order> b) { void M() { a.Drain(b); } }`,
			[]string{w + " via Rp.Drain"}},
		"5 a setter that keeps the row": {`class C<T>(ShopContext db) where T : class { Dictionary<int, T> _c; public T this[int i] { get { return db.Set<T>().Find(i); } set { _c[i] = value; } } public void Put(int i, T x) { this[i] = x; } } class S(C<Order> r) { void M() { r.Put(1, null); } }`, nil},
		"6 an overload that needs no default value": {`class G<T>(ShopContext db) where T : class { public T Get(int id) => db.Set<T>().AsNoTracking().First(); public T Get(int id, bool track = true) => db.Set<T>().Find(id); } class S(G<Order> r) { void M() { r.Get(1).Status = "s"; } }`,
			[]string{r + " via G.Get"}},
		"6 an id inside another object": {`class Cmd { public int? Id { get; set; } public Cmd Inner { get; set; } } class G<T>(ShopContext db) where T : class { public void Del(int id) { var e = db.Set<T>().Find(id); Del(e); } public void Del(T x) => db.Set<T>().Remove(x); } class S(G<Order> r) { void M(Cmd c) { r.Del(c.Inner.Id!.Value); } }`,
			[]string{r + " via G.Del", w + " via G.Del"}},
	} {
		t.Run(name, func(t *testing.T) { checkM(t, tt.code, tt.want) })
	}
}

// What the fifth review found, in the lookup through an interface.
func TestOverloadsOfInterfaces(t *testing.T) {
	const repo = `class G<T>(ShopContext db) : IG<T> where T : class { public void Del(Guid id) { var x = db.Set<T>().Find(id); Del(x); } public void Del(T x) => db.Set<T>().Remove(x); public T Get(Guid id) => db.Set<T>().Find(id); public T Get(ISpec<T> s) => db.Set<T>().AsNoTracking().First(); } interface ISpec<T> { } `
	const ir = `interface IR<T> { void Remove(T x); } class Rp<T>(ShopContext db) : IR<T> where T : class { public void Remove(T x) => db.Set<T>().Remove(x); } `
	const reg = ` static class Reg { static void Add(Svc s) { s.AddScoped(typeof(IR<>), typeof(Rp<>)); `
	const r, w = "M shop_orders read inferred", "M shop_orders write inferred"
	for name, tt := range map[string]struct {
		code string
		want []string // of M
	}{
		"the row's overload in the base interface": {repo + `interface IW<T> { void Del(T x); } interface IG<T> : IW<T> { void Del(Guid id); } class S(IG<Order> r) { void M(Order o) { r.Del(o); } }`,
			[]string{w + " via G.Del"}},
		"the id's overload in the base interface": {repo + `interface IK<T, K> { void Del(K id); } interface IG<T> : IK<T, Guid> { void Del(T x); } class S(IG<Order> r) { void M(Guid id) { r.Del(id); } }`,
			[]string{r + " via G.Del", w + " via G.Del"}},
		"overloads of two interfaces side by side": {repo + `interface IK<T> { void Del(Guid id); } interface IW<T> { void Del(T x); } interface IG<T> : IK<T>, IW<T> { } class S(IG<Order> r) { void M(Order o) { r.Del(o); } }`,
			[]string{w + " via G.Del"}},
		"a row loaded through the base interface": {repo + `interface IK<T> { T Get(Guid id); } interface IG<T> : IK<T> { T Get(ISpec<T> s); } class S(IG<Order> r) { void M(Guid id) { var o = r.Get(id); o.Status = "s"; } }`,
			[]string{r + " via G.Get", w}},
		"an argument of unknown type": {repo + `interface IW<T> { void Del(T x); } interface IG<T> : IW<T> { void Del(Guid id); } class S(IG<Order> r) { void M() { r.Del(Lib.Next()); } }`,
			[]string{w + " via G.Del"}},
		"the nearer of two that fit": {`interface IW<T> { void Del(T x); } interface IG<T> : IW<T> { void Del(object x); } class G<T>(ShopContext db) : IG<T> where T : class { public void Del(object x) { db.Set<T>().Any(); } public void Del(T x) => db.Set<T>().Remove(x); } class S(IG<Order> r) { void M(int i) { r.Del(i); } }`,
			[]string{r + " via G.Del"}},
		"overloads of a class and its base": {`class A<T>(ShopContext db) where T : class { public void Del(T x) => db.Set<T>().Remove(x); } class G<T>(ShopContext db) : A<T>(db) where T : class { public void Del(Guid id) { db.Set<T>().Find(id); } } class S(G<Order> r) { void M(Order o) { r.Del(o); } }`,
			[]string{w + " via A.Del"}},
		"a number cast from an enum": {`enum State { New } interface IG<T> { List<T> By(int state); } class G<T>(ShopContext db) : IG<T> where T : class { public List<T> By(int state) => db.Set<T>().ToList(); } class S(IG<Order> r) { void M(State s) { r.By((int)s); } }`,
			[]string{r + " via G.By"}},
		"an id that converts": {repo + `interface IG<T> { T Get(Guid id); void Del(Guid id); void Del(T x); } record OrderId(Guid Value) { public static implicit operator Guid(OrderId i) => i.Value; } class S(IG<Order> r) { void M(OrderId id) { r.Get(id).Status = "s"; } }`,
			[]string{r + " via G.Get", w}},
		"an overload that takes a library's type": {`interface IK<T> { T Get(int id); } interface IG<T> : IK<T> { T Get(ISpecification<T> s); } class G<T>(ShopContext db) : IG<T> where T : class { public T Get(int id) => db.Set<T>().Find(id); public T Get(ISpecification<T> s) => db.Set<T>().AsNoTracking().First(); } class S(IG<Order> r) { void M(int id) { r.Get(id).Status = "s"; } }`,
			[]string{r + " via G.Get", w}},
		"a better overload in an interface beside it": {`interface IK<T> { void Del(object id); } interface IW<T> { void Del(T x); } interface IG<T> : IK<T>, IW<T> { } class G<T>(ShopContext db) : IG<T> where T : class { public void Del(object id) { var x = db.Set<T>().Find(id); db.Set<T>().Remove(x); } public void Del(T x) => db.Set<T>().Remove(x); } class S(IG<Order> r) { void M(Order o) { r.Del(o); } }`,
			[]string{w + " via G.Del"}},
		"a string put together": {`class G<T>(ShopContext db) where T : class { public T Get(int id) => db.Set<T>().Find(id); public T Get(string slug) => db.Set<T>().AsNoTracking().First(); } class S(G<Order> r) { void M(int i) { r.Get($"o-{i}").Status = "s"; } }`,
			[]string{r + " via G.Get"}},
		"an extension with the same name":                  {`interface IG<T> { T Get(int id); } static class Ext { public static T Get<T>(this IG<T> r, string slug) => default; } class G<T>(ShopContext db) : IG<T> where T : class { public T Get(int id) => db.Set<T>().Find(id); } class S(IG<Order> r) { void M() { r.Get("a").Status = "s"; } }`, nil},
		"an implementation in a library":                   {`interface IG<T> { T Get(int id); } class G<T>(ShopContext db) : Lib.Base<T>, IG<T> where T : class { public T Get(string slug) => db.Set<T>().Find(slug); } class S(IG<Order> r) { void M() { r.Get(5); } }`, nil},
		"a decorator over a store with another repository": {ir + `class Remote : IR<Order> { IR<Customer> _c; public void Remove(Order x) { } } class Cached : IR<Order> { IR<Order> _i; public void M(Order x) { _i.Remove(x); } }` + reg + `s.AddScoped<IR<Order>, Remote>(); s.Decorate<IR<Order>, Cached>(); } }`, nil},
		"two decorators with one base class": {ir + `abstract class Dec : IR<Order> { protected readonly IR<Order> Inner; protected Dec(IR<Order> i) { Inner = i; } public virtual void M(Order x) => Inner.Remove(x); } class D1 : Dec { public D1(IR<Order> i) : base(i) { } } class D2 : Dec { public D2(IR<Order> i) : base(i) { } }` + reg + `s.Decorate<IR<Order>, D1>(); s.Decorate<IR<Order>, D2>(); } }`,
			[]string{w + " via Rp.Remove"}},
	} {
		t.Run(name, func(t *testing.T) { checkM(t, tt.code, tt.want) })
	}
}

// checkM compares the accesses of the functions called M.
func checkM(t *testing.T, code string, want []string) {
	t.Helper()
	res, in := recognise(t, shop(code))
	var got []string
	for _, l := range accessLines(res, in) {
		if l[:2] == "M " {
			got = append(got, l)
		}
	}
	diffLines(t, "accesses", got, want)
}
