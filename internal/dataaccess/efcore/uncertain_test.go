package efcore

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Code that allows more than one answer gives none, or the right one: what
// the review of spec 014 found.

func TestOverloadedMappingHelpers(t *testing.T) {
	const helpers = `static class X { public static void Map(EntityTypeBuilder<Order> e) { e.ToTable("orders_t"); } public static void Map(EntityTypeBuilder<Customer> e) { e.ToTable("customers_t"); } }
static class G { public static void Map<T>(EntityTypeBuilder<T> e) where T : class { e.HasKey("Id"); } public static void Map(EntityTypeBuilder<Customer> e) { e.ToTable("customers_t"); } }
static class U { public static void Map(EntityTypeBuilder<Order> e, int n) { e.ToTable("a"); } public static void Map(EntityTypeBuilder<Order> e, long n) { e.ToTable("b"); } }`
	both := []string{"Order orders_t explicit", "Customer customers_t explicit"}
	for name, tt := range map[string]struct {
		body string
		want []string
	}{
		"by type":        {`X.Map(modelBuilder.Entity<Order>()); X.Map(modelBuilder.Entity<Customer>());`, both},
		"specific first": {`G.Map(modelBuilder.Entity<Order>()); G.Map(modelBuilder.Entity<Customer>());`, []string{"Order Orders default", "Customer customers_t explicit"}},
		"cannot tell":    {`U.Map(modelBuilder.Entity<Order>(), Size());`, []string{"Order  unreadable", "Customer Customers default"}},
	} {
		t.Run(name, func(t *testing.T) { diffLines(t, "tables", tables(t, mapped(tt.body, helpers)), tt.want) })
	}

	groups := mapped(`modelBuilder.Entity<Order>(Map); modelBuilder.Entity<Customer>(Map); }
 void Map(EntityTypeBuilder<Order> e) { e.ToTable("orders_t"); }
 void Map(EntityTypeBuilder<Customer> e) { e.ToTable("customers_t"); `, "")
	diffLines(t, "method groups", tables(t, groups), both)
}

func TestMappingWorkIsBounded(t *testing.T) {
	within := func(name string, s sources) {
		t.Helper()
		start := time.Now()
		tables(t, s)
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s took %v", name, d)
		}
	}
	calls, typed, classes := "", "", ""
	for i := range 12 {
		calls += fmt.Sprintf("Map(b.Entity<E%d>()); ", i)
		typed += fmt.Sprintf(" static void Map(EntityTypeBuilder<E%d> e) { e.ToTable(\"t%d\"); }\n", i, i)
		classes += fmt.Sprintf("public class E%d { }\n", i)
	}
	within("an overload that calls the others", mapped(`Map(modelBuilder); }
 static void Map(ModelBuilder b) { `+calls+"}\n"+typed+" void End() { ", classes))

	chain := "static class C {\n"
	for i := range 6 {
		chain += fmt.Sprintf("public static void M%d(this ModelBuilder b) { %s }\n", i, strings.Repeat(fmt.Sprintf("b.M%d(); ", i+1), 21))
	}
	within("methods that fan out", mapped(`modelBuilder.M0();`, chain+"public static void M6(this ModelBuilder b) { } }"))
}

// A budget that runs out leaves names unreadable, never wrong.
func TestExhaustedMappingBudget(t *testing.T) {
	chain := "static class C {\n"
	for i := range 6 {
		chain += fmt.Sprintf("public static void M%d(this ModelBuilder b) { %s }\n", i, strings.Repeat(fmt.Sprintf("b.M%d(); ", i+1), 21))
	}
	s := mapped(`modelBuilder.M0(); modelBuilder.Entity<Order>().ToTable("t");`, chain+"public static void M6(this ModelBuilder b) { } }")
	diffLines(t, "tables", tables(t, s), []string{"Order  unreadable", "Customer  unreadable"})
}

