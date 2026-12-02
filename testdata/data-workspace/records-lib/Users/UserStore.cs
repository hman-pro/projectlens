using Records.Data;

namespace Records.Users;

// A store that counts its records; UserStore and InvoiceArchive implement it.
public interface IRecordCounter
{
    object CountAll();
}

// Helpers over the declared access class; none is a declared access method.
public class UserStore : IRecordCounter
{
    // Overloads reaching the same container in the same direction: one helper.
    public object FindUser(string email)
    {
        var records = new RecordsDb(null);
        return records.Fetch("users", email); // expect: read extracted main users
    }

    public object FindUser(int id)
    {
        var records = new RecordsDb(null);
        return records.Fetch("users", id.ToString()); // expect: read extracted main users
    }

    // Overloads reaching different containers: a call to them cannot be attributed.
    public object FindRecord(string id)
    {
        var records = new RecordsDb(null);
        return records.Fetch("users", id); // expect: read extracted main users
    }

    public object FindRecord(int id)
    {
        var records = new RecordsDb(null);
        return records.Fetch("invoices", id.ToString()); // expect: read extracted main invoices
    }

    // Overloads that both read users, one also writing invoices: they differ
    // outside a users answer, so a call to them cannot be attributed in any
    // answer (FR-005: the comparison sees every line of both overloads).
    public object FindAccount(string email)
    {
        var records = new RecordsDb(null);
        return records.Fetch("users", email); // expect: read extracted main users
    }

    public object FindAccount(int id)
    {
        var records = new RecordsDb(null);
        records.Put("invoices", id); // expect: write extracted main invoices
        return records.Fetch("users", id.ToString()); // expect: read extracted main users
    }

    public void SaveUser(object user)
    {
        var records = new RecordsDb(null);
        records.Put("users", user); // expect: write extracted main users
    }

    public object CountAll()
    {
        var records = new RecordsDb(null);
        return records.Fetch("users", "count"); // expect: read extracted main users
    }

    // A static helper: callers need no instance.
    public static object FindByEmail(string email)
    {
        var records = new RecordsDb(null);
        return records.Fetch("users", email); // expect: read extracted main users
    }
}

// An extension method one hop from the helper that writes.
public static class UserStoreExtensions
{
    public static void SaveCopy(this UserStore store, object user) =>
        store.SaveUser(user); // expect: write inferred main users
}
