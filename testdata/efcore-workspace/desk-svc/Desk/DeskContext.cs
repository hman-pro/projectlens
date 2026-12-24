using Microsoft.EntityFrameworkCore;
using Microsoft.EntityFrameworkCore.Metadata.Builders;

namespace Desk;

public class Ticket { public int Id { get; set; } public string Title { get; set; } }

public class UrgentTicket : Ticket { }

public class Agent { public int Id { get; set; } }

public class Audit { public int Id { get; set; } }

public class DeskContext : DbContext
{
    public DbSet<Ticket> Tickets { get; set; }
    public DbSet<UrgentTicket> UrgentTickets { get; set; }
    public DbSet<Agent> Agents { get; set; }
    public DbSet<Audit> Audits { get; set; }

    protected override void OnModelCreating(ModelBuilder modelBuilder)
    {
        modelBuilder.ApplyConfigurationsFromAssembly(typeof(DeskContext).Assembly);
        modelBuilder.Entity<Audit>().ToTable(Environment.MachineName + "_audit");
    }
}

public class TicketConfiguration : IEntityTypeConfiguration<Ticket>
{
    public void Configure(EntityTypeBuilder<Ticket> builder) => builder.ToTable("desk_tickets");
}
