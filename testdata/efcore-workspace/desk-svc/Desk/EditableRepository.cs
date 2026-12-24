using System;

namespace Desk;

public interface IEditable<T>
{
    void Add(T row);
}

public abstract class EditableRepository<T>(DeskContext db) : Repository<T>(db), IEditable<T> where T : class
{
    public void Add(T row) => Db.Set<T>().Add(row);

    public virtual void Remove(T row) => Db.Set<T>().Remove(row);
}

public class AgentRepository(DeskContext db) : EditableRepository<Agent>(db);

public class TicketArchive(DeskContext db) : EditableRepository<Ticket>(db)
{
    public override void Remove(Ticket row) => throw new NotSupportedException();
}

public class ArchiveService(TicketArchive archive, IEditable<Ticket> editable)
{
    public void Archive(Ticket ticket) => archive.Add(ticket);

    public void Edit(Ticket ticket) => editable.Add(ticket);
}
