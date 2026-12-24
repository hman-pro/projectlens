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
	run("whole", src)
	for i := 0; i < len(src); i += 3 {
		run(fmt.Sprintf("cut at %d", i), src[:i])
		run(fmt.Sprintf("5 bytes missing at %d", i), src[:i]+src[min(i+5, len(src)):])
	}
}
