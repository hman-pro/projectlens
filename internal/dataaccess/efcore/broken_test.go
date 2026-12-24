package efcore

import (
	"fmt"
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/csharp"
)

// TestBrokenSource: a file cut off anywhere, or with a piece missing, never
// stops the reader.
func TestBrokenSource(t *testing.T) {
	const src = `using Microsoft.EntityFrameworkCore; namespace N;
[Table("orders", Schema = "s")] public class Order { public int Id { get; set; } public string Status { get; set; } public void Cancel() { this.Status = "x"; } }
public class Address { }
public class Db : DbContext { public DbSet<Order> Orders { get; set; }
 protected override void OnModelCreating(ModelBuilder b) { b.HasDefaultSchema("x"); b.Entity<Order>(e => { e.ToTable("t", "s").OwnsOne(o => o.Status, a => a.ToTable("u")); }); b.ApplyConfiguration(new Conf()); } }
class Conf : IEntityTypeConfiguration<Order> { public void Configure(EntityTypeBuilder<Order> b) => b.ToTable(nameof(Order) + $"{1}"); }
static class Ext { public static IQueryable<T> Page<T>(this IQueryable<T> q, int n = 1, params int[] xs) => q.Take(n); }
class S(Db db) { Order this[int i] => db.Orders.Find(i);
 async Task<(Order o, int n)> M(int id) { var (a, b) = (await db.Orders.FindAsync(id), 1); a?.Cancel(); if (a is { Status: { } s } or null || db.Orders.Any()) { a.Status += s; }
  foreach (var (k, v) in await db.Orders.Page(2).ToDictionaryAsync(x => x.Id)) v.Status = k switch { 1 => "a", _ => "b" };
  var q = from x in db.Orders join y in db.Set<Order>() on x.Id equals y.Id into g from z in g.DefaultIfEmpty() let w = z.Id group new { x, w } by x.Id into h select h.First().x;
  db.Entry(a).Property(x => x.Status).IsModified = true; db.Entry(a).CurrentValues["x"] = 1; void L<T>(T t) where T : Order { db.Add(t); } L(a); return (a, b); } }
`
	const uses = `using Microsoft.EntityFrameworkCore; namespace N; public class Order { public int Id { get; set; } public string Status { get; set; } } public class Db : DbContext { public DbSet<Order> Orders { get; set; } }
interface J { } interface I<T> { IQueryable<T> Query(); T this[int i] { get; } void Remove(T x); void Hide(string why, T item = null); }
abstract class B<T>(Db db) where T : class { protected DbSet<T> Set => db.Set<T>(); DbSet<T> _s; public DbSet<T> Lazy { get { return _s ??= Set; } } public virtual void Remove(T x) { Set.Remove(x); } }
class R<T>(Db db) : B<T>(db), J, I<T> where T : class { public IQueryable<T> Query() => Set; public T this[int i] { get => Set.Find(i); set { Set.Update(value); } } public override void Remove(T x) { base.Remove(x); } void I<T>.Hide(string why, T x) { x.Status = why; } public void Remove(int id) { var e = Set.Find(id); Remove(e); } public void All(params T[] xs) { foreach (var x in xs) x.Status = "s"; } }
static class Reg { static void Add(S s) { s.AddScoped(typeof(I<>), typeof(R<>)).Add(new D(typeof(I<Order>), typeof(R<Order>))); s.RegisterGeneric(typeof(R<>)).As(typeof(I<>)); s.AddScoped<I<Order>, R<Order>>(); } }
class S(I<Order> r, R<Order> c, Db db, int cid) { void M(List<int> ks, Order o) { foreach (var k in ks) c.Remove(k); foreach (int k in ks) { c.Remove(k); } var n = int.Parse("1"); c.Remove(n); c.Remove(o.Id); c.Remove(cid);
  I<Order> w = new R<Order>(db); w = c; ((I<Order>)c).Remove(o); var x = r[1]; x.Status = "s"; r.Hide(item: x, why: "b"); c.All(x, null); c.Lazy.ToList(); r[2] = x; c.Remove((int)o.Id.Value); r?.Query().Where(y => y.Id > 1).First().Status = "z"; } }
`
	ex, err := csharp.New()
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	trees, err := csharp.NewTreeParser()
	if err != nil {
		t.Fatal(err)
	}
	defer trees.Close()
	run := func(what, text string) {
		defer func() {
			if p := recover(); p != nil {
				t.Errorf("%s: panic: %v", what, p)
			}
		}()
		fr, err := ex.Extract(syntax.FileContext{RelPath: "a.cs", Project: syntax.Project{Key: "."}}, []byte(text))
		if err != nil {
			return
		}
		Recognise(Input{Files: []syntax.FileResult{fr}, Snapshots: []string{"a.cs"}, Parse: trees.Parse, AmbiguityCap: 5,
			Source: func(string) ([]byte, error) { return []byte(text), nil }})
	}
	for name, src := range map[string]string{"queries": src, "repositories": uses} {
		run(name, src)
		for i := 0; i < len(src); i += 3 {
			run(fmt.Sprintf("%s cut at %d", name, i), src[:i])
			run(fmt.Sprintf("%s, 5 bytes missing at %d", name, i), src[:i]+src[min(i+5, len(src)):])
		}
	}
	run("a loop over nothing", `using Microsoft.EntityFrameworkCore; class Db : DbContext { void M() { foreach (var k in ) { } } }`)
}
