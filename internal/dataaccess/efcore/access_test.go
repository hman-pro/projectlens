package efcore

import (
	"fmt"
	"maps"
	"strings"
	"testing"
)

// shop is the context, its snapshot and one more file.
func shop(code string) sources {
	return sources{"Shop.cs": shopContext, "Migrations/ShopContextModelSnapshot.cs": shopSnapshot, "Use.cs": "using Shop; using System.Linq;\nnamespace App;\n" + code}
}

// inMethod is the body of a method M of a class with a context field.
func inMethod(body string) sources {
	return shop("class Svc { private readonly ShopContext _db; Svc(ShopContext db) { _db = db; }\n async Task M(int id, Order order, List<Order> orders, OrderDto dto, bool c) {\n" + body + "\n} }\nclass OrderDto { public string Status; }")
}

func TestDirections(t *testing.T) {
	const r, w, ref = "M shop_orders read extracted", "M shop_orders write extracted", "M shop_orders reference extracted"
	const cr, wi, refi = "M crm.Customers read extracted", "M shop_orders write inferred", "M shop_orders reference inferred"
	const rw = "M shop_orders readwrite extracted"
	for body, want := range map[string][]string{
		// reads
		`var x = await _db.Orders.Where(o => o.Id == id).ToListAsync();`:                                {r},
		`var q = _db.Orders.Where(o => c); return q;`:                                                   {r},
		`foreach (var o in _db.Orders) { }`:                                                             {r},
		`await foreach (var o in _db.Orders.AsAsyncEnumerable()) { }`:                                   {r},
		`var n = await _db.Set<Order>().CountAsync();`:                                                  {r},
		`var o = await _db.FindAsync<Order>(id);`:                                                       {"M shop_orders read extracted"},
		`var o = await _db.Orders.FindAsync(id);`:                                                       {r},
		`var o = _db.Orders.Include(x => x.Customer).ThenInclude(y => y.Name).AsSplitQuery().Single();`: {r},
		`if (order is null || !await _db.Orders.AnyAsync(o => c)) { }`:                                  {r},
		`if (order is not null && _db.Orders.Any()) { }`:                                                {r},
		// several sets
		`var q = from o in _db.Orders join u in _db.Customers on o.Id equals u.Id select new { o, u };`:            {r, cr},
		`var q = from o in _db.Orders from u in _db.Customers.Where(u => u.Id == o.Id).DefaultIfEmpty() select o;`: {r, cr},
		`var q = _db.Orders.Where(o => _db.Customers.Any(u => u.Id == o.Id)).ToList();`:                            {r, cr},
		`var q = _db.Orders.Join(_db.Customers, o => o.Id, u => u.Id, (o, u) => o).ToList();`:                      {r, cr},
		// writes
		`_db.Orders.Add(order);`:                                                                      {w},
		`await _db.Orders.AddRangeAsync(orders);`:                                                     {w},
		`_db.Orders.Remove(order); await _db.SaveChangesAsync();`:                                     {w},
		`_db.Orders.Update(order);`:                                                                   {w},
		`await _db.Orders.Where(o => c).ExecuteDeleteAsync();`:                                        {w},
		`await _db.Orders.ExecuteUpdateAsync(s => s.SetProperty(o => o.Status, "x"));`:                {w},
		`var q = _db.Orders.Where(o => c); if (await q.AnyAsync()) { await q.ExecuteDeleteAsync(); }`: {rw},
		`_db.Set<Order>().Remove(order);`:                                                             {w},
		// linq2db
		`await _db.Orders.Where(o => c).UpdateAsync(p => new Order { Status = "x" });`: {w},
		`await _db.Orders.ToLinqToDBTable().BulkCopyAsync(orders);`:                    {w},
		`await _db.BulkCopyAsync(orders);`:                                             {wi},
		// the write goes to the set whose row the query selects
		`await (from o in _db.Orders join u in _db.Customers on o.Id equals u.Id select o).ExecuteDeleteAsync();`:                                                    {w, cr},
		`await (from o in _db.Orders join u in _db.Customers on o.Id equals u.Id select new { o, u }).ExecuteUpdateAsync(s => s.SetProperty(x => x.o.Status, "x"));`: {w, cr},
		// unknown directions
		`_db.Orders.Attach(order);`:                      {ref},
		`Use(_db.Orders);`:                               {ref},
		`return _db.Orders;`:                             {ref},
		`_db.Orders.Frobnicate();`:                       {ref},
		`var x = _db.Orders.Frobnicate().ToListAsync();`: {r},
		// the context itself
		`_db.Add(order);`:                                        {wi},
		`_db.Remove(new Order());`:                               {wi},
		`_db.RemoveRange(orders);`:                               {wi},
		`_db.UpdateRange(new List<Order> { order });`:            {wi},
		`var o = Mapper.Map<Order>(dto); await _db.AddAsync(o);`: {wi},
		`_db.Attach(order);`:                                     {refi},
		`_db.Add(dto);`:                                          {},
		`_db.Add(Make());`:                                       {},
		// Entry
		`_db.Entry(order).State = EntityState.Modified;`:               {wi},
		`var e = _db.Entry(order); e.State = EntityState.Deleted;`:     {wi},
		`_db.Entry(order).State = EntityState.Detached;`:               {},
		`_db.Entry(order).State = Next();`:                             {refi},
		`_db.Entry(order).CurrentValues.SetValues(dto);`:               {wi},
		`_db.Entry(order).Property(o => o.Status).IsModified = true;`:  {wi},
		`_db.Entry(order).Property(o => o.Status).IsModified = false;`: {},
		`await _db.Entry(order).Collection(o => o.Lines).LoadAsync();`: {},
		// no access
		`var x = order.Customer.Name; orders.Add(order); orders.Where(o => c).ToList();`: {},
		`await _db.SaveChangesAsync(); _db.Database.EnsureCreated();`:                    {},
	} {
		t.Run(body, func(t *testing.T) {
			res, in := recognise(t, inMethod(body))
			diffLines(t, "accesses", accessLines(res, in), want)
		})
	}
}

