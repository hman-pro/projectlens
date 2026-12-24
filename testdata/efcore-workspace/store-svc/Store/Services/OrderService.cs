using Microsoft.EntityFrameworkCore;
using Store.Data;

namespace Store.Services;

public static class OrderQueries
{
    public static Task PurgeAsync(this IQueryable<Order> orders) => orders.ExecuteDeleteAsync();
}

public class OrderService(StoreContext db)
{
    public Task<List<Order>> OpenOrders() => db.Orders.Where(o => o.Status == "open").ToListAsync();

    public void AddOrder(Order order) => db.Orders.Add(order);

    public Task DeleteClosed() => db.Orders.Where(o => o.Status == "closed").ExecuteDeleteAsync();

    public Task PurgeAll() => db.Orders.PurgeAsync();

    public Task<List<string>> OrderNames() =>
        (from o in db.Orders
         join c in db.Customers on o.CustomerId equals c.Id
         select c.Name).ToListAsync();

    public void RemoveOrder(Order order) => db.Remove(order);

    public async Task CloseOrder(int id)
    {
        var order = await db.Orders.FirstAsync(o => o.Id == id);
        order.Status = "closed";
        await db.SaveChangesAsync();
    }

    public async Task CancelAll()
    {
        foreach (var order in await db.Orders.ToListAsync())
        {
            order.Cancel();
        }
    }

    public async Task<string> Peek(int id)
    {
        var order = await db.Orders.AsNoTracking().FirstAsync(o => o.Id == id);
        order.Status = "seen";
        return order.Status;
    }

    public async Task Rename(int id, Order order)
    {
        var name = await db.Customers.Where(c => c.Id == id).Select(c => c.Name).FirstAsync();
        order.Status = name;
        db.Entry(order).State = EntityState.Modified;
    }
}
