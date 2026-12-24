package efcore

import (
	"slices"
	"strings"
	"testing"
)

// mapped is a context with sets Orders and Customers and a body for
// OnModelCreating, and more code beside it.
func mapped(body, more string) sources {
	return sources{"api/Db.cs": `using Microsoft.EntityFrameworkCore; using System.ComponentModel.DataAnnotations.Schema; namespace N;
public class Order { public Address ShipTo { get; set; } }
public class Customer { }
public class Address { }
public class Db : DbContext { public DbSet<Order> Orders { get; set; } public DbSet<Customer> Customers { get; set; }
 protected override void OnModelCreating(ModelBuilder modelBuilder) { ` + body + ` } }
` + more}
}

// tables renders "Model table source", the namespace N left out.
func tables(t *testing.T, s sources) []string {
	t.Helper()
	res, _ := recognise(t, s)
	var out []string
	for _, l := range modelLines(res) {
		p := strings.Split(l, "|")
		out = append(out, strings.TrimPrefix(p[0], "N.")+" "+p[1]+" "+p[2])
	}
	slices.Sort(out)
	return out
}

func TestMappingCode(t *testing.T) {
	const cust = "Customer Customers default"
	for name, tt := range map[string]struct {
		body, more string
		want       []string
	}{
		"defaults":       {"", "", []string{"Order Orders default", cust}},
		"chained":        {`modelBuilder.Entity<Order>().ToTable("t").HasKey(o => o.Id);`, "", []string{"Order t explicit", cust}},
		"schema":         {`modelBuilder.Entity<Order>().ToTable("t", "s"); modelBuilder.Entity<Customer>().ToTable("c", schema: "s2");`, "", []string{"Order s.t explicit", "Customer s2.c explicit"}},
		"default schema": {`modelBuilder.HasDefaultSchema("d"); modelBuilder.Entity<Order>().ToTable("t");`, "", []string{"Order d.t explicit", "Customer d.Customers default"}},
		"lambda":         {`modelBuilder.Entity<Order>(b => { b.HasKey(o => o.Id); b.ToTable("t", x => x.IsTemporal()); });`, "", []string{"Order t explicit", cust}},
		"lambda only":    {`modelBuilder.Entity<Order>().ToTable(t => t.HasCheckConstraint("a", "b"));`, "", []string{"Order Orders default", cust}},
		"variable":       {`var e = modelBuilder.Entity<Order>(); e.ToTable("t");`, "", []string{"Order t explicit", cust}},
		"typeof":         {`modelBuilder.Entity(typeof(Order)).ToTable("t");`, "", []string{"Order t explicit", cust}},
		"metadata":       {`modelBuilder.Entity<Order>().Metadata.SetTableName("t");`, "", []string{"Order t explicit", cust}},
		"names":          {`modelBuilder.Entity<Order>().ToTable(nameof(Order)); modelBuilder.Entity<Customer>().ToTable(Names.Prefix + "cust");`, `static class Names { public const string Prefix = "x_"; }`, []string{"Order Order explicit", "Customer x_cust explicit"}},
		"interpolated":   {`const string p = "a"; modelBuilder.Entity<Order>().ToTable($"{p}_b");`, "", []string{"Order a_b explicit", cust}},
		"computed":       {`modelBuilder.Entity<Order>().ToTable(Name("x"));`, "", []string{"Order  unreadable", cust}},
		"another entity": {`modelBuilder.Entity<Extra>();`, "public class Extra { }", []string{"Order Orders default", cust, "Extra Extra default"}},
		"ignored":        {`modelBuilder.Ignore<Order>();`, "", []string{cust}},
		"view":           {`modelBuilder.Entity<Order>().ToView("v");`, "", []string{cust}},
		"no table":       {`modelBuilder.Entity<Order>().ToTable((string)null);`, "", []string{cust}},
		"configuration":  {`modelBuilder.ApplyConfiguration(new OrderCfg());`, `class OrderCfg : IEntityTypeConfiguration<Order> { public void Configure(EntityTypeBuilder<Order> builder) { builder.ToTable("t"); } }`, []string{"Order t explicit", cust}},
		"from assembly":  {`modelBuilder.ApplyConfigurationsFromAssembly(typeof(Db).Assembly);`, `class OrderCfg : IEntityTypeConfiguration<Order> { public void Configure(EntityTypeBuilder<Order> builder) { builder.ToTable("t"); } }`, []string{"Order t explicit", cust}},
		"not applied":    {``, `class OrderCfg : IEntityTypeConfiguration<Order> { public void Configure(EntityTypeBuilder<Order> builder) { builder.ToTable("t"); } }`, []string{"Order Orders default", cust}},
		"generic base configuration": {`modelBuilder.ApplyConfigurationsFromAssembly(GetType().Assembly);`, `abstract class BaseCfg<T> : IEntityTypeConfiguration<T> where T : class { protected abstract string Table { get; } public virtual void Configure(EntityTypeBuilder<T> b) { b.HasKey("Id"); } }
class OrderCfg : BaseCfg<Order> { protected override string Table => "x"; public override void Configure(EntityTypeBuilder<Order> b) { base.Configure(b); b.ToTable("t"); } }`, []string{"Order t explicit", cust}},
		"called directly":                   {`new OrderCfg().Configure(modelBuilder.Entity<Order>());`, `class OrderCfg { public void Configure(EntityTypeBuilder<Order> b) { b.ToTable("t"); } }`, []string{"Order t explicit", cust}},
		"own methods":                       {`modelBuilder.MapAll("t"); Conf(modelBuilder.Entity<Customer>());`, `static class X { public static void MapAll(this ModelBuilder b, string n) { b.Entity<Order>().ToTable(n); } } `, []string{"Order t explicit", "Customer  unreadable"}},
		"static helper":                     {`X.Map(modelBuilder.Entity<Order>());`, `static class X { public static void Map(EntityTypeBuilder<Order> b) { b.ToTable("t"); } }`, []string{"Order t explicit", cust}},
		"foreign helper":                    {`modelBuilder.Entity<Order>().ConfigureByConvention(); modelBuilder.Entity<Customer>().ToTable("c").ConfigureByConvention();`, "", []string{"Order  unreadable", "Customer c explicit"}},
		"renamed in a loop":                 {`modelBuilder.Entity<Order>().ToTable("t"); foreach (var e in modelBuilder.Model.GetEntityTypes()) { e.SetTableName(Snake(e.GetTableName())); }`, "", []string{"Order  unreadable", "Customer  unreadable"}},
		"owned":                             {`modelBuilder.Entity<Order>().OwnsOne(o => o.ShipTo, a => { a.ToTable("addresses"); });`, "", []string{"Order Orders default", "Address addresses explicit", cust}},
		"owned in the table":                {`modelBuilder.Entity<Order>().ToTable("t").OwnsOne(o => o.ShipTo).WithOwner(); modelBuilder.Owned<Address>();`, "", []string{"Order t explicit", cust}},
		"per hierarchy":                     {`modelBuilder.Entity<Rush>();`, `public class Rush : Order { }`, []string{"Order Orders default", "Rush Orders default", cust}},
		"through a class that is no entity": {`modelBuilder.Entity<Rush>(); modelBuilder.Entity<Order>().ToTable("t");`, `public class Mid : Order { } public class Rush : Mid { }`, []string{"Order t explicit", "Rush t explicit", cust}},
		"own table":                         {`modelBuilder.Entity<Rush>().ToTable("rush");`, `public class Rush : Order { }`, []string{"Order Orders default", "Rush rush explicit", cust}},
		"per type":                          {`modelBuilder.Entity<Rush>(); modelBuilder.Entity<Order>().UseTptMappingStrategy();`, `public class Rush : Order { }`, []string{"Order Orders default", "Rush Rush default", cust}},
		"per concrete type":                 {`modelBuilder.Entity<Base>().UseTpcMappingStrategy(); modelBuilder.Entity<Leaf>();`, `public abstract class Base { } public class Leaf : Base { }`, []string{"Order Orders default", "Leaf Leaf default", cust}},
	} {
		t.Run(name, func(t *testing.T) {
			diffLines(t, "tables", tables(t, mapped(tt.body, tt.more)), tt.want)
		})
	}
}