func TestAccessLineIsTheSet(t *testing.T) {
	res, _ := recognise(t, inMethod("var q = _db\n  .Orders\n  .Where(o => c);\n var x = q.ToList();"))
	if len(res.Accesses) != 1 || res.Accesses[0].Line != 6 || res.Accesses[0].File != "Use.cs" {
		t.Errorf("accesses = %+v", res.Accesses)
	}
}

func TestWaysToHoldAContext(t *testing.T) {
	const line = " shop_orders read extracted"
	for name, tt := range map[string]struct {
		code string
		want []string
	}{
		"parameter":            {`class S { void M(ShopContext db) { db.Orders.ToList(); } }`, []string{"M" + line}},
		"nullable field":       {`class S { ShopContext? _c; void M() { _c!.Orders.ToList(); _c?.Orders.ToList(); } }`, []string{"M" + line}},
		"primary constructor":  {`class S(ShopContext db) { void M() => db.Orders.ToList(); }`, []string{"M" + line}},
		"inherited":            {`class B { protected ShopContext Db { get; } } class S : B { void M() { Db.Orders.ToList(); this.Db.Orders.ToList(); base.Db.Orders.ToList(); } }`, []string{"M" + line}},
		"generic base":         {`class B<T> where T : DbContext { protected T Db { get; } } class S : B<ShopContext> { void M() { Db.Orders.ToList(); } }`, []string{"M" + line}},
		"lambda parameter":     {`class S { void M(App app) { app.MapGet("/", async (ShopContext db) => await db.Orders.ToListAsync()); } }`, []string{"M" + line}},
		"another object":       {`record Services(ShopContext Context); class S { void M(Services s) { s.Context.Orders.ToList(); } }`, []string{"M" + line}},
		"construction":         {`class S { void M() { using var db = new ShopContext(); db.Orders.ToList(); using (ShopContext d = new()) { d.Orders.ToList(); } } }`, []string{"M" + line}},
		"member's method":      {`class S { ShopContext Get() => null; void M() { var db = Get(); db.Orders.ToList(); } }`, []string{"M" + line}},
		"async method":         {`class S { Task<ShopContext> Get() => null; async Task M() { var db = await Get(); db.Orders.ToList(); } }`, []string{"M" + line}},
		"static method":        {`static class F { public static ShopContext Get() => null; } class S { void M() { F.Get().Orders.ToList(); } }`, []string{"M" + line}},
		"service provider":     {`class S { void M(IServiceProvider p) { using var s = p.CreateScope(); var db = s.ServiceProvider.GetRequiredService<ShopContext>(); db.Orders.ToList(); } }`, []string{"M" + line}},
		"factory":              {`class S(IDbContextFactory<ShopContext> f) { async Task M() { await using var db = await f.CreateDbContextAsync(); db.Orders.ToList(); } }`, []string{"M" + line}},
		"interface":            {`interface IShop { DbSet<Order> Orders { get; } } class S { void M(IShop db) { db.Orders.ToList(); } }`, nil},
		"closure":              {`class S { void M(ShopContext db) { Run(() => { foreach (var x in db.Orders) { } }); void L() { db.Orders.Add(null); } } }`, []string{"M shop_orders read extracted", "M shop_orders write extracted"}},
		"extension":            {`static class E { public static void M(this ShopContext db) { db.Orders.ToList(); } }`, []string{"M" + line}},
		"type parameter":       {`class S<T> where T : DbContext { T _db; void M() { _db.Set<Order>().ToList(); } }`, []string{"M shop_orders read inferred"}},
		"any context":          {`class S { void M(DbContext db) { db.Set<Order>().ToList(); } }`, []string{"M shop_orders read inferred"}},
		"any context, written": {`class S { void M(DbContext db, Order o) { db.Add(o); db.Attach(o); o.Status = "x"; } }`, []string{"M shop_orders write inferred", "M shop_orders reference inferred"}},
		"typed set":            {`class S { void M(DbSet<Order> set) { set.Add(null); } }`, []string{"M shop_orders write inferred"}},
		"property gives a set": {`class S { ShopContext _db; DbSet<Order> Orders => _db.Orders; void M() { Orders.ToList(); } }`, []string{"M" + line}},
		"another type's name":  {`class ShopContext2 { public List<Order> Orders; } class S { void M(ShopContext2 db) { db.Orders.ToList(); } }`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s := shop(tt.code)
			res, in := recognise(t, s)
			diffLines(t, "accesses", accessLines(res, in), tt.want)
		})
	}
}

