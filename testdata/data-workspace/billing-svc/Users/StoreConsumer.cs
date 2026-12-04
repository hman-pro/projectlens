using Records.Users;
using static Records.Users.UserStore;
using Ledger = Records.Invoices.InvoiceLedger;

namespace Billing.Users;

// Billing code that reaches shared containers only through records-lib's
// helpers (spec 004). Records.Invoices comes from GlobalUsings.cs alone.
public class StoreConsumer
{
    private readonly UserStore users;

    public StoreConsumer(UserStore users)
    {
        this.users = users;
    }

    // Way 1: a static method of a type imported with `using`.
    public object LookupByEmail(string email) =>
        UserStore.FindByEmail(email); // expect: read inferred main users repo=records-lib via=UserStore.FindByEmail hops=1

    // Its caller in the same class: one more hop.
    public object HandleEmailLookup(string email) =>
        LookupByEmail(email); // expect: read inferred main users repo=records-lib via=UserStore.FindByEmail hops=2

    // Way 1: a static method brought in by `using static`.
    public object LookupByEmailStatic(string email) =>
        FindByEmail(email); // expect: read inferred main users repo=records-lib via=UserStore.FindByEmail hops=1

    // Way 1: a type imported only by `global using`.
    public object LookupInvoice(string id) =>
        InvoiceLedger.FindInvoice(id); // expect: read inferred main invoices repo=records-lib via=InvoiceLedger.FindInvoice hops=1

    // Way 2: a fully qualified call.
    public object LookupInvoiceQualified(string id) =>
        Records.Invoices.InvoiceLedger.FindInvoice(id); // expect: read inferred main invoices repo=records-lib via=InvoiceLedger.FindInvoice hops=1

    // Way 2: a `using` alias.
    public void ArchiveThroughAlias(object invoice) =>
        Ledger.ArchiveInvoice(invoice); // expect: write inferred main invoices repo=records-lib via=InvoiceLedger.ArchiveInvoice hops=1

    // Way 3: a local built with `new`; the helper writes.
    public void RegisterUser(object user)
    {
        var store = new UserStore();
        store.SaveUser(user); // expect: write inferred main users repo=records-lib via=UserStore.SaveUser hops=1
    }

    // Way 3, target-typed `new()`: FindUser's overloads all read users, so they are one helper.
    public object LookupUser(string email)
    {
        UserStore store = new();
        return store.FindUser(email); // expect: read inferred main users repo=records-lib via=UserStore.FindUser hops=1
    }

    // FindRecord's overloads read different containers: unresolved.
    public object LookupRecord(string id)
    {
        var store = new UserStore();
        return store.FindRecord(id); // expect: unresolved 2 containers=main/users,main/invoices
    }

    // FindAccount's overloads both read users, but one also writes invoices:
    // unresolved in the users answer too, not linked (FR-005).
    public object LookupAccount(string email)
    {
        var store = new UserStore();
        return store.FindAccount(email); // expect: unresolved 2 containers=main/users,main/invoices
    }

    // A declared field: way 3 (spec 005 FR-007), its way-5 row beside it; SaveUser is UserStore's.
    public void SaveForAccount(object user) =>
        users.SaveUser(user); // expect: write inferred main users repo=records-lib via=UserStore.SaveUser hops=1

    // A typed parameter is way 3 (spec 005 FR-007); UserStore defines no SaveCopy (an extension method) and a parameter has no way-5 fallback: unmatched.
    public void SaveCopyOf(UserStore store, object user) =>
        store.SaveCopy(user); // expect: unresolved 0

    // Way 5: an extension method on a field, one hop from the helper that writes.
    public void SaveCopyForAccount(object user) =>
        users.SaveCopy(user); // expect: write inferred main users repo=records-lib via=UserStore.SaveUser calls=UserStoreExtensions.SaveCopy hops=2

    // A `var` local without a constructor has no type (FR-003): not linked.
    public void SaveFound(object user)
    {
        var found = Lookup(user);
        found.SaveUser(user); // expect: none
    }

    private static object Lookup(object user) => user;

    // Console is no type of the workspace, though the file uses its namespaces
    // Records.Users and Records.Invoices (T026 e): neither linked nor counted.
    public void LogEmail(string email) =>
        Console.WriteLine(email); // expect: none

    // A parameter named like the field shadows it (T026 I-2): typed by its
    // declaration, it is way 3 (spec 005 FR-007).
    public void SaveWith(UserStore users, object item) =>
        users.SaveUser(item); // expect: write inferred main users repo=records-lib via=UserStore.SaveUser hops=1

    // A receiver bound to more than one type gets one candidate per type
    // that defines the method (T027, FR-002): UserStore and InvoiceArchive
    // both define CountAll, so a conditional or a reassignment is unresolved.
    public object CountEither(bool invoices)
    {
        IRecordCounter either = invoices ? new InvoiceArchive() : new UserStore();
        return either.CountAll(); // expect: unresolved 2 containers=main/users,main/invoices
    }

    public object CountReassigned(bool invoices)
    {
        IRecordCounter reassigned = new UserStore();
        if (invoices)
            reassigned = new InvoiceArchive();
        return reassigned.CountAll(); // expect: unresolved 2 containers=main/users,main/invoices
    }

    // A field bound to two types across the class (T027 fix round 1): way 5,
    // two candidates although only UserStore defines SaveUser.
    private dynamic recordStore = new UserStore();

    public void UseInvoices() => this.recordStore = new InvoiceArchive();

    public void SaveToRecordStore(object user) =>
        recordStore.SaveUser(user); // expect: unresolved 2 containers=main/users

    // null binds no type: the local holds a UserStore or nothing.
    public void SaveIfFresh(object user, bool isNew)
    {
        UserStore fresh = isNew ? new() : null;
        fresh.SaveUser(user); // expect: write inferred main users repo=records-lib via=UserStore.SaveUser hops=1
    }
}

// A field an object initializer binds elsewhere (T027 fix round 2): two
// candidates although only UserStore defines SaveUser.
public class RecordHolder
{
    public dynamic heldStore = new UserStore();

    public void Save(object user) =>
        heldStore.SaveUser(user); // expect: unresolved 2 containers=main/users
}

public class RecordHolderFactory
{
    public RecordHolder ForInvoices() => new RecordHolder { heldStore = new InvoiceArchive() };
}

// A field set through another object: a value of a type nobody wrote.
public class RecordKeeper
{
    public dynamic keptStore = new UserStore();

    public void Save(object user) =>
        keptStore.SaveUser(user); // expect: unresolved 2 containers=main/users
}

public class RecordKeeperSwitch
{
    public void ToInvoices(RecordKeeper keeper) => keeper.keptStore = new InvoiceArchive();
}

// A subclass reassigns the field its base reads.
public class BaseRecordWriter
{
    protected dynamic writerStore = new UserStore();

    public void Save(object user) =>
        writerStore.SaveUser(user); // expect: unresolved 2 containers=main/users
}

public class InvoiceRecordWriter : BaseRecordWriter
{
    public InvoiceRecordWriter()
    {
        writerStore = new InvoiceArchive();
    }
}

// A property's initializer and an assignment through `this`.
public class RecordSlot
{
    public dynamic slotStore { get; set; } = new UserStore();

    public void UseInvoices() => this.slotStore = new InvoiceArchive();

    public void Save(object user) =>
        slotStore.SaveUser(user); // expect: unresolved 2 containers=main/users
}