func TestTableAttribute(t *testing.T) {
	s := sources{"a/Db.cs": `using Microsoft.EntityFrameworkCore; using System.ComponentModel.DataAnnotations.Schema; namespace N;
[Table("orders_t", Schema = "s")] public class Order { }
[Table(Order2.Name)] public class Order2 { public const string Name = "o2"; }
public abstract class Named { } [Table("shared")] public abstract class WithTable { } public class Child : WithTable { }
[NotMapped] public class Skipped { }
[Table(Compute.Me)] public class Odd { }
public class Db : DbContext { DbSet<Order> Orders { get; set; } DbSet<Order2> Twos { get; set; } DbSet<Child> Children { get; set; } DbSet<Skipped> S { get; set; } DbSet<Odd> Odds { get; set; }
 protected override void OnModelCreating(ModelBuilder b) { b.Entity<Order2>().ToTable("fluent"); } }`}
	diffLines(t, "tables", tables(t, s), []string{
		"Order s.orders_t explicit", "Order2 fluent explicit", "Child shared explicit", "Odd  unreadable"})
}

func TestSetNamesOfOneEntity(t *testing.T) {
	s := sources{"a/Db.cs": `using Microsoft.EntityFrameworkCore; namespace N; class Order { } class Item { }
class Db : DbContext { DbSet<Order> Open { get; set; } DbSet<Order> Closed { get; set; } DbSet<Item> Items { get; set; } }
class Db2 : DbContext { DbSet<Item> Things { get; set; } protected override void ConfigureConventions(ModelConfigurationBuilder c) { c.Conventions.Remove(typeof(TableNameFromDbSetConvention)); } }`}
	diffLines(t, "tables", tables(t, s), []string{"Order Order default", "Item Items default", "Item Item default"})
}