func TestInterfaceOfAContext(t *testing.T) {
	s := sources{
		"Shop.cs": `using Microsoft.EntityFrameworkCore; namespace Shop;
public class Order { }
public interface IShopDb { DbSet<Order> Orders { get; } }
public class ShopContext : DbContext, IShopDb { public DbSet<Order> Orders { get; set; } protected override void OnModelCreating(ModelBuilder b) { b.Entity<Order>().ToTable("orders"); } }
class S { void M(IShopDb db) { db.Orders.ToList(); } }`,
	}
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{"M orders read extracted"})
}

func TestInsideTheContext(t *testing.T) {
	s := shop("")
	s["Shop.cs"] = strings.Replace(shopContext, "public class ShopContext", "public partial class ShopContext", 1)
	s["More.cs"] = `namespace Shop; public partial class ShopContext {
 public IQueryable<Order> Open => Orders.Where(o => o.Status == "open");
 public void Purge() { Orders.RemoveRange(Orders); Set<Customer>().ToList(); Add(new Order()); this.Remove(new Customer()); }
 protected override void OnModelCreating(ModelBuilder b) { b.Entity<Order>().HasQueryFilter(o => Customers.Any()); } }`
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{
		"Open shop_orders read extracted", "Purge shop_orders write extracted", "Purge shop_orders reference extracted",
		"Purge crm.Customers read extracted", "Purge shop_orders write inferred", "Purge crm.Customers write inferred",
	})
}

func TestProjectMethodsOnQueries(t *testing.T) {
	ext := `static class Ext {
 public static IQueryable<Order> Open(this IQueryable<Order> q) => q.Where(o => o.Status == "open");
 public static async Task<List<T>> Page<T>(this IQueryable<T> q, int n) { return await q.Take(n).ToListAsync(); }
 public static Task Purge(this IQueryable<Order> q) { return q.ExecuteDeleteAsync(); }
 public static Task PurgeOpen(this DbSet<Order> q) => q.Open().Purge();
 public static IQueryable<Customer> Open(this IQueryable<Customer> q) { return q; }
 public static void Loop(this IQueryable<Order> q) { q.Loop(); }
}
`
	for body, want := range map[string][]string{
		`_db.Orders.Open().ToList();`:      {"M shop_orders read extracted"},
		`var x = _db.Orders.Open();`:       {"M shop_orders read inferred via Ext.Open"},
		`await _db.Orders.Page(3);`:        {"M shop_orders read inferred via Ext.Page"},
		`await _db.Orders.Open().Purge();`: {"M shop_orders write inferred via Ext.Purge"},
		`await _db.Orders.PurgeOpen();`:    {"M shop_orders write inferred via Ext.PurgeOpen"},
		`var x = _db.Customers.Open();`:    {"M crm.Customers reference extracted"},
		`_db.Orders.Loop();`:               {"M shop_orders reference extracted"},
	} {
		t.Run(body, func(t *testing.T) {
			s := inMethod(body)
			s["Ext.cs"] = "using Shop; namespace App; " + ext
			res, in := recognise(t, s)
			// PurgeOpen itself deletes from the set it is given.
			diffLines(t, "accesses", accessLines(res, in), append(want, "PurgeOpen shop_orders write inferred via Ext.Purge"))
		})
	}
}