func TestUncertainNames(t *testing.T) {
	const cust = "Customer Customers default"
	unread := []string{"Order  unreadable", cust}
	for name, tt := range map[string]struct {
		body, more string
		want       []string
	}{
		"two branches":        {`if (Database.IsNpgsql()) { modelBuilder.Entity<Order>().ToTable("orders"); } else { modelBuilder.Entity<Order>().ToTable("ORDERS"); }`, "", unread},
		"one branch":          {`if (Database.IsNpgsql()) modelBuilder.Entity<Order>().ToTable("orders");`, "", unread},
		"branch in a helper":  {`X.Map(modelBuilder, true);`, `static class X { public static void Map(ModelBuilder b, bool pg) { if (pg) b.Entity<Order>().ToTable("orders"); } }`, unread},
		"decided afterwards":  {`if (c) modelBuilder.Entity<Order>().ToTable("a"); modelBuilder.Entity<Order>().ToTable("t");`, "", []string{"Order t explicit", cust}},
		"same in a branch":    {`modelBuilder.Entity<Order>().ToTable("t"); if (c) modelBuilder.Entity<Order>().ToTable("t");`, "", []string{"Order t explicit", cust}},
		"view in a branch":    {`if (c) modelBuilder.Entity<Order>().ToView("v");`, "", unread},
		"ignore in a branch":  {`if (c) modelBuilder.Ignore<Order>();`, "", []string{"Order Orders default", cust}},
		"schema in a branch":  {`if (c) modelBuilder.HasDefaultSchema("s"); modelBuilder.Entity<Order>().ToTable("t");`, "", []string{"Order  unreadable", "Customer  unreadable"}},
		"conditional name":    {`modelBuilder.Entity<Order>().ToTable(c ? "a" : "b");`, "", unread},
		"half unknown name":   {`modelBuilder.Entity<Order>().ToTable(c ? "a" : F());`, "", unread},
		"same either way":     {`modelBuilder.Entity<Order>().ToTable(c ? "a" : "a");`, "", []string{"Order a explicit", cust}},
		"fallback name":       {`modelBuilder.Entity<Order>().ToTable(F() ?? "a");`, "", unread},
		"switch name":         {`modelBuilder.Entity<Order>().ToTable(k switch { 1 => "a", _ => "b" });`, "", unread},
		"reassigned":          {`var n = "a"; if (c) n = "b"; modelBuilder.Entity<Order>().ToTable(n);`, "", unread},
		"assigned in one":     {`string n; if (c) n = "a"; else n = F(); modelBuilder.Entity<Order>().ToTable(n);`, "", unread},
		"replaced":            {`var n = "a"; n = "b"; modelBuilder.Entity<Order>().ToTable(n);`, "", []string{"Order b explicit", cust}},
		"appended":            {`var n = "a"; n += "_b"; modelBuilder.Entity<Order>().ToTable(n);`, "", []string{"Order a_b explicit", cust}},
		"appended unknown":    {`var n = "a"; n += F(); modelBuilder.Entity<Order>().ToTable(n);`, "", unread},
		"conditional const":   {`modelBuilder.Entity<Order>().ToTable(X.N);`, `static class X { static bool pg; public static string N => pg ? "a" : "b"; }`, unread},
		"no base":             {`modelBuilder.Entity<Rush>().HasBaseType((Type)null);`, `public class Rush : Order { }`, []string{"Order Orders default", "Rush Rush default", cust}},
		"owned in the schema": {`modelBuilder.HasDefaultSchema("s"); modelBuilder.Entity<Order>().OwnsOne(o => o.ShipTo, a => a.ToTable("addresses"));`, "", []string{"Order s.Orders default", "Address s.addresses explicit", "Customer s.Customers default"}},
	} {
		t.Run(name, func(t *testing.T) {
			diffLines(t, "tables", tables(t, mapped(tt.body, tt.more)), tt.want)
		})
	}
}

func TestRenamedByLoops(t *testing.T) {
	all := []string{"Order  unreadable", "Customer  unreadable"}
	stated := `modelBuilder.Entity<Order>().ToTable("t"); `
	for name, tt := range map[string]struct {
		body, more string
		want       []string
	}{
		"by the type":   {`foreach (var e in modelBuilder.Model.GetEntityTypes()) modelBuilder.Entity(e.ClrType).ToTable(e.ClrType.Name);`, "", all},
		"in a helper":   {`foreach (var e in modelBuilder.Model.GetEntityTypes()) H.Snake(e);`, `static class H { public static void Snake(IMutableEntityType e) { e.SetTableName(Low(e.GetTableName())); } }`, all},
		"an extension":  {`foreach (var e in modelBuilder.Model.GetEntityTypes()) e.Snake();`, `static class H { public static void Snake(this IMutableEntityType e) { e.SetTableName(Low(e.GetTableName())); } }`, all},
		"only keys":     {stated + `foreach (var e in modelBuilder.Model.GetEntityTypes()) modelBuilder.Entity(e.ClrType).HasKey("Id");`, "", []string{"Order t explicit", "Customer Customers default"}},
		"configuration": {stated + `foreach (var c in Find()) modelBuilder.ApplyConfiguration(c);`, "", []string{"Order t explicit", "Customer  unreadable"}},
	} {
		t.Run(name, func(t *testing.T) {
			diffLines(t, "tables", tables(t, mapped(tt.body, tt.more)), tt.want)
		})
	}
}

