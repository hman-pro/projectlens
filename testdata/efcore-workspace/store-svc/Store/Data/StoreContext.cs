using Microsoft.EntityFrameworkCore;

namespace Store.Data;

// The snapshot states the table names; nothing here does.
public class StoreContext(DbContextOptions<StoreContext> options) : DbContext(options)
{
    public DbSet<Order> Orders { get; set; }
    public DbSet<Customer> Customers { get; set; }
    public DbSet<Coupon> Coupons { get; set; }
}
