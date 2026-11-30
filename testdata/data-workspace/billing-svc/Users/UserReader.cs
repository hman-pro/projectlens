using System.Threading.Tasks;
using Billing.Data;
using Microsoft.Azure.Cosmos;

namespace Billing.Users;

// Reads users through the shared access class.
public class UserReader
{
    private readonly SharedRecords records;
    private readonly CosmosClient client;

    public UserReader(SharedRecords records, CosmosClient client)
    {
        this.records = records;
        this.client = client;
    }

    public FeedIterator<object> All() =>
        records.QueryAsync<object>(ContainerNames.Users, "SELECT * FROM c"); // expect: read extracted main users

    public FeedIterator<object> Fresh()
    {
        var local = new SharedRecords(null);
        return local.QueryAsync<object>(ContainerNames.Users, "SELECT * FROM c"); // expect: read extracted main users
    }

    public Task<ItemResponse<object>> Raw(string id) =>
        client.GetContainer("main", "users").ReadItemAsync<object>(id, new PartitionKey(id)); // expect: read ambiguous main users; read ambiguous archive users

    public void Trace() =>
        Audit.Record(ContainerNames.Invoices); // expect: reference ambiguous main invoices; reference ambiguous archive invoices
}

public static class Audit
{
    public static void Record(string name) { }
}
