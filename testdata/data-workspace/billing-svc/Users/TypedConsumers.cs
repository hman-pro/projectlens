using Records.Users;

namespace Billing.Users;

// Billing code that reaches records-lib's helpers through declared types
// (spec 005 User Story 3). Records.Invoices comes from GlobalUsings.cs.

// A declared field of a library class set from a constructor parameter
// (scenario 3.2): way 3, not way 5 (FR-007).
public class UserDirectory
{
    private readonly UserStore _store;

    public UserDirectory(UserStore store)
    {
        _store = store;
    }

    public object Find(string email) =>
        _store.FindUser(email); // expect: read inferred main users repo=records-lib via=UserStore.FindUser hops=1

    // By name, InvoiceArchive.CountAll would be a second candidate; the
    // declared type pins UserStore's.
    public object Count() =>
        _store.CountAll(); // expect: read inferred main users repo=records-lib via=UserStore.CountAll hops=1
}

// A typed parameter: way 3 (FR-007).
public class UserLookups
{
    public object FindById(UserStore store, int id) =>
        store.FindUser(id); // expect: read inferred main users repo=records-lib via=UserStore.FindUser hops=1
}

// A field of a library interface: IRecordCounter.CountAll dispatches to its
// two implementations, UserStore and InvoiceArchive (spec 012; the name match
// of spec 005 counted IRecordCounter itself as a third).
public class RecordTotals
{
    private readonly IRecordCounter _counter;

    public RecordTotals(IRecordCounter counter)
    {
        _counter = counter;
    }

    public object Total() =>
        _counter.CountAll(); // expect: unresolved 2 containers=main/users,main/invoices
}
