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
		t.Run(name, func(t *testing.T) {
			res, in := recognise(t, shop(tt.code))
			var got []string
			for _, l := range accessLines(res, in) {
				if l[:2] == "M " {
					got = append(got, l)
				}
			}
			diffLines(t, "accesses", got, tt.want)
		})
	}
}
