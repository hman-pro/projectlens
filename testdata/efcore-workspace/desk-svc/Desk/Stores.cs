using Microsoft.EntityFrameworkCore;

namespace Desk;

public interface IStore<T>
{
    IQueryable<T> Query();

    void Remove(T row);
}

public class Store<T>(DeskContext db) : IStore<T> where T : class
{
    public IQueryable<T> Query() => db.Set<T>();

    public void Remove(T row) => db.Set<T>().Remove(row);
}

public static class Registration
{
    public static void AddStores(this IServiceCollection services) =>
        services.AddScoped(typeof(IStore<>), typeof(Store<>));
}

public class TicketDesk(IStore<Ticket> tickets, IStore<Agent> agents)
{
    public Task<int> Open() => tickets.Query().CountAsync(t => t.Title != null);

    public async Task Close(int id)
    {
        var ticket = await tickets.Query().FirstAsync(t => t.Id == id);
        tickets.Remove(ticket);
    }

    public void Dismiss(Agent agent) => agents.Remove(agent);

    public IQueryable<Ticket> Every() => tickets.Query();
}
