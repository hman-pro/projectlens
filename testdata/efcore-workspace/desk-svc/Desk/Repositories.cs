using Microsoft.EntityFrameworkCore;

namespace Desk;

public abstract class Repository<T>(DeskContext db) where T : class
{
    protected DeskContext Db { get; } = db;

    public Task<List<T>> All() => Db.Set<T>().ToListAsync();
}

public class TicketRepository(DeskContext db) : Repository<Ticket>(db)
{
    public Task<List<Ticket>> Titled(string title) => Db.Tickets.Where(t => t.Title == title).ToListAsync();

    public Task<List<UrgentTicket>> Urgent() => Db.UrgentTickets.ToListAsync();

    public Task<List<Ticket>> Raw() => Db.Tickets.FromSqlRaw("select * from desk_tickets").ToListAsync();

    public Task<int> Agents() => Db.Agents.CountAsync();

    public Task<int> Audits() => Db.Audits.CountAsync();
}