func TestClosedFormsOfOneEntity(t *testing.T) {
	const ctx = `using Microsoft.EntityFrameworkCore; namespace N; public class A { } public class B { } public class Log<T> { }
public class Db : DbContext { public DbSet<Log<A>> ALogs { get; set; } public DbSet<Log<B>> BLogs { get; set; } }
class S { void M(Db db) { db.ALogs.ToList(); } }`
	s := sources{"Db.cs": ctx}
	diffLines(t, "code only", tables(t, s), []string{"Log  unreadable"})
	s["Migrations/DbModelSnapshot.cs"] = `namespace N.Migrations; [DbContext(typeof(Db))] partial class DbModelSnapshot : ModelSnapshot { protected override void BuildModel(ModelBuilder modelBuilder) {
 modelBuilder.Entity("N.Log<N.A>", b => { b.ToTable("a_logs"); });
 modelBuilder.Entity("N.Log<N.B>", b => { b.ToTable("b_logs"); }); } }`
	diffLines(t, "snapshot", tables(t, s), []string{"Log a_logs explicit", "Log b_logs explicit"})
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{"M a_logs read ambiguous 1/2", "M b_logs read ambiguous 1/2"})
}

// One context per database provider, each with its snapshot, over a common
// base that the code uses.
func TestContextsPerProvider(t *testing.T) {
	for _, base := range []string{"public class", "public abstract class"} {
		s := sources{"Db.cs": `using Microsoft.EntityFrameworkCore; namespace N; public class Order { }
` + base + ` AppDb : DbContext { public DbSet<Order> Orders { get; set; } }
public class PgDb : AppDb { } public class LiteDb : AppDb { }
class S { void M(AppDb db) { db.Orders.ToList(); } }`,
			"Pg/PgDbModelSnapshot.cs": `[DbContext(typeof(N.PgDb))] partial class PgDbModelSnapshot : ModelSnapshot { protected override void BuildModel(ModelBuilder modelBuilder) {
 modelBuilder.Entity("N.Order", b => { b.ToTable("orders_real"); }); } }`,
			"Lite/LiteDbModelSnapshot.cs": `[DbContext(typeof(N.LiteDb))] partial class LiteDbModelSnapshot : ModelSnapshot { protected override void BuildModel(ModelBuilder modelBuilder) {
 modelBuilder.Entity("N.Order", b => { b.ToTable("orders_real"); }); } }`}
		diffLines(t, base+": tables", tables(t, s), []string{"Order orders_real explicit"})
		res, in := recognise(t, s)
		diffLines(t, base+": accesses", accessLines(res, in), []string{"M orders_real read extracted"})
	}
	s := sources{"Db.cs": `using Microsoft.EntityFrameworkCore; namespace N; public class Order { }
public abstract class AppDb : DbContext { public DbSet<Order> Orders { get; set; } }
public class PgDb : AppDb { protected override void OnModelCreating(ModelBuilder b) { b.Entity<Order>().ToTable("pg_orders"); } }`}
	diffLines(t, "abstract base without snapshots", tables(t, s), []string{"Order pg_orders explicit"})
}