func TestUnattachedReasons(t *testing.T) {
	for name, tt := range map[string]struct {
		code   string
		want   map[string]int
		access []string
	}{
		"generic base": {`class Repo<T> where T : class { protected ShopContext Db; protected DbSet<T> Table => Db.Set<T>(); void A(T x) { Db.Set<T>().Add(x); } void B() { Table.ToList(); } }
class Orders : Repo<Order> { void C() { Table.ToList(); Db.Orders.ToList(); } }`, map[string]int{"generic_entity": 2}, []string{"C shop_orders read extracted", "C shop_orders read inferred",
			"A shop_orders write inferred for Orders", "B shop_orders read inferred for Orders"}},
		"delegate in a generic base": {`class Repo<T> where T : class { protected Repo(Func<ShopContext, DbSet<T>> get) { Get = get; } protected Func<ShopContext, DbSet<T>> Get { get; } protected ShopContext Db; }
class Orders : Repo<Order> { Orders() : base(db => db.Orders) { } void C() { Get(Db).ToList(); } }`, nil, []string{"C shop_orders read inferred"}},
		"raw sql": {`class S { void M(ShopContext db) { db.Orders.FromSqlRaw("select 1").ToList(); db.Orders.FromSqlInterpolated($"x").Where(o => true).ToList(); } }`, map[string]int{"raw_sql": 2}, nil},
		"unknown": {`class Other { } class S { void M(ShopContext db) { db.Set<Other>().ToList(); db.Add(What()); } }`, map[string]int{"unknown_model": 2}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			res, in := recognise(t, shop(tt.code))
			diffLines(t, "accesses", accessLines(res, in), tt.access)
			if !maps.Equal(res.Unattached, tt.want) {
				t.Errorf("unattached = %v, want %v", res.Unattached, tt.want)
			}
		})
	}
}

func TestSeveralContexts(t *testing.T) {
	s := sources{"All.cs": `using Microsoft.EntityFrameworkCore; namespace N;
class Order { }
class A : DbContext { public DbSet<Order> Orders { get; set; } protected override void OnModelCreating(ModelBuilder b) { b.Entity<Order>().ToTable("a_orders"); } }
class B : DbContext { public DbSet<Order> Orders { get; set; } protected override void OnModelCreating(ModelBuilder b) { b.Entity<Order>().ToTable("b_orders"); } }
class S { void One(A a) { a.Orders.ToList(); } void Any(DbContext c) { c.Set<Order>().ToList(); } }`}
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{
		"One a_orders read extracted", "Any a_orders read ambiguous 1/2", "Any b_orders read ambiguous 1/2"})
	in.AmbiguityCap = 1
	res = Recognise(in)
	if res.Unattached["too_many_models"] != 1 {
		t.Errorf("over the cap: unattached = %v", res.Unattached)
	}
}

func TestTopLevelStatements(t *testing.T) {
	s := shop("")
	s["Program.cs"] = "using Shop;\nvar app = Build();\napp.MapPost(\"/\", (ShopContext db, Order o) => { db.Orders.Add(o); });\n"
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{"- shop_orders write extracted"})
}

func TestCodeThatMakesNoAccess(t *testing.T) {
	s := shop(`class Cfg : IEntityTypeConfiguration<Order> { public void Configure(EntityTypeBuilder<Order> b) { ShopContext db = null; db.Orders.ToList(); } }
class Mig : Migration { protected override void Up(MigrationBuilder b) { ShopContext db = null; db.Orders.ToList(); } }
static class H { static void Map(this ModelBuilder b, ShopContext db) { db.Orders.ToList(); } }
class Repo<T> { public Repo(object a) { } } class R : Repo<Order> { public R(ShopContext db) : base(db.Orders) { } } class P(ShopContext db) : Repo<Order>(db.Orders) { }`)
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), nil)
}

func TestSymbolsOnOneLine(t *testing.T) {
	res, in := recognise(t, shop("class S { ShopContext db; void A() { db.Orders.ToList(); } void B() { db.Customers.ToList(); } object P { get { return db.Orders.Count(); } } object F = Load(new ShopContext().Customers.Count()); }"))
	diffLines(t, "accesses", accessLines(res, in), []string{"A shop_orders read extracted", "B crm.Customers read extracted", "P shop_orders read extracted", "F crm.Customers read extracted"})
}

func TestDeepSourceDoesNotOverflow(t *testing.T) {
	expr := "db.Orders"
	for i := range 2000 {
		expr += fmt.Sprintf(".Where(o => o.Id > %d)", i)
	}
	res, in := recognise(t, shop("class S { void M(ShopContext db) { var x = "+expr+".ToList(); } }"))
	diffLines(t, "accesses", accessLines(res, in), []string{"M shop_orders read extracted"})
}
