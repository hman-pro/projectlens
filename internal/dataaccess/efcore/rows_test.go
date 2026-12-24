package efcore

import "testing"

func TestLoadedRows(t *testing.T) {
	const r, w, wi = "M shop_orders read extracted", "M shop_orders write extracted", "M shop_orders write inferred"
	const load = "var o = await _db.Orders.FirstOrDefaultAsync(x => x.Id == id); "
	for body, want := range map[string][]string{
		load + `o.Status = "x"; await _db.SaveChangesAsync();`: {r, wi},
		load + `o.Status = "x";`:                               {r, wi},
		load + `o.Id++;`:                                       {r, wi},
		load + `o.Id += 1;`:                                    {r, wi},
		load + `if (o is null) return; o!.Status = "x";`:       {r, wi},
		load + `(o.Status, o.Id) = ("x", 1);`:                  {r, wi},
		load + `o?.Cancel();`:                                  {r, wi + " via Order.Cancel"},
		load + `if (o is { Status: { } st, Customer: Customer u }) { u.Name = st; }`: {r},
		load + `o.Cancel();`:                {r, wi + " via Order.Cancel"},
		load + `o.Touch();`:                 {r},
		load + `o.Customer.Name = "x";`:     {r},
		load + `var p = o; p.Status = "x";`: {r, wi},
		load + `if (o == null) { o = new Order(); _db.Orders.Add(o); } o.Status = "x";`:                                                                 {r, w, wi},
		`Order o; if (c) { o = await _db.Orders.FindAsync(id); } else { o = new Order(); } o.Status = "x";`:                                             {r, wi},
		`var o = c ? await _db.Orders.FindAsync(id) : new Order(); o.Status = "x";`:                                                                     {r, wi},
		`if (await _db.Orders.FindAsync(id) is { } o) { o.Status = "x"; }`:                                                                              {r, wi},
		`if (await _db.Orders.FindAsync(id) is not Order o) return; o.Status = "x";`:                                                                    {r, wi},
		`foreach (var o in await _db.Orders.ToListAsync()) { o.Status = "x"; }`:                                                                         {r, wi},
		`foreach (var o in _db.Orders.Where(x => c)) { o.Status = "x"; }`:                                                                               {r, wi},
		`var l = await _db.Orders.ToListAsync(); l.ForEach(x => x.Status = "x");`:                                                                       {r, wi},
		`var l = await _db.Orders.ToListAsync(); var o = l.First(x => x.Id == id); o.Status = "x";`:                                                     {r, wi},
		`var l = await _db.Orders.ToListAsync(); l[0].Status = "x";`:                                                                                    {r, wi},
		`var d = await _db.Orders.ToDictionaryAsync(x => x.Id); d[1].Status = "x"; if (d.TryGetValue(2, out var o)) o.Status = "y";`:                    {r, wi},
		`var d = await _db.Orders.ToDictionaryAsync(x => x.Id); foreach (var (k, v) in d) v.Status = "x";`:                                              {r, wi},
		`var x = await (from o in _db.Orders select new { o, N = 1 }).FirstAsync(); x.o.Status = "x";`:                                                  {r, wi},
		`var l = await (from o in _db.Orders join u in _db.Customers on o.Id equals u.Id select o).ToListAsync(); foreach (var o in l) o.Status = "x";`: {r, wi, "M crm.Customers read extracted"},
		`_db.Orders.Attach(order); order.Status = "x";`:                                                                                                 {"M shop_orders reference extracted", wi},
		`var e = await _db.Orders.FindAsync(id); _db.Entry(e).CurrentValues.SetValues(dto);`:                                                            {r, wi},
		// not loaded rows
		`var o = await _db.Orders.AsNoTracking().FirstAsync(); o.Status = "x";`:                                  {r},
		`var o = await _db.Orders.AsNoTracking().AsTracking().FirstAsync(); o.Status = "x";`:                     {r, wi},
		`var o = await _db.Orders.Select(x => new OrderDto { Status = x.Status }).FirstAsync(); o.Status = "x";`: {r},
		`var o = await _db.Orders.Select(x => new Order { Id = x.Id }).FirstAsync(); o.Status = "x";`:            {r},
		`order.Status = "x"; foreach (var o in orders) o.Status = "x";`:                                          {},
		load + `Change(o); var s = o.Status;`:                                                                    {r},
		`var o = Make(); o.Status = "x"; var p = new Order(); p.Status = "y";`:                                   {},
	} {
		t.Run(body, func(t *testing.T) {
			res, in := recognise(t, inMethod(body))
			diffLines(t, "accesses", accessLines(res, in), want)
		})
	}
}

func TestEntityMethodThroughBaseAndBackingField(t *testing.T) {
	s := sources{"All.cs": `using Microsoft.EntityFrameworkCore; namespace N;
abstract class Entity { protected int _version; public void Bump() { _version++; } }
class Order : Entity { private string _s; public void Set(string s) { this._s = s; } public void Set(int n) { int _s = n; _s = 2; } public string Get() => _s; }
class Db : DbContext { public DbSet<Order> Orders { get; set; } }
class S { void A(Db db) { db.Orders.First().Bump(); } void B(Db db) { db.Orders.First().Set("x"); } void C(Db db) { db.Orders.First().Get(); } }`}
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{
		"A Orders read inferred", "A Orders write inferred via Entity.Bump", "B Orders read inferred", "B Orders write inferred via Order.Set", "C Orders read inferred"})
}

func TestRowMethodWithThis(t *testing.T) {
	s := sources{"All.cs": `using Microsoft.EntityFrameworkCore; namespace N;
class Item { public int Stock { get; set; } public int Take(int n) { int removed = Math.Min(n, this.Stock); this.Stock -= removed; return removed; } }
class Db : DbContext { public DbSet<Item> Items { get; set; } }
class S(Db db) { async Task M(Event @event) { foreach (var x in @event.Lines) { var item = await db.Items.FindAsync(x.Id); item?.Take(x.Units); } await db.SaveChangesAsync(); } }`}
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{"M Items read inferred", "M Items write inferred via Item.Take"})
}