func TestReviewedDirections(t *testing.T) {
	const r, cr = "M shop_orders read extracted", "M crm.Customers read extracted"
	const ref, wi, cw = "M shop_orders reference extracted", "M shop_orders write inferred", "M crm.Customers write inferred"
	for body, want := range map[string][]string{
		// a state set on what Attach gives
		`_db.Orders.Attach(order).State = EntityState.Modified;`:                                             {ref, wi},
		`_db.Attach(order).State = EntityState.Modified;`:                                                    {"M shop_orders reference inferred", wi},
		`var e = _db.Orders.Attach(order); e.State = EntityState.Deleted;`:                                   {ref, wi},
		`var e = _db.Orders.Attach(order); e.Property(x => x.Status).IsModified = true;`:                     {ref, wi},
		`_db.Orders.Attach(order).State = EntityState.Unchanged;`:                                            {ref},
		`_db.Orders.Select(o => o.Customer).ExecuteDelete();`:                                                {r, cw},
		`await _db.Orders.Select(o => o.Customer).ExecuteUpdateAsync(s => s.SetProperty(x => x.Name, "x"));`: {r, cw},
		`_db.Orders.Where(o => c).Insert(_db.Customers, o => new Customer());`:                               {r, "M crm.Customers write extracted"},
		`_db.Orders.Where(o => c).Into(_db.Customers).Value(x => x.Name, "a").Insert();`:                     {r, "M crm.Customers write extracted"},
		`Parallel.ForEach(_db.Orders.ToList(), o => o.Status = "x");`:                                        {r, wi},
		`Func<ShopContext, Task> f = async d => { await d.Orders.ToListAsync(); };`:                          {r},
		`Func<ShopContext, int, Task> f = async (d, n) => { await d.Orders.ToListAsync(); };`:                {r},
		`var q = _db.Orders; var n = 1; n += 2; q.ToList();`:                                                 {r},
	} {
		t.Run(body, func(t *testing.T) {
			res, in := recognise(t, inMethod(body))
			diffLines(t, "accesses", accessLines(res, in), want)
		})
	}
}

func TestOverloadedProjectMethods(t *testing.T) {
	const more = `class Svc { private readonly ShopContext _db; Svc(ShopContext db) { _db = db; }
 Order Make(int x) => null; Customer Make(string s) => null;
 Order Same(int x) => null; Order Same(string s) => null;
 void ByType() { _db.Add(Make("x")); }
 void Unknown(dynamic d) { _db.Add(Make(d)); }
 void EitherWay(dynamic d) { _db.Add(Same(d)); } }`
	res, in := recognise(t, shop(more))
	diffLines(t, "accesses", accessLines(res, in), []string{"ByType crm.Customers write inferred", "EitherWay shop_orders write inferred"})
	if res.Unattached["unknown_model"] != 1 {
		t.Errorf("unattached = %v", res.Unattached)
	}
}

// Parts of the reader that no other test would miss (review M11).
func TestContextsReachedAcrossFiles(t *testing.T) {
	s := shop(`class Reader : Holder { void M() { Db.Orders.ToList(); } } class Other { void N(Holder h) { h.Open.Orders.ToList(); } }`)
	s["Holder.cs"] = `using Shop; namespace App; public class Holder { protected ShopContext Db; public ShopContext Open; }`
	s["Far.cs"] = `namespace App; class Far : Reader { void F() { Db.Orders.Add(null); } }`
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{"M shop_orders read extracted", "N shop_orders read extracted", "F shop_orders write extracted"})
}

func TestEntriesOfWritesAndOtherMappings(t *testing.T) {
	res, in := recognise(t, inMethod(`var e = _db.Orders.Add(order); e.State = EntityState.Modified;
var f = _db.Update(order); f.Property("Status").IsModified = true;`))
	if n := len(res.Accesses); n != 4 {
		t.Errorf("accesses = %q (%d), want the two calls and what is done to their entries", accessLines(res, in), n)
	}
	s := mapped(`modelBuilder.Entity<Order>().ToTable("t"); modelBuilder.Entity<Order>().Metadata.SetSchema("s");`,
		`[EntityTypeConfiguration(typeof(NoteCfg))] public class Note { } public class NoteCfg : IEntityTypeConfiguration<Note> { public void Configure(EntityTypeBuilder<Note> b) { b.ToTable("notes_t"); } }
public class Db2 : DbContext { public DbSet<Note> Notes { get; set; } }`)
	diffLines(t, "tables", tables(t, s), []string{"Order s.t explicit", "Customer Customers default", "Note notes_t explicit"})
}

