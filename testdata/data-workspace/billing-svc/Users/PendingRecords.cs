using System.Collections.Generic;
using System.Net.Http;
using Billing.Local;
using Records.Users;
using static Records.Users.UserStore;

namespace Billing.Users;

// Receivers whose bindings give them a known type that is not records-lib's
// UserStore (spec 004 I-1): a dictionary, a list built by a target-typed
// new(), an array, a third-party client and the service's own class.
// SaveUser is the one method of that name in the imported namespaces, yet
// none of these calls is UserStore's: none is linked.
public class PendingRecords
{
    private readonly Dictionary<string, object> byId = new Dictionary<string, object>();
    private readonly List<object> queue = new();
    private readonly object[] slots = { null };
    private readonly HttpClient http = new HttpClient();
    private readonly InvoiceDrafts drafts = new InvoiceDrafts();
    private readonly UserStore store = new UserStore();

    public void SavePending(object user)
    {
        byId.SaveUser(user); // expect: none
        queue.SaveUser(user); // expect: none
        slots.SaveUser(user); // expect: none
        http.SaveUser(user); // expect: none
        drafts.SaveUser(user); // expect: none
    }

    // A field built by records-lib's own constructor is pinned to that type (way 3).
    public void Save(object user) =>
        store.SaveUser(user); // expect: write inferred main users repo=records-lib via=UserStore.SaveUser hops=1

    // A parameter named like a method `using static` brings in shadows it (I-4).
    public object LookupWith(System.Func<string, object> FindByEmail, string email) =>
        FindByEmail(email); // expect: none
}