func TestNamingConvention(t *testing.T) {
	s := mapped(`modelBuilder.Entity<Order>().ToTable("t");`, `class Start { void M(IServiceCollection s) { s.AddDbContext<Db>(o => o.UseNpgsql("x").UseSnakeCaseNamingConvention()); } }`)
	diffLines(t, "tables", tables(t, s), []string{"Order t explicit", "Customer  unreadable"})
}

func TestIdentity(t *testing.T) {
	s := sources{"a/Db.cs": `using Microsoft.AspNetCore.Identity.EntityFrameworkCore; namespace N;
public class AppUser : IdentityUser { public string City { get; set; } }
public class Db : IdentityDbContext<AppUser> { protected override void OnModelCreating(ModelBuilder b) { base.OnModelCreating(b); b.Entity<IdentityRole>().ToTable("roles"); } }
class S { void M(Db db) { var u = db.Users.First(); u.City = "x"; db.UserRoles.ToList(); db.Set<IdentityUserRole<string>>().Add(null); } }`}
	res, in := recognise(t, s)
	diffLines(t, "tables", tables(t, s), []string{
		"AppUser AspNetUsers builtin",
		"Microsoft.AspNetCore.Identity.IdentityRole roles explicit",
		"Microsoft.AspNetCore.Identity.IdentityRoleClaim AspNetRoleClaims builtin",
		"Microsoft.AspNetCore.Identity.IdentityUserClaim AspNetUserClaims builtin",
		"Microsoft.AspNetCore.Identity.IdentityUserLogin AspNetUserLogins builtin",
		"Microsoft.AspNetCore.Identity.IdentityUserRole AspNetUserRoles builtin",
		"Microsoft.AspNetCore.Identity.IdentityUserToken AspNetUserTokens builtin",
	})
	diffLines(t, "accesses", accessLines(res, in), []string{
		"M AspNetUsers read inferred", "M AspNetUsers write inferred", "M AspNetUserRoles read inferred", "M AspNetUserRoles write inferred"})
}

func TestWhatIsNoContext(t *testing.T) {
	s := sources{"a/Db.cs": `using System.Data.Entity; namespace N; class Order { } class Db : DbContext { public DbSet<Order> Orders { get; set; } }`,
		"a/Other.cs": `namespace N; class Item { } class My : IDbContext { public DbSet<Item> Items { get; set; } } class Q { void M(My m) { m.Items.ToList(); } }`}
	if got := tables(t, s); len(got) != 0 {
		t.Errorf("tables = %q", got)
	}
}

func TestCodeWithoutSnapshotEntityBesideOne(t *testing.T) {
	s := sources{"Shop.cs": strings.Replace(shopContext, "public DbSet<Order> Orders { get; set; }", "public DbSet<Order> Orders { get; set; } public DbSet<Note> Notes { get; set; }", 1) + "public class Note { }",
		"Migrations/ShopContextModelSnapshot.cs": shopSnapshot}
	diffLines(t, "tables", tables(t, s), []string{"Shop.Order shop_orders explicit", "Shop.Customer crm.Customers explicit", "Shop.Note Notes default"})
}

func TestDefaultNamesAreInferredAndHiddenOnesUnattached(t *testing.T) {
	s := mapped(`modelBuilder.Entity<Customer>().ToTable(Name());`, `public class V { } class S { void M(Db db) { db.Orders.ToList(); db.Customers.ToList(); } }`)
	res, in := recognise(t, s)
	diffLines(t, "accesses", accessLines(res, in), []string{"M Orders read inferred"})
	if res.Unattached["no_table_name"] != 1 {
		t.Errorf("unattached = %v", res.Unattached)
	}
	s = mapped(`modelBuilder.Entity<Order>().ToView("v");`, `class S { void M(Db db) { db.Orders.ToList(); } }`)
	res, _ = recognise(t, s)
	if len(res.Accesses) != 0 || res.Unattached["no_table"] != 1 {
		t.Errorf("view: %+v %v", res.Accesses, res.Unattached)
	}
}