// A property that EF Core does not store changes no table.
func TestUnmappedProperties(t *testing.T) {
	s := sources{"Db.cs": `using Microsoft.EntityFrameworkCore; using System.ComponentModel.DataAnnotations.Schema; namespace N;
public class Order { public string Status { get; set; } [NotMapped] public string Parsed { get; set; } public void Parse() { Parsed = "x"; } public void Both() { Parsed = "x"; Status = "y"; } }
public class Db : DbContext { public DbSet<Order> Orders { get; set; } }
class S {
 void Set(Db db) { var o = db.Orders.First(); o.Parsed = "x"; }
 void Call(Db db) { var o = db.Orders.First(); o.Parse(); }
 void Real(Db db) { var o = db.Orders.First(); o.Both(); } }`}
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{"Set Orders read inferred", "Call Orders read inferred",
		"Real Orders read inferred", "Real Orders write inferred via Order.Both"})
}

// Methods that fan out cost a bounded amount of work, and the access is still
// listed.
func TestQueryWorkIsBounded(t *testing.T) {
	code := "static class Q {\n"
	for i := range 5 {
		code += fmt.Sprintf("public static IQueryable<Order> M%d(this IQueryable<Order> q) { %s return q; }\n", i, strings.Repeat(fmt.Sprintf("q.M%d(); ", i+1), 40))
	}
	code += "public static IQueryable<Order> M5(this IQueryable<Order> q) { return q; } }\nclass Svc { void M(ShopContext db) { db.Orders.M0(); } }"
	start := time.Now()
	res, in := recognise(t, shop(code))
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
	if got := accessLines(res, in); len(got) == 0 || !strings.HasPrefix(got[len(got)-1], "M") {
		t.Errorf("accesses = %q", got)
	}
}

// A set known only by a cast has no access of its own.
func TestCastSets(t *testing.T) {
	for _, body := range []string{
		`_db.Orders.Where(o => c).Insert((DbSet<Customer>)x, o => new Customer());`,
		`_db.Orders.Where(o => c).Into((DbSet<Customer>)x).Insert();`,
		`((DbSet<Order>)x).Add(order); ((DbSet<Order>)x).Attach(order); (x as DbSet<Order>).ToList();`,
		`foreach (DbSet<Order> s in x) { s.Add(order); s.Attach(order); }`,
	} {
		recognise(t, inMethod(body)) // must not panic
	}
	res, in := recognise(t, inMethod(`_db.Orders.Where(o => c).Insert((DbSet<Customer>)x, o => new Customer());`))
	diffLines(t, "accesses", accessLines(res, in), []string{"M shop_orders read extracted", "M crm.Customers write inferred"})
}

// Strings that double cost no memory: no name is that long.
func TestLongStrings(t *testing.T) {
	for name, step := range map[string]string{"+=": `n += n;`, "+": `n = n + n;`, "$": `n = $"{n}{n}";`} {
		start := time.Now()
		got := tables(t, mapped(`var n = "abcdefgh"; `+strings.Repeat(step, 22)+` modelBuilder.Entity<Order>().ToTable(n);`, ""))
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s took %v", name, d)
		}
		for i, l := range got {
			got[i] = l[:min(len(l), 60)]
		}
		diffLines(t, name, got, []string{"Order  unreadable", "Customer Customers default"})
	}
}

// A string that overflowed does not start again as another name.
func TestLongInterpolation(t *testing.T) {
	body := `modelBuilder.Entity<Order>().ToTable($"` + strings.Repeat("x", 5000) + `{"tail"}\t_end");`
	diffLines(t, "tables", tables(t, mapped(body, "")), []string{"Order  unreadable", "Customer Customers default"})
}

// Values and types that hold the one before twice are walked once each.
func TestDoublingValues(t *testing.T) {
	objects := `var x = new { a = order, b = order }; ` + strings.Repeat(`x = new { a = x, b = x }; `, 30) + `_db.Orders.Select(o => x).AsNoTracking().ToList();`
	bases := "class S0<T> { protected T V; }\n"
	for i := range 30 {
		bases += fmt.Sprintf("class S%d<T> : S%d<(T, T)> { }\n", i+1, i)
	}
	bases += "class Last : S30<Order> { void N(ShopContext db) { var v = V; db.Orders.ToList(); } }"
	for name, s := range map[string]sources{"objects": inMethod(objects), "types": shop(bases)} {
		done := make(chan bool)
		in := s.input(t)
		go func() { Recognise(in); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("%s: not done after 5 s", name)
		}
	}
}
